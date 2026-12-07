// Package screenshot defines the private protocol used by the native workspace.
package screenshot

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
)

type Request struct {
	Warm   bool     `json:"warm"`
	Ready  bool     `json:"ready"`
	Closed bool     `json:"closed"`
	ID     int      `json:"id"`
	Source string   `json:"source"`
	Target string   `json:"target"`
	Blocks []string `json:"blocks"`
}
type Response struct {
	ID    int      `json:"id"`
	Texts []string `json:"texts"`
	Error string   `json:"error"`
}

// Serve translates in reading order, preserving block positions in the response.
// No recognized content is logged or forwarded to the main-window editor.
func Serve(in io.Reader, out io.Writer, translate func(context.Context, string, string, string) (string, error), onClose ...func()) error {
	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 4096), 2<<20)
	encoder := json.NewEncoder(out)
	ctx, cancel := context.WithCancel(context.Background())
	var workers sync.WaitGroup
	defer func() { cancel(); workers.Wait() }()
	var writeMu sync.Mutex
	closed := false
	for scanner.Scan() {
		var req Request
		if err := json.Unmarshal(scanner.Bytes(), &req); err != nil {
			return fmt.Errorf("invalid screenshot request: %w", err)
		}
		if req.Warm {
			// The launch handshake (Process.WaitWarm); never a translation request.
			continue
		}
		if req.Ready {
			if len(onClose) > 1 {
				onClose[1]()
			}
			continue
		}
		if req.Closed {
			cancel()
			closed = true
			if len(onClose) > 0 {
				onClose[0]()
			}
			continue
		}
		if closed {
			continue
		}
		workers.Add(1)
		go func(req Request) {
			defer workers.Done()
			res := Response{ID: req.ID, Texts: []string{}}
			if len(req.Blocks) == 0 || len(req.Blocks) > 200 {
				res.Error = "识别段落数量无效，请缩小选区"
			} else if texts, err := translateBlocks(ctx, req, translate); ctx.Err() != nil {
				return
			} else if err != nil {
				res.Error = err.Error()
				res.Texts = nil
			} else {
				res.Texts = texts
			}
			writeMu.Lock()
			defer writeMu.Unlock()
			if ctx.Err() == nil {
				_ = encoder.Encode(res)
			}
		}(req)
	}
	if err := scanner.Err(); err != nil {
		cancel()
		return err
	}
	return nil
}

// blockWorkers is how many blocks of one screenshot are translated at once:
// each is a network round trip, so ten paragraphs one after another took ten.
const blockWorkers = 4

// translateBlocks translates every block, a few at a time, keeping their
// order. Any failure fails the whole screenshot, so a partial translation is
// never shown: the first block to fail cancels the others, and its error is
// the one reported.
func translateBlocks(ctx context.Context, req Request, translate func(context.Context, string, string, string) (string, error)) ([]string, error) {
	for _, text := range req.Blocks {
		if len(text) > 16000 {
			return nil, errors.New("识别段落过长，请缩小选区")
		}
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	texts := make([]string, len(req.Blocks))
	var (
		failOnce sync.Once
		failure  error
	)
	sem := make(chan struct{}, blockWorkers)
	var wg sync.WaitGroup
	for i, text := range req.Blocks {
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
		}
		if ctx.Err() != nil {
			break
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			var err error
			if texts[i], err = translate(ctx, text, req.Source, req.Target); err != nil {
				failOnce.Do(func() { failure = err; cancel() })
			}
		}()
	}
	wg.Wait()
	if failure != nil {
		return nil, failure
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return texts, nil
}
