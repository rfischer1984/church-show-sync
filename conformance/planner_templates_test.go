package conformance

// Team templates over HTTP (/v1/teams/{team}/templates) and the team services weekly templates
// make. The two maintenance tests restart the server: it runs the weekly upkeep when it starts.

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

type ttAccount struct{ id, token string }

// ttNewAccount is the Rust Sandbox::account: email is the lowercased name at sandbox.test.
func ttNewAccount(s *T, name string, admin bool, app string) ttAccount {
	s.t.Helper()
	email := strings.ToLower(name + "@sandbox.test")
	id := s.account(email, name, admin)
	return ttAccount{id, s.login(email, app, "Planner sandbox")}
}

// ttCheck is the status and body check of the Rust Sandbox::call.
func ttCheck(s *T, method, uri string, r Res, status int) any {
	s.t.Helper()
	if r.Code != status {
		s.t.Fatalf("%s %s: got %d, want %d: %s", method, uri, r.Code, status, r.Bytes)
	}
	if status == 204 {
		if len(r.Bytes) != 0 {
			s.t.Fatalf("%s %s: 204 with a body: %s", method, uri, r.Bytes)
		}
		return nil
	}
	if r.V == nil && string(r.Bytes) != "null" {
		s.t.Fatalf("%s %s: not JSON: %s", method, uri, r.Bytes)
	}
	if status >= 300 {
		if _, ok := get(r.V, "error").(string); !ok {
			s.t.Fatalf("%s %s: no error string: %s", method, uri, r.Bytes)
		}
	}
	return r.V
}

// ttCall sends body as JSON (nil sends `null`, as the Rust test sends Value::Null).
func ttCall(s *T, method, uri, token string, body any, status int) any {
	s.t.Helper()
	return ttCheck(s, method, uri, s.json(method, uri, token, body), status)
}

func ttGet(s *T, uri, token string, status int) any {
	s.t.Helper()
	return ttCall(s, "GET", uri, token, nil, status)
}

func ttTeam(s *T, admin ttAccount, name string) string {
	s.t.Helper()
	r := ttCall(s, "POST", "/v1/teams", admin.token, M{"name": name}, 201)
	return "/v1/teams/" + get(r, "id").(string)
}

func ttEnroll(s *T, team string, admin, user ttAccount, lead bool) {
	s.t.Helper()
	ttCall(s, "PUT", team+"/members/"+user.id, admin.token, M{"lead": lead}, 204)
}

func ttDraft(weekly any) M {
	return M{"name": "Sunday Morning", "sections": []any{
		M{"name": "Pre-Service", "kind": "loop"}, M{"name": "Worship", "kind": "worship"}, M{"name": "Welcome"},
	}, "weekly": weekly}
}

// ttID is types::Id::new(): a random (v4) UUID.
func ttID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

func ttCreateRequest(draft M) M {
	draft["operation_id"] = ttID()
	return draft
}

func ttClone(v any) any {
	b, _ := json.Marshal(v)
	var out any
	_ = json.Unmarshal(b, &out)
	return out
}

func ttLast(path string) string { return path[strings.LastIndex(path, "/")+1:] }

func TestTemplatesAreTeamScopedAndManagedByLeadsOrMemberAdmins(t *testing.T) {
	s := newT(t)
	admin := ttNewAccount(s, "Admin", true, "churchshow")
	lead := ttNewAccount(s, "Lead", false, "churchshow")
	member := ttNewAccount(s, "Member", false, "churchshow")
	otherApp := ttNewAccount(s, "Other", false, "another-app")
	team := ttTeam(s, admin, "Worship")
	otherTeam := ttTeam(s, admin, "Youth")
	ttEnroll(s, team, admin, lead, true)
	ttEnroll(s, team, admin, member, false)
	ttEnroll(s, team, admin, otherApp, true)
	ttEnroll(s, otherTeam, admin, lead, true)
	templates := team + "/templates"

	ttGet(s, templates, "", 401)
	ttGet(s, templates, admin.token, 403)
	ttGet(s, templates, otherApp.token, 403)
	ttCall(s, "POST", templates, member.token, ttCreateRequest(ttDraft(nil)), 403)
	for _, recurrence := range []M{
		{"weekday": 0, "time": "10:30"},
		{"weekday": 7, "time": "9:00"},
		{"weekday": 7, "time": "24:00"},
	} {
		ttCall(s, "POST", templates, lead.token, ttCreateRequest(ttDraft(recurrence)), 400)
	}

	created := ttCall(s, "POST", templates, lead.token, ttCreateRequest(ttDraft(nil)), 201)
	id := get(created, "id").(string)
	path := templates + "/" + id
	teamID := ttLast(team)
	eq(t, get(created, "team_id"), teamID)
	eq(t, get(created, "owner_id"), lead.id)
	if v, ok := created.(map[string]any)["weekly"]; !ok || v != nil {
		t.Fatalf("weekly must be null: %v", created)
	}
	eq(t, get(created, "sections", 2, "kind"), "other")
	eq(t, ttGet(s, templates, member.token, 200), M{"templates": []any{created}, "can_manage": false})
	eq(t, get(ttGet(s, templates, lead.token, 200), "can_manage"), true)
	eq(t, ttGet(s, path, member.token, 200), created)
	ttGet(s, otherTeam+"/templates/"+id, lead.token, 404)
	ttCall(s, "PUT", path, member.token, ttDraft(nil), 403)
	ttCall(s, "DELETE", path, member.token, nil, 403)

	ttEnroll(s, team, admin, admin, false)
	renamed := ttDraft(nil)
	renamed["name"] = "  Weekend service  "
	updated := ttCall(s, "PUT", path, admin.token, renamed, 200)
	eq(t, get(updated, "id"), id)
	eq(t, get(updated, "name"), "Weekend service")
	eq(t, get(updated, "owner_id"), lead.id)
	ttCall(s, "DELETE", path, admin.token, nil, 204)
	ttGet(s, path, lead.token, 404)
	eq(t, ttGet(s, team+"/services", member.token, 200), M{"services": []any{}})
}

func TestWeeklyServicesUseTheExistingWireAndDoNotReplaceMovedOrDeletedDates(t *testing.T) {
	s := newT(t)
	admin := ttNewAccount(s, "Admin", true, "churchshow")
	lead := ttNewAccount(s, "Lead", false, "churchshow")
	viewer := ttNewAccount(s, "Viewer", false, "churchshow")
	team := ttTeam(s, admin, "Worship")
	destination := ttTeam(s, admin, "Youth")
	ttEnroll(s, team, admin, lead, true)
	ttEnroll(s, team, admin, viewer, false)
	ttEnroll(s, destination, admin, lead, false)
	templates := team + "/templates"
	services := team + "/services"
	// The server uses the UTC date, as the Rust test does (Utc::now().date_naive()).
	today := time.Now().UTC()
	weekday := int(today.Weekday())
	if weekday == 0 {
		weekday = 7 // number_from_monday
	}
	weekly := ttDraft(M{"weekday": weekday, "time": "10:30"})
	created := ttCall(s, "POST", templates, lead.token, ttCreateRequest(ttDraft(M{"weekday": weekday, "time": "10:30"})), 201)
	path := templates + "/" + get(created, "id").(string)
	initial := ttGet(s, services, viewer.token, 200)
	rows := append([]any(nil), arr(get(initial, "services"))...)
	sort.SliceStable(rows, func(i, j int) bool {
		return get(rows[i], "body", "list", "date").(string) < get(rows[j], "body", "list", "date").(string)
	})
	eq(t, len(rows), 8)
	for week, row := range rows {
		eq(t, get(row, "owner_id"), lead.id)
		eq(t, get(row, "permission"), "view")
		eq(t, get(row, "revision"), 1)
		eq(t, get(row, "body", "list", "id"), get(row, "id"))
		eq(t, get(row, "body", "list", "date"), today.AddDate(0, 0, week*7).Format("2006-01-02"))
		eq(t, get(row, "body", "list", "time"), "10:30")
		eq(t, get(row, "body", "list", "items", 0, "src"), "section:Pre-Service")
		eq(t, get(row, "body", "list", "items", 0, "kind"), "loop")
		if _, ok := get(row, "body", "list", "items", 0, "sid").(string); !ok {
			t.Fatalf("sid must be a string: %v", row)
		}
		eq(t, get(row, "body", "files"), M{})
		eq(t, get(row, "refs"), []any{})
	}
	if get(rows[0], "body", "list", "items", 0, "sid") == get(rows[1], "body", "list", "items", 0, "sid") {
		t.Fatal("each week's items get their own sid")
	}

	rescheduled := get(rows[0], "id").(string)
	body := ttClone(get(rows[0], "body")).(map[string]any)
	movedDate := today.AddDate(0, 0, 2).Format("2006-01-02")
	body["list"].(map[string]any)["date"] = movedDate
	ttCall(s, "PUT", services+"/"+rescheduled, lead.token,
		M{"operation_id": ttID(), "base_revision": 1, "body": body, "refs": []any{}}, 200)
	deleted := get(rows[1], "id").(string)
	ttCall(s, "DELETE", services+"/"+deleted, lead.token, nil, 204)
	moved := get(rows[2], "id").(string)
	ttCall(s, "POST", services+"/"+moved+"/move", lead.token, M{"team_id": ttLast(destination)}, 200)

	s.restart()
	ttCall(s, "PUT", path, lead.token, weekly, 200)
	actual := arr(get(ttGet(s, services, viewer.token, 200), "services"))
	eq(t, len(actual), 6)
	var changed any
	for _, row := range actual {
		if get(row, "id") == rescheduled {
			changed = row
		}
	}
	eq(t, get(changed, "body", "list", "date"), movedDate)
	eq(t, get(changed, "revision"), 2)
	for _, start := range rows[:3] {
		for _, service := range actual {
			if get(service, "body", "list", "date") == get(start, "body", "list", "date") {
				t.Fatalf("the date %v came back", get(start, "body", "list", "date"))
			}
		}
	}
	for _, start := range rows[3:] {
		found := false
		for _, service := range actual {
			if ttSame(service, start) {
				found = true
			}
		}
		if !found {
			t.Fatalf("the service %v changed or went", get(start, "id"))
		}
	}
	movedPath := destination + "/services/" + moved
	eq(t, get(ttGet(s, movedPath, lead.token, 200), "id"), moved)
	ttCall(s, "DELETE", path, lead.token, nil, 204)
	eq(t, len(arr(get(ttGet(s, services, viewer.token, 200), "services"))), 6)
}

func TestAnActiveManagerCanResumeProductionAfterTheTemplateOwnerIsRemoved(t *testing.T) {
	s := newT(t)
	admin := ttNewAccount(s, "Admin", true, "churchshow")
	former := ttNewAccount(s, "Former", false, "churchshow")
	lead := ttNewAccount(s, "Lead", false, "churchshow")
	team := ttTeam(s, admin, "Worship")
	ttEnroll(s, team, admin, former, true)
	ttEnroll(s, team, admin, lead, true)
	templates := team + "/templates"
	initial := ttCall(s, "POST", templates, former.token, ttCreateRequest(ttDraft(nil)), 201)
	ttCall(s, "DELETE", team+"/members/"+former.id, admin.token, nil, 204)

	updated := ttCall(s, "PUT", templates+"/"+get(initial, "id").(string), lead.token,
		ttDraft(M{"weekday": 7, "time": "10:30"}), 200)
	eq(t, get(updated, "owner_id"), lead.id)
	services := ttGet(s, team+"/services", lead.token, 200)
	list := arr(get(services, "services"))
	eq(t, len(list), 8)
	for _, row := range list {
		eq(t, get(row, "owner_id"), lead.id)
	}
}

func TestCreateRetryReturnsTheOriginalResponseWithoutDuplicatingAWeeklySchedule(t *testing.T) {
	s := newT(t)
	admin := ttNewAccount(s, "Admin", true, "churchshow")
	lead := ttNewAccount(s, "Lead", false, "churchshow")
	team := ttTeam(s, admin, "Worship")
	ttEnroll(s, team, admin, lead, true)
	templates := team + "/templates"
	services := team + "/services"
	weekly := func() M { return ttDraft(M{"weekday": 7, "time": "10:30"}) }
	request := ttCreateRequest(weekly())

	// Rust sends both at once with tokio::join!.
	var wg sync.WaitGroup
	var both [2]Res
	for i := range both {
		wg.Go(func() { both[i] = s.json("POST", templates, lead.token, request) })
	}
	wg.Wait()
	created := ttCheck(s, "POST", templates, both[0], 201)
	concurrentRetry := ttCheck(s, "POST", templates, both[1], 201)
	eq(t, concurrentRetry, created)
	generated := ttGet(s, services, lead.token, 200)
	eq(t, len(arr(get(generated, "services"))), 8)
	s.restart()
	retried := ttCall(s, "POST", templates, lead.token, request, 201)
	eq(t, retried, created)
	eq(t, len(arr(get(ttGet(s, templates, lead.token, 200), "templates"))), 1)

	path := templates + "/" + get(created, "id").(string)
	edited := weekly()
	edited["name"] = "Updated Sunday Morning"
	updated := ttCall(s, "PUT", path, lead.token, edited, 200)
	eq(t, ttCall(s, "POST", templates, lead.token, request, 201), created)
	eq(t, ttGet(s, path, lead.token, 200), updated)

	ttCall(s, "DELETE", path, lead.token, nil, 204)
	eq(t, ttCall(s, "POST", templates, lead.token, request, 201), created)
	ttGet(s, path, lead.token, 404)
	eq(t, ttGet(s, services, lead.token, 200), generated)
}

func TestCreateOperationConflictsAndRechecksCurrentAccess(t *testing.T) {
	s := newT(t)
	admin := ttNewAccount(s, "Admin", true, "churchshow")
	lead := ttNewAccount(s, "Lead", false, "churchshow")
	team := ttTeam(s, admin, "Worship")
	ttEnroll(s, team, admin, admin, false)
	ttEnroll(s, team, admin, lead, true)
	templates := team + "/templates"
	request := ttCreateRequest(ttDraft(M{"weekday": 7, "time": "10:30"}))

	ttCall(s, "POST", templates, lead.token, ttDraft(M{"weekday": 7, "time": "10:30"}), 400)
	created := ttCall(s, "POST", templates, lead.token, request, 201)
	changed := ttDraft(M{"weekday": 7, "time": "11:30"})
	changed["operation_id"] = request["operation_id"]
	ttCall(s, "POST", templates, lead.token, changed, 409)

	ttEnroll(s, team, admin, lead, false)
	ttCall(s, "POST", templates, lead.token, request, 403)
	ttCall(s, "DELETE", team+"/members/"+lead.id, admin.token, nil, 204)
	ttCall(s, "POST", templates, lead.token, request, 403)
	ttCall(s, "PATCH", "/v1/admin/accounts/"+lead.id, admin.token, M{"disabled": true}, 200)
	ttCall(s, "POST", templates, lead.token, request, 401)

	eq(t, get(ttGet(s, templates, admin.token, 200), "templates"), []any{created})
	eq(t, len(arr(get(ttGet(s, team+"/services", admin.token, 200), "services"))), 8)
}

func ttSame(a, b any) bool {
	ab, _ := json.Marshal(a)
	bb, _ := json.Marshal(b)
	return string(ab) == string(bb)
}

// ttProduced waits up to 5 s for the server's start-up template upkeep to make services.
func ttProduced(s *T, team string, lead ttAccount) []any {
	s.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		list := arr(get(ttGet(s, team+"/services", lead.token, 200), "services"))
		if len(list) > 0 || time.Now().After(deadline) {
			return list
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// Both servers run the upkeep when they start (tokio's interval and MaintainTemplates fire once
// at once), so a restart stands in for spawning maintain_templates.
func TestMaintenanceExtendsAPersistedScheduleWithAnUnproducedWindow(t *testing.T) {
	s := newT(t)
	admin := ttNewAccount(s, "Admin", true, "churchshow")
	lead := ttNewAccount(s, "Lead", false, "churchshow")
	team := ttTeam(s, admin, "Worship")
	ttEnroll(s, team, admin, lead, true)
	template := ttCall(s, "POST", team+"/templates", lead.token, ttCreateRequest(ttDraft(nil)), 201)
	s.exec("UPDATE planner_templates SET weekly_day = 7, weekly_time = '10:30' WHERE id = ?1", get(template, "id"))
	s.restart()
	list := ttProduced(s, team, lead)
	eq(t, len(list), 8)
	for _, row := range list {
		eq(t, get(get(get(row, "body"), "list"), "time"), "10:30")
	}
}

func TestMaintenanceHandsARemovedOwnersScheduleToALead(t *testing.T) {
	s := newT(t)
	admin := ttNewAccount(s, "Admin", true, "churchshow")
	former := ttNewAccount(s, "Former", false, "churchshow")
	lead := ttNewAccount(s, "Lead", false, "churchshow")
	team := ttTeam(s, admin, "Worship")
	ttEnroll(s, team, admin, former, true)
	ttEnroll(s, team, admin, lead, true)
	template := ttCall(s, "POST", team+"/templates", former.token, ttCreateRequest(ttDraft(nil)), 201)
	id := get(template, "id").(string)
	ttCall(s, "DELETE", team+"/members/"+former.id, admin.token, nil, 204)
	s.exec("UPDATE planner_templates SET weekly_day = 7, weekly_time = '10:30' WHERE id = ?1", id)
	s.restart()
	list := ttProduced(s, team, lead)
	eq(t, len(list), 8)
	for _, row := range list {
		eq(t, get(row, "owner_id"), lead.id)
	}
	eq(t, get(ttGet(s, team+"/templates/"+id, lead.token, 200), "owner_id"), lead.id)
}
