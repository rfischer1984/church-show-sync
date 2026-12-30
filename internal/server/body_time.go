package server

// Time limits for request bodies, so somebody without an account can't hold a connection open by
// sending one slowly or not at all.

import (
	"io"
	"net/http"
	"time"
)

// strangerBodyTime is how long a whole body may take on the ordinary listener when nobody is signed
// in: signing in and the first admin's setup. Those are a few hundred bytes, and 64 KB at most.
const strangerBodyTime = 30 * time.Second

// timedBody is a request's body with a time limit.
type timedBody struct {
	io.ReadCloser
	conn *http.ResponseController
	// stall is how long a signed-in caller may send nothing. 0: no limit.
	stall    time.Duration
	signedIn bool
}

// limitBodyTime gives the body a time limit: total for all of it, until callerSignedIn. From then
// on only stall counts.
func limitBodyTime(w http.ResponseWriter, r *http.Request, total, stall time.Duration) {
	if r.Body == nil || r.Body == http.NoBody {
		return
	}
	b := &timedBody{ReadCloser: r.Body, conn: http.NewResponseController(w), stall: stall}
	b.wait(total)
	r.Body = b
}

// wait gives what's read next this long to arrive. 0: no limit.
func (b *timedBody) wait(d time.Duration) {
	var until time.Time
	if d > 0 {
		until = time.Now().Add(d)
	}
	_ = b.conn.SetReadDeadline(until)
}

func (b *timedBody) Read(p []byte) (int, error) {
	if b.signedIn && b.stall > 0 {
		b.wait(b.stall)
	}
	n, err := b.ReadCloser.Read(p)
	if err == io.EOF {
		b.wait(0) // the answer may take longer
	}
	return n, err
}

// callerSignedIn notes whose request this is.
func callerSignedIn(r *http.Request, s *Session) {
	if b, ok := r.Body.(*timedBody); ok && !b.signedIn {
		b.signedIn = true
		b.wait(b.stall)
	}
	if c, ok := r.Context().Value(localConnKey{}).(*localConn); ok {
		c.signedIn(s.User.ID, s.DeviceID)
	}
}

// callerRefused notes that this request's caller isn't signed in, whoever the connection was before.
func callerRefused(r *http.Request) {
	if c, ok := r.Context().Value(localConnKey{}).(*localConn); ok {
		c.refused()
	}
}
