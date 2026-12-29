package server

// The parts of the update check where time must pass.

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func updateApp(t *testing.T, answer http.HandlerFunc) (a *App, asked *atomic.Int64) {
	a, asked = testApp(t), new(atomic.Int64)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		answer(w, r)
	}))
	t.Cleanup(srv.Close)
	a.Config.UpdateCheck, a.Config.UpdateURL = true, srv.URL
	return a, asked
}

func lastWorked(t *testing.T, a *App) (at int64) {
	t.Helper()
	set := a.Settings()
	if err := a.DB.Run(func(c *Conn) error {
		info, err := serverVersionInfo(c, set)
		if err == nil && info.LastWorked != nil {
			at = *info.LastWorked
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return at
}

func TestUpdateCheckIsDaily(t *testing.T) {
	works := true
	a, asked := updateApp(t, func(w http.ResponseWriter, r *http.Request) {
		if !works {
			w.WriteHeader(500)
			return
		}
		_, _ = io.WriteString(w, `[{"tag_name":"v999.0.0","assets":[{"name":"compose.yaml"}]}]`)
	})
	start := now()
	for _, step := range []struct {
		what          string
		at            int64
		works         bool
		asked, worked int64
	}{
		{"the first check", start, true, 1, start},
		{"an hour later", start + 3600, true, 1, start},
		{"a second short of a day", start + day - 1, true, 1, start},
		{"a day later, and it fails", start + day, false, 2, start},
		{"an hour after the failure", start + day + 3600, true, 2, start},
		{"a day after the failure", start + 2*day, true, 3, start + 2*day},
		{"the clock was wrong and is put back", start + day, true, 4, start + day},
	} {
		works = step.works
		a.updateRound(context.Background(), step.at)
		if got := asked.Load(); got != step.asked {
			t.Fatalf("%s: asked %d times, want %d", step.what, got, step.asked)
		}
		if got := lastWorked(t, a); got != step.worked {
			t.Fatalf("%s: last worked at %d, want %d", step.what, got, step.worked)
		}
	}
}

func TestSlowUpdateAnswerIsGivenUp(t *testing.T) {
	defer func(d time.Duration) { updateTimeout = d }(updateTimeout)
	updateTimeout = 200 * time.Millisecond
	a, asked := updateApp(t, func(w http.ResponseWriter, r *http.Request) {
		// A little at a time, so only a limit on the whole answer ends it.
		for r.Context().Err() == nil {
			_, _ = io.WriteString(w, " ")
			w.(http.Flusher).Flush()
			time.Sleep(10 * time.Millisecond)
		}
	})
	done := make(chan struct{})
	go func() { a.updateRound(context.Background(), now()); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("a slow answer was never given up")
	}
	if asked.Load() != 1 || lastWorked(t, a) != 0 {
		t.Fatalf("asked %d times, last worked at %d", asked.Load(), lastWorked(t, a))
	}
}
