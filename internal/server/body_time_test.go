package server

import (
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Bodies sent in pieces to a handler that signs the caller in, or doesn't, before it reads.
func TestBodyTimes(t *testing.T) {
	const total, stall = 300 * time.Millisecond, 200 * time.Millisecond
	type result struct {
		body string
		err  error
		held bool // the request was still there well after its body
	}
	for name, c := range map[string]struct {
		signedIn bool
		stall    time.Duration
		pieces   int
		every    time.Duration
		late     bool
	}{
		"a stranger in time":             {pieces: 2, every: 20 * time.Millisecond},
		"a stranger who drips":           {pieces: 20, every: 50 * time.Millisecond, late: true},
		"signed in, slow and steady":     {signedIn: true, stall: stall, pieces: 12, every: 50 * time.Millisecond},
		"signed in and stuck":            {signedIn: true, stall: stall, pieces: 2, every: 600 * time.Millisecond, late: true},
		"signed in and stuck, unlimited": {signedIn: true, pieces: 2, every: 600 * time.Millisecond},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got := make(chan result, 1)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				limitBodyTime(w, r, total, c.stall)
				if c.signedIn {
					callerSignedIn(r, &Session{})
				}
				b, err := io.ReadAll(r.Body)
				res := result{body: string(b), err: err}
				if err == nil {
					select {
					case <-r.Context().Done():
					case <-time.After(2 * total):
						res.held = true
					}
				}
				got <- res
			}))
			defer srv.Close()
			conn, err := net.Dial("tcp", srv.Listener.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			_, _ = io.WriteString(conn, "POST / HTTP/1.1\r\nHost: x\r\nContent-Length: "+strconv.Itoa(c.pieces)+"\r\n\r\n")
			for i := range c.pieces {
				if i > 0 {
					time.Sleep(c.every)
				}
				if _, err := io.WriteString(conn, "x"); err != nil {
					break
				}
			}
			res := <-got
			if c.late {
				if !errors.Is(res.err, os.ErrDeadlineExceeded) {
					t.Fatalf("got %+v, want it to run out of time", res)
				}
				return
			}
			if res.err != nil || res.body != strings.Repeat("x", c.pieces) || !res.held {
				t.Fatalf("got %+v", res)
			}
		})
	}
}
