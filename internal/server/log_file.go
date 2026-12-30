package server

// The log of a server that runs without a window, as a Windows service does. It's two files in the
// data folder: when server.log is full it becomes server-before.log and a new one starts.

import (
	"os"
	"path/filepath"
	"sync"

	"suitesync/internal/installation"
)

// logBytes is the most that both files hold together.
const logBytes = 10 << 20

// LogFile is a log that keeps only its newest lines.
type LogFile struct {
	mu   sync.Mutex
	dir  string
	max  int64 // of one file
	f    *os.File
	size int64
}

// OpenLogFile opens the log in the data folder.
func OpenLogFile(data string) (*LogFile, error) {
	return openLogFile(filepath.Join(data, installation.LogFolder), logBytes)
}

func openLogFile(dir string, both int64) (*LogFile, error) {
	if err := ensureDir(dir); err != nil {
		return nil, err
	}
	l := &LogFile{dir: dir, max: both / 2}
	return l, l.open()
}

// Path is the file with the newest lines.
func (l *LogFile) Path() string { return filepath.Join(l.dir, installation.LogFile) }

func (l *LogFile) open() error {
	f, err := os.OpenFile(l.Path(), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return err
	}
	l.f, l.size = f, info.Size()
	return nil
}

// Write adds one line.
func (l *LogFile) Write(b []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f != nil && l.size > 0 && l.size+int64(len(b)) > l.max {
		l.f.Close()
		l.f = nil
		// If it can't be moved now, it grows a little more and the next line tries again.
		_ = os.Rename(l.Path(), filepath.Join(l.dir, "server-before.log"))
	}
	if l.f == nil {
		if err := l.open(); err != nil {
			return 0, err
		}
	}
	n, err := l.f.Write(b)
	l.size += int64(n)
	return n, err
}

func (l *LogFile) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f == nil {
		return nil
	}
	err := l.f.Close()
	l.f = nil
	return err
}
