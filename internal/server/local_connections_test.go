package server

import (
	"encoding/hex"
	"io"
	"net"
	"testing"
	"time"
)

// The key pair is RFC 6979's P-256 example (A.2.5). The expected values were worked out with
// Python's hashlib. Church Show's tests use the same ones.
func TestServerCodeExample(t *testing.T) {
	spki, err := hex.DecodeString("3059301306072a8648ce3d020106082a8648ce3d030107034200" +
		"0460fed4ba255a9d31c961eb74c6356d68c049b8923b61fa6ce669622e60f29fb6" +
		"7903fe1008b8bc99a41ae9e95628bc64f2f1b20c2d7e9f5177a3c294d4462299")
	if err != nil {
		t.Fatal(err)
	}
	key, code := keyAndCode(spki)
	if want := "5a7a78cca4a0f420d9bc62bb669c3c2759e39f723d3ae10dcbe0f0815a07ecd4"; key != want {
		t.Errorf("key %s, want %s", key, want)
	}
	if want := "DYQM-ECRH-AA64"; code != want {
		t.Errorf("Server Code %s, want %s", code, want)
	}
}

type callers struct {
	net.Listener
	next chan net.Conn
}

func (c callers) Accept() (net.Conn, error) {
	if conn, ok := <-c.next; ok {
		return conn, nil
	}
	return nil, net.ErrClosed
}

type caller struct {
	net.Conn
	from net.Addr
}

func (c caller) RemoteAddr() net.Addr { return c.from }

func TestOnlyTheOwnNetworkMayConnect(t *testing.T) {
	for from, welcome := range map[string]bool{
		"127.0.0.1:5000":               true,
		"10.0.0.5:5000":                true,
		"172.16.0.1:5000":              true,
		"172.31.255.254:5000":          true,
		"192.168.1.20:5000":            true,
		"169.254.10.10:5000":           true,
		"[::1]:5000":                   true,
		"[fd00::5]:5000":               true,
		"[fe80::1%en0]:5000":           true,
		"[::ffff:192.168.1.20]:5000":   true,
		"172.15.0.1:5000":              false,
		"172.32.0.1:5000":              false,
		"100.64.0.1:5000":              false,
		"203.0.113.9:5000":             false,
		"[2001:db8::1]:5000":           false,
		"[::ffff:203.0.113.9]:5000":    false,
		"[64:ff9b::192.168.1.20]:5000": false,
	} {
		addr, err := net.ResolveTCPAddr("tcp", from)
		if err != nil {
			t.Fatal(err)
		}
		near, far := net.Pipe()
		next := make(chan net.Conn, 1)
		next <- caller{near, addr}
		close(next)
		conn, err := ownNetworkOnly{callers{next: next}, newLocalDoor(doorLimitsFor(256))}.Accept()
		if got := err == nil; got != welcome {
			t.Errorf("%s: let in %v, want %v", from, got, welcome)
		}
		if welcome {
			conn.Close()
			continue
		}
		// Refused means hung up, without a word.
		_ = far.SetReadDeadline(time.Now().Add(time.Second))
		if n, err := far.Read(make([]byte, 1)); n != 0 || err != io.EOF {
			t.Errorf("%s: got %d bytes and %v, want a closed connection", from, n, err)
		}
	}
}
