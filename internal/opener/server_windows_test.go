package opener

import (
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
)

// This test's own process stands in for the service, and then for a program that isn't it.
func TestOnlyTheServiceIsAsked(t *testing.T) {
	for _, address := range []string{"127.0.0.1:0", "0.0.0.0:0"} {
		l, err := net.Listen("tcp", address)
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		asked := make(chan string, 100)
		go http.Serve(l, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			asked <- r.URL.Path
			w.Write([]byte(`{"needed":true}`))
		}))
		me := uint32(os.Getpid())
		s, err := lookForServer(me)
		if err != nil || !s.needed || !s.at.Addr().IsLoopback() || !strings.HasSuffix(l.Addr().String(), s.at.String()[strings.LastIndexByte(s.at.String(), ':'):]) {
			t.Fatalf("%s: %+v %v", address, s, err)
		}
		if p := <-asked; p != "/v1/setup" {
			t.Fatal(p)
		}
		if _, err := askServer(s.at, me+1); err == nil || !strings.Contains(err.Error(), "another program") {
			t.Fatalf("%s: %v", address, err)
		}
		if len(asked) > 0 {
			t.Fatal("a program that isn't the service was asked")
		}
		l.Close()
	}
}

func TestAdminPartTakesOnlyItsOwnArguments(t *testing.T) {
	const key = "0123456789abcdef0123456789abcdef"
	for _, args := range [][]string{{adminPart}, {adminPart, `..\file`}, {adminPart, key + `\x`}, {adminPart, key, "other"}, {adminPart, key, startFirst, "more"}} {
		if is, err := AdminPart(args); !is || err == nil || !strings.Contains(err.Error(), "arguments") {
			t.Errorf("%v: %v %v", args, is, err)
		}
	}
	if is, err := AdminPart(nil); is || err != nil {
		t.Error("without arguments it's the ordinary part")
	}
}
