package server

// The release tool the developer runs on their own computer: makes the signing key (bundles
// are in bundle.go). The private key stays on this computer.

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
)

// DefaultKeyPath is where the signing key lives unless SYNC_RELEASE_KEY says otherwise.
func DefaultKeyPath() string {
	if p, ok := os.LookupEnv("SYNC_RELEASE_KEY"); ok {
		return p
	}
	var base string
	if runtime.GOOS == "windows" {
		base = os.Getenv("APPDATA")
	} else if h, ok := os.LookupEnv("HOME"); ok {
		base = filepath.Join(h, "Library/Application Support")
	}
	return filepath.Join(base, "Suite Sync", "release-signing.key")
}

// Keygen makes a new key; refuses to replace one, since apps in the wild trust the old one.
func Keygen(path string) (string, error) {
	if _, err := os.Stat(path); err == nil {
		doc, err := readKey(path)
		if err != nil {
			return "", err
		}
		pub, err := PublicKey(doc)
		if err != nil {
			return "", err
		}
		return "", fmt.Errorf("there's already a signing key at %s. Apps trust that key, so it isn't replaced. Its public key is: %s", path, pub)
	}
	private, public, err := GenerateKey()
	if err != nil {
		return "", err
	}
	if dir := filepath.Dir(path); dir != "" {
		if err := os.MkdirAll(dir, 0o777); err != nil {
			return "", err
		}
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if _, err := f.Write(private); err != nil {
		return "", err
	}
	if err := f.Sync(); err != nil {
		return "", err
	}
	return public, nil
}
