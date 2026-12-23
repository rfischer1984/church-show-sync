package server

// App updates. A release is signed on the developer's Mac with an Ed25519
// key that never goes on the server; apps carry the public key and check the signature before
// installing. So a server that's been broken into still can't hand out a changed or older
// build.

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
)

// SignedMessage is exactly what gets signed: every field an app acts on. None of them can
// contain a newline (the notes go in as their SHA-256), so the fields can't run into each
// other.
func SignedMessage(app, platform Name, version Version, sha BlobHash, size uint64, fileName, notes string) []byte {
	sum := sha256.Sum256([]byte(notes))
	return fmt.Appendf(nil, "suite-sync release v1\n%s\n%s\n%s\n%s\n%d\n%s\n%s\n", app, platform, version, sha, size, fileName, hex.EncodeToString(sum[:]))
}

func (r *NewRelease) SignedMessage() []byte {
	return SignedMessage(r.App, r.Platform, r.Version, r.Sha256, r.Size, r.FileName, r.Notes)
}

func (r *Release) SignedMessage() []byte {
	return SignedMessage(r.App, r.Platform, r.Version, r.Sha256, r.Size, r.FileName, r.Notes)
}

// The PKCS#8 v2 layout ring writes for an Ed25519 key (seed, then the public key as [1]), so
// key files work with both the Rust and the Go tool. Like ring's from_pkcs8, only this form is
// read.
var (
	pkcs8Head = []byte{0x30, 0x51, 0x02, 0x01, 0x01, 0x30, 0x05, 0x06, 0x03, 0x2b, 0x65, 0x70, 0x04, 0x22, 0x04, 0x20}
	pkcs8Mid  = []byte{0x81, 0x21, 0x00}
)

// GenerateKey makes a new signing key: (private key file contents, public key for apps).
func GenerateKey() ([]byte, string, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, "", errors.New("couldn't make a signing key")
	}
	doc := append(append(append(append([]byte{}, pkcs8Head...), priv.Seed()...), pkcs8Mid...), pub...)
	return doc, base64.StdEncoding.EncodeToString(pub), nil
}

func privateKey(doc []byte) (ed25519.PrivateKey, error) {
	n := len(pkcs8Head)
	if len(doc) != n+32+len(pkcs8Mid)+32 || !bytes.HasPrefix(doc, pkcs8Head) || !bytes.Equal(doc[n+32:n+32+len(pkcs8Mid)], pkcs8Mid) {
		return nil, errors.New("that isn't a release signing key")
	}
	k := ed25519.NewKeyFromSeed(doc[n : n+32])
	if !bytes.Equal(k.Public().(ed25519.PublicKey), doc[n+32+len(pkcs8Mid):]) {
		return nil, errors.New("that isn't a release signing key")
	}
	return k, nil
}

// PublicKey is the base64 public key of a private key file.
func PublicKey(doc []byte) (string, error) {
	k, err := privateKey(doc)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(k.Public().(ed25519.PublicKey)), nil
}

// Sign signs message with a private key file's key (base64 signature).
func Sign(doc, message []byte) (string, error) {
	k, err := privateKey(doc)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(ed25519.Sign(k, message)), nil
}

// decodeB64 is the base64 crate's STANDARD engine after `trim()`: padding required, no
// leftover bits, and no line breaks inside (Go's decoder would skip them).
func decodeB64(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	if strings.ContainsAny(s, "\r\n") {
		return nil, errors.New("line break in base64")
	}
	return base64.StdEncoding.Strict().DecodeString(s)
}

// Verify is what an app does before installing: true only if the signature is good.
func Verify(publicKeyB64 string, message []byte, signatureB64 string) bool {
	key, err1 := decodeB64(publicKeyB64)
	sig, err2 := decodeB64(signatureB64)
	if err1 != nil || err2 != nil || len(key) != ed25519.PublicKeySize {
		return false
	}
	return ed25519.Verify(key, message, sig)
}

// CheckSignature is what an app does with an update listing before downloading.
func CheckSignature(publicKeyB64 string, r *Release) error {
	if !Verify(publicKeyB64, r.SignedMessage(), r.Signature) {
		return errors.New("the release signature doesn't match the signing key")
	}
	return nil
}

func versionKey(v string) ([]uint64, string) {
	var nums []uint64
	for _, s := range strings.FieldsFunc(v, func(r rune) bool { return r < '0' || r > '9' }) {
		n, err := strconv.ParseUint(s, 10, 64)
		if err != nil {
			n = math.MaxUint64
		}
		nums = append(nums, n)
	}
	var letters strings.Builder
	for _, r := range v {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' {
			letters.WriteRune(r)
		}
	}
	l := strings.ToLower(letters.String())
	switch {
	case l == "":
		return nums, "9"
	case strings.HasPrefix(l, "rc"):
		return nums, "3"
	case strings.HasPrefix(l, "b"):
		return nums, "2"
	case strings.HasPrefix(l, "a"):
		return nums, "1"
	}
	return nums, "0" + l
}

// Newer compares versions by their number groups: "0.27.10" > "0.27.9", "0.16.3.1a" >
// "0.16.3a". Letters only break ties ("0.2.0b" > "0.2.0a"); "rc" counts as newer than "b".
// Negative, zero or positive like Rust's Ordering.
func Newer(a, b string) int {
	na, la := versionKey(a)
	nb, lb := versionKey(b)
	for i := 0; i < len(na) && i < len(nb); i++ {
		if na[i] != nb[i] {
			if na[i] < nb[i] {
				return -1
			}
			return 1
		}
	}
	if len(na) != len(nb) {
		if len(na) < len(nb) {
			return -1
		}
		return 1
	}
	return strings.Compare(la, lb)
}

// checkNewRelease checks a release listing before anything is uploaded. Runs on the
// publisher's computer and again on the server.
func checkNewRelease(r *NewRelease) error {
	nameOK := r.FileName != "" && len(r.FileName) <= 120
	for i := 0; nameOK && i < len(r.FileName); i++ {
		b := r.FileName[i]
		nameOK = b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || strings.IndexByte("._- ()", b) >= 0
	}
	if !nameOK {
		return errors.New("The file name can use letters, digits, spaces and . _ - ( ) only (at most 120).")
	}
	if len(r.Notes) > NotesBytes {
		return fmt.Errorf("Release notes can be at most %d KB.", NotesBytes/1024)
	}
	sig, err := decodeB64(r.Signature)
	if err != nil || len(sig) != 64 {
		return errors.New("The signature isn't an Ed25519 signature.")
	}
	return nil
}

func readKey(path string) ([]byte, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("can't read the signing key at %s; make one with `suite-sync release keygen`: %w", path, err)
	}
	return b, nil
}
