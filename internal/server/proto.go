package server

// Every request and response body. Church Show reads these, so field names and order are part
// of the API; optional fields are pointers and are written as null when empty.

import (
	"bytes"
	"encoding/json"
)

type User struct {
	ID       ID     `json:"id"`
	Email    string `json:"email"`
	Name     string `json:"name"`
	Admin    bool   `json:"admin"`
	Disabled bool   `json:"disabled"`
}

type LoginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
	App      Name   `json:"app"`
	// Shown in the device list, e.g. "Sanctuary Mac".
	Device string `json:"device"`
}

type LoginResponse struct {
	Token    string `json:"token"`
	DeviceID ID     `json:"device_id"`
	User     User   `json:"user"`
}

// SetupNeeded is whether the server still has no accounts. Anyone can ask, so it says no more.
type SetupNeeded struct {
	Needed bool `json:"needed"`
	// ServerName is what an installed server is called until the first admin names it. It's here only
	// while Needed, and never with Docker.
	ServerName string `json:"server_name,omitempty"`
}

// SetupRequest makes the first admin. The answer is a LoginResponse.
type SetupRequest struct {
	Name     string `json:"name"`
	Email    string `json:"email"`
	Password string `json:"password"`
	// The Setup Code from the server's log.
	Code string `json:"code"`
	// ServerName is the church's name for an installed server. Others don't look at it.
	ServerName *string `json:"server_name" serde:"default"`
}

// Hello is what the server tells anyone on a Local Connection.
type Hello struct {
	ServerID string `json:"server_id"`
	Name     string `json:"name"`
	Version  string `json:"version"`
}

// ServerInfo is how to find this server and know it's the right one (identity.go). ServerCode and
// Key are null, and LocalAddresses empty, while Local Connections are off.
type ServerInfo struct {
	ServerID       string   `json:"server_id"`
	Name           string   `json:"name"`
	ServerCode     *string  `json:"server_code"`
	Key            *string  `json:"key"`
	LocalAddresses []string `json:"local_addresses"`
	// null: no admin has saved one.
	WebAddress *string `json:"web_address"`
}

type Device struct {
	ID       ID     `json:"id"`
	App      Name   `json:"app"`
	Name     string `json:"name"`
	Created  int64  `json:"created"`
	LastSeen int64  `json:"last_seen"`
}

type Storage struct {
	Used uint64 `json:"used"`
	// nil: no limit.
	Limit *uint64 `json:"limit"`
}

type Me struct {
	User     User     `json:"user"`
	DeviceID ID       `json:"device_id"`
	App      Name     `json:"app"`
	Devices  []Device `json:"devices"`
	Storage  Storage  `json:"storage"`
}

type PasswordRequest struct {
	Old string `json:"old"`
	New string `json:"new"`
}

type Space struct {
	ID   ID        `json:"id"`
	Name string    `json:"name"`
	Kind SpaceKind `json:"kind"`
	Role Role      `json:"role"`
	// Whose space it is, so apps can group shared folders by person.
	Owner SpaceOwner `json:"owner"`
}

type SpaceOwner struct {
	ID ID `json:"id"`
	// The account's display name.
	Name string `json:"name"`
}

type Spaces struct {
	Epoch string `json:"epoch"`
	// Personal space first, then shared spaces by name.
	Spaces []Space `json:"spaces"`
}

type Record struct {
	ID             ID         `json:"id"`
	Space          ID         `json:"space"`
	Kind           Name       `json:"kind"`
	Rev            int64      `json:"rev"`
	Seq            int64      `json:"seq"`
	Deleted        bool       `json:"deleted"`
	Name           string     `json:"name"`
	Body           *RawBody   `json:"body"`
	Blob           *BlobHash  `json:"blob"`
	Refs           []BlobHash `json:"refs"`
	ModifiedBy     string     `json:"modified_by"`
	ModifiedDevice string     `json:"modified_device"`
	ModifiedAt     int64      `json:"modified_at"`
}

type Changes struct {
	Epoch   string   `json:"epoch"`
	Space   ID       `json:"space"`
	Changes []Record `json:"changes"`
	// Ask again with `since` = this. Covers everything up to here, including changes in
	// spaces you can't see.
	Upto int64 `json:"upto"`
	More bool  `json:"more"`
}

// Op is one edit from a device, as sent. ValidOp is the checked form.
type Op struct {
	// Made once on the device; sending the same op again changes nothing.
	OpID  ID   `json:"op_id"`
	ID    ID   `json:"id"`
	Space ID   `json:"space"`
	Kind  Name `json:"kind"`
	// The rev this edit started from; 0 for something new.
	BaseRev int64      `json:"base_rev"`
	Name    string     `json:"name" serde:"default"`
	Body    *Value     `json:"body" serde:"default"`
	Blob    *BlobHash  `json:"blob" serde:"default"`
	Refs    []BlobHash `json:"refs" serde:"default"`
	Deleted bool       `json:"deleted" serde:"default"`
}

type PushRequest struct {
	Ops []Op `json:"ops"`
}

type OpResult struct {
	OpID    ID
	Outcome Outcome
}

// Outcome is the Rust enum tagged by "status": ok, conflict, missing_blobs, denied, invalid.
type Outcome struct {
	Status string
	Rev    int64
	Seq    int64
	// Conflict: what the server has (nil: it doesn't exist).
	Current *Record
	// MissingBlobs: upload these files, then send the same op again.
	Hashes []BlobHash
	// Denied and Invalid.
	Reason string
}

func outcomeOK(rev, seq int64) Outcome        { return Outcome{Status: "ok", Rev: rev, Seq: seq} }
func outcomeConflict(current *Record) Outcome { return Outcome{Status: "conflict", Current: current} }
func outcomeMissing(hashes []BlobHash) Outcome {
	return Outcome{Status: "missing_blobs", Hashes: hashes}
}
func outcomeDenied(reason string) Outcome  { return Outcome{Status: "denied", Reason: reason} }
func outcomeInvalid(reason string) Outcome { return Outcome{Status: "invalid", Reason: reason} }
func (o Outcome) fields() []kv {
	out := []kv{{"status", o.Status}}
	switch o.Status {
	case "ok":
		out = append(out, kv{"rev", o.Rev}, kv{"seq", o.Seq})
	case "conflict":
		out = append(out, kv{"current", o.Current})
	case "missing_blobs":
		h := o.Hashes
		if h == nil {
			h = []BlobHash{}
		}
		out = append(out, kv{"hashes", h})
	default:
		out = append(out, kv{"reason", o.Reason})
	}
	return out
}

func (o Outcome) MarshalJSON() ([]byte, error) { return marshalOrdered(o.fields()) }

func (r OpResult) MarshalJSON() ([]byte, error) {
	return marshalOrdered(append([]kv{{"op_id", r.OpID}}, r.Outcome.fields()...))
}

// kv is one member of a JSON object written in a fixed order (for flattened and tagged
// Rust types).
type kv struct {
	k string
	v any
}

func marshalOrdered(fields []kv) ([]byte, error) {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, f := range fields {
		if i > 0 {
			b.WriteByte(',')
		}
		k, _ := json.Marshal(f.k)
		b.Write(k)
		b.WriteByte(':')
		v, err := marshalJSON(f.v)
		if err != nil {
			return nil, err
		}
		b.Write(v)
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

// marshalJSON is json.Marshal without HTML escaping or a trailing newline.
func marshalJSON(v any) ([]byte, error) {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	if err := e.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(b.Bytes(), []byte("\n")), nil
}

type PushResponse struct {
	Results []OpResult `json:"results"`
}

type ChangesQuery struct {
	Space ID    `json:"space"`
	Since int64 `json:"since" serde:"default"`
	Limit *int  `json:"limit"`
}

// WaitQuery is what a computer asks with for its next signal: the marker from its last answer,
// and how long to hold the request (WaitMax at most, and by default).
type WaitQuery struct {
	Since   *string `json:"since"`
	Seconds *int64  `json:"seconds"`
}

// RawPushRequest is a push as received: each op is parsed on its own, so one bad op can't
// fail the rest.
type RawPushRequest struct {
	Ops []Value `json:"ops"`
}

type Health struct {
	OK      bool   `json:"ok"`
	Version string `json:"version"`
}

// ------------------------------------------------------------------ updates

type Release struct {
	App Name `json:"app"`
	// e.g. "macos-arm64", "macos-x64", "windows-x64".
	Platform Name    `json:"platform"`
	Version  Version `json:"version"`
	// What's new, shown in the app's update window.
	Notes  string   `json:"notes"`
	Sha256 BlobHash `json:"sha256"`
	Size   uint64   `json:"size"`
	// The name to save the download as, e.g. "Church-Show-0.28.0-alpha.dmg".
	FileName string `json:"file_name"`
	// Base64 Ed25519 signature of SignedMessage.
	Signature string `json:"signature"`
	Published int64  `json:"published"`
}

// NewRelease is what the publisher sends after uploading the file.
type NewRelease struct {
	App       Name     `json:"app"`
	Platform  Name     `json:"platform"`
	Version   Version  `json:"version"`
	Notes     string   `json:"notes" serde:"default"`
	Sha256    BlobHash `json:"sha256"`
	Size      uint64   `json:"size"`
	FileName  string   `json:"file_name"`
	Signature string   `json:"signature"`
}

type UpdateQuery struct {
	Current *string `json:"current"`
}

type ReleaseInfo struct {
	Release Release
	// Where to download it, relative to the server.
	URL string
}

func (r ReleaseInfo) MarshalJSON() ([]byte, error) {
	x := r.Release
	return marshalOrdered([]kv{
		{"app", x.App}, {"platform", x.Platform}, {"version", x.Version}, {"notes", x.Notes},
		{"sha256", x.Sha256}, {"size", x.Size}, {"file_name", x.FileName}, {"signature", x.Signature},
		{"published", x.Published}, {"url", r.URL},
	})
}

type UpdateInfo struct {
	// True when `latest` is newer than the version asked about.
	Available bool         `json:"available"`
	Latest    *ReleaseInfo `json:"latest"`
	// True while Service Mode holds updates back, so there may be a newer version after all.
	Paused bool `json:"paused"`
}

// ------------------------------------------------------------------ account management (admins)

// AccountInfo is an account as the admin's account list shows it.
type AccountInfo struct {
	User    User
	Devices uint64
	// Bytes charged to this account.
	StorageUsed uint64
	Created     int64
}

func (a AccountInfo) MarshalJSON() ([]byte, error) {
	u := a.User
	return marshalOrdered([]kv{
		{"id", u.ID}, {"email", u.Email}, {"name", u.Name}, {"admin", u.Admin}, {"disabled", u.Disabled},
		{"devices", a.Devices}, {"storage_used", a.StorageUsed}, {"created", a.Created},
	})
}

type NewAccount struct {
	Email string `json:"email"`
	Name  string `json:"name"`
	// nil: the server makes one up and returns it once.
	Password *string `json:"password" serde:"default"`
	Admin    bool    `json:"admin" serde:"default"`
}

type SetPassword struct {
	// nil: the server makes one up and returns it once.
	Password *string `json:"password" serde:"default"`
}

// AccountCreated carries a password the server made up, shown to the admin once to pass on.
type AccountCreated struct {
	User     User    `json:"user"`
	Password *string `json:"password"`
}

type PasswordSet struct {
	Password *string `json:"password"`
}

type AccountChange struct {
	Disabled *bool   `json:"disabled" serde:"default"`
	Admin    *bool   `json:"admin" serde:"default"`
	Name     *string `json:"name" serde:"default"`
}

type ErrorBody struct {
	// A message an app can show as is.
	Error string `json:"error"`
}

// ------------------------------------------------------------------ shared folders (admin)

type Person struct {
	ID    ID     `json:"id"`
	Name  string `json:"name"`
	Email string `json:"email"`
}

type FolderInfo struct {
	ID   ID     `json:"id"`
	Name string `json:"name"`
}

// ShareInfo is one owner's shared space: the folders they share and the people who see them.
type ShareInfo struct {
	SpaceID ID           `json:"space_id"`
	Owner   Person       `json:"owner"`
	Folders []FolderInfo `json:"folders"`
	Members []Person     `json:"members"`
}

type NewShare struct {
	OwnerID  ID `json:"owner_id"`
	FolderID ID `json:"folder_id"`
}

type ShareCreated struct {
	SpaceID ID `json:"space_id"`
}
