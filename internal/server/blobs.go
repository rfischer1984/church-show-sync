package server

// Uploaded files on disk, stored by their SHA-256 under `blobs/ab/<hash>`. A
// file never changes once stored. Uploads go to `blobs/tmp` first and are renamed into place
// only after the server has checked the hash, so a half-finished upload is never visible.
// Resumable uploads keep their pieces so far in `blobs/partial` (kept across restarts, so an
// upload carries on after one) until the last piece arrives.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const partialDir = "partial"

// Blobs is the folder of stored files.
type Blobs struct {
	root string
}

type uploadResult int

const (
	uploadStored uploadResult = iota
	uploadWrongHash
	uploadTooBig
)

// Upload is how storing a file went; Size is set when it was stored.
type Upload struct {
	Result uploadResult
	Size   uint64
}

// tempFile removes an unfinished upload's temp file however the upload ends, including when
// the connection drops mid-way. Call done() when the file has been moved into place.
type tempFile struct {
	path string
	kept bool
}

func (t *tempFile) remove() {
	if !t.kept {
		_ = removeFile(t.path)
	}
}

func OpenBlobs(root string) (*Blobs, error) {
	for _, d := range []string{"tmp", partialDir} {
		dir := filepath.Join(root, d)
		if err := os.MkdirAll(dir, 0o777); err != nil {
			return nil, fmt.Errorf("can't make %s: %w", dir, err)
		}
	}
	return &Blobs{root: root}, nil
}

// Root is the blobs folder.
func (b *Blobs) Root() string { return b.root }

// partial is where a resumable upload's pieces so far are kept: one file per user, app and
// hash.
func (b *Blobs) partial(owner string, hash BlobHash) string {
	return filepath.Join(b.root, partialDir, owner+"."+string(hash))
}

// partialsOf is the unfinished resumable uploads whose names start with `owner.`, oldest
// first.
func (b *Blobs) partialsOf(owner string) []string {
	entries, err := os.ReadDir(filepath.Join(b.root, partialDir))
	if err != nil {
		return nil
	}
	type found struct {
		t time.Time
		p string
	}
	var list []found
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), owner+".") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		list = append(list, found{info.ModTime(), filepath.Join(b.root, partialDir, e.Name())})
	}
	sort.Slice(list, func(i, j int) bool {
		if !list[i].t.Equal(list[j].t) {
			return list[i].t.Before(list[j].t)
		}
		return list[i].p < list[j].p
	})
	out := make([]string, len(list))
	for i, f := range list {
		out[i] = f.p
	}
	return out
}

// ClearStalePartials drops, at server start, resumable uploads that got no new piece for age.
func (b *Blobs) ClearStalePartials(age time.Duration) {
	dir := filepath.Join(b.root, partialDir)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		info, err := e.Info()
		if err == nil && time.Since(info.ModTime()) > age {
			_ = removeFile(filepath.Join(dir, e.Name()))
		}
	}
}

// finishPartial stores a finished resumable upload, if it hashes to hash; the partial file is
// gone either way.
func (b *Blobs) finishPartial(partial string, hash BlobHash) (Upload, error) {
	guard := b.tempFile()
	defer guard.remove()
	if err := renameFile(partial, guard.path); err != nil {
		return Upload{}, err
	}
	f, err := os.Open(guard.path)
	if err != nil {
		return Upload{}, err
	}
	h := sha256.New()
	size, err := io.Copy(h, f)
	f.Close()
	if err != nil {
		return Upload{}, err
	}
	if hex.EncodeToString(h.Sum(nil)) != string(hash) {
		return Upload{Result: uploadWrongHash}, nil
	}
	if err := b.place(guard, hash); err != nil {
		return Upload{}, err
	}
	return Upload{Result: uploadStored, Size: uint64(size)}, nil
}

// tempFile is a new file name in `tmp`, removed by remove() unless placed.
func (b *Blobs) tempFile() *tempFile {
	return &tempFile{path: filepath.Join(b.root, "tmp", string(NewID()))}
}

// ClearUnfinished: at server start, anything in `tmp` is from an upload that never finished.
func (b *Blobs) ClearUnfinished() error {
	tmp := filepath.Join(b.root, "tmp")
	_ = os.RemoveAll(tmp)
	return os.MkdirAll(tmp, 0o777)
}

// Path is where a stored file is.
func (b *Blobs) Path(hash BlobHash) string {
	h := string(hash)
	return filepath.Join(b.root, h[:2], h)
}

// Put reads the upload, checks it hashes to hash and is at most max bytes, and stores it.
func (b *Blobs) Put(hash BlobHash, body io.Reader, max uint64) (Upload, error) {
	guard := b.tempFile()
	defer guard.remove()
	f, err := os.Create(guard.path)
	if err != nil {
		return Upload{}, err
	}
	defer f.Close()
	h := sha256.New()
	got, err := copyAtMost(io.MultiWriter(f, h), body, max)
	switch {
	case err != nil:
		return Upload{}, err
	case got.over:
		return Upload{Result: uploadTooBig}, nil
	case got.read != nil:
		return Upload{}, fmt.Errorf("the upload stopped: %w", got.read)
	}
	size := got.n
	if err := f.Sync(); err != nil {
		return Upload{}, err
	}
	f.Close()
	if hex.EncodeToString(h.Sum(nil)) != string(hash) {
		return Upload{Result: uploadWrongHash}, nil
	}
	if err := b.place(guard, hash); err != nil {
		return Upload{}, err
	}
	return Upload{Result: uploadStored, Size: size}, nil
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// place moves a checked file into place under its hash (unless the server already has it).
func (b *Blobs) place(guard *tempFile, hash BlobHash) error {
	dest := b.Path(hash)
	if exists(dest) {
		return nil
	}
	shard := filepath.Dir(dest)
	newShard := !exists(shard)
	if err := os.MkdirAll(shard, 0o777); err != nil {
		return err
	}
	if err := renameFile(guard.path, dest); err != nil {
		return err
	}
	guard.kept = true
	// The rename (and a new shard folder) must be on disk before the database says the file
	// exists.
	if err := syncDir(shard); err != nil {
		return err
	}
	if newShard {
		return syncDir(b.root)
	}
	return nil
}

// hasFile: the folder has the file at its recorded size.
func (b *Blobs) hasFile(f storedFile) bool {
	info, err := os.Stat(b.Path(f.hash))
	return err == nil && info.Mode().IsRegular() && info.Size() == f.size
}

// fileState is how a recorded file is in one folder.
type fileState int

const (
	fileGood fileState = iota
	fileGone
	fileDamaged
)

// look is how a file is in this folder, going by its size and, with reread, its contents too.
// The error is a folder or file that can't be looked at, which says nothing about the file.
func (b *Blobs) look(f storedFile, reread bool) (fileState, error) {
	info, err := os.Stat(b.Path(f.hash))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return fileGone, nil
	case err != nil:
		return 0, err
	case !info.Mode().IsRegular() || info.Size() != f.size:
		return fileDamaged, nil
	case !reread:
		return fileGood, nil
	}
	return b.reread(f.hash)
}

// reread is how a file is in this folder, going by its contents alone.
func (b *Blobs) reread(hash BlobHash) (fileState, error) {
	in, err := os.Open(b.Path(hash))
	if errors.Is(err, fs.ErrNotExist) {
		return fileGone, nil
	}
	if err != nil {
		return 0, err
	}
	defer in.Close()
	sum, err := sumOf(in)
	switch {
	case errors.Is(err, errUnreadable):
		return fileDamaged, nil
	case err != nil:
		return 0, err
	case sum != hash:
		return fileDamaged, nil
	}
	return fileGood, nil
}

// errUnreadable: a file opened, but reading its contents failed, as on a bad part of a disk.
var errUnreadable = errors.New("couldn't read the file")

// sumOf is the SHA-256 of a file's contents.
func sumOf(in io.Reader) (BlobHash, error) { return copySum(io.Discard, in) }

// copySum copies in to out and gives the SHA-256 of what it copied. A read that fails part-way
// is errUnreadable.
func copySum(out io.Writer, in io.Reader) (BlobHash, error) {
	h := sha256.New()
	got, err := copyAtMost(io.MultiWriter(out, h), in, math.MaxUint64)
	if err != nil {
		return "", err
	}
	if got.read != nil {
		return "", fmt.Errorf("%w: %w", errUnreadable, got.read)
	}
	return BlobHash(hex.EncodeToString(h.Sum(nil))), nil
}

// rereadFiles reads every file in a folder of stored files and sorts them into those that match
// their hash and those that don't. between runs before each file. It ends early with ctx. run (or
// nil) notes progress.
func rereadFiles(ctx context.Context, run *copyRun, folder fs.FS, between func()) (good, damaged hashSet, err error) {
	good, damaged = hashSet{}, hashSet{}
	sum := func(path string) (BlobHash, error) {
		f, err := folder.Open(path)
		if err != nil {
			return "", err
		}
		defer f.Close()
		return sumOf(untilDone{ctx, f, run})
	}
	shards, err := fs.ReadDir(folder, ".")
	if errors.Is(err, fs.ErrNotExist) {
		return good, damaged, nil
	}
	if err != nil {
		return nil, nil, err
	}
	for _, shard := range shards {
		if !shard.IsDir() {
			continue
		}
		files, err := fs.ReadDir(folder, shard.Name())
		if err != nil {
			return nil, nil, err
		}
		for _, f := range files {
			hash, err := ParseBlobHash(f.Name())
			if err != nil || f.Name()[:2] != shard.Name() || !f.Type().IsRegular() {
				continue
			}
			between()
			got, err := sum(shard.Name() + "/" + f.Name())
			switch {
			case ctx.Err() != nil:
				return nil, nil, ctx.Err()
			case errors.Is(err, fs.ErrNotExist):
			case err != nil || got != hash:
				damaged[hash] = true
			default:
				good[hash] = true
			}
		}
	}
	return good, damaged, nil
}

// fileReview is what copyStored found wrong with the live files, for the admin.
type fileReview struct {
	// lost are Lost Files: no good copy in either folder.
	lost []TroubledFile
	// backupOnly are gone or damaged in the live data, with a good copy in the backup folder.
	backupOnly []TroubledFile
	// looked is every file it looked at.
	looked hashSet
}

// copyStored makes dest have a good copy of every file from has (for backups), and never writes
// to from. A file's size says whether dest's copy is good, but for the doubtful ones, which an
// earlier check found damaged, the contents do. A file with no good copy in either is a Lost File,
// not an error.
func copyStored(from, dest *Blobs, files []storedFile, doubtful hashSet) (fileReview, error) {
	r := fileReview{looked: hashSet{}}
	for _, f := range files {
		reread := doubtful[f.hash]
		kept, err := dest.look(f, reread)
		if err != nil {
			return r, fmt.Errorf("couldn't look at a file in the backup folder: %w", err)
		}
		live, err := from.look(f, reread)
		if err != nil {
			return r, fmt.Errorf("couldn't look at an uploaded file: %w", err)
		}
		if kept != fileGood && live == fileGood {
			src, to := from.Path(f.hash), dest.Path(f.hash)
			if err := makeShard(dest.root, filepath.Dir(to)); err != nil {
				return r, err
			}
			err := copyIntoPlace(src, to, f.hash)
			switch {
			case errors.Is(err, errDamagedSource):
				live = fileDamaged
			case err != nil:
				return r, err
			default:
				kept = fileGood
			}
		}
		r.looked[f.hash] = true
		if live == fileGood {
			continue
		}
		trouble := TroubledFile{Hash: f.hash, Size: f.size, Damaged: live == fileDamaged}
		if kept == fileGood {
			r.backupOnly = append(r.backupOnly, trouble)
		} else {
			r.lost = append(r.lost, trouble)
		}
	}
	return r, nil
}

// makeShard makes a shard folder in root, if it isn't there, so that it survives a power cut.
func makeShard(root, shard string) error {
	if exists(shard) {
		return nil
	}
	if err := os.MkdirAll(shard, 0o777); err != nil {
		return err
	}
	return syncDir(root)
}

// errDamagedSource: a file to copy doesn't match its hash, or can't be read to its end.
var errDamagedSource = errors.New("the file is damaged")

// copyIntoPlace copies a file under a temporary name and renames it to `to`, so a half-made
// copy never has the real name. A copy that doesn't have the hash want isn't put in place
// (errDamagedSource).
func copyIntoPlace(src, to string, want BlobHash) error {
	part := strings.TrimSuffix(to, filepath.Ext(to)) + ".partial"
	sum, err := copyFileSum(src, part, true)
	if errors.Is(err, errUnreadable) || err == nil && sum != want {
		_ = removeFile(part)
		return errDamagedSource
	}
	if err != nil {
		_ = removeFile(part)
		return fmt.Errorf("couldn't copy an uploaded file: %w", err)
	}
	if err := renameFile(part, to); err != nil {
		_ = removeFile(part)
		return err
	}
	return syncDir(filepath.Dir(to))
}

// restoreFiles puts a backup folder's files in the live data, for a restore. A good live file is
// left as it is, and only a file that matches its hash is put in place, in one step, because the
// server may be running. It goes on past the files it can't put back, and gives why for those of
// needed. The backup folder's other files are for other backups.
func restoreFiles(from, live *Blobs, needed []storedFile) map[BlobHash]error {
	failed := map[BlobHash]error{}
	done := hashSet{}
	for _, f := range needed {
		done[f.hash] = true
		if err := restoreFile(from, live, f.hash); err != nil {
			failed[f.hash] = err
		}
	}
	shards, _ := os.ReadDir(from.root)
	for _, shard := range shards {
		files, _ := os.ReadDir(filepath.Join(from.root, shard.Name()))
		for _, f := range files {
			hash, err := ParseBlobHash(f.Name())
			if err != nil || f.Name()[:2] != shard.Name() || done[hash] {
				continue
			}
			_ = restoreFile(from, live, hash)
		}
	}
	return failed
}

func restoreFile(from, live *Blobs, hash BlobHash) error {
	state, err := live.reread(hash)
	if err != nil {
		return fmt.Errorf("couldn't look at the server's own copy: %w", err)
	}
	if state == fileGood {
		return nil
	}
	src, to := from.Path(hash), live.Path(hash)
	if _, err := os.Stat(src); errors.Is(err, fs.ErrNotExist) {
		return errors.New("the backup folder doesn't have it")
	}
	if err := makeShard(live.root, filepath.Dir(to)); err != nil {
		return err
	}
	err = copyIntoPlace(src, to, hash)
	if errors.Is(err, errDamagedSource) {
		return errors.New("it's damaged in the backup folder")
	}
	return err
}

// copyFile copies a file's bytes; durable also syncs the copy to disk (plain is
// std::fs::copy).
func copyFile(src, dst string, durable bool) error {
	_, err := copyFileSum(src, dst, durable)
	return err
}

// copyFileSum is copyFile, and gives the SHA-256 of what it copied (copySum).
func copyFileSum(src, dst string, durable bool) (BlobHash, error) {
	in, err := os.Open(src)
	if err != nil {
		return "", err
	}
	defer in.Close()
	return writeSum(in, dst, durable)
}

func writeSum(in io.Reader, dst string, durable bool) (BlobHash, error) {
	out, err := os.Create(dst)
	if err != nil {
		return "", err
	}
	defer out.Close()
	sum, err := copySum(out, in)
	if err != nil {
		return "", err
	}
	if durable {
		if err := out.Sync(); err != nil {
			return "", err
		}
	}
	return sum, out.Close()
}

// copied is how a copyAtMost went.
type copied struct {
	n    uint64
	over bool  // the body had more than max bytes; the chunk that went past wasn't written
	read error // the body failed before its end (nil at a clean end)
}

// copyAtMost copies body to w in 64 KiB chunks until its end or until it has gone past max
// bytes. The error is a failed write.
func copyAtMost(w io.Writer, body io.Reader, max uint64) (copied, error) {
	var c copied
	buf := make([]byte, 64*1024)
	for {
		n, rerr := body.Read(buf)
		if n > 0 {
			if c.n+uint64(n) > max {
				c.over = true
				return c, nil
			}
			c.n += uint64(n)
			if _, err := w.Write(buf[:n]); err != nil {
				return c, err
			}
		}
		if rerr == io.EOF {
			return c, nil
		}
		if rerr != nil {
			c.read = rerr
			return c, nil
		}
	}
}

// syncDir makes renames inside a folder survive a power cut.
func syncDir(p string) error {
	f, err := os.Open(p)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := f.Sync(); err != nil && !isUnsupportedSync(err) {
		return err
	}
	return nil
}
