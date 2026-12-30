package server

// Release bundles: one file (a tar) holding an app version's installers and
// `release.json`, which lists each installer with its platform and signature. Made on the
// developer's computer with `suite-sync release bundle`; dropped on the admin page, the server
// unpacks it and lists every installer as that version's update.

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const (
	bundleManifest = "release.json"
	bundleFormat   = "suite-sync bundle v1"
	// More installers than any app has platforms.
	maxBuilds = 8
)

type Manifest struct {
	Format  string  `json:"format"`
	App     Name    `json:"app"`
	Version Version `json:"version"`
	Notes   string  `json:"notes" serde:"default"`
	Builds  []Build `json:"builds"`
}

type Build struct {
	Platform  Name     `json:"platform"`
	FileName  string   `json:"file_name"`
	Sha256    BlobHash `json:"sha256"`
	Size      uint64   `json:"size"`
	Signature string   `json:"signature"`
}

func (m *Manifest) release(b *Build) NewRelease {
	return NewRelease{App: m.App, Platform: b.Platform, Version: m.Version, Notes: m.Notes, Sha256: b.Sha256, Size: b.Size, FileName: b.FileName, Signature: b.Signature}
}

// GuessPlatform says which computers an installer is for, from its name: .dmg/.pkg for Mac
// (Intel when the name says x64 or intel), .exe/.msi for Windows. "" when it can't tell.
func GuessPlatform(file string) string {
	base := filepath.Base(file)
	name := strings.ToLower(base)
	i := strings.LastIndexByte(base, '.')
	if i <= 0 {
		return ""
	}
	switch strings.ToLower(base[i+1:]) {
	case "exe", "msi":
		return "windows-x64"
	case "dmg", "pkg":
		if strings.Contains(name, "x64") || strings.Contains(name, "intel") {
			return "macos-x64"
		}
		return "macos-arm64"
	}
	return ""
}

func shaOf(path string) (BlobHash, uint64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, fmt.Errorf("can't open %s: %w", path, err)
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return BlobHash(hex.EncodeToString(h.Sum(nil))), uint64(n), nil
}

// BundleFile is one installer to put in a bundle.
type BundleFile struct {
	Platform Name
	Path     string
}

// MakeBundle signs each installer with the key here and writes the bundle to out.
func MakeBundle(key string, app Name, version Version, notes string, files []BundleFile, out string) (*Manifest, error) {
	if len(files) == 0 {
		return nil, errors.New("give at least one installer")
	}
	if len(files) > maxBuilds {
		return nil, fmt.Errorf("a bundle holds at most %d installers", maxBuilds)
	}
	private, err := readKey(key)
	if err != nil {
		return nil, err
	}
	m := &Manifest{Format: bundleFormat, App: app, Version: version, Notes: notes, Builds: []Build{}}
	for _, f := range files {
		for _, b := range m.Builds {
			if b.Platform == f.Platform {
				return nil, fmt.Errorf("two installers are for %s", f.Platform)
			}
		}
		fileName := filepath.Base(f.Path)
		sha, size, err := shaOf(f.Path)
		if err != nil {
			return nil, err
		}
		b := Build{Platform: f.Platform, FileName: fileName, Sha256: sha, Size: size}
		r := m.release(&b)
		if b.Signature, err = Sign(private, r.SignedMessage()); err != nil {
			return nil, err
		}
		r = m.release(&b)
		if err := checkNewRelease(&r); err != nil {
			return nil, err
		}
		m.Builds = append(m.Builds, b)
	}
	tmp := strings.TrimSuffix(out, filepath.Ext(out)) + ".part"
	err = writeBundle(tmp, out, m, files)
	if err != nil {
		_ = removeFile(tmp)
		return nil, err
	}
	return m, nil
}

func writeBundle(tmp, out string, m *Manifest, files []BundleFile) error {
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	defer f.Close()
	t := tar.NewWriter(f)
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(m); err != nil {
		return err
	}
	data := bytes.TrimSuffix(buf.Bytes(), []byte("\n"))
	if err := t.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: bundleManifest, Size: int64(len(data)), Mode: 0o644, Format: tar.FormatGNU}); err != nil {
		return err
	}
	if _, err := t.Write(data); err != nil {
		return err
	}
	for i, file := range files {
		if err := appendFile(t, file.Path, m.Builds[i].FileName); err != nil {
			return err
		}
	}
	if err := t.Close(); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	f.Close()
	return renameFile(tmp, out)
}

func appendFile(t *tar.Writer, path, name string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	h, err := tar.FileInfoHeader(info, "")
	if err != nil {
		return err
	}
	h.Name = name
	h.Format = tar.FormatGNU
	h.Uname, h.Gname = "", ""
	if err := t.WriteHeader(h); err != nil {
		return err
	}
	_, err = io.Copy(t, f)
	return err
}

// OpenBundle unpacks a bundle into dir (which must be empty), checking every installer is the
// one the list names. Returns the list and where each installer is.
func OpenBundle(bundle, dir string) (*Manifest, []string, error) {
	f, err := os.Open(bundle)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	notBundle := errors.New("it isn't a release file, or it's damaged (make one with `suite-sync release bundle`)")
	type got struct {
		name string
		sha  BlobHash
		size uint64
		path string
	}
	var files []got
	var manifest *Manifest
	r := tar.NewReader(f)
	for {
		h, err := r.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, nil, notBundle
		}
		if h.Typeflag != tar.TypeReg && h.Typeflag != '\x00' {
			continue
		}
		name := h.Name
		// Only plain names: nothing can land outside dir.
		if name == "" || strings.ContainsAny(name, `/\`) || strings.HasPrefix(name, ".") {
			return nil, nil, fmt.Errorf("the release bundle has an unexpected file (%s)", name)
		}
		if name == bundleManifest {
			if h.Size > 256*1024 {
				return nil, nil, errors.New("the release list is too big")
			}
			data, err := io.ReadAll(r)
			if err != nil {
				return nil, nil, err
			}
			tree, err := parseJSONTree(data)
			var m Manifest
			if err == nil {
				err = fromValue(tree, &m)
			}
			if err != nil {
				return nil, nil, fmt.Errorf("the release list isn't readable; make the bundle again: %w", err)
			}
			manifest = &m
			continue
		}
		if len(files) >= maxBuilds {
			return nil, nil, errors.New("the release bundle has too many files")
		}
		for _, g := range files {
			if g.name == name {
				return nil, nil, fmt.Errorf("the release bundle has %s twice", name)
			}
		}
		path := filepath.Join(dir, name)
		out, err := os.Create(path)
		if err != nil {
			return nil, nil, err
		}
		hs := sha256.New()
		n, err := io.Copy(io.MultiWriter(out, hs), r)
		if err == nil {
			err = out.Sync()
		}
		out.Close()
		if err != nil {
			return nil, nil, err
		}
		files = append(files, got{name, BlobHash(hex.EncodeToString(hs.Sum(nil))), uint64(n), path})
	}
	if manifest == nil {
		return nil, nil, errors.New("the file has no release list; make it with `suite-sync release bundle`")
	}
	m := manifest
	if m.Format != bundleFormat {
		return nil, nil, errors.New("the release bundle was made by a newer suite-sync")
	}
	if len(m.Builds) == 0 {
		return nil, nil, errors.New("the release bundle has no installers")
	}
	var paths []string
	for i := range m.Builds {
		b := &m.Builds[i]
		r := m.release(b)
		if err := checkNewRelease(&r); err != nil {
			return nil, nil, err
		}
		var g *got
		for j := range files {
			if files[j].name == b.FileName {
				g = &files[j]
				break
			}
		}
		if g == nil {
			return nil, nil, fmt.Errorf("the release bundle is missing %s", b.FileName)
		}
		if g.sha != b.Sha256 || g.size != b.Size {
			return nil, nil, fmt.Errorf("%s in the release bundle isn't the file that was signed", b.FileName)
		}
		paths = append(paths, g.path)
	}
	return m, paths, nil
}
