package server

import (
	"os"
	"time"
)

// On Windows a file that another program has open can't be renamed or removed, and virus scanners
// and indexers open new files for a moment. So these try again for a while before they give up.
const (
	busyFileTime = 3 * time.Second
	busyFileWait = 10 * time.Millisecond // the first wait; each one is twice as long, up to a quarter second
)

func patiently(f func() error) error {
	until := time.Now().Add(busyFileTime)
	for wait := busyFileWait; ; wait = min(2*wait, 250*time.Millisecond) {
		err := f()
		if err == nil || !mayBeBusy(err) || time.Now().After(until) {
			return err
		}
		time.Sleep(wait)
	}
}

// rename is os.Rename for files that must be there after a power cut. Follow it with syncDir.
func renameFile(from, to string) error {
	return patiently(func() error { return moveFile(from, to) })
}

func removeFile(path string) error {
	return patiently(func() error { return os.Remove(path) })
}
