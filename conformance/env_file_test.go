package conformance

// server.env in the data folder: settings for a server without a compose.yaml.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func (s *T) envFile(text string) string {
	s.t.Helper()
	path := filepath.Join(s.dir, "data", "server.env")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		s.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		s.t.Fatal(err)
	}
	return path
}

func TestServerEnvHasTheSettings(t *testing.T) {
	s := setNew(t)
	s.stop()
	// As Notepad saves it, with a mark at the start and Windows line ends.
	s.envFile("\ufeff# Our own settings\r\n\r\n  SYNC_LOCAL = on \r\nSYNC_BACKUP_KEEP=\"9\"\r\nSYNC_BACKUP_COPY_DIR=\r\nSYNC_QUOTA_MB=5\r\nSYNC_FUTURE=1\r\n")
	s.extra = append(s.extra, "SYNC_BACKUP_KEEP=", "SYNC_LOCAL_LISTEN="+freePort(t))
	s.start()
	settings := get(s.settings(), "settings")
	eq(t, get(settings, "backup_keep", "value"), 9)
	eq(t, get(settings, "backup_keep", "source"), "env")
	eq(t, get(settings, "quota_mb", "value"), 4, "a real environment variable wins")
	eq(t, get(s.call("GET", localURL, s.adminPage, nil).V, "on"), true)
	if log := s.log.String(); !strings.Contains(log, "SYNC_FUTURE") {
		t.Fatalf("nothing about the setting this version doesn't know: %s", log)
	}
}

func TestBadServerEnvIsNamed(t *testing.T) {
	s := newT(t)
	s.stop()
	for text, want := range map[string]string{
		"# fine\n\nSYNC_LOCAL: on\n":            `line 3 must be like SYNC_QUOTA_MB=100, not "SYNC_LOCAL: on"`,
		"SYNC_LOCAL=on\nPATH=/bin\n":            `line 2 must be like SYNC_QUOTA_MB=100, not "PATH=/bin"`,
		"SYNC_LOCAL=on\n\nSYNC_LOCAL=off\n":     "line 3 sets SYNC_LOCAL again",
		"SYNC_DATA=/elsewhere\n":                "line 1: SYNC_DATA can't be set here, because this file is in the data folder",
		"\xff\xfeS\x00Y\x00N\x00C\x00":          "save it as UTF-8",
		"SYNC_MAX_UPLOAD_MB=\nSYNC_QUOTA_MB=x9": "SYNC_QUOTA_MB must be a whole number",
	} {
		path := s.envFile(text)
		s.extra = []string{"SYNC_QUOTA_MB="}
		for _, args := range [][]string{{"serve"}, {"user", "list"}} {
			out := s.fails(args...)
			if !strings.Contains(out, want) || !strings.Contains(out, path) {
				t.Fatalf("%v with %q doesn't say %q and %s: %s", args, text, want, path, out)
			}
		}
	}
}
