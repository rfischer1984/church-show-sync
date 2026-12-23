package server

// Unit tests for addresses, sync decisions, releases, bundles and sign-in limits.

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// ------------------------------------------------------------------ addresses

func TestRanges(t *testing.T) {
	must := func(s string) Cidr {
		c, err := ParseCidr(s)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	ip := netip.MustParseAddr
	r := must("172.18.0.0/16")
	if !r.Contains(ip("172.18.5.9")) || r.Contains(ip("172.30.0.1")) || !r.Contains(ip("::ffff:172.18.0.2")) {
		t.Fatal("172.18.0.0/16")
	}
	if !must("10.0.0.1").Contains(ip("10.0.0.1")) || must("10.0.0.1").Contains(ip("10.0.0.2")) {
		t.Fatal("single address")
	}
	if !must("0.0.0.0/0").Contains(ip("8.8.8.8")) {
		t.Fatal("everything")
	}
	if _, err := ParseCidr("10.0.0.0/33"); err == nil {
		t.Fatal("/33")
	}
	if _, err := ParseCidr("nope"); err == nil {
		t.Fatal("nope")
	}
}

func TestClientAddress(t *testing.T) {
	cfg := func(trusted string, cf bool) *Config {
		c, err := ConfigFromEnv()
		if err != nil {
			t.Fatal(err)
		}
		r, _ := ParseCidr(trusted)
		c.TrustedProxies = []Cidr{r}
		c.BehindCloudflare = cf
		return c
	}
	str := func(s string) *string { return &s }
	caddy := netip.MustParseAddr("172.30.0.9")
	c := cfg("172.30.0.0/16", true)
	check := func(got netip.Addr, want string) {
		t.Helper()
		if got.String() != want {
			t.Fatalf("got %s, want %s", got, want)
		}
	}
	// Through Cloudflare: Caddy saw a Cloudflare edge address.
	check(c.ClientIP(caddy, str("104.16.1.1"), str("203.0.113.7")), "203.0.113.7")
	// Through a tunnel on Caddy's network.
	check(c.ClientIP(caddy, str("172.30.0.20"), str("203.0.113.7")), "203.0.113.7")
	// Straight to Caddy, faking Cloudflare's header: the header is ignored.
	check(c.ClientIP(caddy, str("198.51.100.4"), str("203.0.113.7")), "198.51.100.4")
	// Straight to the server, not through Caddy: nothing is believed.
	check(c.ClientIP(netip.MustParseAddr("198.51.100.4"), str("1.1.1.1"), str("2.2.2.2")), "198.51.100.4")
	// Not behind Cloudflare: its header means nothing.
	check(cfg("172.30.0.0/16", false).ClientIP(caddy, str("104.16.1.1"), str("203.0.113.7")), "104.16.1.1")
	if k := LimitKey(netip.MustParseAddr("2001:db8:1:2:aaaa::1")); k != "2001:db8:1:2::/64" {
		t.Fatal(k)
	}
}

// ------------------------------------------------------------------ sync

func op(t *testing.T, baseRev int64, body any, deleted bool) *ValidOp {
	t.Helper()
	o := Op{OpID: "op1", ID: "r1", Space: "s1", Kind: "song", BaseRev: baseRev, Deleted: deleted, Refs: []BlobHash{}}
	if body != nil {
		o.Body = &Value{V: body}
	}
	v, err := ParseValidOp(o)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func rec(rev int64, deleted bool, space string) *Record {
	return &Record{ID: "r1", Space: ID(space), Kind: "song", Rev: rev, Seq: 9, Deleted: deleted, Refs: []BlobHash{}}
}

func runRoom(t *testing.T, o *ValidOp, f Facts, missing []BlobHash, room *uint64) Decision {
	t.Helper()
	d, err := decide(o, o.Digest(), &f, Lookups{
		Missing: func() ([]BlobHash, error) { return missing, nil },
		Room:    func() (*uint64, error) { return room, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func run(t *testing.T, o *ValidOp, f Facts, missing []BlobHash) Decision {
	return runRoom(t, o, f, missing, nil)
}

func sameDecision(t *testing.T, got, want Decision, name string) {
	t.Helper()
	g, _ := json.Marshal(got)
	w, _ := json.Marshal(want)
	if !bytes.Equal(g, w) {
		t.Fatalf("%s: got %s, want %s", name, g, w)
	}
}

func TestRules(t *testing.T) {
	editor, viewer := RoleEditor, RoleViewer
	edit := op(t, 2, map[string]any{}, false)
	newOp := op(t, 0, map[string]any{}, false)
	delNew := op(t, 0, nil, true)
	hash := BlobHash(strings.Repeat("a", 64))
	r2, r3, d2, d0 := rec(2, false, "s1"), rec(3, false, "s1"), rec(2, true, "s1"), rec(0, true, "s1")
	apply := func(rev int64) Decision { return Decision{Kind: decisionApply, Rev: rev} }
	conflict := Decision{Kind: decisionConflict}
	denied := func(r string) Decision { return Decision{Kind: decisionDenied, Reason: r} }
	cases := []struct {
		name    string
		o       *ValidOp
		f       Facts
		missing []BlobHash
		want    Decision
	}{
		{"edit from the current rev", edit, Facts{Role: &editor, Existing: r2}, nil, apply(3)},
		{"edit from a stale rev", edit, Facts{Role: &editor, Existing: r3}, nil, conflict},
		{"edit of a deleted item", edit, Facts{Role: &editor, Existing: d2}, nil, conflict},
		{"re-create of a deleted item", newOp, Facts{Role: &editor, Existing: d0}, nil, conflict},
		{"edit of something the server never had", edit, Facts{Role: &editor}, nil, conflict},
		{"delete of something the server never had", delNew, Facts{Role: &editor}, nil, apply(1)},
		{"not a member", newOp, Facts{}, nil, denied("you don't have access to that folder")},
		{"viewer", newOp, Facts{Role: &viewer}, nil, denied("you can only view this folder")},
		{"files not uploaded", newOp, Facts{Role: &editor}, []BlobHash{hash}, Decision{Kind: decisionMissingBlobs, Missing: []BlobHash{hash}}},
	}
	for _, c := range cases {
		sameDecision(t, run(t, c.o, c.f, c.missing), c.want, c.name)
	}
	n := func(v uint64) *uint64 { return &v }
	sameDecision(t, runRoom(t, newOp, Facts{Role: &editor}, nil, n(1)), denied(ownerFull), "owner's storage full")
	sameDecision(t, runRoom(t, newOp, Facts{Role: &editor}, nil, n(100)), apply(1), "room left")
	sameDecision(t, runRoom(t, delNew, Facts{Role: &editor}, nil, n(0)), apply(1), "deletes always fit")
}

func TestReplays(t *testing.T) {
	editor := RoleEditor
	o := op(t, 0, map[string]any{}, false)
	saved := Saved{Applied: true, Rev: 1, Seq: 5}
	s := &SavedOp{Digest: o.Digest(), Saved: saved}
	// Same op again, even though the record moved on since.
	sameDecision(t, run(t, o, Facts{Role: &editor, Saved: s, Existing: rec(4, false, "s1")}, nil), Decision{Kind: decisionReplay, Replay: saved}, "replay")
	// After losing access: refused, not replayed.
	sameDecision(t, run(t, o, Facts{Saved: s}, nil), Decision{Kind: decisionDenied, Reason: "you don't have access to that folder"}, "no access")
	// Same op_id, different change.
	other := op(t, 0, map[string]any{"x": json.Number("1")}, false)
	if d := run(t, other, Facts{Role: &editor, Saved: s}, nil); d.Kind != decisionInvalid {
		t.Fatalf("got %+v", d)
	}
}

func TestDigestIgnoresUnknownAndOrderOfRefs(t *testing.T) {
	a := op(t, 0, map[string]any{}, false)
	b := op(t, 0, map[string]any{}, false)
	if a.Digest() != b.Digest() {
		t.Fatal("same op, other digest")
	}
	a.Name = "Other"
	if a.Digest() == b.Digest() {
		t.Fatal("name not in the digest")
	}
	if op(t, 0, nil, true).Digest() != op(t, 0, nil, true).Digest() {
		t.Fatal("delete digest")
	}
	h1, h2 := BlobHash(strings.Repeat("1", 64)), BlobHash(strings.Repeat("2", 64))
	mk := func(refs ...BlobHash) string {
		v, err := ParseValidOp(Op{OpID: "o", ID: "r", Space: "s", Kind: "k", Body: &Value{V: json.Number("1")}, Refs: refs})
		if err != nil {
			t.Fatal(err)
		}
		return v.Digest()
	}
	if mk(h1, h2) != mk(h2, h1) {
		t.Fatal("refs order changes the digest")
	}
}

func TestBadShapesAreRefused(t *testing.T) {
	base := Op{OpID: "o", ID: "r", Space: "s", Kind: "k", Refs: []BlobHash{}}
	one := &Value{V: json.Number("1")}
	hash := BlobHash(strings.Repeat("a", 64))
	with := func(f func(*Op)) Op { o := base; f(&o); return o }
	for name, o := range map[string]Op{
		"no content":       base,
		"both":             with(func(o *Op) { o.Body = one; o.Blob = &hash }),
		"delete with body": with(func(o *Op) { o.Deleted = true; o.Body = one }),
		"negative rev":     with(func(o *Op) { o.BaseRev = -1; o.Body = one }),
		"too big":          with(func(o *Op) { o.Body = &Value{V: strings.Repeat("x", BodyBytes)} }),
	} {
		if _, err := ParseValidOp(o); err == nil {
			t.Fatal(name)
		}
	}
}

// ------------------------------------------------------------------ releases

func TestOnlyPlainVersionsAreAllowed(t *testing.T) {
	for _, ok := range []string{"0.28.0", "0.16.3.1a", "0.2.0b", "1.0rc", "3"} {
		if _, err := ParseVersion(ok); err != nil {
			t.Fatal(ok, err)
		}
	}
	for _, bad := range []string{"v0.28.0", "0.28.0-rc1", "1.0rc1", "", "a", "0..1", "1.0beta", "1.0.", "0.28.0 "} {
		if _, err := ParseVersion(bad); err == nil {
			t.Fatal(bad)
		}
	}
}

func TestVersionsCompareByNumbers(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want int
	}{
		{"0.27.10", "0.27.9", 1}, {"0.28.0", "0.27.99", 1}, {"0.16.3.1a", "0.16.3a", 1},
		{"0.2.0b", "0.2.0a", 1}, {"1.0rc", "1.0b", 1}, {"1.0", "1.0rc", 1}, {"0.27.1", "0.27.1", 0},
	} {
		if got := Newer(c.a, c.b); got != c.want {
			t.Fatalf("Newer(%s, %s) = %d", c.a, c.b, got)
		}
	}
}

func TestSignaturesCoverAppPlatformVersionAndFile(t *testing.T) {
	private, public, err := GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	if p, _ := PublicKey(private); p != public {
		t.Fatal("public key")
	}
	h := BlobHash(strings.Repeat("a", 64))
	msg := SignedMessage("churchshow", "macos-arm64", "0.28.0", h, 10, "a.dmg", "notes")
	sig, err := Sign(private, msg)
	if err != nil {
		t.Fatal(err)
	}
	if !Verify(public, msg, sig) {
		t.Fatal("own signature")
	}
	for name, m := range map[string][]byte{
		"other version":   SignedMessage("churchshow", "macos-arm64", "0.29.0", h, 10, "a.dmg", "notes"),
		"other platform":  SignedMessage("churchshow", "windows-x64", "0.28.0", h, 10, "a.dmg", "notes"),
		"other size":      SignedMessage("churchshow", "macos-arm64", "0.28.0", h, 11, "a.dmg", "notes"),
		"other file name": SignedMessage("churchshow", "macos-arm64", "0.28.0", h, 10, "b.dmg", "notes"),
		"other notes":     SignedMessage("churchshow", "macos-arm64", "0.28.0", h, 10, "a.dmg", "install the helper too"),
	} {
		if Verify(public, m, sig) {
			t.Fatal(name)
		}
	}
	_, otherKey, _ := GenerateKey()
	if Verify(otherKey, msg, sig) {
		t.Fatal("other key")
	}
	if Verify(public, msg, "not base64!") {
		t.Fatal("not base64")
	}
	// The base64 crate's STANDARD engine refuses line breaks inside; Go's decoder skips them.
	if Verify(public, msg, sig[:40]+"\r\n"+sig[40:]) || Verify(public, msg, sig[:40]+"\n"+sig[40:]) {
		t.Fatal("line break inside the signature")
	}
	if !Verify(public, msg, "\n"+sig+"\n") {
		t.Fatal("line breaks around the signature are trimmed")
	}
}

// ------------------------------------------------------------------ bundles

func TestABundleOpensToTheSignedInstallers(t *testing.T) {
	dir := t.TempDir()
	private, public, _ := GenerateKey()
	key := filepath.Join(dir, "key")
	os.WriteFile(key, private, 0o600)
	dmg, exe := filepath.Join(dir, "App-1.2.dmg"), filepath.Join(dir, "App-Setup-1.2.exe")
	os.WriteFile(dmg, []byte("mac build"), 0o644)
	os.WriteFile(exe, []byte("windows build"), 0o644)
	files := []BundleFile{{Name(GuessPlatform(dmg)), dmg}, {Name(GuessPlatform(exe)), exe}}
	out := filepath.Join(dir, "App-1.2-release.tar")
	if _, err := MakeBundle(key, "app", "1.2", "Notes", files, out); err != nil {
		t.Fatal(err)
	}
	unpack := filepath.Join(dir, "unpack")
	os.Mkdir(unpack, 0o755)
	m, paths, err := OpenBundle(out, unpack)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Builds) != 2 || m.Builds[1].Platform != "windows-x64" {
		t.Fatalf("%+v", m.Builds)
	}
	if b, _ := os.ReadFile(paths[0]); string(b) != "mac build" {
		t.Fatal(string(b))
	}
	for i := range m.Builds {
		r := m.release(&m.Builds[i])
		if !Verify(public, r.SignedMessage(), m.Builds[i].Signature) {
			t.Fatal("signature")
		}
	}
}

func TestAChangedInstallerIsRefused(t *testing.T) {
	dir := t.TempDir()
	private, _, _ := GenerateKey()
	key := filepath.Join(dir, "key")
	os.WriteFile(key, private, 0o600)
	dmg := filepath.Join(dir, "App-1.2.dmg")
	os.WriteFile(dmg, []byte("mac build"), 0o644)
	out := filepath.Join(dir, "b.tar")
	m, err := MakeBundle(key, "app", "1.2", "", []BundleFile{{"macos-arm64", dmg}}, out)
	if err != nil {
		t.Fatal(err)
	}
	// Same list, other bytes.
	other := []byte("something else")
	m.Builds[0].Size = 9
	f, _ := os.Create(out)
	tw := tar.NewWriter(f)
	j, _ := json.Marshal(m)
	tw.WriteHeader(&tar.Header{Name: bundleManifest, Size: int64(len(j)), Mode: 0o644, Format: tar.FormatGNU})
	tw.Write(j)
	tw.WriteHeader(&tar.Header{Name: "App-1.2.dmg", Size: int64(len(other)), Mode: 0o644, Format: tar.FormatGNU})
	tw.Write(other)
	tw.Close()
	f.Close()
	unpack := filepath.Join(dir, "u")
	os.Mkdir(unpack, 0o755)
	if _, _, err := OpenBundle(out, unpack); err == nil {
		t.Fatal("a changed installer was accepted")
	}
}

// ------------------------------------------------------------------ sign-in limits and publishing

func TestOneAddressCantLockOutOthers(t *testing.T) {
	l := NewLimiter()
	for i := range PerAddress {
		if !l.Attempt("1.2.3.4", fmt.Sprintf("victim%d@x.org", i)) {
			t.Fatal(i)
		}
	}
	// Over its own limit: refused, and the victims' counts don't grow.
	for range 100 {
		if l.Attempt("1.2.3.4", "admin@x.org") {
			t.Fatal("over the address limit")
		}
	}
	if !l.Attempt("5.6.7.8", "admin@x.org") {
		t.Fatal("the admin can still sign in from elsewhere")
	}
}

func TestAddAllListsAllOrNone(t *testing.T) {
	store, err := OpenDB(filepath.Join(t.TempDir(), "sync.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	build := func(platform string) Release {
		h := sha256.Sum256([]byte(platform))
		return Release{App: "churchshow", Platform: Name(platform), Version: "0.30.0", Sha256: BlobHash(hex.EncodeToString(h[:])), Size: 1, FileName: "Church-Show-" + platform + ".zip"}
	}
	for _, p := range []string{"macos-arm64", "macos-x64", "windows-x64"} {
		b := build(p)
		if err := store.Run(func(c *Conn) error {
			_, err := c.Exec("INSERT INTO blobs(hash, size, created) VALUES(?1, 1, 0)", b.Sha256)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	addAll := func(rs ...Release) bool {
		var ok bool
		if err := store.Run(func(c *Conn) (err error) { ok, err = releasesAddAll(c, rs); return }); err != nil {
			t.Fatal(err)
		}
		return ok
	}
	listed := func() string {
		var list []Release
		store.Run(func(c *Conn) (err error) { list, err = releasesList(c, nil); return })
		var out []string
		for _, r := range list {
			out = append(out, string(r.Platform))
		}
		return strings.Join(out, ",")
	}
	// Another upload already listed the Windows build of this version.
	if !addAll(build("windows-x64")) {
		t.Fatal("first")
	}
	if addAll(build("macos-arm64"), build("windows-x64")) {
		t.Fatal("listed twice")
	}
	if got := listed(); got != "windows-x64" {
		t.Fatal("the Mac build was listed on its own: ", got)
	}
	if !addAll(build("macos-arm64"), build("macos-x64")) {
		t.Fatal("new builds")
	}
	if got := listed(); got != "macos-arm64,macos-x64,windows-x64" {
		t.Fatal(got)
	}
}

// ------------------------------------------------------------------ serde_json numbers

// Checked against the Rust server (serde_json 1.0.154): what a pushed body's number reads as
// and how it's written back.
func TestNumbersReadAndWriteLikeSerdeJSON(t *testing.T) {
	cases := map[string]string{
		"1e16":                    "1e+16",
		"2e300":                   "2e+300",
		"1.2345678901234568e29":   "1.2345678901234568e+29",
		"1.2345678901234566e16":   "1.2345678901234566e+16",
		"12345678901234567.0":     "1.2345678901234566e+16", // serde_json's fast path, not nearest
		"1e15":                    "1000000000000000.0",
		"1e-5":                    "0.00001",
		"1e-7":                    "1e-7",
		"-1e16":                   "-1e+16",
		"1.7976931348623157e308":  "1.7976931348623157e+308",
		"5e-324":                  "5e-324",
		"1e-400":                  "0.0",
		"-0":                      "-0.0",
		"100.0":                   "100.0",
		"18446744073709551616":    "1.8446744073709552e+19",
		"-9223372036854775809":    "-9.223372036854776e+18",
		"0e999999999999":          "0.0",
		"184467440737095516150.5": "1.844674407370955e+20",
		"10e307":                  "1e+308",
	}
	for in, want := range cases {
		n, err := classifyNumber(in)
		if err != nil {
			t.Fatalf("%s: %v", in, err)
		}
		if got := n.String(); got != want {
			t.Errorf("%s: got %s, want %s", in, got, want)
		}
	}
	for _, in := range []string{"1e309", "1.8e308", "1e2147483648", "1.7976931348623158e308"} {
		if _, err := classifyNumber(in); err == nil || err.Error() != "number out of range" {
			t.Errorf("%s: %v", in, err)
		}
	}
}

func TestStoredBodiesComeBackAsRustGivesThem(t *testing.T) {
	cases := map[string]string{
		`{"a":[1,-2,"x.e\"5",true,false,null]}`: `{"a":[1,-2,"x.e\"5",true,false,null]}`,
		`{"n":12345678901234567.0}`:             `{"n":1.2345678901234566e+16}`, // serde_json reads it one ulp off
		`{"n":1e16}`:                            `{"n":1e+16}`,                  // older serde_json wrote no sign
		`{"b":1, "a":2}`:                        `{"a":2,"b":1}`,
		`[-0,18446744073709551616]`:             `[-0.0,1.8446744073709552e+19]`,
	}
	for in, want := range cases {
		if got := RawBody(in).Canonical(); got != want {
			t.Errorf("%s: got %s, want %s", in, got, want)
		}
	}
}
