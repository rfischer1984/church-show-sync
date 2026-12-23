package server

// The three-way merge of team services.

import (
	"slices"
	"testing"
)

func mustObject(t *testing.T, src string) object {
	t.Helper()
	tree, err := strictJSON([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	return tree.(object)
}

func TestLanesAreKeyedByLaneIdAndOlderLanesByTheirScreen(t *testing.T) {
	for src, want := range map[string]string{
		`{"lane":"lane:front","screen":"o1"}`:       "lane:front",
		`{"screen":"o2","screen_name":" Room #2 "}`: "screen:room -2",
		`{"screen":"o3"}`:                           "screen-id:o3",
	} {
		got, err := laneKey(mustObject(t, src))
		if err != nil || got != want {
			t.Fatalf("%s: got %q, %v; want %q", src, got, err, want)
		}
	}
	if _, err := laneKey(mustObject(t, `{"mode":"items"}`)); err == nil {
		t.Fatal("a lane with no key must be refused")
	}
}

func sunday(t *testing.T, lanes string) object {
	return mustObject(t, `{"name":"Sunday","date":"2026-12-06","items":[{"name":"Worship","src":"section:Worship","sid":"w","lanes":`+lanes+`}]}`)
}

func TestLanesThatShareAKeyAreKeptUnderDistinctKeys(t *testing.T) {
	screens := func(lanes string) []string {
		o, err := parseOutline(sunday(t, lanes))
		if err != nil {
			t.Fatal(err)
		}
		return o.screens["w"]
	}
	// The same lane twice: once by id and once saved before 0.47 under the screen it is named after.
	if got := screens(`[{"lane":"screen:lobby"},{"screen":"o2","screen_name":"LOBBY"}]`); !slices.Equal(got, []string{"screen:lobby", "screen-id:o2"}) {
		t.Fatal(got)
	}
	// Two computers with a screen called Lobby.
	if got := screens(`[{"screen":"o1","screen_name":"Lobby"},{"screen":"o2","screen_name":"Lobby"}]`); !slices.Equal(got, []string{"screen:lobby", "screen-id:o2"}) {
		t.Fatal(got)
	}
	// Explicit duplicates and a legacy lane whose screen id is taken too.
	more := `[{"lane":"screen:lobby"},{"lane":"screen:lobby"},{"screen":"o2","screen_name":"Lobby"},{"screen":"o2","screen_name":"Lobby"}]`
	if got := screens(more); !slices.Equal(got, []string{"screen:lobby", "screen:lobby#2", "screen-id:o2", "screen:lobby#3"}) {
		t.Fatal(got)
	}
	o, _ := parseOutline(sunday(t, more))
	if n := len(o.itemsAt(mainPlace)[0].(object)["lanes"].([]any)); n != 4 {
		t.Fatal(n)
	}
}

func TestCollidingLanesMergeAndSaveUnchanged(t *testing.T) {
	portable := func(lanes string) Portable { return Portable{List: sunday(t, lanes), Files: map[BlobHash]object{}} }
	lobby := func(screen, every string) string {
		return `{"screen":"` + screen + `","screen_name":"Lobby","mode":"items","every":` + every + `}`
	}
	base := portable(`[` + lobby("o1", "8") + `,` + lobby("o2", "8") + `]`)
	current := portable(`[` + lobby("o1", "12") + `,` + lobby("o2", "8") + `]`)
	incoming := portable(`[` + lobby("o1", "8") + `,` + lobby("o2", "20") + `]`)
	if err := base.validate(); err != nil {
		t.Fatal(err)
	}
	merged, err := mergePortable(base, current, incoming)
	if err != nil {
		t.Fatal(err)
	}
	if err := merged.validate(); err != nil {
		t.Fatal(err)
	}
	lanes := getPath(asArray(merged.List["items"])[0], "lanes")
	want, _ := strictJSON([]byte(`[` + lobby("o1", "12") + `,` + lobby("o2", "20") + `]`))
	if !sameJSON(lanes, want) {
		t.Fatalf("got %s", canonicalJSON(lanes))
	}
}
