package opener

import (
	"testing"
	"time"
)

func TestNewestProblem(t *testing.T) {
	const log = `time=2026-12-29T09:00:00.000+01:00 level=ERROR msg="Church Show Sync didn't start: an old reason"
time=2026-12-29T10:00:00.250+01:00 level=INFO msg="Windows asked the server to stop"
time=2026-12-29T10:00:01.500+01:00 level=ERROR msg="Church Show Sync didn't start: can't listen on 127.0.0.1:8099; is something else using that port?: \"no\""
time=2026-12-29T10:00:01.600+01:00 level=WARN msg="something else"
`
	at := func(s string) time.Time {
		t.Helper()
		when, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Fatal(err)
		}
		return when
	}
	const want = `Church Show Sync didn't start: can't listen on 127.0.0.1:8099; is something else using that port?: "no"`
	if got := newestProblem(log, at("2026-12-29T09:00:01.500900Z")); got != want {
		t.Errorf("got %s", got)
	}
	if got := newestProblem(log, at("2026-12-29T10:00:00Z")); got != "" {
		t.Errorf("an old problem: %s", got)
	}
	if got := newestProblem("time=2026-12-29T10:00:00Z level=ERROR msg=short\n", at("2026-12-29T10:00:00Z")); got != "short" {
		t.Errorf("without quotes: %s", got)
	}
	if got := newestProblem("half a line", time.Time{}); got != "" {
		t.Errorf("got %s", got)
	}
}
