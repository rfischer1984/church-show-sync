package server

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLogFileKeepsTheNewest(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "logs")
	f, err := openLogFile(dir, 1000)
	if err != nil {
		t.Fatal(err)
	}
	line := func(i int) string { return fmt.Sprintf("line %04d %s\n", i, strings.Repeat("x", 60)) }
	for i := range 100 {
		if _, err := f.Write([]byte(line(i))); err != nil {
			t.Fatal(err)
		}
	}
	f.Close()
	read := func() string {
		old, _ := os.ReadFile(filepath.Join(dir, "server-before.log"))
		b, err := os.ReadFile(filepath.Join(dir, "server.log"))
		if err != nil {
			t.Fatal(err)
		}
		return string(old) + string(b)
	}
	all := read()
	if len(all) > 1000 || len(all) < 500 || !strings.HasSuffix(all, line(98)+line(99)) {
		t.Fatalf("%d bytes, ending with %q", len(all), all[max(0, len(all)-150):])
	}
	// A restart goes on in the same file.
	f, err = openLogFile(dir, 1000)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.Write([]byte("after\n")); err != nil {
		t.Fatal(err)
	}
	if got := read(); got != all+"after\n" {
		t.Fatalf("%q", got)
	}
}
