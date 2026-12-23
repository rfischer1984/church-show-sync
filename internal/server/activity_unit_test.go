package server

// Sync Activity and Devices page parts the conformance tests can't see: query plans, the page
// cut, stored kinds this version doesn't know, and the settings body's keys.

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
)

// queryPlan is EXPLAIN QUERY PLAN's steps for q.
func queryPlan(t *testing.T, a *App, q string, args ...any) []string {
	t.Helper()
	var steps []string
	if err := a.DB.Run(func(c *Conn) (err error) {
		steps, err = queryAll(c, func(r scanner) (s string, err error) {
			var id, parent, unused int
			err = r.Scan(&id, &parent, &unused, &s)
			return
		}, "EXPLAIN QUERY PLAN "+q, args...)
		return
	}); err != nil {
		t.Fatal(err)
	}
	return steps
}

// readsOnlyIndexes: every step that reads table (by its alias) does it from a covering index.
func readsOnlyIndexes(t *testing.T, steps []string, table, index string) {
	t.Helper()
	found := false
	for _, s := range steps {
		if strings.HasPrefix(s, "SCAN "+table+" ") || strings.HasPrefix(s, "SEARCH "+table+" ") || s == "SCAN "+table {
			if !strings.Contains(s, "USING COVERING INDEX "+index) {
				t.Errorf("%s isn't read from the covering index %s: %q\n%s", table, index, s, strings.Join(steps, "\n"))
			}
			found = true
		}
	}
	if !found {
		t.Errorf("no step reads %s:\n%s", table, strings.Join(steps, "\n"))
	}
}

// The Devices page and the device filter never read an item's or a version's body.
func TestDevicePageQueriesReadNoBodies(t *testing.T) {
	a := testApp(t)
	// The Team Library status: each show's current version only.
	steps := queryPlan(t, a, "SELECT t.id, ("+teamChangedSQL+") FROM teams t")
	readsOnlyIndexes(t, steps, "v", "team_service_versions_current")

	// Last sync: one computer's changes.
	const mine = ` FROM records WHERE modified_by = ?1 AND modified_device = ?2
                   AND space_id IN (SELECT space_id FROM members WHERE user_id = ?3)`
	readsOnlyIndexes(t, queryPlan(t, a, "SELECT MAX(modified_at)"+mine, "Pat", "Sanctuary", "u"), "records", "records_device")
	readsOnlyIndexes(t, queryPlan(t, a, "SELECT COUNT(*)"+mine+" AND modified_at BETWEEN ?4 AND ?5", "Pat", "Sanctuary", "u", 0, 59), "records", "records_device")

	// Sync Activity's library changes, with and without the device filter.
	inner := func(where string) string {
		return `SELECT MAX(r.modified_at), COUNT(*), SUM(r.deleted), r.kind, r.modified_device, r.modified_by, r.space_id, r.modified_at / 60 AS bucket
                FROM records r WHERE ` + where + ` GROUP BY bucket, r.modified_device, r.modified_by, r.space_id, r.kind`
	}
	readsOnlyIndexes(t, queryPlan(t, a, inner("r.modified_at BETWEEN ?1 AND ?2"), 0, 100), "r", "records_modified")
	readsOnlyIndexes(t, queryPlan(t, a, inner("r.modified_at BETWEEN ?1 AND ?2 AND r.modified_by = ?3 AND r.modified_device = ?4 AND r.space_id IN (SELECT space_id FROM members WHERE user_id = ?5)"),
		0, 100, "Pat", "Sanctuary", "u"), "r", "records_device")
}

func at(times ...int64) []ActivityEvent {
	out := make([]ActivityEvent, len(times))
	for i, t := range times {
		out[i] = ActivityEvent{At: t}
	}
	return out
}

func times(events []ActivityEvent) []int64 {
	out := make([]int64, len(events))
	for i, e := range events {
		out[i] = e.At
	}
	return out
}

func TestCutAtTimeNeverSplitsASecond(t *testing.T) {
	for _, c := range []struct {
		name   string
		events []ActivityEvent
		end    int
		kept   []int64
		next   int64
	}{
		{"a clean edge", at(9, 8, 7, 6), 2, []int64{9, 8}, 8},
		{"a second across the edge moves up", at(9, 8, 7, 7, 7, 6), 3, []int64{9, 8}, 8},
		{"a second that fills the page moves down", at(7, 7, 7, 7, 6), 2, []int64{7, 7, 7, 7}, 7},
		{"nothing wanted keeps the first second", at(5, 5, 4), 0, []int64{5, 5}, 5},
		{"everything", at(3, 2), 2, []int64{3, 2}, 2},
	} {
		kept, next := cutAtTime(slices.Clone(c.events), c.end)
		if !slices.Equal(times(kept), c.kept) || next != c.next {
			t.Errorf("%s: kept %v next %d, want %v next %d", c.name, times(kept), next, c.kept, c.next)
		}
	}
}

// A stored event of a kind this version doesn't know (a newer server wrote it before a switch
// back) is logged once and left off the page, and the events around it still page right.
func TestUnknownStoredKindsAreLeftOutNotLost(t *testing.T) {
	a := testApp(t)
	if err := a.DB.Run(func(c *Conn) error {
		for i, kind := range []string{storedBackupNow, "from-the-future", storedBackupNow, "from-the-future", storedBackupNow} {
			if err := activityRecord(c, 1000-int64(i), kind, "", activityDetail{By: "Admin", File: "f", Bytes: 1}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	read := func(f activityFilter, limit int) *ActivityPage {
		t.Helper()
		var page *ActivityPage
		if err := a.DB.Run(func(c *Conn) (err error) { page, err = activityRead(c, &f, "", limit, now()); return }); err != nil {
			t.Fatal(err)
		}
		return page
	}
	page := read(activityFilter{lo: 0, hi: 2000}, 200)
	if got := times(page.Events); !slices.Equal(got, []int64{1000, 998, 996}) {
		t.Fatalf("got %v, want the three known events", got)
	}
	if _, logged := unknownStoredKinds.Load("from-the-future"); !logged {
		t.Fatal("the unknown kind wasn't logged")
	}
	// Two at a time: every known event once, in order.
	var all []int64
	f := activityFilter{lo: 0, hi: 2000}
	for range 5 {
		page := read(f, 2)
		all = append(all, times(page.Events)...)
		if page.NextBefore == nil {
			break
		}
		f.hi = *page.NextBefore - 1
	}
	if !slices.Equal(all, []int64{1000, 998, 996}) {
		t.Fatalf("paged %v", all)
	}
	// Every stored kind has a page kind the page knows.
	for kind, k := range storedKinds {
		if !slices.Contains(activityKinds, k.page) {
			t.Errorf("%s: page kind %q isn't in activityKinds", kind, k.page)
		}
	}
}

func TestSettingsBodyKeys(t *testing.T) {
	five := Value{V: json.Number("5")}
	for _, c := range []struct {
		body map[string]Value
		want string
	}{
		{map[string]Value{"colour": five}, `There's no setting called "colour".`},
		{map[string]Value{"quota_mb": five, "colour": five}, `There's no setting called "colour".`},
		{map[string]Value{"clear": {V: []any{"quota_mb", "colour"}}}, `There's no setting called "colour".`},
		{map[string]Value{"backup_keep": five, "clear": {V: []any{"backup_keep"}}}, "Backups to keep can't be changed and cleared at once."},
	} {
		_, err := settingsChanges(c.body)
		var api *APIError
		if !errors.As(err, &api) || api.Code != 400 || api.Msg != c.want {
			t.Errorf("%v: got %v, want 400 %q", c.body, err, c.want)
		}
	}
	changes, err := settingsChanges(map[string]Value{"device_days": {V: json.Number("60")}, "quota_mb": five, "clear": {V: []any{"stale_days", "stale_days"}}})
	if err != nil {
		t.Fatal(err)
	}
	want := []settingChange{{id: setQuota, value: 5}, {id: setStaleDays, clear: true}, {id: setDeviceDays, value: 60}}
	if !slices.Equal(changes, want) {
		t.Fatalf("got %v, want %v", changes, want)
	}
}
