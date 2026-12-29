package server

// Noticing a Second Copy that hangs. A network drive that goes away can hold up a read or write
// for good, without an error, and nothing can end that from outside. So a copy that makes no
// progress for an hour counts as failed, and once more for each hour after that. Only progress
// counts, not the time a copy takes: a large first copy to a slow drive can run for days.
//
// The stuck copy is left alone. It goes on if the drive answers. Until it ends, no other copy
// starts to that folder; one to a different folder may.

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"slices"
	"sync/atomic"
	"time"
)

// stuckMinutes is how long a copy may go without progress. Checking a large database on a slow
// drive is the longest step that shows none.
const stuckMinutes = 60

// syncEvery is how many bytes are written before waiting for them to be on the disk. Without it
// a large file could sit in memory and then take very long at once, which looks like hanging.
const syncEvery = 64 << 20

// copyRun is one round of copying. moves goes up with every bit of progress. The other fields
// belong to secondCopy.mu.
type copyRun struct {
	moves  atomic.Int64
	folder string // "" until the round has read the setting
	seen   int64  // moves at the last minute's look
	idle   int    // minutes without progress
	noted  bool   // counted as failed since it last made progress
	again  bool   // another round is wanted when it ends
	// checking: the round is over and the weekly check is on (second_copy_check.go). wanted asks it
	// for another round between two files.
	checking, wanted bool
}

func (r *copyRun) progress() {
	if r != nil {
		r.moves.Add(1)
	}
}

func (r *copyRun) stuck() bool { return r.idle >= stuckMinutes }

func (s *secondCopy) begin() *copyRun {
	run := &copyRun{}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.runs = append(s.runs, run)
	return run
}

func (s *secondCopy) end(run *copyRun) {
	s.mu.Lock()
	s.runs = slices.DeleteFunc(s.runs, func(r *copyRun) bool { return r == run })
	again := run.again || run.wanted
	s.mu.Unlock()
	if again {
		s.due()
	}
	s.look()
}

// look makes the loop see that a run ended or went on to its check.
func (s *secondCopy) look() {
	select {
	case s.ended <- struct{}{}:
	default:
	}
}

// copying: a copy is running or about to, and isn't stuck. The caller holds mu.
func (s *secondCopy) copying() bool {
	return slices.ContainsFunc(s.runs, func(r *copyRun) bool { return !r.stuck() && (!r.checking || r.wanted) })
}

// rereading: the weekly check is on and isn't stuck. The caller holds mu.
func (s *secondCopy) rereading() bool {
	return slices.ContainsFunc(s.runs, func(r *copyRun) bool { return !r.stuck() && r.checking })
}

// isCopying: a run that isn't stuck is copying or checking.
func (s *secondCopy) isCopying() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.ContainsFunc(s.runs, func(r *copyRun) bool { return !r.stuck() })
}

// askCheck asks a running weekly check for a round of copying. False when there's none.
func (s *secondCopy) askCheck() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.runs, func(r *copyRun) bool { return !r.stuck() && r.checking })
	if i >= 0 {
		s.runs[i].wanted = true
	}
	return i >= 0
}

// takeWanted is whether the check was asked for a round, which starts now.
func (s *secondCopy) takeWanted(run *copyRun) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !run.wanted {
		return false
	}
	run.wanted, run.checking = false, false
	return true
}

func (s *secondCopy) setChecking(run *copyRun, on bool) {
	s.mu.Lock()
	run.checking = on
	s.mu.Unlock()
	if on {
		s.look()
	}
}

// follow ties a round to its folder, unless another copy is still stuck there. The caller
// holds mu.
func (s *secondCopy) follow(run *copyRun, folder string) bool {
	for _, r := range s.runs {
		if r != run && r.folder == folder && folder != "" {
			r.again = true
			return false
		}
	}
	run.folder = folder
	return true
}

// watchCopies is the look at the running copies once a minute. It counts a stuck copy as failed
// and gives that error, or nil.
func (a *App) watchCopies() error {
	sc := a.secondCopy
	sc.mu.Lock()
	defer sc.mu.Unlock()
	for _, r := range sc.runs {
		if moves := r.moves.Load(); moves != r.seen {
			r.seen, r.idle, r.noted = moves, 0, false
		} else {
			r.idle++
		}
	}
	i := slices.IndexFunc(sc.runs, func(r *copyRun) bool { return r.stuck() && r.folder != "" })
	if i < 0 {
		return nil
	}
	var set secondCopySetting
	if err := a.DB.Run(func(c *Conn) (err error) { set, err = secondCopyLoad(c, a.Config); return }); err != nil {
		slog.Error("reading the Second Copy folder failed: " + err.Error())
		return nil
	}
	i = slices.IndexFunc(sc.runs, func(r *copyRun) bool { return r.stuck() && r.folder == set.Folder })
	if i < 0 || set.Folder == "" {
		return nil // stuck on a folder that isn't used any more
	}
	run := sc.runs[i]
	if run.idle%stuckMinutes != 0 && a.BackupStatus(secondCopyBackups).Failure != nil {
		return nil // counted within the hour
	}
	err := errors.New("nothing was copied for an hour, because " + set.Folder + " doesn't respond. Check the drive and its connection. If the copy doesn't go on after that, restart the sync server.")
	run.noted, run.again = true, true
	a.backupFailed(secondCopyBackups, err)
	a.spaceMeasured(secondCopyBackups, nil)
	a.secondCopySearched(nil, nil) // it isn't available, so the lost files are lost
	slog.Error("Second Copy failed: " + err.Error())
	return err
}

// CLISecondCopy is `suite-sync backup`'s Second Copy, made before the command ends.
func CLISecondCopy(a *App) error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- a.copyBackups(ctx) }()
	minute := time.NewTicker(time.Minute)
	defer minute.Stop()
	for {
		select {
		case err := <-done:
			return err
		case <-minute.C:
			if err := a.watchCopies(); err != nil {
				return err
			}
		}
	}
}

// steadyWriter writes a copy so that progress means bytes on the disk.
type steadyWriter struct {
	run      *copyRun
	f        *os.File
	unsynced int
}

var _ io.Writer = (*steadyWriter)(nil)

func (w *steadyWriter) Write(b []byte) (int, error) {
	n, err := w.f.Write(b)
	if err != nil {
		return n, err
	}
	w.run.progress()
	if w.unsynced += n; w.unsynced >= syncEvery {
		w.unsynced = 0
		if err := w.f.Sync(); err != nil {
			return n, err
		}
		w.run.progress()
	}
	return n, nil
}
