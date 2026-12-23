package server

// Three-way merge of the portable service format.
//
// JSON values here are the trees serde.go reads (nil, bool, string, json.Number, []any,
// map[string]any). Two values are equal when they print the same in serde_json's canonical
// form, which is how serde_json::Value compares them. Maps are iterated in sorted key order,
// as Rust's BTreeMap is, so the same error comes first.

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
)

type object = map[string]any

// Portable is a team service: its outline (`list`) and the file information for the blobs
// it uses (`files`).
type Portable struct {
	List  object
	Files map[BlobHash]object
}

// portableWire reads a Portable from a request with serde's rules.
type portableWire struct {
	List  map[string]Value              `json:"list"`
	Files map[BlobHash]map[string]Value `json:"files"`
}

func unwrapObject(m map[string]Value) object {
	out := make(object, len(m))
	for k, v := range m {
		out[k] = v.V
	}
	return out
}

func (w portableWire) portable() Portable {
	p := Portable{List: unwrapObject(w.List), Files: make(map[BlobHash]object, len(w.Files))}
	for h, f := range w.Files {
		p.Files[h] = unwrapObject(f)
	}
	return p
}

// parsePortable reads a stored body.
func parsePortable(data []byte) (Portable, error) {
	tree, err := parseJSONTree(data)
	if err != nil {
		return Portable{}, err
	}
	var w portableWire
	if err := fromValue(tree, &w); err != nil {
		return Portable{}, err
	}
	return w.portable(), nil
}

func (p Portable) filesTree() object {
	out := make(object, len(p.Files))
	for h, f := range p.Files {
		out[string(h)] = f
	}
	return out
}

// JSON is serde_json::to_string(&Portable): `list`, then `files`, each in canonical form.
func (p Portable) JSON() string {
	return `{"list":` + canonicalJSON(p.List) + `,"files":` + canonicalJSON(p.filesTree()) + `}`
}

func (p Portable) MarshalJSON() ([]byte, error) { return []byte(p.JSON()), nil }

func sameJSON(a, b any) bool { return canonicalJSON(a) == canonicalJSON(b) }

func cloneObject(o object) object {
	out := make(object, len(o)+1)
	for k, v := range o {
		out[k] = v
	}
	return out
}

func asString(v any) (string, bool) {
	s, ok := v.(string)
	return s, ok
}

// getPath is serde_json's `v["a"]["b"]`: null when anything on the way is missing.
func getPath(v any, keys ...string) any {
	for _, k := range keys {
		m, ok := v.(object)
		if !ok {
			return nil
		}
		v = m[k]
	}
	return v
}

func asArray(v any) []any {
	a, _ := v.([]any)
	return a
}

// ------------------------------------------------------------------ places and keys

type place struct {
	lane            bool
	section, screen string
}

var mainPlace = place{}

func cmpPlace(a, b place) int {
	if a.lane != b.lane {
		if !a.lane {
			return -1
		}
		return 1
	}
	if c := strings.Compare(a.section, b.section); c != 0 {
		return c
	}
	return strings.Compare(a.screen, b.screen)
}

type mkey struct {
	item bool // false: a section
	id   string
}

func cmpKey(a, b mkey) int {
	if a.item != b.item {
		if !a.item {
			return -1
		}
		return 1
	}
	return strings.Compare(a.id, b.id)
}

func sortedMapKeys[K comparable, V any](m map[K]V, less func(a, b K) int) []K {
	keys := make([]K, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, less)
	return keys
}

// unionKeys is the sorted set of keys of three maps.
func unionKeys[K comparable, V any](less func(a, b K) int, maps ...map[K]V) []K {
	set := map[K]bool{}
	for _, m := range maps {
		for k := range m {
			set[k] = true
		}
	}
	return sortedMapKeys(set, less)
}

type entry struct {
	place place
	data  object
}

func sameEntry(a, b *entry) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.place == b.place && sameJSON(a.data, b.data)
}

type outline struct {
	metadata object
	entries  map[mkey]*entry
	order    map[place][]mkey
	lanes    map[place]object
	screens  map[string][]string
}

func invalid(text string) *Problem { return &Problem{Kind: problemInvalid, Text: text} }

const missingField = "A service item, section or lane is missing a required field."

func parseOutline(list object) (*outline, error) {
	list = cloneObject(list)
	if _, ok := list["name"].(string); !ok {
		return nil, invalid("A team service needs a name.")
	}
	items, ok := list["items"].([]any)
	if !ok {
		return nil, invalid("A service needs an items list.")
	}
	delete(list, "items")
	o := &outline{metadata: list, entries: map[mkey]*entry{}, order: map[place][]mkey{}, lanes: map[place]object{}, screens: map[string][]string{}}
	if err := o.readItems(mainPlace, items); err != nil {
		return nil, err
	}
	return o, nil
}

func (o *outline) readItems(p place, items []any) error {
	for _, item := range items {
		data, ok := item.(object)
		if !ok {
			return invalid("Service items must be objects.")
		}
		data = cloneObject(data)
		src, err := requiredField(data, "src")
		if err != nil {
			return err
		}
		if _, ok := data["name"].(string); !ok {
			return invalid("Service items need a name.")
		}
		var key mkey
		if strings.HasPrefix(src, "section:") {
			if p != mainPlace {
				return invalid("Sections belong in the main service.")
			}
			id, err := identity(data, "sid")
			if err != nil {
				return err
			}
			lanes, has := data["lanes"]
			delete(data, "lanes")
			if err := o.readLanes(id, lanes, has); err != nil {
				return err
			}
			key = mkey{id: id}
		} else {
			id, err := identity(data, "team_item_id")
			if err != nil {
				return err
			}
			key = mkey{item: true, id: id}
		}
		if _, dup := o.entries[key]; dup {
			return invalid("Service items and sections need unique IDs.")
		}
		o.entries[key] = &entry{place: p, data: data}
		o.order[p] = append(o.order[p], key)
	}
	return nil
}

func (o *outline) readLanes(section string, value any, has bool) error {
	if !has {
		return nil
	}
	lanes, ok := value.([]any)
	if !ok {
		return invalid("Section lanes must be a list.")
	}
	for _, lane := range lanes {
		data, ok := lane.(object)
		if !ok {
			return invalid("Service lanes must be objects.")
		}
		data = cloneObject(data)
		screen, err := distinctLaneKey(data, o.screens[section])
		if err != nil {
			return err
		}
		p := place{lane: true, section: section, screen: screen}
		if items, has := data["items"]; has {
			delete(data, "items")
			list, ok := items.([]any)
			if !ok {
				return invalid("Lane items must be a list.")
			}
			if err := o.readItems(p, list); err != nil {
				return err
			}
		}
		o.lanes[p] = data
		o.screens[section] = append(o.screens[section], screen)
	}
	return nil
}

func (o *outline) itemsAt(p place) []any {
	out := []any{}
	for _, key := range o.order[p] {
		e := cloneObject(o.entries[key].data)
		if !key.item {
			lanes := []any{}
			for _, screen := range o.screens[key.id] {
				lp := place{lane: true, section: key.id, screen: screen}
				lane := cloneObject(o.lanes[lp])
				if items := o.itemsAt(lp); len(items) > 0 {
					lane["items"] = items
				}
				lanes = append(lanes, lane)
			}
			if len(lanes) > 0 {
				e["lanes"] = lanes
			}
		}
		out = append(out, e)
	}
	return out
}

// requiredField is a non-blank string field.
func requiredField(o object, key string) (string, error) {
	s, ok := o[key].(string)
	if !ok || strings.TrimSpace(s) == "" {
		return "", invalid(missingField)
	}
	return s, nil
}

// trimmedText is a string field, trimmed, when it isn't blank.
func trimmedText(o object, key string) (string, bool) {
	s, ok := o[key].(string)
	s = strings.TrimSpace(s)
	return s, ok && s != ""
}

// laneKey is the lane a section lane belongs to, as Church Show works it out: its `lane`
// id; for a lane saved before Church Show 0.47, the lane named after its screen (`screen:`
// and the name in lower case, with # and @ as -), or for one with no screen name, its
// screen id.
func laneKey(o object) (string, error) {
	if lane, ok := trimmedText(o, "lane"); ok {
		return lane, nil
	}
	if name, ok := trimmedText(o, "screen_name"); ok {
		return "screen:" + strings.NewReplacer("#", "-", "@", "-").Replace(strings.ToLower(name)), nil
	}
	if screen, ok := trimmedText(o, "screen"); ok {
		return "screen-id:" + screen, nil
	}
	return "", invalid(missingField)
}

// distinctLaneKey is the key the merge tracks a lane under: its laneKey, unless an earlier
// lane in the same section already has it. Church Show uses the first lane with a key, so
// that one keeps it. A later lane saved before 0.47 falls back to its screen id, and anything
// still taken gets a numbered key. These keys only match lanes up between saves; the lane
// itself is stored unchanged.
func distinctLaneKey(o object, taken []string) (string, error) {
	free := func(k string) bool { return !slices.Contains(taken, k) }
	key, err := laneKey(o)
	if err != nil {
		return "", err
	}
	if free(key) {
		return key, nil
	}
	lane, isString := o["lane"].(string)
	legacy := !isString || strings.TrimSpace(lane) == ""
	if screen, ok := trimmedText(o, "screen"); legacy && ok {
		if byScreen := "screen-id:" + screen; free(byScreen) {
			return byScreen, nil
		}
	}
	for n := 2; ; n++ {
		if k := key + "#" + strconv.Itoa(n); free(k) {
			return k, nil
		}
	}
}

func identity(o object, key string) (string, error) {
	id, err := requiredField(o, key)
	if err != nil {
		return "", err
	}
	if _, err := ParseID(id); err != nil {
		return "", invalid("A service item or section has an invalid ID.")
	}
	return id, nil
}

func decimal(value string, width int) (int, bool) {
	if len(value) != width {
		return 0, false
	}
	n := 0
	for i := 0; i < len(value); i++ {
		if value[i] < '0' || value[i] > '9' {
			return 0, false
		}
		n = n*10 + int(value[i]-'0')
	}
	return n, true
}

func validDate(value string) bool {
	parts := strings.Split(value, "-")
	if len(parts) < 3 {
		return false
	}
	year, ok1 := decimal(parts[0], 4)
	month, ok2 := decimal(parts[1], 2)
	day, ok3 := decimal(parts[2], 2)
	if !ok1 || !ok2 || !ok3 {
		return false
	}
	var days int
	switch month {
	case 1, 3, 5, 7, 8, 10, 12:
		days = 31
	case 4, 6, 9, 11:
		days = 30
	case 2:
		days = 28
		if year%4 == 0 && (year%100 != 0 || year%400 == 0) {
			days = 29
		}
	default:
		return false
	}
	return len(parts) == 3 && day >= 1 && day <= days
}

func validTime(value string) bool {
	hour, minute, ok := strings.Cut(value, ":")
	if !ok {
		return false
	}
	h, okh := decimal(hour, 2)
	m, okm := decimal(minute, 2)
	return okh && h < 24 && okm && m < 60
}

func (p Portable) validate() error {
	if date, ok := p.List["date"].(string); !ok || !validDate(date) {
		return invalid("Enter a service date in YYYY-MM-DD format.")
	}
	if t, has := p.List["time"]; has && t != nil {
		if s, ok := t.(string); !ok || !validTime(s) {
			return invalid("Enter a service start time in 24-hour HH:MM format.")
		}
	}
	o, err := parseOutline(p.List)
	if err != nil {
		return err
	}
	ids := map[string]bool{}
	for _, k := range sortedMapKeys(o.entries, cmpKey) {
		if ids[k.id] {
			return invalid("Service items and sections need unique IDs.")
		}
		ids[k.id] = true
	}
	for _, f := range p.Files {
		name, ok := f["name"].(string)
		if !ok || name == "" || strings.ContainsAny(name, `/\`) {
			return invalid("Each service asset needs a name.")
		}
	}
	return nil
}

// hasAnchor says whether a comment's section and item are in the service.
func (p Portable) hasAnchor(section, item *ID) bool {
	var active *string
	sectionFound := section == nil
	for _, e := range asArray(p.List["items"]) {
		sid, isSid := asString(getPath(e, "sid"))
		src, _ := asString(getPath(e, "src"))
		if isSid && strings.HasPrefix(src, "section:") {
			active = &sid
			if section != nil && string(*section) == sid {
				sectionFound = true
			}
			if (section == nil || string(*section) == sid) && item != nil {
				for _, lane := range asArray(getPath(e, "lanes")) {
					for _, it := range asArray(getPath(lane, "items")) {
						if id, ok := asString(getPath(it, "team_item_id")); ok && id == string(*item) {
							return true
						}
					}
				}
			}
		} else if item != nil {
			if id, ok := asString(getPath(e, "team_item_id")); ok && id == string(*item) &&
				(section == nil || (active != nil && *active == string(*section))) {
				return true
			}
		}
	}
	return item == nil && sectionFound
}

// ------------------------------------------------------------------ merge

// lastChange: the incoming value when it changed anything, otherwise the current one.
func lastChange[T any](base, current, incoming *T, same func(a, b *T) bool) *T {
	if same(incoming, base) {
		return current
	}
	return incoming
}

func sameAnyPtr(a, b *any) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return sameJSON(*a, *b)
}

func sameObjectPtr(a, b *object) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return sameJSON(*a, *b)
}

func lookup[K comparable, V any](m map[K]V, k K) *V {
	if v, ok := m[k]; ok {
		return &v
	}
	return nil
}

func fields(base, current, incoming object) object {
	out := object{}
	for _, key := range unionKeys(strings.Compare, base, current, incoming) {
		b, c, i := lookup(base, key), lookup(current, key), lookup(incoming, key)
		if b != nil && c != nil && i != nil {
			bo, ok1 := (*b).(object)
			co, ok2 := (*c).(object)
			io, ok3 := (*i).(object)
			if ok1 && ok2 && ok3 {
				out[key] = fields(bo, co, io)
				continue
			}
		}
		if v := lastChange(b, c, i, sameAnyPtr); v != nil {
			out[key] = *v
		}
	}
	return out
}

func mergeObject(base, current, incoming *object) *object {
	if base != nil && current != nil && incoming != nil {
		o := fields(*base, *current, *incoming)
		return &o
	}
	return lastChange(base, current, incoming, sameObjectPtr)
}

func mergePortable(base, current, incoming Portable) (Portable, error) {
	b, err := parseOutline(base.List)
	if err != nil {
		return Portable{}, err
	}
	c, err := parseOutline(current.List)
	if err != nil {
		return Portable{}, err
	}
	i, err := parseOutline(incoming.List)
	if err != nil {
		return Portable{}, err
	}
	merged := &outline{
		metadata: fields(b.metadata, c.metadata, i.metadata),
		entries:  map[mkey]*entry{}, order: map[place][]mkey{}, lanes: map[place]object{}, screens: map[string][]string{},
	}
	for _, key := range unionKeys(cmpPlace, b.lanes, c.lanes, i.lanes) {
		if v := mergeObject(lookup(b.lanes, key), lookup(c.lanes, key), lookup(i.lanes, key)); v != nil {
			merged.lanes[key] = *v
		}
	}
	for _, key := range unionKeys(cmpKey, b.entries, c.entries, i.entries) {
		before, cur, inc := b.entries[key], c.entries[key], i.entries[key]
		var e *entry
		if cur != nil && inc != nil {
			var bp *place
			if before != nil {
				bp = &before.place
			}
			p := *lastChange(bp, &cur.place, &inc.place, func(x, y *place) bool {
				if x == nil || y == nil {
					return x == nil && y == nil
				}
				return *x == *y
			})
			var data object
			if !key.item && before != nil {
				data = fields(before.data, cur.data, inc.data)
			} else {
				var bd *object
				if before != nil {
					bd = &before.data
				}
				data = *lastChange(bd, &cur.data, &inc.data, sameObjectPtr)
			}
			e = &entry{place: p, data: data}
		} else if v := lastChange(&before, &cur, &inc, func(x, y **entry) bool { return sameEntry(*x, *y) }); v != nil {
			e = *v
		}
		if e != nil {
			merged.entries[key] = e
		}
	}
	// A later edit can keep an item that the other save removed along with its lane.
	// Keep only the containers needed to render surviving items and lanes.
	for _, key := range sortedMapKeys(merged.entries, cmpKey) {
		e := merged.entries[key]
		if !e.place.lane {
			continue
		}
		if _, ok := merged.lanes[e.place]; !ok {
			lane, ok := i.lanes[e.place]
			if !ok {
				if lane, ok = c.lanes[e.place]; !ok {
					return Portable{}, invalid("A merged item is missing its lane.")
				}
			}
			merged.lanes[e.place] = lane
		}
	}
	for _, p := range sortedMapKeys(merged.lanes, cmpPlace) {
		if !p.lane {
			continue
		}
		key := mkey{id: p.section}
		if _, ok := merged.entries[key]; !ok {
			section, ok := i.entries[key]
			if !ok {
				if section, ok = c.entries[key]; !ok {
					return Portable{}, invalid("A merged lane is missing its section.")
				}
			}
			merged.entries[key] = section
		}
	}
	inPlace := map[place][]mkey{}
	for _, key := range sortedMapKeys(merged.entries, cmpKey) {
		p := merged.entries[key].place
		inPlace[p] = append(inPlace[p], key)
	}
	for _, p := range sortedMapKeys(inPlace, cmpPlace) {
		merged.order[p] = ordered(b.order[p], c.order[p], i.order[p], inPlace[p])
	}
	bySection := map[string][]string{}
	for _, p := range sortedMapKeys(merged.lanes, cmpPlace) {
		if p.lane {
			bySection[p.section] = append(bySection[p.section], p.screen)
		}
	}
	for section, allowed := range bySection {
		merged.screens[section] = ordered(b.screens[section], c.screens[section], i.screens[section], allowed)
	}
	merged.metadata["items"] = merged.itemsAt(mainPlace)
	files := map[BlobHash]object{}
	for _, h := range unionKeys(func(x, y BlobHash) int { return cmp.Compare(x, y) }, base.Files, current.Files, incoming.Files) {
		if v := mergeObject(lookup(base.Files, h), lookup(current.Files, h), lookup(incoming.Files, h)); v != nil {
			files[h] = *v
		}
	}
	return Portable{List: merged.metadata, Files: files}, nil
}

// ordered keeps the current order for entries the incoming save did not move, and inserts
// the incoming additions and moves before their next surviving anchor. allowed is sorted.
func ordered[K comparable](base, current, incoming, allowed []K) []K {
	ok := map[K]bool{}
	for _, k := range allowed {
		ok[k] = true
	}
	basePos := map[K]int{}
	for i, k := range base {
		basePos[k] = i
	}
	filter := func(keys []K) []K {
		var out []K
		for _, k := range keys {
			if ok[k] {
				out = append(out, k)
			}
		}
		return out
	}
	cur, inc := filter(current), filter(incoming)
	unchanged := unchangedOrder(basePos, inc)
	moved := map[K]bool{}
	for i, k := range inc {
		if !unchanged[i] {
			moved[k] = true
		}
	}
	var backbone []K
	for _, k := range cur {
		if !moved[k] {
			backbone = append(backbone, k)
		}
	}
	positions := map[K]int{}
	for i, k := range backbone {
		positions[k] = i
	}
	before := make([][]K, len(backbone)+1)
	slot := len(backbone)
	for j := len(inc) - 1; j >= 0; j-- {
		k := inc[j]
		if i, found := positions[k]; found {
			slot = i
		} else {
			before[slot] = append(before[slot], k)
		}
	}
	result := []K{}
	for i, following := range before {
		for j := len(following) - 1; j >= 0; j-- {
			result = append(result, following[j])
		}
		if i < len(backbone) {
			result = append(result, backbone[i])
		}
	}
	assigned := map[K]bool{}
	for _, k := range result {
		assigned[k] = true
	}
	for _, k := range allowed {
		if !assigned[k] {
			result = append(result, k)
		}
	}
	return result
}

// unchangedOrder is the longest incoming subsequence still in base order. Matching stable
// IDs makes this an increasing subsequence of base positions, found in O(n log n).
func unchangedOrder[K comparable](base map[K]int, incoming []K) map[int]bool {
	type tail struct{ pos, i int }
	var tails []tail
	previous := make([]int, len(incoming))
	for i, k := range incoming {
		previous[i] = -1
		pos, found := base[k]
		if !found {
			continue
		}
		slot, _ := slices.BinarySearchFunc(tails, pos, func(t tail, p int) int {
			if t.pos < p {
				return -1
			}
			return 1
		})
		if slot > 0 {
			previous[i] = tails[slot-1].i
		}
		if slot == len(tails) {
			tails = append(tails, tail{pos, i})
		} else {
			tails[slot] = tail{pos, i}
		}
	}
	ids := map[int]bool{}
	if len(tails) > 0 {
		for cursor := tails[len(tails)-1].i; cursor >= 0; cursor = previous[cursor] {
			ids[cursor] = true
		}
	}
	return ids
}
