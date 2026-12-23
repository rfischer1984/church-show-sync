package conformance

// Team Library services over HTTP: saving, merging, versions, comments, files and permissions.
// Where a test changes rows directly, it runs SQL against sync.sqlite.

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

// tsUser is one sandbox account and its churchshow session.
type tsUser struct {
	id    string
	token string
}

type tsSandbox struct {
	*T
	t *testing.T
}

func tsNew(t *testing.T) *tsSandbox {
	return &tsSandbox{newT(t), t}
}

// tsID is a random UUID v4, like the Rust Id::new().
func tsID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// tsClone deep-copies decoded JSON (Rust's Value::clone).
func tsClone(v any) any {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	var out any
	if err := json.Unmarshal(b, &out); err != nil {
		panic(err)
	}
	return out
}

func (s *tsSandbox) sandboxLogin(email, app string) string {
	s.t.Helper()
	return s.login(email, app, "Sandbox")
}

func (s *tsSandbox) user(name string, admin bool) tsUser {
	s.t.Helper()
	email := strings.ToLower(name) + "@sandbox.test"
	id := s.account(email, name, admin)
	return tsUser{id, s.sandboxLogin(email, "churchshow")}
}

// request sends body as JSON (nil sends `null`, like Value::Null), checks the status and
// returns the decoded answer (nil when empty).
func (s *tsSandbox) request(method, path, token string, body any, want int) any {
	s.t.Helper()
	r := s.json(method, path, token, body)
	if r.Code != want {
		s.t.Fatalf("%s %s: got %d, want %d: %s", method, path, r.Code, want, r.Bytes)
	}
	if len(r.Bytes) == 0 {
		return nil
	}
	if r.V == nil && string(r.Bytes) != "null" {
		s.t.Fatalf("%s %s: answer isn't JSON: %s", method, path, r.Bytes)
	}
	return r.V
}

func (s *tsSandbox) send(method, path string, u tsUser, body any, want int) any {
	s.t.Helper()
	return s.request(method, path, u.token, body, want)
}

func (s *tsSandbox) team(admin tsUser, name string) string {
	s.t.Helper()
	r := s.send("POST", "/v1/teams", admin, M{"name": name}, 201)
	return "/v1/teams/" + get(r, "id").(string)
}

func (s *tsSandbox) member(team string, admin, u tsUser, lead bool) {
	s.t.Helper()
	s.send("PUT", team+"/members/"+u.id, admin, M{"lead": lead}, 204)
}

func tsRefs(body any) []any {
	refs := []any{}
	for k := range get(body, "files").(map[string]any) {
		refs = append(refs, k)
	}
	return refs
}

func (s *tsSandbox) create(team string, owner tsUser, id, op string, body any) any {
	s.t.Helper()
	return s.send("POST", team+"/services", owner, M{"id": id, "operation_id": op, "body": body, "refs": tsRefs(body)}, 201)
}

func (s *tsSandbox) put(u tsUser, b []byte) string {
	s.t.Helper()
	code, h := s.upload(u.token, b)
	if code != 201 {
		s.t.Fatalf("upload: %d", code)
	}
	return h
}

func tsBody(items []any) M {
	return M{"list": M{"name": "Sunday", "date": "2026-12-06", "items": items}, "files": M{}}
}

func tsMedia(hash, id string) M {
	return M{"team_item_id": id, "src": "media:blob:" + hash, "name": "Video"}
}

func tsWrite(op string, base int64, body any) M {
	return M{"operation_id": op, "base_revision": base, "body": body, "refs": tsRefs(body)}
}

func tsItem(id, name string) M {
	return M{"team_item_id": id, "src": "countdown:", "name": name}
}

// tsSet sets v[path...] = val in decoded JSON (maps and slices), like Rust's v["a"][0] = x.
func tsSet(v any, val any, path ...any) {
	parent := get(v, path[:len(path)-1]...)
	switch k := path[len(path)-1].(type) {
	case string:
		parent.(map[string]any)[k] = val
	case int:
		parent.([]any)[k] = val
	}
}

func TestRolesAdminAuditAndAppIsolation(t *testing.T) {
	s := tsNew(t)
	admin := s.user("Admin", true)
	owner := s.user("Owner", false)
	lead := s.user("Lead", false)
	outsider := s.user("Outsider", false)
	otherApp := s.sandboxLogin("owner@sandbox.test", "another-app")
	source := s.team(admin, "Source")
	other := s.team(admin, "Other")
	s.member(source, admin, owner, false)
	s.member(source, admin, lead, true)
	s.member(other, admin, outsider, false)
	id, op := tsID(), tsID()
	body := tsBody([]any{})
	created := s.create(source, owner, id, op, body)
	eq(t, get(created, "revision"), 1)
	eq(t, get(created, "owner_name"), "Owner")
	eq(t, get(created, "editors"), []any{"Owner"})
	eq(t, s.create(source, owner, id, op, body), created)
	path := source + "/services/" + id
	grants := path + "/permissions"
	transfer := path + "/owner"
	activity := path + "/activity"

	s.request("GET", path, "", nil, 401)
	s.request("GET", path, otherApp, nil, 403)
	s.request("PUT", path, otherApp, tsWrite(tsID(), 1, body), 403)
	s.send("GET", path, outsider, nil, 403)
	s.send("GET", other+"/services/"+id, outsider, nil, 404)
	s.send("GET", path, admin, nil, 403)
	s.send("PUT", path, admin, tsWrite(tsID(), 1, body), 403)
	s.send("GET", source+"/services", admin, nil, 403)
	discovery := "/v1/admin/team-services"
	adminOtherApp := s.sandboxLogin("admin@sandbox.test", "another-app")
	s.request("GET", discovery, adminOtherApp, nil, 403)
	s.send("GET", discovery, lead, nil, 403)
	summary := s.send("GET", discovery, admin, nil, 200)
	eq(t, summary, M{"services": []any{M{
		"id": id, "name": "Sunday", "date": "2026-12-06", "team_id": strings.TrimPrefix(source, "/v1/teams/"),
		"team_name": "Source", "owner_id": owner.id, "owner_name": "Owner",
	}}})
	eq(t, get(s.send("GET", path, lead, nil, 200), "permission"), "view")
	s.send("PUT", path, lead, tsWrite(tsID(), 1, body), 403)
	s.send("DELETE", path, lead, nil, 403)
	s.send("PUT", grants, lead, M{"user_id": lead.id, "permission": "edit"}, 403)
	s.send("POST", transfer, lead, M{"user_id": lead.id}, 403)
	s.send("PUT", grants, owner, M{"user_id": outsider.id, "permission": "edit"}, 400)
	s.send("PUT", grants, admin, M{"user_id": admin.id, "permission": "edit"}, 400)

	eq(t, get(s.send("GET", grants, admin, nil, 200), "owner_id"), owner.id)
	s.member(source, admin, admin, false)
	eq(t, get(s.send("GET", path, admin, nil, 200), "permission"), "view")
	s.send("PUT", grants, admin, M{"user_id": admin.id, "permission": "edit"}, 204)
	eq(t, get(s.send("PUT", path, admin, tsWrite(tsID(), 1, body), 200), "revision"), 2)
	viewing := s.send("GET", source+"/services", lead, nil, 200)
	eq(t, get(viewing, "services", 0, "permission"), "view")
	eq(t, get(viewing, "services", 0, "editors"), []any{"Owner", "Admin"})
	s.send("DELETE", source+"/members/"+admin.id, admin, nil, 204)
	s.send("POST", transfer, admin, M{"user_id": lead.id}, 204)
	eq(t, get(s.send("GET", path, lead, nil, 200), "permission"), "owner")
	eq(t, get(s.send("GET", path, owner, nil, 200), "permission"), "view")
	viewing = s.send("GET", path, owner, nil, 200)
	eq(t, get(viewing, "editors"), []any{"Lead"})
	log := s.send("GET", activity, owner, nil, 200)
	eq(t, get(log, "events", 0, "display_name"), "Admin")
	if a, _ := get(log, "events", 0, "action").(string); !strings.Contains(a, "Lead") {
		t.Fatalf("events[0].action %q doesn't name Lead", a)
	}
	eq(t, get(log, "events", 1, "display_name"), "Admin")
	if a, _ := get(log, "events", 1, "action").(string); !strings.Contains(a, "Can edit") {
		t.Fatalf("events[1].action %q doesn't say Can edit", a)
	}

	s.member(source, admin, admin, false)
	eq(t, get(s.send("GET", path, admin, nil, 200), "permission"), "view")
	s.send("DELETE", path, lead, nil, 204)
	eq(t, get(s.send("GET", source+"/services", owner, nil, 200), "services"), []any{})
}

// Rust sets created_at with an UPDATE through the app's database; here the same UPDATE runs
// against sync.sqlite.
func TestCommentsAreThreadedAndReadPositionsArePerPerson(t *testing.T) {
	s := tsNew(t)
	admin := s.user("Admin", true)
	owner := s.user("Owner", false)
	reader := s.user("Reader", false)
	team := s.team(admin, "Worship")
	s.member(team, admin, owner, false)
	s.member(team, admin, reader, false)
	id := tsID()
	section := M{"name": "Worship", "src": "section:Worship", "sid": "sec",
		"lanes": []any{M{"screen": "lobby", "items": []any{tsItem("lane-item", "Countdown")}}}}
	s.create(team, owner, id, tsID(), tsBody([]any{section}))
	path := team + "/services/" + id
	comments := path + "/comments"
	read := comments + "/read"
	first, second, third := tsID(), tsID(), tsID()
	message := M{"id": first, "item_id": "lane-item", "section_id": "sec", "text": "Use ten minutes."}
	s.send("POST", comments, reader, message, 403)
	s.send("POST", comments, owner, M{"id": tsID(), "item_id": "missing", "text": "Missing"}, 400)
	posted := s.send("POST", comments, owner, message, 201)
	eq(t, s.send("POST", comments, owner, message, 201), posted)
	eq(t, get(s.send("GET", comments, reader, nil, 200), "unread"), 1)
	eq(t, get(s.send("GET", comments, owner, nil, 200), "unread"), 0)

	s.send("PUT", path+"/permissions", owner, M{"user_id": reader.id, "permission": "comment"}, 204)
	reply := s.send("POST", comments, reader, M{"id": second, "parent_id": first, "text": "Will do."}, 201)
	eq(t, get(reply, "parent_id"), first)
	eq(t, get(reply, "section_id"), "sec")
	eq(t, get(reply, "item_id"), "lane-item")
	s.send("PUT", path, reader, tsWrite(tsID(), 1, tsBody([]any{})), 403)
	later := s.send("POST", comments, owner, M{"id": third, "text": "Also check the lobby."}, 201)
	firstCursor := num(get(posted, "cursor"))
	lastCursor := num(get(later, "cursor"))
	if !(firstCursor < num(get(reply, "cursor"))) || !(num(get(reply, "cursor")) < lastCursor) {
		t.Fatalf("cursors out of order: %d %d %d", firstCursor, num(get(reply, "cursor")), lastCursor)
	}

	// Force identical wall-clock seconds so this stays deterministic around clock ticks.
	sec := num(get(posted, "created_at"))
	s.exec("UPDATE team_service_comments SET created_at = ?1 WHERE service_id = ?2", sec, id)
	snapshot := s.send("GET", comments, reader, nil, 200)
	eq(t, get(snapshot, "comments", 2, "created_at"), get(snapshot, "comments", 0, "created_at"))
	eq(t, get(snapshot, "comments", 2, "cursor"), lastCursor)
	s.send("POST", read, reader, M{"through": lastCursor + 1}, 400)
	s.send("POST", read, reader, M{"through": firstCursor}, 204)
	eq(t, get(s.send("GET", comments, reader, nil, 200), "unread"), 1)
	s.send("POST", read, reader, M{"through": third}, 204)
	s.send("POST", read, reader, M{"through": firstCursor}, 204)
	eq(t, get(s.send("GET", comments, reader, nil, 200), "unread"), 0)
	eq(t, get(s.send("GET", comments, owner, nil, 200), "unread"), 1)
}

func TestConcurrentSavesMergeMainLaneAndMetadataAndRestore(t *testing.T) {
	s := tsNew(t)
	admin := s.user("Admin", true)
	owner := s.user("Owner", false)
	editor := s.user("Editor", false)
	team := s.team(admin, "Worship")
	s.member(team, admin, owner, false)
	s.member(team, admin, editor, false)
	id := tsID()
	section := M{"name": "Worship", "src": "section:Worship", "sid": "w",
		// A lane saved by Church Show 0.47 (only a lane id) and one saved before (a screen and its name).
		"lanes": []any{
			M{"lane": "lane:front", "items": []any{tsItem("lane-a", "A"), tsItem("lane-b", "B")}},
			M{"screen": "office-lobby", "screen_name": "Lobby", "mode": "blank"},
		}}
	original := tsClone(tsBody([]any{section, tsItem("main-a", "A"), tsItem("main-b", "B"), tsItem("shared", "Shared")}))
	s.create(team, owner, id, tsID(), original)
	path := team + "/services/" + id
	s.send("PUT", path+"/permissions", owner, M{"user_id": editor.id, "permission": "edit"}, 204)

	earlier := tsClone(original)
	tsSet(earlier, "Evening", "list", "name")
	tsSet(earlier, "Main A earlier", "list", "items", 1, "name")
	tsSet(earlier, "Lane A earlier", "list", "items", 0, "lanes", 0, "items", 0, "name")
	tsSet(earlier, "Shared earlier", "list", "items", 3, "name")
	s.send("PUT", path, owner, tsWrite(tsID(), 1, earlier), 200)

	later := tsClone(original)
	tsSet(later, "18:00", "list", "time")
	tsSet(later, "Lane B later", "list", "items", 0, "lanes", 0, "items", 1, "name")
	tsSet(later, "Shared later", "list", "items", 3, "name")
	items := arr(get(later, "list", "items"))
	moved := items[2]
	tsSet(later, append(append([]any{}, items[:2]...), items[3:]...), "list", "items")
	laneItems := arr(get(later, "list", "items", 0, "lanes", 0, "items"))
	tsSet(later, append(laneItems, moved), "list", "items", 0, "lanes", 0, "items")
	op := tsID()
	merged := s.send("PUT", path, editor, tsWrite(op, 1, later), 200)
	eq(t, get(merged, "revision"), 3)
	eq(t, get(merged, "updated_by"), "Editor")
	eq(t, get(merged, "body", "list", "name"), "Evening")
	eq(t, get(merged, "body", "list", "time"), "18:00")
	mi := get(merged, "body", "list", "items")
	eq(t, get(mi, 1, "name"), "Main A earlier")
	eq(t, get(mi, 2, "name"), "Shared later")
	eq(t, len(arr(mi)), 3)
	lane := get(mi, 0, "lanes", 0, "items")
	eq(t, get(lane, 0, "name"), "Lane A earlier")
	eq(t, get(lane, 1, "name"), "Lane B later")
	eq(t, get(lane, 2, "team_item_id"), "main-b")
	eq(t, get(mi, 0, "lanes", 0, "lane"), "lane:front")
	eq(t, get(mi, 0, "lanes", 1, "screen_name"), "Lobby", "a lane saved before 0.47 is kept as it is")
	eq(t, s.send("PUT", path, editor, tsWrite(op, 1, later), 200), merged)
	s.send("PUT", path, editor, tsWrite(op, 1, earlier), 409)
	s.send("PUT", path, editor, tsWrite(tsID(), 500, earlier), 409)

	request := M{"operation_id": tsID()}
	restore := path + "/versions/1/restore"
	restored := s.send("POST", restore, editor, request, 200)
	eq(t, get(restored, "revision"), 4)
	eq(t, get(restored, "body"), original)
	eq(t, s.send("POST", restore, editor, request, 200), restored)
	versions := s.send("GET", path+"/versions", owner, nil, 200)
	eq(t, len(arr(get(versions, "versions"))), 4)
	eq(t, get(versions, "versions", 3, "revision"), 1)
}

func TestPrivateGrantsDoNotFollowAppsMembershipsOrPersonalSync(t *testing.T) {
	s := tsNew(t)
	admin := s.user("Admin", true)
	owner := s.user("Owner", false)
	reader := s.user("Reader", false)
	destinationReader := s.user("Destination", false)
	wrongApp := s.sandboxLogin("reader@sandbox.test", "another-app")
	source := s.team(admin, "Source")
	destination := s.team(admin, "Destination")
	s.member(source, admin, owner, false)
	s.member(source, admin, reader, false)
	s.member(destination, admin, destinationReader, false)
	s.member(destination, admin, reader, false)

	hash := s.put(owner, []byte("the service's video"))
	blob := "/v1/blobs/" + hash
	s.send("HEAD", blob, reader, nil, 404)
	movie := tsBody([]any{tsMedia(hash, "video")})
	movie["files"].(M)[hash] = M{"name": "video.mp4"}
	uploadReq := M{"id": tsID(), "operation_id": tsID(), "body": movie, "refs": []any{hash}}
	s.send("POST", destination+"/services", destinationReader, uploadReq, 400)
	id := tsID()
	s.create(source, owner, id, tsID(), movie)
	old := source + "/services/" + id
	newPath := destination + "/services/" + id
	s.send("HEAD", blob, reader, nil, 200)
	r := s.call("GET", blob, reader.token, nil)
	eq(t, r.Code, 200)
	eq(t, string(r.Bytes), "the service's video")
	s.request("HEAD", blob, wrongApp, nil, 404)
	s.send("HEAD", blob, admin, nil, 404)
	s.send("HEAD", blob, destinationReader, nil, 404)

	spaces := s.send("GET", "/v1/spaces", reader, nil, 200)
	space := get(spaces, "spaces", 0, "id")
	result := s.send("POST", "/v1/push", reader, M{"ops": []any{M{"op_id": "private-op",
		"id": "private-record", "space": space, "kind": "song", "name": "Private", "base_rev": 0,
		"body": M{"title": "Private"}, "refs": []any{hash}}}}, 200)
	if get(result, "results", 0, "status") == "ok" {
		t.Fatal("a personal push that refs a team-only blob was accepted")
	}

	moves := old + "/move"
	destID := strings.TrimPrefix(destination, "/v1/teams/")
	s.send("POST", moves, owner, M{"team_id": destID}, 403)
	s.send("GET", old, reader, nil, 200)
	s.send("PUT", old+"/permissions", owner, M{"user_id": reader.id, "permission": "edit"}, 204)
	s.member(destination, admin, owner, false)
	s.send("POST", moves, reader, M{"team_id": destID}, 403)
	eq(t, get(s.send("POST", moves, owner, M{"team_id": destID}, 200), "team_id"), destID)
	s.send("GET", old, reader, nil, 404)
	eq(t, get(s.send("GET", newPath, reader, nil, 200), "permission"), "view")
	s.send("HEAD", blob, destinationReader, nil, 200)
	s.send("DELETE", destination+"/members/"+reader.id, admin, nil, 204)
	s.send("HEAD", blob, reader, nil, 404)

	s.send("PUT", newPath, owner, tsWrite(tsID(), 1, tsBody([]any{})), 200)
	s.send("HEAD", blob, destinationReader, nil, 200) // A retained version still needs it.
	s.send("POST", destination+"/services", destinationReader, uploadReq, 201)
}

// Rust ages the saved versions with an UPDATE through the app's database; here the same UPDATE
// runs against sync.sqlite.
func TestVersionRetentionKeepsRecentSavesAndTheLatestOlderSavePerWeek(t *testing.T) {
	s := tsNew(t)
	admin := s.user("Admin", true)
	owner := s.user("Owner", false)
	reader := s.user("Reader", false)
	team := s.team(admin, "Worship")
	s.member(team, admin, owner, false)
	s.member(team, admin, reader, false)
	id := tsID()
	path := team + "/services/" + id

	var assets []string
	for revision := int64(1); revision <= 6; revision++ {
		hash := s.put(owner, fmt.Appendf(nil, "version %d media", revision))
		movie := tsBody([]any{tsMedia(hash, "video")})
		movie["files"].(M)[hash] = M{"name": "video.mp4"}
		assets = append(assets, hash)
		if revision == 1 {
			s.create(team, owner, id, tsID(), movie)
		} else {
			s.send("PUT", path, owner, tsWrite(tsID(), revision-1, movie), 200)
		}
	}

	// Age the fixtures without making the public API accept client-supplied save times.
	const day = int64(86_400)
	now := time.Now().Unix()
	monday := ((now-120*day-4*day)/(7*day))*(7*day) + 4*day
	ages := []int64{now - 366*day, monday + day, monday + 2*day, monday + 7*day, now - 30*day}
	for i, ts := range ages {
		s.exec("UPDATE team_service_versions SET updated_at = ?3 WHERE service_id = ?1 AND revision = ?2", id, i+1, ts)
	}

	// Asset authority respects the retention window even before maintenance runs.
	for index, hash := range assets {
		want := 200
		if index < 2 {
			want = 404
		}
		s.send("HEAD", "/v1/blobs/"+hash, reader, nil, want)
	}
	versions := s.send("GET", path+"/versions", reader, nil, 200)
	var retained []int64
	for _, v := range arr(get(versions, "versions")) {
		retained = append(retained, num(get(v, "revision")))
	}
	eq(t, retained, []int64{6, 5, 4, 3})
	s.send("POST", path+"/versions/2/restore", owner, M{"operation_id": tsID()}, 404)
	restored := s.send("POST", path+"/versions/3/restore", owner, M{"operation_id": tsID()}, 200)
	eq(t, get(restored, "revision"), 7)
	eq(t, get(restored, "refs"), []any{assets[2]})
}

func TestPortablePresentationDependenciesAreValidatedAndPreservedByMerge(t *testing.T) {
	s := tsNew(t)
	admin := s.user("Admin", true)
	owner := s.user("Owner", false)
	team := s.team(admin, "Worship")
	s.member(team, admin, owner, false)
	id := tsID()
	path := team + "/services/" + id
	original := tsClone(tsBody([]any{tsItem("countdown", "Countdown")}))
	s.create(team, owner, id, tsID(), original)

	image := s.put(owner, []byte("presentation image"))
	doc := M{
		"format": "bcog", "version": 1, "id": "portable-doc", "name": "Presentation", "size": M{"w": 1920, "h": 1080},
		"background": M{"type": "image", "path": "blob:" + image}, "slides": []any{},
	}
	docBytes, _ := json.Marshal(doc)
	presentation := s.put(owner, docBytes)
	changed := tsClone(tsBody([]any{tsItem("countdown", "Countdown"), M{
		"team_item_id": "linked", "src": "file:blob:" + presentation, "name": "Linked",
	}}))
	tsSet(changed, M{"name": "presentation.bcog"}, "files", presentation)
	s.send("PUT", path, owner, tsWrite(tsID(), 1, changed), 400)
	tsSet(changed, M{"name": "image.png"}, "files", image)
	saved := s.send("PUT", path, owner, tsWrite(tsID(), 1, changed), 200)
	eq(t, get(saved, "revision"), 2)

	stale := tsClone(original)
	tsSet(stale, "Evening", "list", "name")
	merged := s.send("PUT", path, owner, tsWrite(tsID(), 1, stale), 200)
	eq(t, get(merged, "body", "files"), get(changed, "files"))
	eq(t, get(merged, "body", "list", "items", 1, "team_item_id"), "linked")
	eq(t, get(merged, "body", "list", "name"), "Evening")

	local := tsClone(changed)
	tsSet(local, "file:/private/file.bcog", "list", "items", 1, "src")
	s.send("PUT", path, owner, tsWrite(tsID(), 3, local), 400)
	large := tsClone(stale)
	tsSet(large, strings.Repeat("N", 70_000), "list", "items", 0, "name")
	s.send("PUT", path, owner, tsWrite(tsID(), 3, large), 200)
}

func TestDisjointItemReordersSurviveConcurrentSaves(t *testing.T) {
	s := tsNew(t)
	admin := s.user("Admin", true)
	owner := s.user("Owner", false)
	team := s.team(admin, "Worship")
	s.member(team, admin, owner, false)
	id := tsID()
	path := team + "/services/" + id
	original := tsClone(tsBody([]any{tsItem("a", "A"), tsItem("b", "B"), tsItem("c", "C"), tsItem("d", "D")}))
	s.create(team, owner, id, tsID(), original)
	earlier := tsClone(original)
	ei := arr(get(earlier, "list", "items"))
	ei[0], ei[1] = ei[1], ei[0]
	s.send("PUT", path, owner, tsWrite(tsID(), 1, earlier), 200)
	later := original
	li := arr(get(later, "list", "items"))
	li[2], li[3] = li[3], li[2]
	merged := s.send("PUT", path, owner, tsWrite(tsID(), 1, later), 200)
	var order []string
	for _, it := range arr(get(merged, "body", "list", "items")) {
		order = append(order, get(it, "team_item_id").(string))
	}
	eq(t, order, []string{"b", "a", "d", "c"})
}

func TestSavesRequireARealCalendarDateAndACanonicalOptionalClock(t *testing.T) {
	s := tsNew(t)
	admin := s.user("Admin", true)
	owner := s.user("Owner", false)
	team := s.team(admin, "Worship")
	s.member(team, admin, owner, false)
	id := tsID()

	incoming := tsClone(tsBody([]any{}))
	tsSet(incoming, "1900-02-29", "list", "date")
	s.send("POST", team+"/services", owner, M{"id": id, "operation_id": tsID(), "body": incoming, "refs": []any{}}, 400)
	tsSet(incoming, "2000-02-29", "list", "date")
	tsSet(incoming, "00:00", "list", "time")
	s.create(team, owner, id, tsID(), incoming)
	path := team + "/services/" + id

	for _, date := range []string{"2026-2-01", "2026-02-30", "2026-04-31", "2026-13-01", "2026-01-00", "tomorrow"} {
		tsSet(incoming, date, "list", "date")
		s.send("PUT", path, owner, tsWrite(tsID(), 1, incoming), 400)
	}
	tsSet(incoming, "2028-02-29", "list", "date")
	for _, tm := range []any{"24:00", "12:60", "9:30", "7 PM", 930} {
		tsSet(incoming, tm, "list", "time")
		s.send("PUT", path, owner, tsWrite(tsID(), 1, incoming), 400)
	}
	tsSet(incoming, "23:59", "list", "time")
	saved := s.send("PUT", path, owner, tsWrite(tsID(), 1, incoming), 200)
	eq(t, get(saved, "revision"), 2)
	tsSet(incoming, nil, "list", "time")
	s.send("PUT", path, owner, tsWrite(tsID(), 2, incoming), 200)
}

// Rust calls db::spaces::create_shared and set_member; here the same rows (space, owner
// membership, viewer membership) are written to sync.sqlite directly.
func TestLegacyBlobReadDoesNotSkipTheUploadNeededForTeamAttachment(t *testing.T) {
	s := tsNew(t)
	admin := s.user("Admin", true)
	uploader := s.user("Uploader", false)
	reader := s.user("Reader", false)
	anotherMember := s.user("Member", false)
	otherApp := s.sandboxLogin("reader@sandbox.test", "another-app")
	team := s.team(admin, "Worship")
	s.member(team, admin, reader, false)
	s.member(team, admin, anotherMember, false)

	bytes := []byte("a file in a legacy shared space")
	hash := s.put(uploader, bytes)
	space := tsID()
	s.exec("INSERT INTO spaces(id, name, kind, owner_id, created) VALUES(?1, 'Legacy', 'shared', ?2, ?3)", space, uploader.id, time.Now().Unix())
	s.exec("INSERT INTO members(space_id, user_id, role) VALUES(?1, ?2, 'owner')", space, uploader.id)
	s.exec("INSERT INTO members(space_id, user_id, role) VALUES(?1, ?2, 'viewer') ON CONFLICT(space_id, user_id) DO UPDATE SET role = 'viewer'", space, reader.id)
	saved := s.send("POST", "/v1/push", uploader, M{"ops": []any{M{
		"op_id": "legacy-upload", "id": "legacy-record", "space": space, "kind": "song",
		"name": "Legacy", "base_rev": 0, "body": M{"title": "Legacy"}, "refs": []any{hash},
	}}}, 200)
	eq(t, get(saved, "results", 0, "status"), "ok")

	download := "/v1/blobs/" + hash
	attach := download + "/team-attachment"
	s.send("HEAD", download, reader, nil, 200)
	s.send("HEAD", attach, reader, nil, 404)
	s.send("HEAD", attach, uploader, nil, 200)
	s.request("HEAD", attach, otherApp, nil, 403)
	portable := tsBody([]any{tsMedia(hash, "video")})
	portable["files"].(M)[hash] = M{"name": "video.mp4"}
	id, op := tsID(), tsID()
	s.send("POST", team+"/services", reader, M{"id": id, "operation_id": op, "body": portable, "refs": []any{hash}}, 400)

	eq(t, s.put(reader, bytes), hash)
	s.send("HEAD", attach, reader, nil, 200)
	s.create(team, reader, id, op, portable)
	s.send("HEAD", attach, anotherMember, nil, 200)
	s.send("DELETE", team+"/members/"+anotherMember.id, admin, nil, 204)
	s.send("HEAD", attach, anotherMember, nil, 404)
}

func TestSuiteAdminPageCanManageServicesWithoutLibraryAccess(t *testing.T) {
	s := tsNew(t)
	admin := s.user("Admin", true)
	owner := s.user("Owner", false)
	member := s.user("Member", false)
	adminPage := s.sandboxLogin("admin@sandbox.test", "suite-admin")
	memberPage := s.sandboxLogin("member@sandbox.test", "suite-admin")
	team := s.team(admin, "Worship")
	s.member(team, admin, owner, false)
	s.member(team, admin, member, false)
	id := tsID()
	hash := s.put(owner, []byte("Team Library asset for admin access test"))
	serviceBody := tsBody([]any{tsMedia(hash, "asset")})
	serviceBody["files"].(M)[hash] = M{"name": "asset.mp4"}
	s.create(team, owner, id, tsID(), serviceBody)
	nextID := tsID()
	next := tsBody([]any{})
	next["list"].(M)["date"] = "2026-12-13"
	next["list"].(M)["time"] = "10:30"
	s.create(team, owner, nextID, tsID(), next)
	path := team + "/services/" + id
	grants := path + "/permissions"
	teamID := strings.TrimPrefix(team, "/v1/teams/")
	directory := "/v1/admin/team-services"
	discovery := s.request("GET", directory, adminPage, nil, 200)
	eq(t, discovery, M{"services": []any{
		M{"id": id, "name": "Sunday", "date": "2026-12-06", "team_id": teamID, "team_name": "Worship", "owner_id": owner.id, "owner_name": "Owner"},
		M{"id": nextID, "name": "Sunday", "date": "2026-12-13", "time": "10:30", "team_id": teamID, "team_name": "Worship", "owner_id": owner.id, "owner_name": "Owner"},
	}})
	s.request("GET", directory, memberPage, nil, 403)
	eq(t, get(s.request("GET", grants, adminPage, nil, 200), "owner_id"), owner.id)
	s.request("PUT", grants, memberPage, M{"user_id": member.id, "permission": "edit"}, 403)
	s.request("PUT", grants, adminPage, M{"user_id": member.id, "permission": "edit"}, 204)
	eq(t, get(s.send("GET", path, member, nil, 200), "permission"), "edit")

	// Membership through Church Show must never upgrade an Admin page session.
	s.member(team, admin, admin, false)
	s.request("POST", path+"/owner", adminPage, M{"user_id": member.id}, 204)
	log := s.request("GET", path+"/activity", adminPage, nil, 200)
	eq(t, get(log, "events", 0, "display_name"), "Admin")
	eq(t, get(s.send("GET", path, member, nil, 200), "permission"), "owner")
	for _, address := range []string{team + "/services", path, path + "/comments", path + "/versions"} {
		s.request("GET", address, adminPage, nil, 403)
	}
	s.request("HEAD", "/v1/blobs/"+hash, adminPage, nil, 404)
}
