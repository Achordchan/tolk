package screenshot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func exchange(t *testing.T, request string, translate func(context.Context, string, string, string) (string, error)) Response {
	t.Helper()
	input, feed := io.Pipe()
	output, reply := io.Pipe()
	defer input.Close()
	defer output.Close()
	done := make(chan error, 1)
	go func() { done <- Serve(input, reply, translate); reply.Close() }()
	fmt.Fprintln(feed, request)
	var res Response
	if err := json.NewDecoder(output).Decode(&res); err != nil {
		t.Fatal(err)
	}
	feed.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	return res
}
func TestBlockTranslation(t *testing.T) {
	res := exchange(t, `{"id":7,"source":"自动检测","target":"英语","blocks":["一","二"]}`, func(_ context.Context, text, source, target string) (string, error) {
		if source != "自动检测" || target != "英语" {
			return "", errors.New("language lost")
		}
		return "translated:" + text, nil
	})
	if res.ID != 7 || len(res.Texts) != 2 || res.Texts[1] != "translated:二" {
		t.Fatalf("%+v", res)
	}
}
func TestFailureDoesNotExportPartialTranslation(t *testing.T) {
	res := exchange(t, `{"id":8,"blocks":["one","two"]}`, func(_ context.Context, text, _, _ string) (string, error) {
		if text == "two" {
			return "", errors.New("offline")
		}
		return "ok", nil
	})
	if res.Error != "offline" || len(res.Texts) != 0 {
		t.Fatalf("%+v", res)
	}
}

// Blocks are translated a few at a time, and the answer keeps their order
// whichever finishes first.
func TestBlocksTranslateConcurrentlyInOrder(t *testing.T) {
	var running, peak atomic.Int32
	res := exchange(t, `{"id":9,"blocks":["a","b","c","d","e","f","g","h"]}`, func(_ context.Context, text, _, _ string) (string, error) {
		n := running.Add(1)
		defer running.Add(-1)
		for {
			p := peak.Load()
			if n <= p || peak.CompareAndSwap(p, n) {
				break
			}
		}
		// Earlier blocks take longer, so they finish last.
		time.Sleep(time.Duration('i'-text[0]) * 5 * time.Millisecond)
		return strings.ToUpper(text), nil
	})
	if res.Error != "" || strings.Join(res.Texts, "") != "ABCDEFGH" {
		t.Fatalf("%+v", res)
	}
	if p := peak.Load(); p < 2 || p > blockWorkers {
		t.Fatalf("peak concurrency %d, want 2..%d", p, blockWorkers)
	}
}

// The first failure stops the blocks still running and starts no others.
func TestFailureCancelsOtherBlocks(t *testing.T) {
	var started atomic.Int32
	res := exchange(t, `{"id":10,"blocks":["bad","x","x","x","x","x","x","x","x","x"]}`, func(ctx context.Context, text, _, _ string) (string, error) {
		started.Add(1)
		if text == "bad" {
			return "", errors.New("quota exceeded")
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(5 * time.Second):
			return "late", nil
		}
	})
	if res.Error != "quota exceeded" || len(res.Texts) != 0 {
		t.Fatalf("%+v", res)
	}
	if n := started.Load(); n > blockWorkers {
		t.Fatalf("%d blocks started after the failure, want at most %d", n, blockWorkers)
	}
}

func TestWorkspaceCloseReleasesCaptureWithoutTranslation(t *testing.T) {
	var out bytes.Buffer
	closed := false
	err := Serve(strings.NewReader("{\"closed\":true}\n"), &out, func(context.Context, string, string, string) (string, error) {
		t.Fatal("close translated")
		return "", nil
	}, func() { closed = true })
	if err != nil || !closed || out.Len() != 0 {
		t.Fatalf("close=%v err=%v out=%s", closed, err, out.String())
	}
}

func TestReadyDoesNotCloseOrTranslate(t *testing.T) {
	var out bytes.Buffer
	ready := false
	err := Serve(strings.NewReader("{\"ready\":true}\n"), &out, func(context.Context, string, string, string) (string, error) {
		t.Fatal("ready translated")
		return "", nil
	}, func() { t.Fatal("ready closed") }, func() { ready = true })
	if err != nil || !ready || out.Len() != 0 {
		t.Fatalf("ready=%v error=%v", ready, err)
	}
}

func TestWarmLineIsNeverATranslationRequest(t *testing.T) {
	var out bytes.Buffer
	err := Serve(strings.NewReader("{\"warm\":true,\"types\":\"cache\",\"typesMs\":12}\n"), &out, func(context.Context, string, string, string) (string, error) {
		t.Fatal("warm translated")
		return "", nil
	}, func() { t.Fatal("warm closed") }, func() { t.Fatal("warm counted as ready") })
	// A reply here would be read by the workspace as its start message.
	if err != nil || out.Len() != 0 {
		t.Fatalf("error=%v out=%s", err, out.String())
	}
}

func TestCloseCancelsActiveTranslation(t *testing.T) {
	reader, writer := io.Pipe()
	defer reader.Close()
	started := make(chan struct{})
	closed := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- Serve(reader, io.Discard, func(ctx context.Context, _, _, _ string) (string, error) {
			close(started)
			<-ctx.Done()
			return "", ctx.Err()
		}, func() { close(closed) })
	}()
	fmt.Fprintln(writer, `{"id":1,"blocks":["text"]}`)
	<-started
	fmt.Fprintln(writer, `{"closed":true}`)
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("close blocked behind translation")
	}
	writer.Close()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("translation not cancelled")
	}
}

func TestDisconnectCancelsActiveTranslation(t *testing.T) {
	input, feed := io.Pipe()
	defer input.Close()
	started := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- Serve(input, io.Discard, func(ctx context.Context, _, _, _ string) (string, error) {
			close(started)
			<-ctx.Done()
			return "", ctx.Err()
		})
	}()
	fmt.Fprintln(feed, `{"id":1,"blocks":["text"]}`)
	<-started
	feed.Close()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("EOF did not cancel translation")
	}
}
