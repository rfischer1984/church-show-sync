package conformance

// Somebody who opens many connections: on the church's Wi-Fi without an account, with one, and on the
// ordinary listener.

import (
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"
)

// stalledLogin starts to sign in and never finishes.
const stalledLogin = "POST /v1/login HTTP/1.1\r\nHost: x\r\nContent-Type: application/json\r\nContent-Length: 100\r\n\r\n{"

// stranger opens a Local Connection and sends that, or gives nil when it can't.
func stranger(address string) net.Conn {
	conn, err := tls.DialWithDialer(&net.Dialer{Timeout: 2 * time.Second}, "tcp", address, &tls.Config{InsecureSkipVerify: true})
	if err != nil {
		return nil
	}
	_, _ = io.WriteString(conn, stalledLogin)
	return conn
}

// The server may have only 256 files open, and everybody comes from one address, as in Docker.
func TestStrangersCantCrowdOutAChurch(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no such limit")
	}
	t.Parallel()
	address, on := localOn(t)
	s := &T{t: t, dir: t.TempDir(), extra: append(on, "SYNC_TRUSTED_PROXIES=127.0.0.1"), openFiles: 256}
	s.start()
	t.Cleanup(s.stop)
	local := s.overLocal(address, keyAt(t, address))
	// As Church Show does: a new connection for each request.
	local.client.Transport.(*http.Transport).DisableKeepAlives = true

	const computers = 60
	var tokens []string
	for i := range computers {
		email := fmt.Sprintf("pat%d@x.org", i/8) // a few computers each, for the sign-in limit
		if i%8 == 0 {
			s.user(email)
		}
		b, _ := json.Marshal(M{"email": email, "password": PW, "app": "churchshow", "device": fmt.Sprint("Mac ", i)})
		r := s.do("POST", "/v1/login", "", strings.NewReader(string(b)), "x-forwarded-for", fmt.Sprintf("10.0.0.%d", i+1))
		expect(t, r, 200, "sign in")
		tokens = append(tokens, get(r.V, "token").(string))
	}
	var held []<-chan Res
	for i, token := range tokens {
		held = append(held, local.listen(fmt.Sprint("computer ", i), token).hold(50))
	}

	for range 300 {
		if conn := stranger(address); conn != nil {
			defer conn.Close()
		}
	}
	eq(t, s.call("GET", "/health", "", nil).Code, 200, "the other listener")
	for _, token := range tokens {
		eq(t, local.call("GET", "/v1/me", token, nil).Code, 200, "a computer that's signed in")
	}
	eq(t, local.login("pat1@x.org", "churchshow", "New Mac") != "", true, "a new computer can sign in")
	for i, h := range held {
		stillHeld(t, h, fmt.Sprint("computer ", i))
	}
	if n := strings.Count(s.log.String(), "level=WARN"); n != 1 {
		t.Fatalf("%d warnings:\n%s", n, s.log)
	}
	for range 30 {
		if conn := stranger(address); conn != nil {
			defer conn.Close()
		}
	}
	start := time.Now()
	s.stop()
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("stopping took %v", d)
	}
	for _, h := range held {
		eq(t, answered(t, h, "a computer").Code, 200)
	}
}

func TestTurningOffDoesntWaitForStrangers(t *testing.T) {
	address := freePort(t)
	s := setNew(t, "SYNC_LOCAL_LISTEN="+address)
	s.saveLocal(M{"on": true})
	conn := stranger(address)
	defer conn.Close()
	time.Sleep(200 * time.Millisecond)
	s.saveLocal(M{"on": false})
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := io.Copy(io.Discard, conn); errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatal("the stranger is still connected")
	}
}

// Without an account a request has to arrive in time, also when it drips. That's 10 seconds on the
// church's own network and 30 on the internet.
func TestAStrangersRequestHasToArriveInTime(t *testing.T) {
	t.Parallel()
	address, on := localOn(t)
	s := newT(t, on...)
	web := func() net.Conn {
		conn, err := net.Dial("tcp", s.addr)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.WriteString(conn, stalledLogin)
		return conn
	}
	for _, c := range []struct {
		what    string
		connect func() net.Conn
		limit   time.Duration
	}{{"local", func() net.Conn { return stranger(address) }, 10 * time.Second}, {"web", web, 30 * time.Second}} {
		t.Run(c.what, func(t *testing.T) {
			t.Parallel()
			// Only now, because a computer with few processors can keep this test waiting for its turn.
			start := time.Now()
			conn := c.connect()
			defer conn.Close()
			go func() {
				for range 60 {
					time.Sleep(time.Second)
					if _, err := io.WriteString(conn, " "); err != nil {
						return
					}
				}
			}()
			_ = conn.SetReadDeadline(start.Add(c.limit + 5*time.Second))
			answer, err := io.ReadAll(conn)
			if errors.Is(err, os.ErrDeadlineExceeded) || time.Since(start) < c.limit-2*time.Second {
				t.Fatalf("after %v: %v", time.Since(start), err)
			}
			if !strings.HasPrefix(string(answer), "HTTP/1.1 408 ") || !strings.Contains(string(answer), "The request took too long to arrive. Try again.") {
				t.Fatalf("the answer: %s", answer)
			}
		})
	}
}

// Everybody comes from one address again, and Pat keeps as many connections as Pat can.
func TestOneAccountCantCrowdOutTheOthers(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no such limit")
	}
	t.Parallel()
	address, on := localOn(t)
	s := &T{t: t, dir: t.TempDir(), extra: on, openFiles: 256}
	s.start()
	t.Cleanup(s.stop)
	s.user("pat@x.org")
	s.user("sam@x.org")
	local := s.overLocal(address, keyAt(t, address))
	local.client.Transport.(*http.Transport).DisableKeepAlives = true
	pat, sam := local.login("pat@x.org", "churchshow", "Mac"), local.login("sam@x.org", "churchshow", "Mac")
	held := local.listen("Sam", sam).hold(50)
	for range 200 {
		conn, err := tls.DialWithDialer(&net.Dialer{Timeout: 2 * time.Second}, "tcp", address, &tls.Config{InsecureSkipVerify: true})
		if err != nil {
			continue
		}
		defer conn.Close()
		fmt.Fprintf(conn, "GET /v1/server HTTP/1.1\r\nHost: x\r\nAuthorization: Bearer %s\r\n\r\n", pat)
		_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		_, _ = conn.Read(make([]byte, 2000)) // answered, and kept open
	}
	for range 50 {
		eq(t, local.call("GET", "/v1/me", sam, nil).Code, 200)
	}
	eq(t, local.call("GET", "/v1/me", pat, nil).Code, 200, "Pat too")
	stillHeld(t, held, "Sam")
}

func TestUnfinishedRequestsCantHoldUpTheOrdinaryListener(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no such limit")
	}
	t.Parallel()
	address, on := localOn(t)
	s := &T{t: t, dir: t.TempDir(), extra: on, openFiles: 256}
	s.start()
	t.Cleanup(s.stop)
	s.user("a@x.org")
	token := s.login("a@x.org", "churchshow", "Mac")
	local := s.overLocal(address, keyAt(t, address))
	held := s.listen("a computer", token).hold(45)
	var last net.Conn
	for i := range 300 {
		conn, err := net.DialTimeout("tcp", s.addr, 2*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		// Nothing, half a request, or a whole one and then nothing.
		_, _ = io.WriteString(conn, []string{"", "GET /health HTTP/1.1\r\nHost: x\r\n", "GET /health HTTP/1.1\r\nHost: x\r\n\r\n"}[i%3])
		if i%3 == 1 {
			last = conn
		}
	}
	for range 20 {
		eq(t, s.call("GET", "/v1/me", token, nil).Code, 200, "the ordinary listener")
		eq(t, local.call("GET", "/v1/me", token, nil).Code, 200, "the local one")
	}
	if n := strings.Count(s.log.String(), "level=WARN"); n != 1 || strings.Contains(s.log.String(), "too many open files") {
		t.Fatalf("%d warnings:\n%s", n, s.log)
	}
	// One that's left alone ends too, and a held request doesn't.
	_ = last.SetReadDeadline(time.Now().Add(35 * time.Second))
	if _, err := io.Copy(io.Discard, last); errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatal("an unfinished request is still open")
	}
	stillHeld(t, held, "a computer")
}

// Two accounts at one address keep as many connections as they can. They don't lock anybody out, and
// an admin can end them without a restart.
func TestSignedOutLocalConnectionsEnd(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no such limit")
	}
	t.Parallel()
	address, on := localOn(t)
	s := &T{t: t, dir: t.TempDir(), extra: on, openFiles: 256}
	s.start()
	t.Cleanup(s.stop)
	s.userAs("admin@x.org", true)
	for _, name := range []string{"pat", "sam", "kim"} {
		s.user(name + "@x.org")
	}
	local := s.overLocal(address, keyAt(t, address))
	local.client.Transport.(*http.Transport).DisableKeepAlives = true
	admin := s.login("admin@x.org", "suite-admin", "Admin page")
	kim := local.login("kim@x.org", "churchshow", "Kim's Mac")

	// Each has one held request; the others are idle.
	ask := func(token, path string) *tls.Conn {
		conn, err := tls.DialWithDialer(&net.Dialer{Timeout: 2 * time.Second}, "tcp", address, &tls.Config{InsecureSkipVerify: true})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { conn.Close() })
		fmt.Fprintf(conn, "GET %s HTTP/1.1\r\nHost: x\r\nAuthorization: Bearer %s\r\n\r\n", path, token)
		return conn
	}
	fill := func(token string) (conns []*tls.Conn) {
		first := ask(token, "/v1/wait") // told at once to check everything
		b := make([]byte, 2000)
		_ = first.SetReadDeadline(time.Now().Add(5 * time.Second))
		n, err := first.Read(b)
		if err != nil {
			t.Fatal(err)
		}
		_, body, _ := strings.Cut(string(b[:n]), "\r\n\r\n")
		var v any
		if err := json.Unmarshal([]byte(body), &v); err != nil {
			t.Fatalf("%v: %s", err, b[:n])
		}
		conns = append(conns, ask(token, "/v1/wait?seconds=50&since="+get(v, "marker").(string)))
		for range 60 {
			conn := ask(token, "/v1/server")
			_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
			if _, err := conn.Read(b); err != nil {
				t.Fatal(err)
			}
			conns = append(conns, conn)
		}
		return conns
	}
	open := func(conns []*tls.Conn, within time.Duration) (n int) {
		until := time.Now().Add(within)
		for _, conn := range conns {
			_ = conn.SetReadDeadline(until)
			if _, err := io.Copy(io.Discard, conn); errors.Is(err, os.ErrDeadlineExceeded) {
				n++
			}
		}
		return n
	}
	patsToken, samsToken := local.login("pat@x.org", "churchshow", "Pat's Mac"), local.login("sam@x.org", "churchshow", "Sam's Mac")
	pats, sams := fill(patsToken), fill(samsToken)
	for range 60 {
		eq(t, local.call("GET", "/v1/me", kim, nil).Code, 200, "somebody else at that address")
	}
	kims := local.listen("Kim", kim).hold(30)
	if n := open(pats, 200*time.Millisecond); n < 50 {
		t.Fatalf("only %d of Pat's connections are open", n)
	}

	expect(t, s.json("PATCH", "/v1/admin/accounts/"+s.userID(patsToken), admin, M{"disabled": true}), 200, "turn Pat's account off")
	eq(t, open(pats, time.Second), 0, "Pat's connections, at once")
	s.cli("", "user", "disable", "sam@x.org") // beside the server, which sees it within 5 seconds
	eq(t, open(sams, 7*time.Second), 0, "Sam's connections")
	stillHeld(t, kims, "Kim")

	// Signing out gets its answer, and then the connection ends.
	leaving := ask(kim, "/v1/server")
	b := make([]byte, 2000)
	_ = leaving.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := leaving.Read(b); err != nil {
		t.Fatal(err)
	}
	fmt.Fprintf(leaving, "POST /v1/logout HTTP/1.1\r\nHost: x\r\nContent-Length: 0\r\nAuthorization: Bearer %s\r\n\r\n", kim)
	_ = leaving.SetReadDeadline(time.Now().Add(2 * time.Second))
	answer, err := io.ReadAll(leaving)
	if errors.Is(err, os.ErrDeadlineExceeded) || !strings.HasPrefix(string(answer), "HTTP/1.1 204 ") {
		t.Fatalf("signing out: %v %s", err, answer)
	}
	eq(t, answered(t, kims, "Kim").Code, 401)
}
