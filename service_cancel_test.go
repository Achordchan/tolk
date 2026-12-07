package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"tolk/internal/engine"
)

// slowEngine waits on "slow" until its request is cancelled, and answers
// anything else at once.
type slowEngine struct{ started chan struct{} }

func (s slowEngine) Translate(ctx context.Context, text, _, _ string) (engine.Result, error) {
	if text != "slow" {
		return engine.Result{Text: "译文"}, nil
	}
	close(s.started)
	select {
	case <-ctx.Done():
		return engine.Result{}, ctx.Err()
	case <-time.After(5 * time.Second):
		return engine.Result{Text: "too late"}, nil
	}
}

// A new main-window translation cancels the one before, which the page would
// only have thrown away.
func TestMainTranslationCancelsThePreviousOne(t *testing.T) {
	t.Setenv("TOLK_HOME", t.TempDir()) // no config: microsoft with no options
	eng := slowEngine{started: make(chan struct{})}
	enginesMu.Lock()
	clear(engines)
	engines[`microsoft|[null,null]`] = eng
	enginesMu.Unlock()
	t.Cleanup(func() { enginesMu.Lock(); clear(engines); enginesMu.Unlock() })

	first := make(chan error, 1)
	go func() {
		_, err := Tolk{}.Translate("slow", "英语", "简体中文")
		first <- err
	}()
	<-eng.started
	r, err := Tolk{}.Translate("fast", "英语", "简体中文")
	if err != nil || r.Text != "译文" {
		t.Fatalf("second translation: %+v, %v", r, err)
	}
	select {
	case err := <-first:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("first translation ended with %v, want it cancelled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the first translation kept running")
	}
}
