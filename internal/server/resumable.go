package server

// Resumable uploads: a big file goes up in pieces, so a dropped connection
// (or a closed tab, or a server restart) carries on from the last piece the server kept
// instead of starting over.
//
// `GET /v1/uploads/{hash}` says how many bytes the server holds; `PUT
// /v1/uploads/{hash}?offset=&total=` adds the next piece at offset. When the bytes reach total
// the server checks the hash and stores the file exactly as `PUT /v1/blobs/{hash}` would.
// Pieces are kept per user and app, so nobody can add to someone else's upload.

import (
	"fmt"
	"net/http"
	"os"
	"sync"
)

func registerResumable(m *Mux, a *App) {
	m.Route(a, "GET /v1/uploads/{hash}", uploadStatus)
	m.Route(a, "PUT /v1/uploads/{hash}", uploadPiece)
}

type Progress struct {
	// Bytes the server holds so far.
	Received uint64 `json:"received"`
	// The file is stored and attached to the account.
	Done bool `json:"done"`
}

type PieceAt struct {
	Offset uint64 `json:"offset"`
	Total  uint64 `json:"total"`
}

func uploadOwner(s *Session) string {
	return string(s.User.ID) + "-" + string(s.App)
}

func haveUpload(a *App, s *Session, hash BlobHash) (bool, error) {
	var size *uint64
	if err := a.DB.Run(func(c *Conn) (err error) { size, err = blobsUploadedSize(c, s.User.ID, s.App, hash); return }); err != nil {
		return false, err
	}
	return size != nil && exists(a.Blobs.Path(hash)), nil
}

func fileSize(p string) uint64 {
	info, err := os.Stat(p)
	if err != nil {
		return 0
	}
	return uint64(info.Size())
}

func uploadStatus(a *App, w http.ResponseWriter, r *http.Request) error {
	s, err := session(a, r)
	if err != nil {
		return err
	}
	hash, err := pathArg(r, "hash", ParseBlobHash)
	if err != nil {
		return err
	}
	have, err := haveUpload(a, s, hash)
	if err != nil {
		return err
	}
	if have {
		writeJSON(w, 200, Progress{Received: 0, Done: true})
		return nil
	}
	writeJSON(w, 200, Progress{Received: fileSize(a.Blobs.partial(uploadOwner(s), hash))})
	return nil
}

// busyUploads: one piece at a time per file: a second window sending the same file waits its
// turn.
var busyUploads = struct {
	sync.Mutex
	m map[string]bool
}{m: map[string]bool{}}

func takeBusy(path string) (func(), bool) {
	busyUploads.Lock()
	defer busyUploads.Unlock()
	if busyUploads.m[path] {
		return nil, false
	}
	busyUploads.m[path] = true
	return func() {
		busyUploads.Lock()
		delete(busyUploads.m, path)
		busyUploads.Unlock()
	}, true
}

func uploadPiece(a *App, w http.ResponseWriter, r *http.Request) error {
	s, err := session(a, r)
	if err != nil {
		return err
	}
	hash, err := pathArg(r, "hash", ParseBlobHash)
	if err != nil {
		return err
	}
	var at PieceAt
	if err := queryArgs(r, &at); err != nil {
		return err
	}
	if maxUpload := a.MaxUpload(); at.Total > maxUpload {
		return filesTooLarge(maxUpload)
	}
	release, ok := a.Uploads.Take(s.User.ID)
	if !ok {
		return tooManyUploads()
	}
	defer release()
	quota := a.QuotaFor(&s.User)
	var room *uint64
	if err := a.DB.Run(func(c *Conn) (err error) { room, err = blobsUploadRoom(c, s.User.ID, s.App, hash, quota); return }); err != nil {
		return err
	}
	if room != nil && at.Total > *room {
		return apiErr(http.StatusInsufficientStorage, storageFull)
	}
	who := uploadOwner(s)
	path := a.Blobs.partial(who, hash)
	free, ok := takeBusy(path)
	if !ok {
		return apiErr(http.StatusConflict, "This file is already uploading.")
	}
	defer free()
	have, err := haveUpload(a, s, hash)
	if err != nil {
		return err
	}
	if have {
		_ = removeFile(path)
		writeJSON(w, 200, Progress{Received: at.Total, Done: true})
		return nil
	}
	held := fileSize(path)
	if at.Offset != held {
		return apiErr(http.StatusConflict, fmt.Sprintf("The server has %d bytes of this file; send from there.", held))
	}
	if held == 0 {
		// A new upload: keep only the newest few unfinished ones.
		var others []string
		for _, p := range a.Blobs.partialsOf(who) {
			if p != path {
				others = append(others, p)
			}
		}
		for len(others) >= UnfinishedUploadsPerUser {
			_ = removeFile(others[0])
			others = others[1:]
		}
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o666)
	if err != nil {
		return err
	}
	// A dropped connection keeps what arrived; the next piece starts from there.
	got, err := copyAtMost(f, r.Body, at.Total-min(held, at.Total))
	if err != nil {
		f.Close()
		return err
	}
	if got.over {
		f.Close()
		_ = removeFile(path)
		return apiErr(http.StatusBadRequest, "More arrived than the file's size. Upload it again.")
	}
	received := held + got.n
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	f.Close()
	if received < at.Total {
		writeJSON(w, 200, Progress{Received: received})
		return nil
	}
	up, err := a.Blobs.finishPartial(path, hash)
	if err != nil {
		return err
	}
	if up.Result != uploadStored {
		return apiErr(http.StatusBadRequest, "The file didn't arrive intact (its hash doesn't match). Upload it again.")
	}
	var added bool
	if err := a.DB.Run(func(c *Conn) (err error) { added, err = blobsAdd(c, s.User.ID, s.App, hash, up.Size, quota); return }); err != nil {
		return err
	}
	if !added {
		return apiErr(http.StatusInsufficientStorage, storageFull)
	}
	writeJSON(w, http.StatusCreated, Progress{Received: received, Done: true})
	return nil
}
