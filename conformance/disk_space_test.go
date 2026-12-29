package conformance

// The warning that a disk is too full for the next backup. A test can't fill a disk, so an
// uploaded file is made far larger than any disk: all of it is a hole that takes no room.

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestDiskTooFullForTheNextBackup(t *testing.T) {
	s := setNew(t)
	v := s.firstBackup()
	eq(t, get(v, "low_space"), M{"main": nil, "second_copy": nil})
	_, hash := s.upload(s.pat, []byte("a video"))
	// The backup can't put the file in its folder, so it never starts to copy it.
	unblock := blockFolder(t, filepath.Dir(s.backupFile(hash)))
	s.stop()
	const huge = 8 << 40
	resize := func(size int64) error {
		s.exec("UPDATE blobs SET size = ?1 WHERE hash = ?2", size, hash)
		return os.Truncate(filepath.Join(s.dir, "data", "blobs", hash[:2], hash), size)
	}
	if err := resize(huge); err != nil {
		t.Skipf("this disk can't hold a file with a hole: %v", err)
	}
	s.start()

	low := func(v any) bool { return get(v, "low_space", "main") != nil }
	v = s.backupsWhen("the warning", low)
	eq(t, get(v, "status", "main", "failure"), nil, "low space isn't a Failed Backup")
	since := num(get(v, "low_space", "main", "since"))
	if needed, free := num(get(v, "low_space", "main", "needed")), num(get(v, "low_space", "main", "free")); needed <= huge || free <= 0 || free >= needed {
		t.Fatalf("needed %v, free %v", needed, free)
	}

	// A restart doesn't make it a new warning.
	time.Sleep(1100 * time.Millisecond)
	s.restart()
	v = s.backupsWhen("the warning after a restart", low)
	eq(t, num(get(v, "low_space", "main", "since")), since)

	// It clears at the next check once there's room.
	s.stop()
	if err := resize(int64(len("a video"))); err != nil {
		t.Fatal(err)
	}
	unblock()
	s.start()
	r := s.call("POST", backupsURL, s.adminPage, nil)
	expect(t, r, 200, "Back Up Now")
	eq(t, get(r.V, "backups", "low_space", "main"), nil)
}
