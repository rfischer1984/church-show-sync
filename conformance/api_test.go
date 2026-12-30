package conformance

// Accounts, sync, files, backups and releases over HTTP. A step the HTTP API doesn't offer uses
// the server's own command-line tool, or the database itself.

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"suitesync/internal/server"
)

// Rust calls db::releases::add_all directly. Over HTTP: a bundle whose Windows build is already
// listed is refused whole (409) and lists nothing; one with only new builds lists all of them.
// (The rollback inside add_all itself is checked in internal/server's TestAddAllListsAllOrNone.)
func TestABundleListsAllItsInstallersOrNone(t *testing.T) {
	s := newT(t)
	s.userAs("admin@x.org", true)
	admin := s.login("admin@x.org", "suite-admin", "Mac")
	keyDir := t.TempDir()
	key := filepath.Join(keyDir, "release.key")
	if _, err := server.Keygen(key); err != nil {
		t.Fatal(err)
	}
	file := func(name string) string {
		p := filepath.Join(keyDir, name)
		if err := os.WriteFile(p, []byte("installer "+name), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	bundle := func(out string, installers ...string) []byte {
		var files []server.BundleFile
		for _, f := range installers {
			files = append(files, server.BundleFile{Platform: server.Name(server.GuessPlatform(f)), Path: f})
		}
		p := filepath.Join(keyDir, out)
		if _, err := server.MakeBundle(key, "churchshow", "0.30.0", "", files, p); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	listed := func() []string {
		var out []string
		for _, r := range arr(s.json("GET", "/v1/admin/releases", admin, nil).V) {
			out = append(out, get(r, "platform").(string))
		}
		return out
	}
	win, mac, intel := file("Church-Show.exe"), file("Church-Show.dmg"), file("Church-Show-x64.dmg")
	// Another upload already listed the Windows build of this version.
	eq(t, s.call("POST", "/v1/admin/releases/bundle", admin, bundle("w.tar", win)).Code, 200)
	booth := s.listen("booth", s.login("admin@x.org", "churchshow", "Booth"))
	r := s.call("POST", "/v1/admin/releases/bundle", admin, bundle("both.tar", mac, win))
	eq(t, r.Code, 409, string(r.Bytes))
	eq(t, listed(), []string{"windows-x64"}, "the Mac build was not listed on its own")
	s.signals("a refused bundle", func() {}, map[*listener]string{booth: ""})
	r = s.call("POST", "/v1/admin/releases/bundle", admin, bundle("new.tar", mac, intel))
	eq(t, r.Code, 200, string(r.Bytes))
	s.signals("a published bundle", func() {}, map[*listener]string{booth: "releases"})
	eq(t, listed(), []string{"macos-arm64", "macos-x64", "windows-x64"})
}

func TestSignInAndOut(t *testing.T) {
	s := newT(t)
	s.user("a@x.org")
	r := s.json("POST", "/v1/login", "", M{"email": "a@x.org", "password": "wrong password", "app": "churchshow", "device": "Mac"})
	eq(t, r.Code, 401)
	eq(t, get(r.V, "error"), "That email and password don't match an account.")
	r = s.json("POST", "/v1/login", "", M{"email": "nobody@x.org", "password": PW, "app": "churchshow", "device": "Mac"})
	eq(t, r.Code, 401)
	// A malformed request gets the same error shape as everything else.
	r = s.json("POST", "/v1/login", "", M{"email": "a@x.org"})
	eq(t, r.Code, 400)
	if !strings.HasPrefix(get(r.V, "error").(string), "The request isn't in the expected form") {
		t.Fatal(string(r.Bytes))
	}

	tok := s.login(" A@X.org ", "churchshow", "Mac")
	r = s.json("GET", "/v1/me", tok, nil)
	eq(t, r.Code, 200)
	eq(t, get(r.V, "app"), "churchshow")
	eq(t, get(r.V, "devices", 0, "name"), "Mac")

	eq(t, s.json("POST", "/v1/logout", tok, nil).Code, 204)
	eq(t, s.json("GET", "/v1/me", tok, nil).Code, 401)
	r = s.json("GET", "/v1/nope", "", nil)
	eq(t, r.Code, 404)
	if _, ok := get(r.V, "error").(string); !ok {
		t.Fatal(string(r.Bytes))
	}
}

const perAccount = 10
const perAddress = 50

func TestTooManyWrongPasswordsAreRefused(t *testing.T) {
	s := newT(t)
	s.user("a@x.org")
	for range perAccount {
		eq(t, s.json("POST", "/v1/login", "", M{"email": "a@x.org", "password": "nope nope nope", "app": "churchshow", "device": "Mac"}).Code, 401)
	}
	// Even the right password waits now.
	eq(t, s.json("POST", "/v1/login", "", M{"email": "a@x.org", "password": PW, "app": "churchshow", "device": "Mac"}).Code, 429)
}

func TestParallelGuessesCantGetPastTheLimit(t *testing.T) {
	s := newT(t)
	s.user("a@x.org")
	codes := make([]int, 30)
	var wg sync.WaitGroup
	for i := range codes {
		wg.Go(func() {
			codes[i] = s.json("POST", "/v1/login", "", M{"email": "a@x.org", "password": "nope nope nope", "app": "churchshow", "device": "Mac"}).Code
		})
	}
	wg.Wait()
	checked := 0
	for _, c := range codes {
		if c == 401 {
			checked++
		}
	}
	if checked > perAccount {
		t.Fatalf("%d passwords were checked", checked)
	}
}

// Rust calls db::accounts::set_disabled; here `suite-sync user disable`, which does the same.
func TestTurnedOffAccountsAreSignedOut(t *testing.T) {
	s := newT(t)
	s.user("a@x.org")
	tok := s.login("a@x.org", "churchshow", "Mac")
	s.cli("", "user", "disable", "a@x.org")
	eq(t, s.json("GET", "/v1/me", tok, nil).Code, 401)
	eq(t, s.json("POST", "/v1/login", "", M{"email": "a@x.org", "password": PW, "app": "churchshow", "device": "Mac"}).Code, 401)
}

func TestChangesReachOtherDevicesAndConflictsKeepBoth(t *testing.T) {
	s := newT(t)
	s.user("a@x.org")
	laptop := s.login("a@x.org", "churchshow", "Laptop")
	desk := s.login("a@x.org", "churchshow", "Desk")
	space := s.personal(laptop)

	r := s.push(laptop, song("op1", "s1", space, 0, "Amazing Grace"))
	eq(t, get(r, "status"), "ok")
	eq(t, get(r, "rev"), 1)

	ch := s.changes(desk, space, 0)
	eq(t, ch.Code, 200)
	eq(t, get(ch.V, "changes", 0, "name"), "Amazing Grace")
	eq(t, get(ch.V, "changes", 0, "modified_device"), "Laptop")
	upto := num(get(ch.V, "upto"))
	eq(t, len(arr(get(s.changes(desk, space, upto).V, "changes"))), 0)

	eq(t, get(s.push(desk, song("op2", "s1", space, 1, "Amazing Grace (Chris Tomlin)")), "status"), "ok")
	r = s.push(laptop, song("op3", "s1", space, 1, "Amazing Grace v2"))
	eq(t, get(r, "status"), "conflict")
	eq(t, get(r, "current", "rev"), 2)
	eq(t, get(r, "current", "name"), "Amazing Grace (Chris Tomlin)")
}

func TestSendingTheSameOpAgainChangesNothing(t *testing.T) {
	s := newT(t)
	s.user("a@x.org")
	tok := s.login("a@x.org", "churchshow", "Mac")
	space := s.personal(tok)
	first := s.push(tok, song("op1", "s1", space, 0, "Grace"))
	again := s.push(tok, song("op1", "s1", space, 0, "Grace"))
	eq(t, first, again)
	eq(t, len(arr(get(s.changes(tok, space, 0).V, "changes"))), 1)
	eq(t, get(s.push(tok, song("op1", "s1", space, 0, "Different")), "status"), "invalid")
}

func TestOneBadOpDoesntBlockTheRest(t *testing.T) {
	s := newT(t)
	s.user("a@x.org")
	tok := s.login("a@x.org", "churchshow", "Mac")
	space := s.personal(tok)
	bad := M{"op_id": "bad1", "id": "s1", "space": space, "base_rev": "two"}
	r := s.json("POST", "/v1/push", tok, M{"ops": []any{bad, song("good1", "s2", space, 0, "Joy")}})
	eq(t, r.Code, 200, string(r.Bytes))
	eq(t, get(r.V, "results", 0, "status"), "invalid")
	eq(t, get(r.V, "results", 0, "op_id"), "bad1")
	eq(t, get(r.V, "results", 1, "status"), "ok")
}

func TestDeletesReachOtherDevicesAndStayDeleted(t *testing.T) {
	s := newT(t)
	s.user("a@x.org")
	a := s.login("a@x.org", "churchshow", "A")
	b := s.login("a@x.org", "churchshow", "B")
	space := s.personal(a)
	s.push(a, song("op1", "s1", space, 0, "Grace"))
	upto := num(get(s.changes(b, space, 0).V, "upto"))

	r := s.push(a, M{"op_id": "op2", "id": "s1", "space": space, "kind": "song", "base_rev": 1, "deleted": true})
	eq(t, get(r, "status"), "ok")
	ch := s.changes(b, space, upto).V
	eq(t, get(ch, "changes", 0, "deleted"), true)
	eq(t, get(ch, "changes", 0, "body"), nil)

	eq(t, get(s.push(b, song("op3", "s1", space, 1, "Grace edit")), "status"), "conflict")
	eq(t, get(s.push(b, song("op4", "s1", space, 0, "Grace again")), "status"), "conflict")
}

func TestFilesMustBeUploadedIntactBeforeUse(t *testing.T) {
	s := newT(t)
	s.user("a@x.org")
	tok := s.login("a@x.org", "churchshow", "Mac")
	space := s.personal(tok)
	video := []byte("pretend this is a video")
	hash := hexSha(video)
	pres := M{"op_id": "op1", "id": "p1", "space": space, "kind": "presentation", "base_rev": 0, "name": "Sunday", "blob": hash}

	r := s.push(tok, pres)
	eq(t, get(r, "status"), "missing_blobs")
	eq(t, get(r, "hashes", 0), hash)

	eq(t, s.call("PUT", "/v1/blobs/"+hash, tok, []byte("something else")).Code, 400)
	eq(t, s.call("HEAD", "/v1/blobs/"+hash, tok, nil).Code, 404)

	c, _ := s.upload(tok, video)
	eq(t, c, 201)
	// The same op_id works now: a missing file wasn't remembered as the answer.
	eq(t, get(s.push(tok, pres), "status"), "ok")
	got := s.call("GET", "/v1/blobs/"+hash, tok, nil)
	eq(t, got.Code, 200)
	eq(t, string(got.Bytes), string(video))

	c, _ = s.upload(tok, make([]byte, 1024*1024+1))
	eq(t, c, 413)
	eq(t, s.call("PUT", "/v1/blobs/not-a-hash", tok, []byte("x")).Code, 400)
}

func filled(b byte, n int) []byte {
	out := make([]byte, n)
	for i := range out {
		out[i] = b
	}
	return out
}

func TestStorageLimitIsEnforced(t *testing.T) {
	s := newT(t)
	s.user("a@x.org")
	tok := s.login("a@x.org", "churchshow", "Mac")
	first := filled(0, 1000*1024)
	for i := range byte(4) {
		c, _ := s.upload(tok, filled(i, 1000*1024))
		eq(t, c, 201)
	}
	c, _ := s.upload(tok, filled(9, 200*1024))
	eq(t, c, 507)
	// Re-uploading something you already have still works when full.
	c, _ = s.upload(tok, first)
	eq(t, c, 201)
	// Over the single-file limit is "too large", even when full.
	c, _ = s.upload(tok, filled(7, 1024*1024+1))
	eq(t, c, 413)
}

func TestFileInfoGivesSizeAndDateOnlyForFilesYouCanRead(t *testing.T) {
	s := newT(t)
	s.user("a@x.org")
	s.user("b@x.org")
	a := s.login("a@x.org", "churchshow", "A")
	b := s.login("b@x.org", "churchshow", "B")
	picture := []byte("a picture")
	_, hash := s.upload(a, picture)
	missing := hexSha([]byte("never uploaded"))
	body := func() []byte { j, _ := json.Marshal(M{"hashes": []string{hash, missing}}); return j }

	r := s.call("POST", "/v1/blobs/info", a, body())
	eq(t, r.Code, 200)
	eq(t, get(r.V, "files", hash, "size"), len(picture))
	if num(get(r.V, "files", hash, "added")) <= 1_700_000_000 {
		t.Fatal(string(r.Bytes))
	}
	if get(r.V, "files", missing) != nil {
		t.Fatal(string(r.Bytes))
	}

	r = s.call("POST", "/v1/blobs/info", b, body())
	eq(t, r.Code, 200)
	eq(t, get(r.V, "files"), M{}, "another user's file isn't described")

	eq(t, s.call("POST", "/v1/blobs/info", "", body()).Code, 401)
	eq(t, s.call("POST", "/v1/blobs/info", a, []byte(`{"hashes":["not-a-hash"]}`)).Code, 400)
	// The download route for a hash is unchanged.
	r = s.call("GET", "/v1/blobs/"+hash, a, nil)
	eq(t, r.Code, 200)
	eq(t, string(r.Bytes), string(picture))
}

func TestOneUserCantReachAnothersThings(t *testing.T) {
	s := newT(t)
	s.user("a@x.org")
	s.user("b@x.org")
	a := s.login("a@x.org", "churchshow", "A")
	b := s.login("b@x.org", "churchshow", "B")
	aSpace, bSpace := s.personal(a), s.personal(b)

	secret := []byte("a's private video")
	_, hash := s.upload(a, secret)
	s.push(a, M{"op_id": "op1", "id": "p1", "space": aSpace, "kind": "presentation", "base_rev": 0, "blob": hash})

	eq(t, s.changes(b, aSpace, 0).Code, 403)
	eq(t, get(s.push(b, song("x1", "s1", aSpace, 0, "Sneaky")), "status"), "denied")
	eq(t, s.call("GET", "/v1/blobs/"+hash, b, nil).Code, 404)
	eq(t, s.call("HEAD", "/v1/blobs/"+hash, b, nil).Code, 404)
	r := s.push(b, M{"op_id": "x2", "id": "p2", "space": bSpace, "kind": "presentation", "base_rev": 0, "blob": hash})
	eq(t, get(r, "status"), "missing_blobs")
	// The same id in B's space is B's own item; A's isn't revealed.
	r = s.push(b, M{"op_id": "x3", "id": "p1", "space": bSpace, "kind": "presentation", "base_rev": 1, "body": M{}})
	eq(t, get(r, "status"), "conflict")
	eq(t, get(r, "current"), nil)
	// Having the same bytes does let B use them.
	s.upload(b, secret)
	r = s.push(b, M{"op_id": "x4", "id": "p2", "space": bSpace, "kind": "presentation", "base_rev": 0, "blob": hash})
	eq(t, get(r, "status"), "ok")
}

func TestEveryoneCanHaveAnItemWithTheSameID(t *testing.T) {
	s := newT(t)
	s.user("a@x.org")
	s.user("b@x.org")
	a := s.login("a@x.org", "churchshow", "A")
	b := s.login("b@x.org", "churchshow", "B")
	sa, sb := s.personal(a), s.personal(b)
	eq(t, get(s.push(a, M{"op_id": "p", "id": "prefs", "space": sa, "kind": "prefs", "base_rev": 0, "body": M{"look": "dark"}}), "status"), "ok")
	eq(t, get(s.push(b, M{"op_id": "p", "id": "prefs", "space": sb, "kind": "prefs", "base_rev": 0, "body": M{"look": "light"}}), "status"), "ok")
	eq(t, get(s.changes(b, sb, 0).V, "changes", 0, "body", "look"), "light")
}

// Rust calls db::spaces::create_shared / set_member / remove_member; here the same rows are
// written to the database directly.
func TestSharedFoldersFollowMembership(t *testing.T) {
	s := newT(t)
	s.user("a@x.org")
	s.user("b@x.org")
	a := s.login("a@x.org", "churchshow", "A")
	b := s.login("b@x.org", "churchshow", "B")
	owner, other := s.userID(a), s.userID(b)
	space := "4f0e4a8c-1d43-4a8b-9a51-6f1f2b9c0e11"
	s.exec("INSERT INTO spaces(id, name, kind, owner_id, created) VALUES(?1, 'Team', 'shared', ?2, ?3)", space, owner, time.Now().Unix())
	s.exec("INSERT INTO members(space_id, user_id, role) VALUES(?1, ?2, 'owner')", space, owner)
	setMember := func(role string) {
		s.exec("INSERT INTO members(space_id, user_id, role) VALUES(?1, ?2, ?3) ON CONFLICT(space_id, user_id) DO UPDATE SET role = ?3", space, other, role)
	}
	setMember("viewer")

	// Personal comes first, whatever the names.
	v := s.json("GET", "/v1/spaces", b, nil).V
	eq(t, get(v, "spaces", 0, "kind"), "personal")
	eq(t, get(v, "spaces", 1, "role"), "viewer")

	eq(t, get(s.push(a, song("op1", "s1", space, 0, "Grace")), "status"), "ok")
	eq(t, get(s.changes(b, space, 0).V, "changes", 0, "name"), "Grace")
	r := s.push(b, song("op2", "s1", space, 1, "Changed"))
	eq(t, get(r, "status"), "denied")
	eq(t, get(r, "reason"), "you can only view this folder")
	setMember("editor")
	eq(t, get(s.push(b, song("op3", "s1", space, 1, "Changed")), "status"), "ok")

	// Removed: changes and replays of old ops are refused.
	s.exec("DELETE FROM members WHERE space_id = ?1 AND user_id = ?2", space, other)
	eq(t, get(s.push(b, song("op3", "s1", space, 1, "Changed")), "status"), "denied")
	eq(t, s.changes(b, space, 0).Code, 403)
	eq(t, len(arr(get(s.json("GET", "/v1/spaces", b, nil).V, "spaces"))), 1)
}

func TestAppsDontSeeEachOthersRecords(t *testing.T) {
	s := newT(t)
	s.user("a@x.org")
	show := s.login("a@x.org", "churchshow", "Mac")
	other := s.login("a@x.org", "recipes", "Mac")
	space := s.personal(show)
	s.push(show, song("op1", "s1", space, 0, "Grace"))
	eq(t, len(arr(get(s.changes(other, space, 0).V, "changes"))), 0)
	eq(t, get(s.push(other, song("op1", "s1", space, 0, "Pancakes")), "status"), "ok")
}

func TestChangingThePasswordSignsOutOtherDevices(t *testing.T) {
	s := newT(t)
	s.user("a@x.org")
	a := s.login("a@x.org", "churchshow", "A")
	b := s.login("a@x.org", "churchshow", "B")
	// A wrong current password isn't a sign-out (403, not 401).
	eq(t, s.json("POST", "/v1/password", a, M{"old": "wrong", "new": "a brand new password"}).Code, 403)
	eq(t, s.json("POST", "/v1/password", a, M{"old": PW, "new": "short"}).Code, 400)
	eq(t, s.json("POST", "/v1/password", a, M{"old": PW, "new": "a brand new password"}).Code, 204)
	eq(t, s.json("GET", "/v1/me", a, nil).Code, 200)
	eq(t, s.json("GET", "/v1/me", b, nil).Code, 401)
}

func TestPagesOfChangesCoverEverythingOnce(t *testing.T) {
	s := newT(t)
	s.user("a@x.org")
	s.user("b@x.org")
	tok := s.login("a@x.org", "churchshow", "Mac")
	other := s.login("b@x.org", "churchshow", "Mac")
	space, otherSpace := s.personal(tok), s.personal(other)
	for i := range 7 {
		s.push(tok, song(fmt.Sprintf("op%d", i), fmt.Sprintf("s%d", i), space, 0, "x"))
		s.push(other, song(fmt.Sprintf("op%d", i), fmt.Sprintf("s%d", i), otherSpace, 0, "x"))
	}
	var since int64
	var seen []string
	for {
		v := s.json("GET", fmt.Sprintf("/v1/changes?space=%s&since=%d&limit=3", space, since), tok, nil).V
		for _, r := range arr(get(v, "changes")) {
			seen = append(seen, get(r, "id").(string))
		}
		since = num(get(v, "upto"))
		if get(v, "more") == false {
			break
		}
	}
	eq(t, seen, []string{"s0", "s1", "s2", "s3", "s4", "s5", "s6"})
	eq(t, since, 14, "upto moves past changes in spaces this user can't see")
}

// backup runs `suite-sync backup` (Rust: backup::run) and returns the snapshot's path.
func (s *T) backup() string {
	out := strings.TrimSpace(s.cli("", "backup"))
	p, ok := strings.CutPrefix(out, "Saved ")
	if !ok {
		s.t.Fatalf("backup said %q", out)
	}
	return p
}

// Rust calls backup::run and backup::stage_restore; here `suite-sync backup` and
// `suite-sync restore`, then a server started on the fresh folder.
func TestRestorePutsDataBackAndTellsDevices(t *testing.T) {
	s := newT(t)
	s.user("a@x.org")
	tok := s.login("a@x.org", "churchshow", "Mac")
	space := s.personal(tok)
	_, hash := s.upload(tok, []byte("slide background"))
	s.push(tok, M{"op_id": "op1", "id": "p1", "space": space, "kind": "presentation", "base_rev": 0, "blob": hash})
	epoch := s.epoch(tok)
	snap := s.backup()
	s.push(tok, song("op2", "late", space, 0, "After the backup"))

	// A fresh data folder (as after losing the disk), restored from the backup.
	fresh := t.TempDir()
	staging := &T{t: t, dir: fresh}
	staging.cli("", "restore", snap)
	if _, err := os.Stat(snap + "-wal"); err == nil {
		t.Fatal("the backup itself is left alone")
	}
	restored := startIn(t, fresh)
	tok2 := restored.login("a@x.org", "churchshow", "Mac")
	if restored.epoch(tok2) == epoch {
		t.Fatal("devices must see the restore")
	}
	var ids []string
	for _, r := range arr(get(restored.changes(tok2, space, 0).V, "changes")) {
		ids = append(ids, get(r, "id").(string))
	}
	eq(t, ids, []string{"p1"})
	r := restored.call("GET", "/v1/blobs/"+hash, tok2, nil)
	eq(t, r.Code, 200)
	eq(t, string(r.Bytes), "slide background")

	for range 3 {
		s.backup()
	}
	entries, _ := os.ReadDir(filepath.Join(s.dir, "backups"))
	n := 0
	for _, e := range entries {
		if filepath.Ext(e.Name()) == ".sqlite" {
			n++
		}
	}
	eq(t, n, 2, "older backups beyond the limit are removed")
}

func TestUpdatesArePublishedSignedAndChecked(t *testing.T) {
	s := newT(t)
	s.userAs("admin@x.org", true)
	s.user("a@x.org")
	admin := s.login("admin@x.org", "suite-admin", "Mac")
	user := s.login("a@x.org", "churchshow", "Mac")
	build := []byte("pretend this is Church Show 0.28.0")
	c, hash := s.upload(admin, build)
	eq(t, c, 201)

	private, public, err := server.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	sig, err := server.Sign(private, server.SignedMessage("churchshow", "macos-arm64", "0.28.0", server.BlobHash(hash), uint64(len(build)), "Church-Show-0.28.0-alpha.dmg", "New: sync."))
	if err != nil {
		t.Fatal(err)
	}
	rel := func(size int) M {
		return M{"app": "churchshow", "platform": "macos-arm64", "version": "0.28.0", "notes": "New: sync.", "sha256": hash, "size": size, "file_name": "Church-Show-0.28.0-alpha.dmg", "signature": sig}
	}

	eq(t, s.json("POST", "/v1/admin/releases", user, rel(len(build))).Code, 403, "admins only")
	eq(t, s.json("POST", "/v1/admin/releases", admin, rel(5)).Code, 400, "size must match the file")
	eq(t, s.json("POST", "/v1/admin/releases", admin, rel(len(build))).Code, 201)
	eq(t, s.json("POST", "/v1/admin/releases", admin, rel(len(build))).Code, 409, "same version twice")

	// No sign-in needed to check.
	r := s.json("GET", "/v1/updates/churchshow/macos-arm64?current=0.27.1", "", nil)
	eq(t, r.Code, 200)
	eq(t, get(r.V, "available"), true)
	eq(t, get(r.V, "latest", "version"), "0.28.0")
	eq(t, get(r.V, "latest", "size"), len(build))
	var latest server.Release
	b, _ := json.Marshal(get(r.V, "latest"))
	if err := json.Unmarshal(b, &latest); err != nil {
		t.Fatal(err)
	}
	if err := server.CheckSignature(public, &latest); err != nil {
		t.Fatal(err)
	}
	eq(t, get(s.json("GET", "/v1/updates/churchshow/macos-arm64?current=0.28.0", "", nil).V, "available"), false)
	eq(t, get(s.json("GET", "/v1/updates/churchshow/windows-x64?current=0.27.1", "", nil).V, "available"), false, "nothing for Windows yet")

	got := s.call("GET", get(r.V, "latest", "url").(string), "", nil)
	eq(t, got.Code, 200)
	eq(t, string(got.Bytes), string(build))

	eq(t, s.json("DELETE", "/v1/admin/releases/churchshow/macos-arm64/0.28.0", admin, nil).Code, 204)
	eq(t, get(s.json("GET", "/v1/updates/churchshow/macos-arm64?current=0.27.1", "", nil).V, "available"), false)
}

// Rust tests auth::Limiter on its own (as does internal/server's TestOneAddressCantLockOutOthers).
// Over HTTP the caller's address comes from X-Forwarded-For, trusted from 127.0.0.1: one
// address over its limit is refused, and the admin can still sign in from another.
func TestOneAddressCantLockOutOthers(t *testing.T) {
	s := newT(t, "SYNC_TRUSTED_PROXIES=127.0.0.1")
	s.user("admin@x.org")
	from := func(ip, email, pw string) int {
		b, _ := json.Marshal(M{"email": email, "password": pw, "app": "churchshow", "device": "Mac"})
		return s.do("POST", "/v1/login", "", strings.NewReader(string(b)), "x-forwarded-for", ip).Code
	}
	for i := range perAddress {
		eq(t, from("1.2.3.4", fmt.Sprintf("victim%d@x.org", i), "nope nope nope"), 401)
	}
	// Over its own limit: refused, and the admin's count doesn't grow.
	for range 20 {
		eq(t, from("1.2.3.4", "admin@x.org", "nope nope nope"), 429)
	}
	eq(t, from("5.6.7.8", "admin@x.org", PW), 200, "the admin can still sign in from elsewhere")
}

func (s *T) publish(admin, version string, b []byte) int {
	s.t.Helper()
	_, hash := s.upload(admin, b)
	private, _, err := server.GenerateKey()
	if err != nil {
		s.t.Fatal(err)
	}
	r := server.NewRelease{App: "churchshow", Platform: "macos-arm64", Version: server.Version(version), Sha256: server.BlobHash(hash), Size: uint64(len(b)), FileName: "build.dmg"}
	if r.Signature, err = server.Sign(private, r.SignedMessage()); err != nil {
		s.t.Fatal(err)
	}
	return s.json("POST", "/v1/admin/releases", admin, r).Code
}

func TestDownloadsCanResume(t *testing.T) {
	s := newT(t)
	s.userAs("admin@x.org", true)
	admin := s.login("admin@x.org", "suite-admin", "Mac")
	build := make([]byte, 5000)
	for i := range build {
		build[i] = byte(i % 251)
	}
	eq(t, s.publish(admin, "0.28.0", build), 201)
	r := s.do("GET", "/v1/releases/churchshow/macos-arm64/0.28.0/download", "", nil, "range", "bytes=4000-")
	eq(t, r.Code, 206)
	eq(t, r.Header.Get("content-disposition"), `attachment; filename="build.dmg"`)
	eq(t, r.Bytes, build[4000:])
}

// Rust calls backup::run and backup::stage_restore while its App runs; here the CLI does both
// while the server runs, then the server restarts.
func TestRestoreNeverBringsBackAReleaseThatWasTakenDown(t *testing.T) {
	s := newT(t)
	s.userAs("admin@x.org", true)
	admin := s.login("admin@x.org", "suite-admin", "Mac")
	eq(t, s.publish(admin, "0.28.0", []byte("broken build")), 201)
	snap := s.backup()
	// 0.28.0 turns out broken: taken down, 0.28.1 published.
	eq(t, s.json("DELETE", "/v1/admin/releases/churchshow/macos-arm64/0.28.0", admin, nil).Code, 204)
	eq(t, s.publish(admin, "0.28.1", []byte("fixed build")), 201)

	s.cli("", "restore", snap)
	// Taken down after staging, before the restart: must stay down too.
	eq(t, s.publish(admin, "0.28.2", []byte("another build")), 201)
	eq(t, s.json("DELETE", "/v1/admin/releases/churchshow/macos-arm64/0.28.2", admin, nil).Code, 204)
	s.restart()
	v := s.json("GET", "/v1/updates/churchshow/macos-arm64?current=0.27.0", "", nil).V
	eq(t, get(v, "latest", "version"), "0.28.1")
	r := s.call("GET", get(v, "latest", "url").(string), "", nil)
	eq(t, r.Code, 200)
	eq(t, string(r.Bytes), "fixed build")
}

func TestAdminsManageAccounts(t *testing.T) {
	s := newT(t)
	s.userAs("boss@x.org", true)
	s.user("worker@x.org")
	admin := s.login("boss@x.org", "churchshow", "Mac")
	worker := s.login("worker@x.org", "churchshow", "Mac")
	boss := s.userID(admin)

	// Only admins.
	eq(t, s.json("GET", "/v1/admin/accounts", worker, nil).Code, 403)
	eq(t, s.json("POST", "/v1/admin/accounts", worker, M{"email": "x@x.org", "name": "X"}).Code, 403)

	// Add one with a made-up password; it works for sign-in and gets its own folder.
	r := s.json("POST", "/v1/admin/accounts", admin, M{"email": " New@X.org ", "name": "Pat"})
	eq(t, r.Code, 201, string(r.Bytes))
	pw := get(r.V, "password").(string)
	eq(t, get(r.V, "user", "email"), "new@x.org")
	eq(t, s.json("POST", "/v1/login", "", M{"email": "new@x.org", "password": pw, "app": "churchshow", "device": "Laptop"}).Code, 200)
	patID := get(r.V, "user", "id").(string)

	// Same email again; bad email; short password.
	eq(t, s.json("POST", "/v1/admin/accounts", admin, M{"email": "new@x.org", "name": "Pat"}).Code, 409)
	eq(t, s.json("POST", "/v1/admin/accounts", admin, M{"email": "nope", "name": "Pat"}).Code, 400)
	eq(t, s.json("POST", "/v1/admin/accounts", admin, M{"email": "a2@x.org", "name": "A", "password": "short"}).Code, 400)

	// The list.
	list := arr(s.json("GET", "/v1/admin/accounts", admin, nil).V)
	var emails []string
	for _, a := range list {
		emails = append(emails, get(a, "email").(string))
	}
	if !slices.Contains(emails, "new@x.org") || !slices.Contains(emails, "worker@x.org") {
		t.Fatal(emails)
	}

	// Reset a password: old one stops working, their devices are signed out.
	r = s.json("POST", "/v1/admin/accounts/"+patID+"/password", admin, M{"password": "a chosen password"})
	eq(t, r.Code, 200, string(r.Bytes))
	eq(t, get(r.V, "password"), nil, "a chosen password isn't echoed back")
	eq(t, s.json("POST", "/v1/login", "", M{"email": "new@x.org", "password": pw, "app": "churchshow", "device": "Laptop"}).Code, 401)

	// Turn off and on; worker's token stops working when turned off.
	var workerID string
	for _, a := range list {
		if get(a, "email") == "worker@x.org" {
			workerID = get(a, "id").(string)
		}
	}
	eq(t, s.json("PATCH", "/v1/admin/accounts/"+workerID, admin, M{"disabled": true}).Code, 200)
	eq(t, s.json("GET", "/v1/me", worker, nil).Code, 401)
	r = s.json("PATCH", "/v1/admin/accounts/"+workerID, admin, M{"disabled": false, "name": "Worker Bee", "admin": true})
	eq(t, r.Code, 200)
	eq(t, get(r.V, "name"), "Worker Bee")
	eq(t, get(r.V, "admin"), true)

	// There's always an admin who can sign in.
	eq(t, s.json("PATCH", "/v1/admin/accounts/"+workerID, admin, M{"admin": false}).Code, 200)
	r = s.json("PATCH", "/v1/admin/accounts/"+boss, admin, M{"disabled": true})
	eq(t, r.Code, 409, string(r.Bytes))
	eq(t, s.json("PATCH", "/v1/admin/accounts/"+boss, admin, M{"admin": false}).Code, 409)
	eq(t, s.json("PATCH", "/v1/admin/accounts/no-such-id", admin, M{"disabled": true}).Code, 404)
}

// putDropped sends a PUT that says it's longer than it is and then closes the connection, as a
// dropped connection does (Rust: a body stream that ends in an error).
func (s *T) putDropped(uri, token string, sent []byte) {
	conn, err := net.Dial("tcp", s.addr)
	if err != nil {
		s.t.Fatal(err)
	}
	fmt.Fprintf(conn, "PUT %s HTTP/1.1\r\nHost: %s\r\nAuthorization: Bearer %s\r\nContent-Length: %d\r\n\r\n", uri, s.addr, token, len(sent)+50_000)
	conn.Write(sent)
	// Half-close (the body ends early), then wait for the server to finish with the request:
	// it answers or hangs up once its handler is done, as the Rust test waits for its call.
	conn.(*net.TCPConn).CloseWrite()
	conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	io.Copy(io.Discard, conn)
	conn.Close()
}

func TestABigFileGoesUpInPiecesAndCarriesOnAfterADroppedConnection(t *testing.T) {
	s := newT(t)
	s.user("a@x.org")
	s.user("b@x.org")
	tok := s.login("a@x.org", "churchshow", "Mac")
	other := s.login("b@x.org", "churchshow", "Mac")
	video := make([]byte, 300_000)
	for n := range video {
		video[n] = byte(n % 251)
	}
	hash := hexSha(video)
	at := func(offset int) string {
		return fmt.Sprintf("/v1/uploads/%s?offset=%d&total=%d", hash, offset, len(video))
	}
	status := func(tok string) any { return s.call("GET", "/v1/uploads/"+hash, tok, nil).V }
	eq(t, status(tok), M{"received": 0, "done": false})

	r := s.call("PUT", at(0), tok, video[:100_000])
	eq(t, r.Code, 200)
	eq(t, r.V, M{"received": 100_000, "done": false})
	// The connection drops partway through the next piece: what arrived is kept.
	s.putDropped(at(100_000), tok, video[100_000:150_000])
	eq(t, get(status(tok), "received"), 150_000)
	// A piece sent from the wrong place is turned down; someone else has their own (empty) upload.
	eq(t, s.call("PUT", at(100_000), tok, make([]byte, 10)).Code, 409)
	eq(t, get(status(other), "received"), 0)

	r = s.call("PUT", at(150_000), tok, video[150_000:])
	eq(t, r.Code, 201, string(r.Bytes))
	eq(t, r.V, M{"received": len(video), "done": true})
	got := s.call("GET", "/v1/blobs/"+hash, tok, nil)
	eq(t, got.Code, 200)
	if string(got.Bytes) != string(video) {
		t.Fatal("the stored file isn't the one sent")
	}
	eq(t, get(status(tok), "done"), true)
	// Having the bytes isn't the same as having uploaded them: b still can't read it.
	eq(t, s.call("GET", "/v1/blobs/"+hash, other, nil).Code, 404)

	// Pieces that don't hash to the name are thrown away.
	wrong := hexSha([]byte("something else"))
	eq(t, s.call("PUT", "/v1/uploads/"+wrong+"?offset=0&total=5", tok, []byte("hello")).Code, 400)
	eq(t, get(s.call("GET", "/v1/uploads/"+wrong, tok, nil).V, "received"), 0)
	// The size limit holds for the whole file, not just a piece.
	eq(t, s.call("PUT", fmt.Sprintf("/v1/uploads/%s?offset=0&total=%d", wrong, 1024*1024+1), tok, []byte("x")).Code, 413)
}

// Windows only takes paths of more than 260 characters from programs that ask for it.
func TestDataFolderWithALongPath(t *testing.T) {
	dir := t.TempDir()
	for len(dir) < 400 {
		dir = filepath.Join(dir, strings.Repeat("long", 12))
	}
	s := startIn(t, dir)
	s.user("pat@x.org")
	pat := s.login("pat@x.org", "present", "PC")
	code, hash := s.upload(pat, []byte("a picture"))
	eq(t, code, 201)
	s.cli("", "backup")
	s.restart()
	if r := s.call("GET", "/v1/blobs/"+hash, pat, nil); string(r.Bytes) != "a picture" {
		t.Fatalf("%d %s", r.Code, r.Bytes)
	}
}
