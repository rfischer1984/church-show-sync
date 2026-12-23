package server

// Small domain types, checked once when they enter the server.

import (
	"crypto/rand"
	"fmt"
	"strings"
	"unicode/utf8"
)

// Role is what a member may do in a space.
type Role string

const (
	RoleOwner  Role = "owner"
	RoleEditor Role = "editor"
	RoleViewer Role = "viewer"
)

// CanWrite is false only for viewers.
func (r Role) CanWrite() bool { return r != RoleViewer }

// ParseRole checks a role the way serde reads the Rust enum.
func ParseRole(s string) (Role, error) {
	switch Role(s) {
	case RoleOwner, RoleEditor, RoleViewer:
		return Role(s), nil
	}
	return "", fmt.Errorf("unknown variant `%s`, expected one of `owner`, `editor`, `viewer`", s)
}

// SpaceKind is a personal or shared space.
type SpaceKind string

const (
	SpacePersonal SpaceKind = "personal"
	SpaceShared   SpaceKind = "shared"
)

// ParseSpaceKind checks a space kind the way serde reads the Rust enum.
func ParseSpaceKind(s string) (SpaceKind, error) {
	switch SpaceKind(s) {
	case SpacePersonal, SpaceShared:
		return SpaceKind(s), nil
	}
	return "", fmt.Errorf("unknown variant `%s`, expected one of `personal`, `shared`", s)
}

// BlobHash is a file's name: the lowercase hex SHA-256 of its bytes.
type BlobHash string

// Name says which app a device signed in from, e.g. "churchshow". Also used for record kinds.
type Name string

// ID is a record, space or op id.
type ID string

// Version is a release version: numbers with dots, then optionally a, b or rc ("0.28.0",
// "0.16.3.1a", "1.0rc"). Ordered by Newer.
type Version string

func isBlobHash(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		b := s[i]
		if !(b >= '0' && b <= '9' || b >= 'a' && b <= 'f') {
			return false
		}
	}
	return true
}

func isName(s string) bool {
	if s == "" || len(s) > 40 {
		return false
	}
	for i := 0; i < len(s); i++ {
		b := s[i]
		if !(b >= 'a' && b <= 'z' || b >= '0' && b <= '9' || b == '_' || b == '-') {
			return false
		}
	}
	return true
}

func isID(s string) bool {
	if s == "" || len(s) > 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		b := s[i]
		if !(b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b == '-' || b == '_') {
			return false
		}
	}
	return true
}

func isVersion(s string) bool {
	nums := s
	switch {
	case strings.HasSuffix(s, "rc"):
		nums = strings.TrimSuffix(s, "rc")
	case strings.HasSuffix(s, "a"):
		nums = strings.TrimSuffix(s, "a")
	case strings.HasSuffix(s, "b"):
		nums = strings.TrimSuffix(s, "b")
	}
	if len(s) > 40 || nums == "" {
		return false
	}
	for _, p := range strings.Split(nums, ".") {
		if p == "" || len(p) > 9 {
			return false
		}
		for i := 0; i < len(p); i++ {
			if p[i] < '0' || p[i] > '9' {
				return false
			}
		}
	}
	return true
}

// ParseBlobHash gives the Rust message for a bad hash.
func ParseBlobHash(s string) (BlobHash, error) {
	if isBlobHash(s) {
		return BlobHash(s), nil
	}
	return "", fmt.Errorf("%s isn't a lowercase SHA-256 hash", rustDebug(s))
}

// ParseName gives the Rust message for a bad app or kind name.
func ParseName(s string) (Name, error) {
	if isName(s) {
		return Name(s), nil
	}
	return "", fmt.Errorf("%s must be 1–40 lowercase letters, digits, - or _", rustDebug(s))
}

// ParseID gives the Rust message for a bad id.
func ParseID(s string) (ID, error) {
	if isID(s) {
		return ID(s), nil
	}
	return "", fmt.Errorf("%s must be 1–64 letters, digits, - or _", rustDebug(s))
}

// ParseVersion gives the Rust message for a bad version.
func ParseVersion(s string) (Version, error) {
	if isVersion(s) {
		return Version(s), nil
	}
	return "", fmt.Errorf("%s isn't a version number like 0.28.0, 0.28.0a, 0.28.0b or 0.28.0rc", rustDebug(s))
}

// NewID is a random (version 4) UUID, like Rust's `Id::new()`.
func NewID() ID {
	return ID(newUUID())
}

func newUUID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// normalizeEmail compares emails without case and surrounding spaces.
func normalizeEmail(e string) string {
	return strings.ToLower(strings.TrimSpace(e))
}

// rustDebug formats a string the way Rust's `{:?}` does: in double quotes, with quotes,
// backslashes and control characters escaped.
func rustDebug(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for len(s) > 0 {
		r, size := utf8.DecodeRuneInString(s)
		s = s[size:]
		switch {
		case r == utf8.RuneError && size == 1:
			b.WriteString("\\u{fffd}")
		case r == '"':
			b.WriteString(`\"`)
		case r == '\\':
			b.WriteString(`\\`)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\r':
			b.WriteString(`\r`)
		case r == '\t':
			b.WriteString(`\t`)
		case r == 0:
			b.WriteString(`\0`)
		case r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0):
			fmt.Fprintf(&b, "\\u{%x}", r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}
