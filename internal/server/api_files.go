package server

// Files: info, downloads with resuming, and uploads in one piece.

import (
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// ------------------------------------------------------------------ files

// usable is false both when the file doesn't exist and when this user can't use it, so a
// hash alone tells nobody anything.
func usable(a *App, s *Session, hash BlobHash) (bool, error) {
	var ok bool
	err := a.DB.Run(func(c *Conn) (err error) { ok, err = blobsReadable(c, s.User.ID, s.App, hash); return })
	return ok, err
}

type BlobInfoRequest struct {
	Hashes []BlobHash `json:"hashes"`
}

// blobInfo is the Library's Size and Added columns: `{"files": {hash: {"size": bytes,
// "added": unix seconds}}}` for the files this user may read. Others are left out.
func blobInfo(a *App, w http.ResponseWriter, r *http.Request) error {
	s, err := session(a, r)
	if err != nil {
		return err
	}
	var req BlobInfoRequest
	if err := decodeJSON(r, &req, RequestBytes); err != nil {
		return err
	}
	if len(req.Hashes) > RefsPerPush {
		return apiErr(http.StatusBadRequest, fmt.Sprintf("Ask about at most %d files at a time.", RefsPerPush))
	}
	var found []BlobInfo
	if err := a.DB.Run(func(c *Conn) (err error) { found, err = blobsInfo(c, s.User.ID, s.App, req.Hashes); return }); err != nil {
		return err
	}
	type info struct {
		Size  uint64 `json:"size"`
		Added int64  `json:"added"`
	}
	files := map[string]info{}
	for _, f := range found {
		files[string(f.Hash)] = info{f.Size, f.Added}
	}
	writeJSON(w, 200, map[string]any{"files": files})
	return nil
}

func headBlob(a *App, w http.ResponseWriter, r *http.Request) error {
	s, err := session(a, r)
	if err != nil {
		return err
	}
	hash, err := pathArg(r, "hash", ParseBlobHash)
	if err != nil {
		return err
	}
	ok, err := usable(a, s, hash)
	if err != nil {
		return err
	}
	if ok && exists(a.Blobs.Path(hash)) {
		w.WriteHeader(http.StatusOK)
	} else {
		w.WriteHeader(http.StatusNotFound)
	}
	return nil
}

func getBlob(a *App, w http.ResponseWriter, r *http.Request) error {
	s, err := session(a, r)
	if err != nil {
		return err
	}
	hash, err := pathArg(r, "hash", ParseBlobHash)
	if err != nil {
		return err
	}
	ok, err := usable(a, s, hash)
	if err != nil {
		return err
	}
	if !ok {
		return apiErr(http.StatusNotFound, "That file isn't on the server or isn't shared with you.")
	}
	// Access can change after a download. Check the current bearer on every request.
	return sendFile(a, w, r, hash, "", "private, no-store")
}

// headerWriter sets the caching headers once the status is known.
type headerWriter struct {
	http.ResponseWriter
	cacheAlways string
	wrote       bool
}

func (h *headerWriter) WriteHeader(code int) {
	if !h.wrote {
		h.wrote = true
		switch {
		case h.cacheAlways != "":
			h.Header().Set("Cache-Control", h.cacheAlways)
		case code >= 200 && code < 300:
			h.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
		}
	}
	h.ResponseWriter.WriteHeader(code)
}

func (h *headerWriter) Write(b []byte) (int, error) {
	if !h.wrote {
		h.WriteHeader(http.StatusOK)
	}
	return h.ResponseWriter.Write(b)
}

// sendFile serves a stored file the way tower-http's ServeFile does (the Rust server uses
// it): If-Unmodified-Since (412) and If-Modified-Since (304), then one byte range for
// resuming a dropped download. Several ranges get 416 "Cannot serve multipart range
// requests"; a range header it can't use gets 416 with an empty body. Files never change, so
// they can be cached forever; cacheAlways replaces that Cache-Control on every answer when set.
func sendFile(a *App, w http.ResponseWriter, r *http.Request, hash BlobHash, fileName, cacheAlways string) error {
	path := a.Blobs.Path(hash)
	f, err := os.Open(path)
	if err != nil {
		slog.Error(fmt.Sprintf("file %s is listed but missing on disk", hash))
		return apiErr(http.StatusNotFound, "That file is missing on the server. Upload it again.")
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return fmt.Errorf("serving %s: %w", hash, err)
	}
	hw := &headerWriter{ResponseWriter: w, cacheAlways: cacheAlways}
	h := w.Header()
	if fileName != "" {
		if v := fmt.Sprintf("attachment; filename=\"%s\"", fileName); visibleASCII(v) {
			h.Set("Content-Disposition", v)
		}
	}
	modified := info.ModTime().UTC().Truncate(time.Second)
	if since, ok := httpDate(r, "If-Unmodified-Since"); ok && since.Before(modified) {
		hw.WriteHeader(http.StatusPreconditionFailed)
		return nil
	}
	if since, ok := httpDate(r, "If-Modified-Since"); ok && !since.Before(modified) {
		hw.WriteHeader(http.StatusNotModified)
		return nil
	}
	size := uint64(info.Size())
	h.Set("Content-Type", "application/octet-stream")
	h.Set("Accept-Ranges", "bytes")
	h.Set("Last-Modified", modified.Format(http.TimeFormat))
	header := r.Header.Get("Range")
	if header == "" || !visibleASCII(header) {
		h.Set("Content-Length", strconv.FormatUint(size, 10))
		hw.WriteHeader(http.StatusOK)
		_, _ = io.Copy(w, f)
		return nil
	}
	ranges, ok := parseRanges(header, size)
	unsatisfiable := func(body string) error {
		h.Set("Content-Range", fmt.Sprintf("bytes */%d", size))
		h.Set("Content-Length", strconv.Itoa(len(body)))
		hw.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
		_, _ = io.WriteString(w, body)
		return nil
	}
	switch {
	case !ok:
		return unsatisfiable("")
	case len(ranges) > 1:
		return unsatisfiable("Cannot serve multipart range requests")
	}
	start, end := ranges[0][0], ranges[0][1]
	length := end - start + 1
	if size == 0 {
		length = 0
	}
	h.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, size))
	h.Set("Content-Length", strconv.FormatUint(length, 10))
	hw.WriteHeader(http.StatusPartialContent)
	if _, err := f.Seek(int64(start), io.SeekStart); err == nil {
		_, _ = io.CopyN(w, f, int64(length))
	}
	return nil
}

// httpDate reads a date header like the httpdate crate: a value that isn't a date, names
// the wrong weekday or is before 1970 is ignored.
func httpDate(r *http.Request, name string) (time.Time, bool) {
	v := r.Header.Get(name)
	if v == "" {
		return time.Time{}, false
	}
	t, err := http.ParseTime(v)
	if err != nil || t.Year() < 1970 || !strings.HasPrefix(v, t.Weekday().String()[:3]) {
		return time.Time{}, false
	}
	return t, true
}

// parseRanges reads a Range header like the http-range-header crate (parse_range_header,
// then validate against the file size): inclusive [start, end] pairs, or false when the
// header is malformed, a range is reversed or past the end, or two ranges overlap.
func parseRanges(header string, size uint64) ([][2]uint64, bool) {
	prefix, rest, found := strings.Cut(header, "bytes=")
	if !found || prefix != "" || strings.IndexFunc(rest, unicode.IsSpace) == 0 {
		return nil, false
	}
	var out [][2]uint64
	for _, part := range strings.Split(rest, ",") {
		spaces := 0
		for _, c := range part {
			if unicode.IsSpace(c) {
				spaces++
			}
		}
		last, _ := utf8.DecodeLastRuneInString(part)
		if spaces > 1 || (part != "" && unicode.IsSpace(last)) {
			return nil, false
		}
		first, second, found := strings.Cut(strings.TrimSpace(part), "-")
		if !found {
			return nil, false
		}
		var start, end uint64
		if first == "" {
			n, ok := strictU64(second)
			if !ok || n == 0 || n > size {
				return nil, false
			}
			start, end = size-n, max(size, 1)-1
		} else {
			n, ok := strictU64(first)
			if !ok {
				return nil, false
			}
			start, end = n, max(size, 1)-1
			if second != "" {
				m, ok := strictU64(second)
				if !ok {
					return nil, false
				}
				end = min(m, end)
			}
		}
		if start > end {
			return nil, false
		}
		out = append(out, [2]uint64{start, end})
	}
	for i := range out {
		for j := i + 1; j < len(out); j++ {
			if out[i][0] <= out[j][1] && out[j][0] <= out[i][1] {
				return nil, false
			}
		}
	}
	return out, true
}

// strictU64 is a whole number with no sign and no leading zero.
func strictU64(s string) (uint64, bool) {
	if strings.HasPrefix(s, "+") || (len(s) > 1 && s[0] == '0') {
		return 0, false
	}
	n, err := strconv.ParseUint(s, 10, 64)
	return n, err == nil
}

// filesTooLarge is the answer to a file over the server's upload limit.
func filesTooLarge(maxUpload uint64) *APIError {
	return apiErr(http.StatusRequestEntityTooLarge, fmt.Sprintf("Files can be at most %d MB.", maxUpload/(1024*1024)))
}

const storageFull = "Your storage on the sync server is full. Ask the server's admin for more room."

func tooManyUploads() *APIError {
	return apiErr(http.StatusTooManyRequests, "Wait for your other uploads to finish.")
}

// putBlob always reads and checks the bytes, even when the server already has the file:
// having the file is what lets a user attach it.
func putBlob(a *App, w http.ResponseWriter, r *http.Request) error {
	s, err := session(a, r)
	if err != nil {
		return err
	}
	hash, err := pathArg(r, "hash", ParseBlobHash)
	if err != nil {
		return err
	}
	maxUpload := a.MaxUpload()
	tooLarge := filesTooLarge(maxUpload)
	var declared *uint64
	if v := r.Header.Get("Content-Length"); v != "" {
		if n, err := strconv.ParseUint(v, 10, 64); err == nil {
			declared = &n
		}
	}
	if declared != nil && *declared > maxUpload {
		return tooLarge
	}
	release, ok := a.Uploads.Take(s.User.ID)
	if !ok {
		return tooManyUploads()
	}
	defer release()
	quota := a.QuotaFor(&s.User)
	// Already yours: re-uploading costs nothing. Otherwise the upload must fit what's left.
	var room *uint64
	if err := a.DB.Run(func(c *Conn) (err error) { room, err = blobsUploadRoom(c, s.User.ID, s.App, hash, quota); return }); err != nil {
		return err
	}
	limit := maxUpload
	if room != nil {
		limit = min(limit, *room)
	}
	if declared != nil && *declared > limit {
		return apiErr(http.StatusInsufficientStorage, storageFull)
	}
	up, err := a.Blobs.Put(hash, r.Body, limit)
	if err != nil {
		return err
	}
	switch {
	case up.Result == uploadWrongHash:
		return apiErr(http.StatusBadRequest, "The file didn't arrive intact (its hash doesn't match). Upload it again.")
	case up.Result == uploadTooBig && limit == maxUpload:
		return tooLarge
	case up.Result == uploadTooBig:
		return apiErr(http.StatusInsufficientStorage, storageFull)
	}
	var added bool
	if err := a.DB.Run(func(c *Conn) (err error) { added, err = blobsAdd(c, s.User.ID, s.App, hash, up.Size, quota); return }); err != nil {
		return err
	}
	if !added {
		return apiErr(http.StatusInsufficientStorage, storageFull)
	}
	w.WriteHeader(http.StatusCreated)
	return nil
}
