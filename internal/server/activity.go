package server

// GET /v1/admin/activity, behind the admin page's Sync Activity page: what the server recorded,
// newest first, as plain sentences (db_activity.go reads it). Like the other admin page routes,
// it answers only an admin signed in on the admin page itself.

import (
	"cmp"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

// ActivityRef names a computer or an account. ID is missing when the server only has the
// name: library changes record the computer's and the account's names, not their ids, and a
// computer signed out since has none.
type ActivityRef struct {
	ID   *ID    `json:"id,omitempty"`
	Name string `json:"name"`
}

// ActivityEvent is one line on the page. Link is a page address (#devices/{id},
// #shows/{team}/{id}, #updates) when there's somewhere to go.
type ActivityEvent struct {
	At      int64        `json:"at"`
	Kind    string       `json:"kind"`
	Device  *ActivityRef `json:"device,omitempty"`
	Account *ActivityRef `json:"account,omitempty"`
	Text    string       `json:"text"`
	Link    string       `json:"link,omitempty"`
	// hidden: an event this version has no words for (storedEvents). It counts toward its
	// source's n, so paging stays right, and is left off the page.
	hidden bool
}

// ActivityPage is one page of events. NextBefore, when there may be older events, is the
// `before` that asks for them.
type ActivityPage struct {
	Events     []ActivityEvent `json:"events"`
	NextBefore *int64          `json:"next_before,omitempty"`
}

type ActivityQuery struct {
	Device *ID     `json:"device"`
	Kind   *string `json:"kind"`
	Since  *int64  `json:"since"`
	Until  *int64  `json:"until"`
	Before *int64  `json:"before"`
	Q      *string `json:"q"`
	Limit  *int    `json:"limit"`
}

// activityKinds are the page's event types, in the order the page lists them.
var activityKinds = []string{"library", "save", "restore", "show", "comment", "signin", "signout", "release", "service-mode", "backup", "settings"}

const (
	activityLimit    = 200
	activityMaxLimit = 1000
	// activityScan is how many events each source reads for one page when the page searches:
	// the search runs over the finished sentences, so it can't be done in SQL. A page with
	// fewer matches than its limit still has next_before while there's more to look through.
	activityScan = 2000
	// activityLatest stands in for "no end": far past any time, and safe to add a minute to.
	activityLatest = int64(1) << 62
)

func adminActivity(a *App, w http.ResponseWriter, r *http.Request) error {
	if _, err := requireAdminPage(a, r); err != nil {
		return err
	}
	var q ActivityQuery
	if err := queryArgs(r, &q); err != nil {
		return err
	}
	f := activityFilter{lo: 0, hi: activityLatest}
	if q.Since != nil {
		f.lo = max(*q.Since, 0)
	}
	if q.Until != nil {
		f.hi = min(f.hi, *q.Until)
	}
	if q.Before != nil {
		f.hi = min(f.hi, max(*q.Before, 0)-1)
	}
	if q.Kind != nil && *q.Kind != "" {
		if !slices.Contains(activityKinds, *q.Kind) {
			return apiErr(http.StatusBadRequest, "The address isn't in the expected form: kind must be one of "+strings.Join(activityKinds, ", ")+".")
		}
		f.kind = *q.Kind
	}
	limit := activityLimit
	if q.Limit != nil {
		if *q.Limit < 1 {
			return apiErr(http.StatusBadRequest, "The address isn't in the expected form: limit must be at least 1.")
		}
		limit = min(*q.Limit, activityMaxLimit)
	}
	search := ""
	if q.Q != nil {
		search = strings.ToLower(strings.TrimSpace(*q.Q))
		if utf8.RuneCountInString(search) > 200 {
			return apiErr(http.StatusBadRequest, "The address isn't in the expected form: the search can be up to 200 characters.")
		}
	}
	if f.hi < f.lo {
		writeJSON(w, http.StatusOK, ActivityPage{Events: []ActivityEvent{}})
		return nil
	}
	return answerRead(a, w, serviceErr, func(c *Conn) (*ActivityPage, error) {
		var page *ActivityPage
		err := c.Tx(false, func() (err error) {
			if q.Device != nil {
				if f.device, err = activityFindDevice(c, *q.Device); err != nil {
					return err
				}
			}
			page, err = activityRead(c, &f, search, limit, now())
			return err
		})
		return page, err
	})
}

// activitySource reads one kind of event: at most n, newest first, as finished events.
type activitySource struct {
	kinds []string
	// device: the source has events of one computer, so it can follow the device filter.
	device bool
	read   func(c *Conn, f *activityFilter, n int, t int64) ([]ActivityEvent, error)
}

var activitySources = []activitySource{
	{[]string{"library"}, true, libraryEvents},
	{[]string{"save"}, false, teamSource(activitySaves)},
	{[]string{"save", "restore", "show"}, false, teamSource(activityTeamEvents)},
	{[]string{"comment"}, false, teamSource(activityComments)},
	{[]string{"signin"}, true, signinEvents},
	{[]string{"release"}, false, releaseEvents},
	{storedPageKinds(), true, storedEvents},
}

func (s *activitySource) wanted(f *activityFilter) bool {
	if f.kind != "" && !slices.Contains(s.kinds, f.kind) {
		return false
	}
	return f.device == nil || s.device
}

// newestFirst sorts events by time, newest first, keeping each source's own order within a second.
func newestFirst(events []ActivityEvent) {
	slices.SortStableFunc(events, func(a, b ActivityEvent) int { return cmp.Compare(b.At, a.At) })
}

// cutAtTime keeps events[:end] (newest first) without splitting a second: when events[end]
// has the same time as the event before it, the cut moves up to before that second, and when
// that would leave nothing it moves down past the end of it instead. next is the time of the
// last event kept, and the next page asks for events older than it (at < next_before):
// every event at that time is on this page.
func cutAtTime(events []ActivityEvent, end int) (kept []ActivityEvent, next int64) {
	if end < len(events) && end > 0 && events[end].At == events[end-1].At {
		second := events[end].At
		for end > 0 && events[end-1].At == second {
			end--
		}
	}
	if end == 0 && len(events) > 0 {
		for end < len(events) && events[end].At == events[0].At {
			end++
		}
	}
	if end == 0 {
		return events[:0], 0
	}
	return events[:end], events[end-1].At
}

// activityRead merges every source, newest first. When a source fills its n, its oldest
// second may be cut short and older events may be missing from it, so the page stops above
// that second and next_before picks up from there. Then the search, then the limit. Both cuts
// are cutAtTime's. In the one case where a cut can't be above a second, the newest second all
// from one source that filled its n, the page keeps that second and any more of that
// source's events in it are left out.
func activityRead(c *Conn, f *activityFilter, search string, limit int, t int64) (*ActivityPage, error) {
	n := limit + 1
	if search != "" {
		n = activityScan
	}
	var all []ActivityEvent
	full := false
	cutoff := int64(-1)
	for i := range activitySources {
		src := &activitySources[i]
		if !src.wanted(f) {
			continue
		}
		events, err := src.read(c, f, n, t)
		if err != nil {
			return nil, err
		}
		newestFirst(events)
		if len(events) >= n {
			events = events[:n]
			full = true
			cutoff = max(cutoff, events[n-1].At)
		}
		all = append(all, events...)
	}
	newestFirst(all)
	page := &ActivityPage{Events: []ActivityEvent{}}
	if full {
		end := slices.IndexFunc(all, func(e ActivityEvent) bool { return e.At <= cutoff })
		if end < 0 {
			end = len(all)
		}
		var next int64
		all, next = cutAtTime(all, end)
		page.NextBefore = &next
	}
	for _, e := range all {
		if !e.hidden && (search == "" || e.matches(search)) {
			page.Events = append(page.Events, e)
		}
	}
	if len(page.Events) > limit {
		var next int64
		page.Events, next = cutAtTime(page.Events, limit)
		page.NextBefore = &next
	}
	return page, nil
}

// matches reports whether the search is in what the line shows: its text, computer and account.
func (e *ActivityEvent) matches(search string) bool {
	parts := []string{e.Text}
	if e.Device != nil {
		parts = append(parts, e.Device.Name)
	}
	if e.Account != nil {
		parts = append(parts, e.Account.Name)
	}
	return strings.Contains(strings.ToLower(strings.Join(parts, "\n")), search)
}

// ------------------------------------------------------------------ the sentences

func plural(n int64, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return strconv.FormatInt(n, 10) + " " + many
}

// andList is "A", "A and B" or "A, B and C".
func andList(items []string) string {
	if len(items) < 2 {
		return strings.Join(items, "")
	}
	return strings.Join(items[:len(items)-1], ", ") + " and " + items[len(items)-1]
}

type kindWords struct{ kind, one, many string }

// libraryKinds are Church Show's synced item kinds in words. They're generic types, never
// what an item is called. Any other kind counts as an "other item".
var libraryKinds = []kindWords{
	{"song", "song", "songs"},
	{"presentation", "presentation", "presentations"},
	{"playlist", "playlist", "playlists"},
	{"mediafolder", "media folder", "media folders"},
	{"bible", "Bible", "Bibles"},
}

// kindWord is one item's kind to start a sentence with: "Song", "Media folder".
func kindWord(kind string) string {
	for _, k := range libraryKinds {
		if k.kind == kind {
			return strings.ToUpper(k.one[:1]) + k.one[1:]
		}
	}
	return "Item"
}

// kindCounts is "3 songs, 2 presentations" from "song:3,presentation:2".
func kindCounts(kinds string) string {
	counts := map[string]int64{}
	var other int64
	for _, part := range strings.Split(kinds, ",") {
		kind, num, _ := strings.Cut(part, ":")
		n, _ := strconv.ParseInt(num, 10, 64)
		if slices.ContainsFunc(libraryKinds, func(k kindWords) bool { return k.kind == kind }) {
			counts[kind] += n
		} else {
			other += n
		}
	}
	var out []string
	for _, k := range libraryKinds {
		if n := counts[k.kind]; n > 0 {
			out = append(out, plural(n, k.one, k.many))
		}
	}
	if other > 0 {
		out = append(out, plural(other, "other item", "other items"))
	}
	return strings.Join(out, ", ")
}

func libraryEvents(c *Conn, f *activityFilter, n int, _ int64) ([]ActivityEvent, error) {
	if f.device != nil && !f.device.found {
		return nil, nil
	}
	groups, err := activityLibrary(c, f, n)
	if err != nil {
		return nil, err
	}
	out := make([]ActivityEvent, 0, len(groups))
	for i := range groups {
		g := &groups[i]
		if f.device != nil {
			// Matched by name: it's the computer asked for, even if another of the account's has the same name.
			g.deviceID = &f.device.id
		}
		var place, what string
		switch {
		case g.share:
			const most = 5
			names, total, err := activityFolders(c, g, most)
			if err != nil {
				return nil, err
			}
			if total > most {
				names = append(names, plural(int64(total-most), "more", "more"))
			}
			place = "the shared " + folderNoun(total) + " " + andList(names)
		case g.shared:
			place = "the shared space " + g.spaceName
			what = kindCounts(g.kinds)
		default:
			place = g.owner.Name + "'s library"
			what = kindCounts(g.kinds)
		}
		e := ActivityEvent{At: g.at, Kind: "library", Account: &ActivityRef{ID: g.accID, Name: g.by},
			Device: &ActivityRef{ID: g.deviceID, Name: g.device}}
		if g.deviceID != nil {
			e.Link = "#devices/" + string(*g.deviceID)
		}
		e.Text = g.device + " synced " + plural(g.n, "change", "changes") + " to " + place
		if what != "" {
			e.Text += ": " + what
		}
		if g.removed > 0 {
			e.Text += " (" + strconv.FormatInt(g.removed, 10) + " removed)"
		}
		out = append(out, e)
	}
	return out, nil
}

func folderNoun(n int) string {
	if n == 1 {
		return "folder"
	}
	return "folders"
}

// lowerWords is a setting's value inside a sentence: "No limit" reads "no limit".
func lowerWords(s string) string {
	switch s {
	case "No limit", "On", "Off":
		return strings.ToLower(s)
	}
	return s
}

// byteWords is a file size the way the admin page writes it (bytes in web/admin/format.ts).
func byteWords(n int64) string {
	f := float64(n)
	switch {
	case n < 1e3:
		return plural(n, "byte", "bytes")
	case n < 1e6:
		return strconv.FormatFloat(f/1e3, 'f', 1, 64) + " KB"
	case n < 1e9:
		return strconv.FormatFloat(f/1e6, 'f', 1, 64) + " MB"
	}
	return strconv.FormatFloat(f/1e9, 'f', 1, 64) + " GB"
}

// lowerFirst lowercases an action's first letter ("Restored version 3" → "restored version
// 3") unless it starts a word in capitals.
func lowerFirst(s string) string {
	first, size := utf8.DecodeRuneInString(s)
	next, _ := utf8.DecodeRuneInString(s[size:])
	if unicode.IsUpper(next) {
		return s
	}
	return string(unicode.ToLower(first)) + s[size:]
}

// teamSource turns Team Library rows into events, with each show's current name.
func teamSource(read func(c *Conn, f *activityFilter, n int) ([]teamRow, error)) func(*Conn, *activityFilter, int, int64) ([]ActivityEvent, error) {
	return func(c *Conn, f *activityFilter, n int, _ int64) ([]ActivityEvent, error) {
		rows, err := read(c, f, n)
		if err != nil {
			return nil, err
		}
		ids := []ID{}
		seen := map[ID]bool{}
		for _, row := range rows {
			if !seen[row.service] {
				seen[row.service] = true
				ids = append(ids, row.service)
			}
		}
		names, err := activityShowNames(c, ids)
		if err != nil {
			return nil, err
		}
		out := make([]ActivityEvent, 0, len(rows))
		for _, row := range rows {
			name := names[row.service]
			show := cmp.Or(name.show, "Untitled service")
			out = append(out, ActivityEvent{
				At: row.at, Kind: row.kind, Account: &ActivityRef{ID: row.whoID, Name: row.who},
				Text: show + " (" + name.team + "): " + row.who + " " + row.did,
				Link: "#shows/" + string(row.team) + "/" + string(row.service),
			})
		}
		return out, nil
	}
}

// activityApps are the apps' names, as the admin page writes them (APPS in web/admin/format.ts),
// and how a sentence says them.
var activityApps = map[Name]struct{ name, inSentence string }{
	"churchshow":  {"Church Show", "Church Show"},
	"suite-admin": {"Admin page", "the admin page"},
}

// appName is an app's name ("Admin page"); an app the server doesn't know keeps its id.
func appName(app Name) string { return cmp.Or(activityApps[app].name, string(app)) }

// appInSentence is an app's name inside a sentence ("signed in to the admin page").
func appInSentence(app Name) string { return cmp.Or(activityApps[app].inSentence, string(app)) }

var activityPlatforms = map[string]string{"macos-arm64": "Mac (Apple silicon)", "macos-x64": "Mac (Intel)", "windows-x64": "Windows"}

func signinEvents(c *Conn, f *activityFilter, n int, _ int64) ([]ActivityEvent, error) {
	if f.device != nil && !f.device.found {
		return nil, nil
	}
	rows, err := activitySignins(c, f, n)
	if err != nil {
		return nil, err
	}
	out := make([]ActivityEvent, 0, len(rows))
	for _, s := range rows {
		out = append(out, ActivityEvent{
			At: s.at, Kind: "signin", Device: &s.device, Account: &s.account,
			Text: s.device.Name + " signed in to " + appInSentence(s.app) + " as " + s.account.Name,
			Link: "#devices/" + string(*s.device.ID),
		})
	}
	return out, nil
}

func releaseEvents(c *Conn, f *activityFilter, n int, _ int64) ([]ActivityEvent, error) {
	rows, err := activityReleases(c, f, n)
	if err != nil {
		return nil, err
	}
	out := make([]ActivityEvent, 0, len(rows))
	for _, x := range rows {
		out = append(out, ActivityEvent{
			At: x.at, Kind: "release",
			Text: appName(Name(x.app)) + " " + x.version + " for " + cmp.Or(activityPlatforms[x.platform], x.platform) + " was published",
			Link: "#updates",
		})
	}
	return out, nil
}

// storedKind is how one stored event kind reads on the page: its page kind (the Event type
// filter), where its line links to, and its sentence. Every line also gets the account that
// did it (detail.by) and the computer it's about (detail.device_id) when it has them.
type storedKind struct {
	page string
	link func(d *activityDetail) string
	text func(d *activityDetail) string
}

// storedKinds is every stored event kind this version reads.
var storedKinds = map[string]storedKind{
	storedServiceStart: {"service-mode", showLink, func(d *activityDetail) string {
		return d.By + " started Service Mode for " + showWords(d) + ". Automatic updates are paused."
	}},
	storedServiceEnd: {"service-mode", showLink, func(d *activityDetail) string {
		if d.Expired {
			hours := cmp.Or(d.Hours, settingDefs[setServiceHours].def)
			return "Service Mode for " + showWords(d) + " ended on its own after " + plural(hours, "hour", "hours") + ". Automatic updates are back on."
		}
		return d.By + " ended Service Mode for " + showWords(d) + ". Automatic updates are back on."
	}},
	storedSignOut: {"signout", noLink, func(d *activityDetail) string {
		return d.By + " signed out " + d.Device + " (" + appName(d.App) + ", " + d.Owner + ")"
	}},
	storedUnshare: {"library", noLink, func(d *activityDetail) string {
		return d.By + " stopped sharing the " + folderNoun(len(d.Folders)) + " " + andList(d.Folders)
	}},
	storedSettingChanged: {"settings", settingsLink, func(d *activityDetail) string {
		return d.By + " changed " + d.Setting + " from " + lowerWords(d.From) + " to " + lowerWords(d.To)
	}},
	storedSettingCleared: {"settings", settingsLink, func(d *activityDetail) string {
		where := "the default"
		if d.Source == "env" {
			where = "the setup file value"
		}
		return d.By + " set " + d.Setting + " back to " + where + ", " + lowerWords(d.To)
	}},
	storedBackupNow: {"backup", settingsLink, func(d *activityDetail) string {
		return d.By + " backed up the server now: " + d.File + " (" + byteWords(d.Bytes) + ")"
	}},
	storedBackupDownload: {"backup", settingsLink, func(d *activityDetail) string {
		return d.By + " downloaded the backup " + d.File + " (" + byteWords(d.Bytes) + ")"
	}},
	storedEmailChanged: {"settings", settingsLink, func(d *activityDetail) string {
		return d.By + " changed the email settings"
	}},
	storedEmailOff: {"settings", settingsLink, func(d *activityDetail) string {
		return d.By + " turned email off"
	}},
	storedBackupFailed: {"backup", settingsLink, func(d *activityDetail) string {
		return d.placeWords().started + ": " + d.Reason
	}},
	storedBackupRecovered: {"backup", settingsLink, func(d *activityDetail) string {
		text := d.placeWords().is + " working again"
		if d.File != "" {
			text += ": " + d.File
		}
		return text
	}},
}

// placeWords is for the place a line is about, the backup folder unless it says otherwise.
func (d *activityDetail) placeWords() placeWords {
	if words, ok := wordsFor[d.Place]; ok {
		return words
	}
	return wordsFor[mainBackups]
}

func noLink(*activityDetail) string       { return "" }
func settingsLink(*activityDetail) string { return "#settings" }

// showLink opens the show a Service Mode line is about, while it exists.
func showLink(d *activityDetail) string {
	if d.Service == "" || d.Show == "" {
		return ""
	}
	return "#shows/" + string(d.Team) + "/" + string(d.Service)
}

// showWords is the show a Service Mode line is about: its name and team as they were then.
func showWords(d *activityDetail) string {
	show := cmp.Or(d.Show, "a show that's gone")
	if d.TeamName != "" {
		show += " (" + d.TeamName + ")"
	}
	return show
}

// storedPageKinds is the page kinds stored events have, in activityKinds' order.
func storedPageKinds() []string {
	var out []string
	for _, kind := range activityKinds {
		for _, k := range storedKinds {
			if k.page == kind {
				out = append(out, kind)
				break
			}
		}
	}
	return out
}

// unknownStoredKinds are stored kinds this version can't read that it has logged already.
var unknownStoredKinds sync.Map

func storedEvents(c *Conn, f *activityFilter, n int, t int64) ([]ActivityEvent, error) {
	// Every kind when the filter takes them all, so one this version doesn't know is seen.
	var kinds []string
	if f.kind != "" {
		kinds = []string{}
		for kind, k := range storedKinds {
			if k.page == f.kind {
				kinds = append(kinds, kind)
			}
		}
		slices.Sort(kinds)
	}
	rows, err := activityStored(c, f, kinds, f.kind == "" || f.kind == storedKinds[storedServiceEnd].page, n, t)
	if err != nil {
		return nil, err
	}
	out := make([]ActivityEvent, 0, len(rows))
	for i := range rows {
		s := &rows[i]
		d := &s.detail
		k, ok := storedKinds[s.kind]
		if !ok {
			// Written by a newer version of the server (before a switch back): logged once,
			// and left off the page, which has no words for it.
			if _, seen := unknownStoredKinds.LoadOrStore(s.kind, true); !seen {
				slog.Warn("Sync Activity: activity_events has events of a kind this version doesn't know; they aren't shown", slog.String("kind", s.kind))
			}
			out = append(out, ActivityEvent{At: s.at, hidden: true})
			continue
		}
		e := ActivityEvent{At: s.at, Kind: k.page, Text: k.text(d), Link: k.link(d)}
		if d.By != "" {
			actor := s.actor
			e.Account = &ActivityRef{ID: &actor, Name: d.By}
		}
		if d.DeviceID != "" {
			id := d.DeviceID
			e.Device = &ActivityRef{ID: &id, Name: d.Device}
		}
		out = append(out, e)
	}
	return out, nil
}
