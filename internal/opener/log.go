package opener

import (
	"strconv"
	"strings"
	"time"
)

// newestProblem is the last error in the server's log at or after a time, or "" when there's none.
// Other lines are never shown, because the log is only for administrators.
func newestProblem(log string, since time.Time) string {
	lines := strings.Split(log, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		at, rest, ok := strings.Cut(strings.TrimPrefix(strings.TrimSpace(lines[i]), "time="), " level=ERROR msg=")
		if !ok {
			continue
		}
		// The log has milliseconds, so the line may seem a little older than it is.
		if t, err := time.Parse(time.RFC3339, at); err != nil || t.Before(since.Add(-time.Millisecond)) {
			return ""
		}
		if quoted, err := strconv.QuotedPrefix(rest); err == nil {
			rest, _ = strconv.Unquote(quoted)
		}
		return rest
	}
	return ""
}
