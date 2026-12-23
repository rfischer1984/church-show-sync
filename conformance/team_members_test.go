package conformance

// Teams and their members over HTTP. The v1 database and the old schema are built with SQL; a
// staged restore uses the `restore` command.

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	tmTeams      = "/v1/teams"
	tmAdminTeams = "/v1/admin/teams"
)

// tmExpect is the Rust Client::expect: the status must match, a 204 has an empty body, and a
// failure carries an "error" string. nil sends `null`, as the Rust test sends Value::Null.
func tmExpect(s *T, method, path, token string, body any, status int) any {
	s.t.Helper()
	r := s.json(method, path, token, body)
	if r.Code != status {
		s.t.Fatalf("%s %s: got %d, want %d: %s", method, path, r.Code, status, r.Bytes)
	}
	if status == 204 {
		if len(r.Bytes) != 0 {
			s.t.Fatalf("%s %s: 204 with a body: %s", method, path, r.Bytes)
		}
		return nil
	}
	if r.V == nil && string(r.Bytes) != "null" {
		s.t.Fatalf("%s %s: not JSON: %s", method, path, r.Bytes)
	}
	if status >= 300 {
		if _, ok := get(r.V, "error").(string); !ok {
			s.t.Fatalf("%s %s: no error string: %s", method, path, r.Bytes)
		}
	}
	return r.V
}

func tmGet(s *T, path, token string, status int) any {
	s.t.Helper()
	return tmExpect(s, "GET", path, token, nil, status)
}

func tmSet(s *T, path, token string, lead bool, status int) {
	s.t.Helper()
	tmExpect(s, "PUT", path, token, M{"lead": lead}, status)
}

func tmRemove(s *T, path, token string, status int) {
	s.t.Helper()
	tmExpect(s, "DELETE", path, token, nil, status)
}

func tmCreate(s *T, path, token, name string) any {
	s.t.Helper()
	return tmExpect(s, "POST", path, token, M{"name": name}, 201)
}

func tmLogin(s *T, email, app string) string {
	s.t.Helper()
	return s.login(email, app, "Test device")
}

func tmSchema(t *testing.T, path string) int {
	t.Helper()
	d, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(10000)")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	var v int
	if err := d.QueryRow("PRAGMA user_version").Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestChurchShowMembershipAndLeadAuthority(t *testing.T) {
	s := newT(t)
	adminID := s.account("admin@example.org", "Admin", true)
	leadID := s.account("lead@example.org", "Lead", false)
	memberID := s.account("member@example.org", "Member", false)
	peerID := s.account("peer@example.org", "Peer", false)
	admin := tmLogin(s, "admin@example.org", "churchshow")
	lead := tmLogin(s, "lead@example.org", "churchshow")
	member := tmLogin(s, "member@example.org", "churchshow")
	otherApp := tmLogin(s, "admin@example.org", "other-app")

	tmGet(s, tmTeams, "", 401)
	tmGet(s, tmTeams, otherApp, 403)
	tmExpect(s, "POST", tmTeams, lead, M{"name": "Worship"}, 403)
	tmExpect(s, "POST", tmTeams, admin, M{"name": "   "}, 400)

	team := tmCreate(s, tmTeams, admin, "  Worship  ")
	teamID := get(team, "id").(string)
	eq(t, team, M{"id": teamID, "name": "Worship", "lead": false})
	roster := tmTeams + "/" + teamID + "/members"
	services := tmTeams + "/" + teamID + "/services"
	candidates := roster + "/candidates"
	leadPath := roster + "/" + leadID
	memberPath := roster + "/" + memberID
	peerPath := roster + "/" + peerID

	youth := tmCreate(s, tmTeams, admin, "Youth")
	youthID := get(youth, "id").(string)
	adminList := tmGet(s, tmTeams, admin, 200)
	personal := tmGet(s, "/v1/spaces", admin, 200)
	eq(t, adminList, M{"teams": []any{}, "admin": true, "user_id": adminID, "epoch": get(personal, "epoch")})
	eq(t, len(arr(get(personal, "spaces"))), 1)
	eq(t, get(personal, "spaces", 0, "kind"), "personal")
	eq(t, tmGet(s, roster, admin, 200), M{"members": []any{}})
	tmGet(s, services, admin, 403)
	tmGet(s, roster, member, 403)

	tmSet(s, leadPath, admin, true, 204)
	tmSet(s, peerPath, admin, true, 204)
	eq(t, get(tmGet(s, tmTeams, lead, 200), "teams"), []any{M{"id": teamID, "name": "Worship", "lead": true}})
	tmGet(s, tmTeams+"/"+youthID+"/members", lead, 403)
	available := tmGet(s, candidates, lead, 200)
	eq(t, available, M{"members": []any{
		M{"id": adminID, "name": "Admin", "lead": false},
		M{"id": memberID, "name": "Member", "lead": false},
	}})
	alias := tmTeams + "/" + teamID + "/candidates"
	eq(t, tmGet(s, alias, lead, 200), available)

	tmSet(s, memberPath, lead, true, 403)
	tmSet(s, peerPath, lead, false, 403)
	tmRemove(s, peerPath, lead, 403)
	tmRemove(s, leadPath, lead, 403)
	tmSet(s, memberPath, lead, false, 204)
	tmSet(s, memberPath, lead, false, 204)
	eq(t, tmGet(s, services, member, 200), M{"services": []any{}})
	eq(t, get(tmGet(s, tmTeams, member, 200), "teams"), []any{team})
	eq(t, get(tmGet(s, roster, member, 200), "members"), []any{
		M{"id": leadID, "name": "Lead", "lead": true},
		M{"id": memberID, "name": "Member", "lead": false},
		M{"id": peerID, "name": "Peer", "lead": true},
	})
	tmGet(s, candidates, member, 403)
	tmRemove(s, peerPath, member, 403)

	tmRemove(s, memberPath, lead, 204)
	tmRemove(s, memberPath, lead, 204)
	eq(t, get(tmGet(s, tmTeams, member, 200), "teams"), []any{})
	tmGet(s, services, member, 403)
	tmGet(s, roster, member, 403)
	tmGet(s, tmTeams+"/missing/members", admin, 404)
	tmSet(s, roster+"/missing", admin, false, 404)
}

func TestAdminPageManagesAllTeamsAndExcludesInactiveCandidates(t *testing.T) {
	s := newT(t)
	s.account("admin@example.org", "Admin", true)
	memberID := s.account("member@example.org", "Member", false)
	disabledID := s.account("disabled@example.org", "Disabled", false)
	admin := tmLogin(s, "admin@example.org", "suite-admin")
	ordinary := tmLogin(s, "member@example.org", "suite-admin")
	churchshow := tmLogin(s, "admin@example.org", "churchshow")
	member := tmLogin(s, "member@example.org", "churchshow")

	page := s.call("GET", "/admin", "", nil)
	eq(t, page.Code, 200)
	eq(t, page.Header.Get("cache-control"), "no-store")
	html := string(page.Bytes)
	if !strings.Contains(html, "Church Show Sync") {
		t.Fatalf("the admin page has neither title")
	}
	for _, text := range []string{"Create Team", "Make Team Lead", "Publish an update", tmAdminTeams} {
		if !strings.Contains(html, text) {
			t.Fatalf("the admin page doesn't contain %q", text)
		}
	}

	tmGet(s, tmTeams, admin, 403)
	tmGet(s, tmAdminTeams, ordinary, 403)
	tmGet(s, tmAdminTeams, churchshow, 403)
	team := tmCreate(s, tmAdminTeams, admin, "Worship")
	teamID := get(team, "id").(string)
	roster := tmAdminTeams + "/" + teamID + "/members"
	candidates := roster + "/candidates"
	memberPath := roster + "/" + memberID
	disabledPath := roster + "/" + disabledID
	eq(t, get(tmGet(s, tmAdminTeams, admin, 200), "teams"), []any{team})
	eq(t, get(tmGet(s, tmTeams, churchshow, 200), "teams"), []any{})

	tmSet(s, memberPath, admin, false, 204)
	tmSet(s, memberPath, admin, true, 204)
	tmSet(s, disabledPath, admin, true, 204)
	tmExpect(s, "PATCH", "/v1/admin/accounts/"+disabledID, admin, M{"disabled": true}, 200)
	tmSet(s, disabledPath, admin, false, 404)
	eq(t, len(arr(get(tmGet(s, candidates, admin, 200), "members"))), 1)
	rows := tmGet(s, roster, admin, 200)
	eq(t, get(rows, "members", 0), M{"id": disabledID, "name": "Disabled", "lead": true, "email": "disabled@example.org", "disabled": true})
	churchshowRoster := tmTeams + "/" + teamID + "/members"
	eq(t, tmGet(s, churchshowRoster, member, 200), M{"members": []any{M{"id": memberID, "name": "Member", "lead": true}}})
	tmRemove(s, churchshowRoster+"/"+disabledID, member, 403)
	tmRemove(s, disabledPath, admin, 204)
	available := tmGet(s, candidates, admin, 200)
	eq(t, len(arr(get(available, "members"))), 1)
	eq(t, get(available, "members", 0, "email"), "admin@example.org")

	tmSet(s, memberPath, admin, false, 204)
	eq(t, get(tmGet(s, tmTeams, member, 200), "teams", 0, "lead"), false)
	tmRemove(s, memberPath, admin, 204)
	eq(t, get(tmGet(s, roster, admin, 200), "members"), []any{})
}

func TestUpgradeKeepsExistingAccountsSessionsAndPersonalSpaces(t *testing.T) {
	dir := t.TempDir()
	data := filepath.Join(dir, "data")
	if err := os.Mkdir(data, 0o755); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(data, "sync.sqlite")
	{
		// The v1 tables and rows used by this request sequence.
		v1, err := sql.Open("sqlite", "file:"+dbPath)
		if err != nil {
			t.Fatal(err)
		}
		v1.SetMaxOpenConns(1)
		for _, q := range []string{
			`CREATE TABLE meta(id INTEGER PRIMARY KEY CHECK(id = 1), seq INTEGER NOT NULL, epoch TEXT NOT NULL)`,
			`CREATE TABLE users(id TEXT PRIMARY KEY, email TEXT NOT NULL UNIQUE COLLATE NOCASE, name TEXT NOT NULL,
				password TEXT NOT NULL, admin INTEGER NOT NULL DEFAULT 0, disabled INTEGER NOT NULL DEFAULT 0, created INTEGER NOT NULL)`,
			`CREATE TABLE devices(id TEXT PRIMARY KEY, user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
				app TEXT NOT NULL, name TEXT NOT NULL, token_hash TEXT NOT NULL UNIQUE, created INTEGER NOT NULL, last_seen INTEGER NOT NULL)`,
			`CREATE TABLE spaces(id TEXT PRIMARY KEY, name TEXT NOT NULL, kind TEXT NOT NULL CHECK(kind IN ('personal','shared')),
				owner_id TEXT NOT NULL REFERENCES users(id), created INTEGER NOT NULL)`,
			`CREATE TABLE members(space_id TEXT NOT NULL REFERENCES spaces(id) ON DELETE CASCADE,
				user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE, role TEXT NOT NULL CHECK(role IN ('owner','editor','viewer')),
				PRIMARY KEY(space_id, user_id))`,
			`CREATE TABLE records(
				app TEXT NOT NULL, space_id TEXT NOT NULL REFERENCES spaces(id), id TEXT NOT NULL,
				kind TEXT NOT NULL, rev INTEGER NOT NULL, seq INTEGER NOT NULL UNIQUE,
				deleted INTEGER NOT NULL DEFAULT 0, name TEXT NOT NULL DEFAULT '',
				body TEXT, blob TEXT, refs TEXT NOT NULL DEFAULT '[]',
				modified_by TEXT NOT NULL, modified_device TEXT NOT NULL, modified_at INTEGER NOT NULL,
				PRIMARY KEY(app, space_id, id),
				CHECK((deleted = 1 AND body IS NULL AND blob IS NULL AND refs = '[]')
				   OR (deleted = 0 AND ((body IS NULL) <> (blob IS NULL)))))`,
			`CREATE TABLE blobs(hash TEXT PRIMARY KEY, size INTEGER NOT NULL, created INTEGER NOT NULL)`,
			`INSERT INTO meta VALUES(1, 7, 'original-epoch')`,
			`INSERT INTO users VALUES('original-user', 'original@example.org', 'Original User', '', 1, 0, 0)`,
			`INSERT INTO spaces VALUES('original-library', 'Personal', 'personal', 'original-user', 0)`,
			`INSERT INTO members VALUES('original-library', 'original-user', 'owner')`,
			`INSERT INTO records VALUES('churchshow', 'original-library', 'original-song', 'song', 1, 7, 0,
				'Original song', '{}', NULL, '[]', 'Original User', 'Original Computer', 0)`,
			`PRAGMA user_version = 1`,
		} {
			if _, err := v1.Exec(q); err != nil {
				t.Fatalf("%v\n%s", err, q)
			}
		}
		// auth::token_hash is the hex SHA-256 of the token.
		if _, err := v1.Exec("INSERT INTO devices VALUES('original-device', 'original-user', 'churchshow', 'Original Computer', ?, 0, 0)",
			hexSha([]byte("original-token"))); err != nil {
			t.Fatal(err)
		}
		v1.Close()
	}
	// Rust calls backup::stage_restore(config(restore), db_path) directly: the `restore`
	// command run against the other folder does the same.
	restore := t.TempDir()
	(&T{t: t, dir: restore}).cli("", "restore", dbPath)
	eq(t, tmSchema(t, dbPath), 1)
	c := startIn(t, dir)
	token := "original-token"
	eq(t, tmGet(c, tmTeams, token, 200), M{"user_id": "original-user", "teams": []any{}, "admin": true, "epoch": "original-epoch"})
	eq(t, tmGet(c, "/v1/spaces", token, 200), M{
		"epoch": "original-epoch",
		"spaces": []any{M{"id": "original-library", "name": "Personal", "kind": "personal", "role": "owner",
			"owner": M{"id": "original-user", "name": "Original User"}}},
	})
	changes := "/v1/changes?space=original-library&since=0"
	oldChanges := tmGet(c, changes, token, 200)
	eq(t, get(oldChanges, "upto"), 7)
	eq(t, get(oldChanges, "changes", 0, "id"), "original-song")
	eq(t, get(oldChanges, "changes", 0, "body"), M{})

	// Rust: App::start(config(restore)), which puts the staged restore in place.
	restored := startIn(t, restore)
	restoredChanges := tmGet(restored, changes, token, 200)
	eq(t, get(restoredChanges, "changes"), get(oldChanges, "changes"))
	if tmEqJSON(get(restoredChanges, "epoch"), get(oldChanges, "epoch")) {
		t.Fatal("the restored copy must have a new epoch")
	}

	team := tmCreate(c, tmTeams, token, "Worship")
	teamID := get(team, "id").(string)
	tmSet(c, tmTeams+"/"+teamID+"/members/original-user", token, true, 204)
	c.restart()
	eq(t, get(tmGet(c, tmTeams, token, 200), "teams"), []any{M{"id": teamID, "name": "Worship", "lead": true}})
	eq(t, tmSchema(t, dbPath), 7)
}

// The Rust test reads /v1/planner/teams/{team}/media-folders, a Planner route the Go server
// doesn't have. That route lists planner_team_media_folders (ORDER BY name, id) with the body
// parsed from JSON, so the same rows are checked in the database instead.
func TestUpgradePreservesRegisteredMediaInItsShelf(t *testing.T) {
	s := newT(t)
	owner := s.account("owner@example.org", "Owner", true)
	token := tmLogin(s, "owner@example.org", "churchshow")
	team := tmCreate(s, tmTeams, token, "Worship")
	teamID := get(team, "id").(string)
	tmSet(s, tmTeams+"/"+teamID+"/members/"+owner, token, true, 204)
	s.stop()

	dbPath := filepath.Join(s.dir, "data", "sync.sqlite")
	{
		previous := s.db()
		for _, q := range []string{
			"DROP TABLE shared_folders",
			"DROP TABLE share_spaces",
			"DROP TABLE planner_team_media_folders",
			"ALTER TABLE planner_computers DROP COLUMN main_lane",
			"PRAGMA user_version = 4",
		} {
			if _, err := previous.Exec(q); err != nil {
				t.Fatalf("%v\n%s", err, q)
			}
		}
		for _, f := range [][2]string{{strings.Repeat("a", 64), "image.png"}, {strings.Repeat("b", 64), "music.MP3"}} {
			if _, err := previous.Exec("INSERT INTO blobs(hash, size, created) VALUES(?, 1, 0)", f[0]); err != nil {
				t.Fatal(err)
			}
			if _, err := previous.Exec("INSERT INTO planner_team_assets(team_id, hash, name) VALUES(?, ?, ?)", teamID, f[0], f[1]); err != nil {
				t.Fatal(err)
			}
		}
		previous.Close()
	}
	s.start()

	d := s.db()
	rows, err := d.Query("SELECT id, rev, body FROM planner_team_media_folders WHERE team_id = ? ORDER BY name, id", teamID)
	if err != nil {
		t.Fatal(err)
	}
	var folders []any
	for rows.Next() {
		var id, body string
		var rev int64
		if err := rows.Scan(&id, &rev, &body); err != nil {
			t.Fatal(err)
		}
		var b any
		if err := json.Unmarshal([]byte(body), &b); err != nil {
			t.Fatal(err)
		}
		folders = append(folders, M{"id": id, "rev": rev, "body": b})
	}
	rows.Close()
	d.Close()
	a, b := strings.Repeat("a", 64), strings.Repeat("b", 64)
	eq(t, folders, []any{
		M{"id": "audio", "rev": 1, "body": M{"name": "Audio", "items": []any{b}, "files": M{b: "music.MP3"}}},
		M{"id": "media", "rev": 1, "body": M{"name": "Media", "items": []any{a}, "files": M{a: "image.png"}}},
	})
	eq(t, tmSchema(t, dbPath), 7)
}

func tmEqJSON(a, b any) bool {
	ab, _ := json.Marshal(a)
	bb, _ := json.Marshal(b)
	return string(ab) == string(bb)
}
