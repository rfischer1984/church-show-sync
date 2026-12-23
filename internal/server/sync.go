package server

// The sync rules, with no storage: what happens to one pushed edit, given what the server
// knows. recordsPush gathers the facts, calls decide, and writes the result.

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"unicode/utf8"
)

type contentKind int

const (
	// contentBody: the body and the exact JSON text it's stored as (its size is what's
	// limited and charged).
	contentBody contentKind = iota
	contentBlob
	contentDeleted
)

// Content is what an op leaves the item holding.
type Content struct {
	Kind  contentKind
	Value Value
	Text  string
	Blob  BlobHash
}

// ValidOp is an op that passed every check that doesn't need the database.
type ValidOp struct {
	OpID    ID
	ID      ID
	Space   ID
	Kind    Name
	BaseRev int64
	Name    string
	Content Content
	// Every file the item needs, the blob included; sorted, no repeats.
	Refs []BlobHash
}

// ParseValidOp is `ValidOp::parse`.
func ParseValidOp(op Op) (*ValidOp, error) {
	if op.BaseRev < 0 {
		return nil, errors.New("base_rev can't be negative")
	}
	if utf8.RuneCountInString(op.Name) > NameChars {
		return nil, fmt.Errorf("name is longer than %d characters", NameChars)
	}
	if len(op.Refs) > Refs {
		return nil, fmt.Errorf("an item can use at most %d files", Refs)
	}
	var content Content
	switch {
	case op.Deleted && op.Body == nil && op.Blob == nil && len(op.Refs) == 0:
		content = Content{Kind: contentDeleted}
	case op.Deleted:
		return nil, errors.New("a delete can't carry a body, blob or refs")
	case op.Body != nil && op.Blob == nil:
		text := op.Body.String()
		if len(text) > BodyBytes {
			return nil, fmt.Errorf("body is over %d KB; send it as a blob", BodyBytes/1024)
		}
		content = Content{Kind: contentBody, Value: *op.Body, Text: text}
	case op.Body == nil && op.Blob != nil:
		content = Content{Kind: contentBlob, Blob: *op.Blob}
	default:
		return nil, errors.New("send exactly one of body or blob")
	}
	refs := append([]BlobHash{}, op.Refs...)
	if content.Kind == contentBlob {
		refs = append(refs, content.Blob)
	}
	sort.Slice(refs, func(i, j int) bool { return refs[i] < refs[j] })
	refs = dedup(refs)
	return &ValidOp{OpID: op.OpID, ID: op.ID, Space: op.Space, Kind: op.Kind, BaseRev: op.BaseRev, Name: op.Name, Content: content, Refs: refs}, nil
}

func dedup(s []BlobHash) []BlobHash {
	out := s[:0]
	for i, h := range s {
		if i == 0 || h != s[i-1] {
			out = append(out, h)
		}
	}
	return out
}

// Digest identifies the change an op_id stands for. A fixed, versioned encoding of the
// fields, so adding fields to Op later doesn't make queued retries look different.
func (op *ValidOp) Digest() string {
	var content any
	switch op.Content.Kind {
	case contentBody:
		content = []any{"body", op.Content.Value.V}
	case contentBlob:
		content = []any{"blob", string(op.Content.Blob)}
	default:
		content = []any{"deleted"}
	}
	refs := make([]any, len(op.Refs))
	for i, r := range op.Refs {
		refs[i] = string(r)
	}
	v := []any{"v1", string(op.Space), string(op.ID), string(op.Kind), op.BaseRev, op.Name, content, refs}
	sum := sha256.Sum256([]byte(canonicalJSON(v)))
	return hex.EncodeToString(sum[:])
}

// Saved is what the server remembers about an op it already handled: applied (with its rev
// and seq) or a conflict.
type Saved struct {
	Applied bool
	Rev     int64
	Seq     int64
}

// JSON is the stored form, serde's `{"saved":"applied","rev":1,"seq":5}` or
// `{"saved":"conflict"}`.
func (s Saved) JSON() string {
	if s.Applied {
		return fmt.Sprintf(`{"saved":"applied","rev":%d,"seq":%d}`, s.Rev, s.Seq)
	}
	return `{"saved":"conflict"}`
}

func parseSaved(text string) (Saved, error) {
	tree, err := parseJSONTree([]byte(text))
	if err != nil {
		return Saved{}, err
	}
	m, ok := tree.(map[string]any)
	if !ok {
		return Saved{}, errors.New(invalidType(tree, "internally tagged enum Saved"))
	}
	switch m["saved"] {
	case "applied":
		var x struct {
			Rev int64 `json:"rev"`
			Seq int64 `json:"seq"`
		}
		if err := fromValue(tree, &x); err != nil {
			return Saved{}, err
		}
		return Saved{Applied: true, Rev: x.Rev, Seq: x.Seq}, nil
	case "conflict":
		return Saved{}, nil
	case nil:
		return Saved{}, errors.New("missing field `saved`")
	}
	return Saved{}, fmt.Errorf("unknown variant %v, expected `applied` or `conflict`", m["saved"])
}

// SavedOp is the digest and result of an earlier op with the same op_id.
type SavedOp struct {
	Digest string
	Saved  Saved
}

// Facts is what the server knows when an op arrives.
type Facts struct {
	Role  *Role
	Saved *SavedOp
	// The item with this id in the op's space.
	Existing *Record
}

type decisionKind int

const (
	decisionInvalid decisionKind = iota
	decisionDenied
	// Sent before: answer the same way, change nothing.
	decisionReplay
	decisionConflict
	decisionMissingBlobs
	decisionApply
)

// Decision is what to do with one op.
type Decision struct {
	Kind    decisionKind
	Reason  string
	Replay  Saved
	Missing []BlobHash
	Rev     int64
}

const ownerFull = "the folder owner's storage on the sync server is full"

// Outcome is what to tell the device, for every decision except Apply (which needs the
// write's seq).
func (d Decision) Outcome(current *Record) Outcome {
	switch d.Kind {
	case decisionInvalid:
		return outcomeInvalid(d.Reason)
	case decisionDenied:
		return outcomeDenied(d.Reason)
	case decisionMissingBlobs:
		return outcomeMissing(d.Missing)
	case decisionReplay:
		if d.Replay.Applied {
			return outcomeOK(d.Replay.Rev, d.Replay.Seq)
		}
	}
	return outcomeConflict(current)
}

// Lookups are the lazy lookups decide needs, asked only once everything before them has
// passed.
type Lookups struct {
	// The op's files the user can't use.
	Missing func() ([]BlobHash, error)
	// Bytes the space's owner has left (nil: no limit), counting the item's current body as
	// free since this edit replaces it.
	Room func() (*uint64, error)
}

func decide(op *ValidOp, digest string, f *Facts, look Lookups) (Decision, error) {
	if f.Saved != nil && f.Saved.Digest != digest {
		return Decision{Kind: decisionInvalid, Reason: "this op_id was already used for a different change"}, nil
	}
	// Access is checked before replaying too: someone removed from a folder gets nothing back.
	if f.Role == nil {
		return Decision{Kind: decisionDenied, Reason: "you don't have access to that folder"}, nil
	}
	if !f.Role.CanWrite() {
		return Decision{Kind: decisionDenied, Reason: "you can only view this folder"}, nil
	}
	if f.Saved != nil {
		return Decision{Kind: decisionReplay, Replay: f.Saved.Saved}, nil
	}
	var nextRev int64
	switch e := f.Existing; {
	case e != nil && (e.Deleted || e.Rev != op.BaseRev):
		return Decision{Kind: decisionConflict}, nil
	case e != nil:
		nextRev = e.Rev + 1
	// Deleting something the server never had leaves a tombstone, so the id stays used.
	case op.BaseRev == 0:
		nextRev = 1
	default:
		return Decision{Kind: decisionConflict}, nil
	}
	missing, err := look.Missing()
	if err != nil {
		return Decision{}, err
	}
	if len(missing) > 0 {
		return Decision{Kind: decisionMissingBlobs, Missing: missing}, nil
	}
	if op.Content.Kind == contentBody {
		left, err := look.Room()
		if err != nil {
			return Decision{}, err
		}
		if left != nil && uint64(len(op.Content.Text)) > *left {
			return Decision{Kind: decisionDenied, Reason: ownerFull}, nil
		}
	}
	return Decision{Kind: decisionApply, Rev: nextRev}, nil
}
