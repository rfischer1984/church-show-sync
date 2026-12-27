package server

// Updates and releases: update checks, downloads, publishing (signed builds or a release
// bundle from the admin page) and taking a release down.

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// ------------------------------------------------------------------ updates

func releaseInfo(r Release) ReleaseInfo {
	return ReleaseInfo{Release: r, URL: fmt.Sprintf("/v1/releases/%s/%s/%s/download", r.App, r.Platform, r.Version)}
}

// checkUpdate: anyone can ask; no sign-in needed.
func checkUpdate(a *App, w http.ResponseWriter, r *http.Request) error {
	app, err := pathArg(r, "app", ParseName)
	if err != nil {
		return err
	}
	platform, err := pathArg(r, "platform", ParseName)
	if err != nil {
		return err
	}
	var q UpdateQuery
	if err := queryArgs(r, &q); err != nil {
		return err
	}
	// While Service Mode is on (an admin page feature the Rust server doesn't have), the answer
	// is the one for an app with nothing published, except that it says why.
	info := UpdateInfo{}
	var latest *Release
	if err := a.DB.Run(func(c *Conn) error {
		on, err := serviceModeOn(c, now())
		if err != nil {
			return err
		}
		if on != nil {
			info.Paused = true
			return nil
		}
		latest, err = releasesLatest(c, app, platform)
		return err
	}); err != nil {
		return err
	}
	if latest != nil {
		info.Available = q.Current == nil || Newer(string(latest.Version), *q.Current) > 0
		ri := releaseInfo(*latest)
		info.Latest = &ri
	}
	writeJSON(w, 200, info)
	return nil
}

func releasePath(r *http.Request) (Name, Name, Version, error) {
	app, err := pathArg(r, "app", ParseName)
	if err != nil {
		return "", "", "", err
	}
	platform, err := pathArg(r, "platform", ParseName)
	if err != nil {
		return "", "", "", err
	}
	version, err := pathArg(r, "version", ParseVersion)
	return app, platform, version, err
}

func downloadRelease(a *App, w http.ResponseWriter, r *http.Request) error {
	app, platform, version, err := releasePath(r)
	if err != nil {
		return err
	}
	var rel *Release
	if err := a.DB.Run(func(c *Conn) (err error) { rel, err = releasesGet(c, app, platform, version); return }); err != nil {
		return err
	}
	if rel == nil {
		return apiErr(http.StatusNotFound, "There's no such release.")
	}
	return sendFile(a, w, r, rel.Sha256, rel.FileName, "")
}

func signedByServerKey(a *App, message []byte, signature string) bool {
	if len(a.Config.ReleaseKeys) == 0 {
		return true
	}
	for _, k := range a.Config.ReleaseKeys {
		if Verify(k, message, signature) {
			return true
		}
	}
	return false
}

// publishRelease lists an uploaded file (PUT /v1/blobs first) as a release.
func publishRelease(a *App, w http.ResponseWriter, r *http.Request) error {
	s, err := session(a, r)
	if err != nil {
		return err
	}
	var nr NewRelease
	if err := decodeJSON(r, &nr, RequestBytes); err != nil {
		return err
	}
	if err := requireAdmin(s); err != nil {
		return err
	}
	if err := checkNewRelease(&nr); err != nil {
		return apiErr(http.StatusBadRequest, err.Error())
	}
	if !signedByServerKey(a, nr.SignedMessage(), nr.Signature) {
		return apiErr(http.StatusBadRequest, "The signature doesn't match this server's release signing key.")
	}
	var size *uint64
	if err := a.DB.Run(func(c *Conn) (err error) { size, err = blobsUploadedSize(c, s.User.ID, s.App, nr.Sha256); return }); err != nil {
		return err
	}
	if size == nil {
		return apiErr(http.StatusConflict, "Upload the file first.")
	}
	if *size != nr.Size {
		return apiErr(http.StatusBadRequest, "The file on the server isn't the size the release says.")
	}
	rel := Release{App: nr.App, Platform: nr.Platform, Version: nr.Version, Notes: nr.Notes, Sha256: nr.Sha256, Size: *size, FileName: nr.FileName, Signature: strings.TrimSpace(nr.Signature)}
	var added bool
	if err := a.DB.Run(func(c *Conn) (err error) { added, err = releasesAdd(c, &rel); return }); err != nil {
		return err
	}
	if !added {
		return apiErr(http.StatusConflict, "That version is already published for that platform. Use a new version number, or remove the old one first.")
	}
	a.signalReleases()
	w.WriteHeader(http.StatusCreated)
	return nil
}

func removeRelease(a *App, w http.ResponseWriter, r *http.Request) error {
	s, err := session(a, r)
	if err != nil {
		return err
	}
	app, platform, version, err := releasePath(r)
	if err != nil {
		return err
	}
	if err := requireAdmin(s); err != nil {
		return err
	}
	var removed bool
	if err := a.DB.Run(func(c *Conn) (err error) { removed, err = releasesRemove(c, app, platform, version); return }); err != nil {
		return err
	}
	if !removed {
		return apiErr(http.StatusNotFound, "There's no such release.")
	}
	a.signalReleases()
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// ------------------------------------------------------------------ the admin page

func listReleases(a *App, w http.ResponseWriter, r *http.Request) error {
	s, err := session(a, r)
	if err != nil {
		return err
	}
	if err := requireAdmin(s); err != nil {
		return err
	}
	var list []Release
	if err := a.DB.Run(func(c *Conn) (err error) { list, err = releasesList(c, nil); return }); err != nil {
		return err
	}
	writeJSON(w, 200, list)
	return nil
}

// publishBundle takes a release bundle (see bundle.go): unpacked, every installer checked,
// then all of them listed as that version's update. Nothing is listed unless every installer
// passes.
func publishBundle(a *App, w http.ResponseWriter, r *http.Request) error {
	s, err := session(a, r)
	if err != nil {
		return err
	}
	if err := requireAdmin(s); err != nil {
		return err
	}
	release, ok := a.Uploads.Take(s.User.ID)
	if !ok {
		return tooManyUploads()
	}
	defer release()
	// A folder removed when the request ends, however it ends.
	work := filepath.Join(a.Blobs.Root(), "tmp", string(NewID()))
	defer os.RemoveAll(work)
	files := filepath.Join(work, "files")
	if err := os.MkdirAll(files, 0o777); err != nil {
		return err
	}
	tarPath := filepath.Join(work, "bundle.tar")
	if err := receiveBundle(a, r.Body, tarPath); err != nil {
		return err
	}
	m, paths, err := OpenBundle(tarPath, files)
	if err != nil {
		return apiErr(http.StatusBadRequest, fmt.Sprintf("That release file can't be used: %s.", err))
	}
	// Every installer checks out before any is listed.
	for i := range m.Builds {
		b := &m.Builds[i]
		nr := m.release(b)
		if !signedByServerKey(a, nr.SignedMessage(), nr.Signature) {
			return apiErr(http.StatusBadRequest, fmt.Sprintf("%s isn't signed with this server's release signing key.", b.FileName))
		}
		var existing *Release
		if err := a.DB.Run(func(c *Conn) (err error) { existing, err = releasesGet(c, nr.App, nr.Platform, nr.Version); return }); err != nil {
			return err
		}
		if existing != nil {
			return apiErr(http.StatusConflict, fmt.Sprintf("%s %s is already published for %s. Use a new version number, or take the old one down first.", m.App, m.Version, b.Platform))
		}
	}
	quota := a.QuotaFor(&s.User)
	var listed []Release
	for i := range m.Builds {
		b := &m.Builds[i]
		f, err := os.Open(paths[i])
		if err != nil {
			return err
		}
		up, err := a.Blobs.Put(b.Sha256, f, ^uint64(0))
		f.Close()
		if err != nil {
			return err
		}
		if up.Result != uploadStored {
			return fmt.Errorf("%s changed while it was filed", b.FileName)
		}
		var added bool
		if err := a.DB.Run(func(c *Conn) (err error) {
			added, err = blobsAdd(c, s.User.ID, s.App, b.Sha256, up.Size, quota)
			return
		}); err != nil {
			return err
		}
		if !added {
			return apiErr(http.StatusInsufficientStorage, storageFull)
		}
		nr := m.release(b)
		listed = append(listed, Release{App: nr.App, Platform: nr.Platform, Version: nr.Version, Notes: nr.Notes, Sha256: nr.Sha256, Size: up.Size, FileName: nr.FileName, Signature: strings.TrimSpace(nr.Signature)})
	}
	// All of them in one transaction, so another upload of the same bundle can't list half.
	platforms := []string{}
	for _, r := range listed {
		platforms = append(platforms, string(r.Platform))
	}
	var added bool
	if err := a.DB.Run(func(c *Conn) (err error) { added, err = releasesAddAll(c, listed); return }); err != nil {
		return err
	}
	if !added {
		return apiErr(http.StatusConflict, fmt.Sprintf("%s %s was published by another upload while this one was checked. Nothing more was listed.", m.App, m.Version))
	}
	a.signalReleases()
	writeJSON(w, 200, map[string]any{"app": m.App, "version": m.Version, "platforms": platforms})
	return nil
}

// receiveBundle saves the uploaded bundle, at most MaxUpload bytes.
func receiveBundle(a *App, body io.Reader, path string) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	maxUpload := a.MaxUpload()
	got, err := copyAtMost(f, body, maxUpload)
	switch {
	case err != nil:
		return err
	case got.over:
		return apiErr(http.StatusRequestEntityTooLarge, fmt.Sprintf("Release files can be at most %d MB.", maxUpload/(1024*1024)))
	case got.read != nil:
		return apiErr(http.StatusBadRequest, "The upload stopped before it finished. Try again.")
	}
	return f.Sync()
}
