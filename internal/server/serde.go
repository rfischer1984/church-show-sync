package server

// JSON the way the Rust server (serde, serde_json) reads and writes it.
//
// Reading: request bodies are checked field by field like serde's derived Deserialize: a
// missing field that has no default is an error, `null` is only accepted for Option fields
// (pointers here), checked string types (BlobHash, Name, ID, Version, Role, SpaceKind) give
// their own messages, and unknown fields are ignored. Struct tags: `json:"name"` is a required
// field; add `serde:"default"` for `#[serde(default)]`. Pointer fields are optional.
//
// Writing: Value is any JSON value, kept and written exactly like serde_json::Value: object
// keys sorted, integers as integers, floats in serde_json's (ryu's) shortest form, and only
// the characters serde_json escapes escaped. Bodies are stored and hashed in this form.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Value is any JSON value, like serde_json::Value. V holds nil, bool, string, json.Number,
// []any or map[string]any.
type Value struct{ V any }

// MarshalJSON writes the value the way serde_json does.
func (v Value) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	if err := writeCanonical(&b, v.V); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// UnmarshalJSON keeps any JSON value.
func (v *Value) UnmarshalJSON(data []byte) error {
	tree, err := parseJSONTree(data)
	if err != nil {
		return err
	}
	v.V = tree
	return nil
}

// String is serde_json's `Value::to_string()`.
func (v Value) String() string {
	b, err := v.MarshalJSON()
	if err != nil {
		return "null"
	}
	return string(b)
}

// RawBody is a stored item body as the database holds it: serde_json text. Reading an item
// back in the Rust server parses the text into a serde_json::Value and writes it out again;
// for text the server wrote itself that changes nothing unless it has a float (serde_json's
// float reading can move a value by one unit in the last place) or isn't in canonical form,
// so only then is it parsed again here.
type RawBody string

// Canonical is the text the Rust server gives for this body (serde_json's Value round trip).
func (b RawBody) Canonical() string {
	if plainCanonical(string(b)) {
		return string(b)
	}
	tree, err := parseJSONTree([]byte(b))
	if err != nil {
		return string(b)
	}
	return canonicalJSON(tree)
}

// MarshalJSON writes the body in the Rust server's form.
func (b RawBody) MarshalJSON() ([]byte, error) { return []byte(b.Canonical()), nil }

// plainCanonical is true for JSON text that serde_json's Value round trip gives back
// unchanged: no whitespace outside strings, and only integers that stay integers (it can't
// see key order or string escapes, which the server's own writes always have canonical).
func plainCanonical(s string) bool {
	for i := 0; i < len(s); {
		switch c := s[i]; {
		case c == '"':
			i++
			for i < len(s) && s[i] != '"' {
				if s[i] == '\\' {
					i++
				}
				i++
			}
			i++
		case c == '-' || c >= '0' && c <= '9':
			start := i
			if c == '-' {
				i++
			}
			for i < len(s) && s[i] >= '0' && s[i] <= '9' {
				i++
			}
			digits := s[start:i]
			if i < len(s) && (s[i] == '.' || s[i] == 'e' || s[i] == 'E') {
				return false // a float
			}
			if len(digits) > 19 || digits == "-0" {
				return false // may not fit i64/u64, or is -0: read back as a float
			}
		case strings.IndexByte("{}[]:,truefalsn", c) >= 0:
			i++
		default:
			return false
		}
	}
	return true
}

// Get is `value[key]`: the member of an object, or null.
func (v Value) Get(key string) Value {
	if m, ok := v.V.(map[string]any); ok {
		return Value{m[key]}
	}
	return Value{}
}

// parseJSONTree reads the first JSON value in data, with serde_json's rules for a
// serde_json::Value (see serde_parse.go). Like serde_json::from_slice without `end()`
// (which axum's Json uses), anything after it is ignored.
func parseJSONTree(data []byte) (any, error) {
	raw, _, err := parseRaw(data)
	if err != nil {
		return nil, err
	}
	return materialize(raw)
}

type numKind int

const (
	numU64 numKind = iota
	numI64
	numF64
)

type serdeNumber struct {
	kind numKind
	u    uint64
	i    int64
	f    float64
}

// classifyNumber reads a JSON number the way serde_json does: a whole number that fits in
// u64 (or, negative, in i64) stays an integer; "-0", fractions, exponents and anything larger
// become f64.
func classifyNumber(s string) (serdeNumber, error) {
	if !strings.ContainsAny(s, ".eE") {
		if strings.HasPrefix(s, "-") {
			if u, err := strconv.ParseUint(s[1:], 10, 64); err == nil {
				neg := -int64(u)
				if neg < 0 {
					return serdeNumber{kind: numI64, i: neg}, nil
				}
			}
		} else if u, err := strconv.ParseUint(s, 10, 64); err == nil {
			return serdeNumber{kind: numU64, u: u}, nil
		}
	}
	f, err := serdeFloat(s)
	if err != nil {
		return serdeNumber{}, err
	}
	return serdeNumber{kind: numF64, f: f}, nil
}

// pow10 is serde_json's POW10 table: 1e0 through 1e308.
var pow10 = func() (t [309]float64) {
	for i := range t {
		t[i], _ = strconv.ParseFloat("1e"+strconv.Itoa(i), 64)
	}
	return
}()

// serdeFloat reads a JSON number as f64 exactly the way serde_json 1.0.154 does without its
// float_roundtrip feature (the Rust server's build): up to 19 significant digits gathered in
// a u64 (later digits dropped), then one multiply or divide by a power of ten. That can be
// one unit in the last place away from the nearest f64 (12345678901234567.0 reads as
// 12345678901234566.0), and stored bodies keep whatever it gives, so this copies it rather
// than using strconv.ParseFloat.
func serdeFloat(s string) (float64, error) {
	outOfRange := errors.New("number out of range")
	invalid := errors.New("invalid number")
	positive := !strings.HasPrefix(s, "-")
	if !positive {
		s = s[1:]
	}
	i := 0
	digit := func() (uint64, bool) {
		if i < len(s) && s[i] >= '0' && s[i] <= '9' {
			return uint64(s[i] - '0'), true
		}
		return 0, false
	}
	// serde_json's overflow!(a * 10 + b, max).
	overflows := func(a, b, max uint64) bool { return a >= max/10 && (a > max/10 || b > max%10) }
	var significand uint64
	exponent := 0 // a power of ten, kept in i32 range below
	if d, ok := digit(); !ok {
		return 0, invalid
	} else if d == 0 {
		i++
	} else {
		long := false // parse_long_integer: past u64, further integer digits only scale
		for d, ok := digit(); ok; d, ok = digit() {
			i++
			if long || overflows(significand, d, math.MaxUint64) {
				long = true
				exponent++
				continue
			}
			significand = significand*10 + d
		}
	}
	if i < len(s) && s[i] == '.' {
		i++
		after := 0
		dropping := false // parse_decimal_overflow: past u64, the rest is ignored
		for d, ok := digit(); ok; d, ok = digit() {
			i++
			if dropping || overflows(significand, d, math.MaxUint64) {
				dropping = true
				continue
			}
			significand = significand*10 + d
			after++
		}
		if after == 0 && !dropping {
			return 0, invalid
		}
		exponent -= after
	}
	if i < len(s) && (s[i] == 'e' || s[i] == 'E') {
		i++
		positiveExp := true
		if i < len(s) && (s[i] == '+' || s[i] == '-') {
			positiveExp = s[i] == '+'
			i++
		}
		var exp uint64
		if _, ok := digit(); !ok {
			return 0, invalid
		}
		for d, ok := digit(); ok; d, ok = digit() {
			i++
			if overflows(exp, d, math.MaxInt32) {
				// parse_exponent_overflow: infinity is an error, anything else rounds to zero.
				if significand != 0 && positiveExp {
					return 0, outOfRange
				}
				for _, ok := digit(); ok; _, ok = digit() {
					i++
				}
				if i != len(s) {
					return 0, invalid
				}
				if positive {
					return 0, nil
				}
				return math.Copysign(0, -1), nil
			}
			exp = exp*10 + d
		}
		if positiveExp {
			exponent = min(exponent+int(exp), math.MaxInt32)
		} else {
			exponent = max(exponent-int(exp), math.MinInt32)
		}
	}
	if i != len(s) {
		return 0, invalid
	}
	f := float64(significand)
	for {
		abs := exponent
		if abs < 0 {
			abs = -abs
		}
		if abs < len(pow10) {
			if exponent >= 0 {
				f *= pow10[abs]
				if math.IsInf(f, 0) {
					return 0, outOfRange
				}
			} else {
				f /= pow10[abs]
			}
			break
		}
		if f == 0 {
			break
		}
		if exponent >= 0 {
			return 0, outOfRange
		}
		f /= 1e308
		exponent += 308
	}
	if !positive {
		f = -f
	}
	return f, nil
}

func writeCanonical(b *bytes.Buffer, tree any) error {
	switch t := tree.(type) {
	case nil:
		b.WriteString("null")
	case bool:
		if t {
			b.WriteString("true")
		} else {
			b.WriteString("false")
		}
	case string:
		writeSerdeString(b, t)
	case json.Number:
		n, err := classifyNumber(string(t))
		if err != nil {
			return err
		}
		b.WriteString(n.String())
	case float64:
		b.WriteString(formatRyu(t))
	case int64:
		b.WriteString(strconv.FormatInt(t, 10))
	case uint64:
		b.WriteString(strconv.FormatUint(t, 10))
	case int:
		b.WriteString(strconv.Itoa(t))
	case []any:
		b.WriteByte('[')
		for i, e := range t {
			if i > 0 {
				b.WriteByte(',')
			}
			if err := writeCanonical(b, e); err != nil {
				return err
			}
		}
		b.WriteByte(']')
	case []string:
		b.WriteByte('[')
		for i, e := range t {
			if i > 0 {
				b.WriteByte(',')
			}
			writeSerdeString(b, e)
		}
		b.WriteByte(']')
	case map[string]any:
		keys := make([]string, 0, len(t))
		for k := range t {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		b.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				b.WriteByte(',')
			}
			writeSerdeString(b, k)
			b.WriteByte(':')
			if err := writeCanonical(b, t[k]); err != nil {
				return err
			}
		}
		b.WriteByte('}')
	case Value:
		return writeCanonical(b, t.V)
	default:
		return fmt.Errorf("can't write %T as JSON", tree)
	}
	return nil
}

func (n serdeNumber) String() string {
	switch n.kind {
	case numU64:
		return strconv.FormatUint(n.u, 10)
	case numI64:
		return strconv.FormatInt(n.i, 10)
	}
	return formatRyu(n.f)
}

// formatRyu writes a float the way serde_json 1.0.154 does: shortest round-trip digits,
// plain up to 16 integer digits, otherwise scientific with a signed exponent.
func formatRyu(f float64) string {
	var b strings.Builder
	if math.Signbit(f) {
		b.WriteByte('-')
		f = -f
	}
	if f == 0 {
		b.WriteString("0.0")
		return b.String()
	}
	e := strconv.FormatFloat(f, 'e', -1, 64) // d.ddde±XX
	mant, expStr, _ := strings.Cut(e, "e")
	digits := strings.Replace(mant, ".", "", 1)
	exp, _ := strconv.Atoi(expStr)
	length := len(digits)
	kk := exp + 1
	k := kk - length
	switch {
	case 0 <= k && kk <= 16:
		b.WriteString(digits)
		b.WriteString(strings.Repeat("0", k))
		b.WriteString(".0")
	case 0 < kk && kk <= 16:
		b.WriteString(digits[:kk])
		b.WriteByte('.')
		b.WriteString(digits[kk:])
	case -5 < kk && kk <= 0:
		b.WriteString("0.")
		b.WriteString(strings.Repeat("0", -kk))
		b.WriteString(digits)
	case length == 1:
		b.WriteString(digits)
		writeExponent(&b, kk-1)
	default:
		b.WriteString(digits[:1])
		b.WriteByte('.')
		b.WriteString(digits[1:])
		writeExponent(&b, kk-1)
	}
	return b.String()
}

// writeExponent writes `e+16` or `e-7`: serde_json (1.0.154, zmij) signs positive exponents.
func writeExponent(b *strings.Builder, exp int) {
	b.WriteByte('e')
	if exp >= 0 {
		b.WriteByte('+')
	}
	b.WriteString(strconv.Itoa(exp))
}

// writeSerdeString escapes only what serde_json escapes: quote, backslash and control
// characters.
func writeSerdeString(b *bytes.Buffer, s string) {
	const hex = "0123456789abcdef"
	b.WriteByte('"')
	for i := 0; i < len(s); {
		c := s[i]
		if c >= 0x20 && c != '"' && c != '\\' {
			r, size := utf8.DecodeRuneInString(s[i:])
			if r == utf8.RuneError && size == 1 {
				b.WriteString("\ufffd")
			} else {
				b.WriteString(s[i : i+size])
			}
			i += size
			continue
		}
		switch c {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\b':
			b.WriteString(`\b`)
		case '\f':
			b.WriteString(`\f`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			b.WriteString(`\u00`)
			b.WriteByte(hex[c>>4])
			b.WriteByte(hex[c&0xf])
		}
		i++
	}
	b.WriteByte('"')
}

// canonicalJSON is serde_json::to_string of any value built from the types writeCanonical
// knows.
func canonicalJSON(tree any) string {
	var b bytes.Buffer
	if err := writeCanonical(&b, tree); err != nil {
		panic(err)
	}
	return b.String()
}

// ------------------------------------------------------------------ strict reading

// serdeError is a decoding error with the field path it happened at (empty at the top).
type serdeError struct {
	path string
	msg  string
	// A struct given as an array had this many elements, more than it has fields: serde_json
	// calls that "trailing characters" in a body, "invalid length" in a parsed value.
	trailing int
	// serde_json counts it as a syntax error (bad string, too deep, number out of range).
	syntax bool
}

func (e *serdeError) Error() string {
	if e.path == "" {
		return e.msg
	}
	return e.path + ": " + e.msg
}

var valueType = reflect.TypeFor[Value]()

// checkedTypes are string types checked when they're read from JSON, a query or a path.
var checkedTypes = map[reflect.Type]func(string) error{
	reflect.TypeFor[BlobHash]():  func(s string) error { _, err := ParseBlobHash(s); return err },
	reflect.TypeFor[Name]():      func(s string) error { _, err := ParseName(s); return err },
	reflect.TypeFor[ID]():        func(s string) error { _, err := ParseID(s); return err },
	reflect.TypeFor[Version]():   func(s string) error { _, err := ParseVersion(s); return err },
	reflect.TypeFor[Role]():      func(s string) error { _, err := ParseRole(s); return err },
	reflect.TypeFor[SpaceKind](): func(s string) error { _, err := ParseSpaceKind(s); return err },
}

// unexpected describes a JSON value the way serde's `Unexpected` does.
func unexpected(tree any) string {
	switch t := tree.(type) {
	case nil:
		return "null"
	case bool:
		return fmt.Sprintf("boolean `%t`", t)
	case string:
		return "string " + rustDebug(t)
	case json.Number:
		n, _ := classifyNumber(string(t))
		switch n.kind {
		case numU64:
			return fmt.Sprintf("integer `%d`", n.u)
		case numI64:
			return fmt.Sprintf("integer `%d`", n.i)
		}
		return fmt.Sprintf("floating point `%s`", rustFloatDisplay(n.f))
	case []any:
		return "sequence"
	case map[string]any, *rawObject:
		return "map"
	}
	return "value"
}

// rustFloatDisplay is Rust's `{}` for f64 with a decimal point kept, as serde shows floats.
func rustFloatDisplay(f float64) string {
	s := strconv.FormatFloat(f, 'f', -1, 64)
	if !strings.ContainsAny(s, ".") {
		s += ".0"
	}
	return s
}

func invalidType(tree any, expected string) string {
	return fmt.Sprintf("invalid type: %s, expected %s", unexpected(tree), expected)
}

func expectedName(t reflect.Type) string {
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch t.Kind() {
	case reflect.String:
		return "a string"
	case reflect.Bool:
		return "a boolean"
	case reflect.Int64:
		return "i64"
	case reflect.Int:
		return "usize"
	case reflect.Uint64:
		return "u64"
	case reflect.Uint32:
		return "u32"
	case reflect.Float64:
		return "f64"
	case reflect.Slice:
		return "a sequence"
	case reflect.Map:
		return "a map"
	case reflect.Struct:
		return "struct " + t.Name()
	}
	return t.String()
}

func joinPath(base, field string) string {
	if base == "" {
		return field
	}
	return base + "." + field
}

// treeDecoder fills Go values from a JSON tree with serde's rules and messages. raw is true
// for a tree straight from parseRaw (a request body), whose strings, numbers and depth are
// only judged where they're read; false for a plain tree (serde_json::from_value).
type treeDecoder struct{ raw bool }

// decode fills rv from tree.
func (d treeDecoder) decode(tree any, rv reflect.Value, path string) error {
	fail := func(msg string) error { return &serdeError{path: path, msg: msg} }
	syntax := func(err error) error { return &serdeError{path: path, msg: err.Error(), syntax: true} }
	switch t := tree.(type) {
	case badString:
		return syntax(t.err)
	case tooDeep:
		return syntax(t.err)
	}
	t := rv.Type()
	if t == valueType {
		if d.raw {
			v, err := materialize(tree)
			if err != nil {
				return syntax(err)
			}
			tree = v
		}
		rv.Set(reflect.ValueOf(Value{tree}))
		return nil
	}
	if num, ok := tree.(json.Number); ok {
		if _, err := classifyNumber(string(num)); err != nil {
			return syntax(err)
		}
	}
	if t.Kind() == reflect.Pointer {
		if tree == nil {
			rv.SetZero()
			return nil
		}
		p := reflect.New(t.Elem())
		if err := d.decode(tree, p.Elem(), path); err != nil {
			return err
		}
		rv.Set(p)
		return nil
	}
	switch t.Kind() {
	case reflect.String:
		s, ok := tree.(string)
		if !ok {
			return fail(invalidType(tree, expectedName(t)))
		}
		if check := checkedTypes[t]; check != nil {
			if err := check(s); err != nil {
				return fail(err.Error())
			}
		}
		rv.SetString(s)
	case reflect.Bool:
		b, ok := tree.(bool)
		if !ok {
			return fail(invalidType(tree, "a boolean"))
		}
		rv.SetBool(b)
	case reflect.Int64, reflect.Int, reflect.Uint64, reflect.Uint32:
		num, ok := tree.(json.Number)
		if !ok {
			return fail(invalidType(tree, expectedName(t)))
		}
		n, _ := classifyNumber(string(num))
		if n.kind == numF64 {
			return fail(invalidType(tree, expectedName(t)))
		}
		invalidValue := func() error {
			return fail(fmt.Sprintf("invalid value: %s, expected %s", unexpected(tree), expectedName(t)))
		}
		switch t.Kind() {
		case reflect.Int64:
			if n.kind == numU64 {
				if n.u > math.MaxInt64 {
					return invalidValue()
				}
				rv.SetInt(int64(n.u))
			} else {
				rv.SetInt(n.i)
			}
		default:
			if n.kind == numI64 {
				return invalidValue()
			}
			if t.Kind() == reflect.Uint32 && n.u > math.MaxUint32 {
				return invalidValue()
			}
			if t.Kind() == reflect.Int {
				if n.u > math.MaxInt {
					return invalidValue()
				}
				rv.SetInt(int64(n.u))
			} else {
				rv.SetUint(n.u)
			}
		}
	case reflect.Float64:
		num, ok := tree.(json.Number)
		if !ok {
			return fail(invalidType(tree, "f64"))
		}
		n, _ := classifyNumber(string(num))
		switch n.kind {
		case numU64:
			rv.SetFloat(float64(n.u))
		case numI64:
			rv.SetFloat(float64(n.i))
		default:
			rv.SetFloat(n.f)
		}
	case reflect.Slice:
		arr, ok := tree.([]any)
		if !ok {
			return fail(invalidType(tree, "a sequence"))
		}
		s := reflect.MakeSlice(t, len(arr), len(arr))
		for i, e := range arr {
			if err := d.decode(e, s.Index(i), fmt.Sprintf("%s[%d]", path, i)); err != nil {
				return err
			}
		}
		rv.Set(s)
	case reflect.Map:
		keys, vals, ok := objectEntries(tree)
		if !ok {
			return fail(invalidType(tree, "a map"))
		}
		out := reflect.MakeMapWithSize(t, len(keys))
		for i, k := range keys {
			if err := keyError(tree, i); err != nil {
				return syntax(err)
			}
			ev := reflect.New(t.Elem()).Elem()
			if err := d.decode(vals[i], ev, joinPath(path, k)); err != nil {
				return err
			}
			kv := reflect.New(t.Key()).Elem()
			if check := checkedTypes[t.Key()]; check != nil {
				if err := check(k); err != nil {
					return fail(err.Error())
				}
			}
			kv.SetString(k)
			out.SetMapIndex(kv, ev) // a repeated key keeps the last value, as a BTreeMap does
		}
		rv.Set(out)
	case reflect.Struct:
		if a, ok := tree.([]any); ok {
			return d.decodeStructSeq(a, rv, path)
		}
		keys, vals, ok := objectEntries(tree)
		if !ok {
			return fail(invalidType(tree, "struct "+t.Name()))
		}
		return d.decodeStruct(tree, keys, vals, rv, path)
	default:
		return fail("unsupported field type " + t.String())
	}
	return nil
}

// objectEntries lists an object's members: in written order with repeats for a raw object,
// sorted for a plain map.
func objectEntries(tree any) ([]string, []any, bool) {
	switch t := tree.(type) {
	case *rawObject:
		return t.keys, t.vals, true
	case map[string]any:
		keys := sortedKeys(t)
		vals := make([]any, len(keys))
		for i, k := range keys {
			vals[i] = t[k]
		}
		return keys, vals, true
	}
	return nil, nil, false
}

// keyError is why key i of a raw object can't be read, or nil.
func keyError(tree any, i int) error {
	if o, ok := tree.(*rawObject); ok && o.keyErr[i] != nil {
		return o.keyErr[i]
	}
	return nil
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

type fieldInfo struct {
	index int
	name  string
	// May be left out of an object: an Option, or #[serde(default)].
	optional bool
	// #[serde(default)]: may also be left off the end of an array.
	def bool
}

func structFields(t reflect.Type) []fieldInfo {
	var out []fieldInfo
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if !f.IsExported() {
			continue
		}
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if name == "-" {
			continue
		}
		if name == "" {
			name = f.Name
		}
		def := f.Tag.Get("serde") == "default"
		out = append(out, fieldInfo{i, name, f.Type.Kind() == reflect.Pointer || def, def})
	}
	return out
}

// decodeStruct is serde's derived visit_map: members in order, unknown ones skipped, a field
// given twice refused.
func (d treeDecoder) decodeStruct(tree any, keys []string, vals []any, rv reflect.Value, path string) error {
	t := rv.Type()
	fields := structFields(t)
	byName := map[string]fieldInfo{}
	for _, f := range fields {
		byName[f.name] = f
	}
	seen := map[string]bool{}
	for i, k := range keys {
		if err := keyError(tree, i); err != nil {
			return &serdeError{path: path, msg: err.Error(), syntax: true}
		}
		f, ok := byName[k]
		if !ok {
			continue
		}
		if seen[k] {
			return &serdeError{path: path, msg: fmt.Sprintf("duplicate field `%s`", k)}
		}
		seen[k] = true
		if err := d.decode(vals[i], rv.Field(f.index), joinPath(path, k)); err != nil {
			return err
		}
	}
	for _, f := range fields {
		if seen[f.name] {
			continue
		}
		if !f.optional {
			return &serdeError{path: path, msg: fmt.Sprintf("missing field `%s`", f.name)}
		}
		fv := rv.Field(f.index)
		if fv.Kind() == reflect.Slice && fv.IsNil() {
			fv.Set(reflect.MakeSlice(fv.Type(), 0, 0))
		}
	}
	return nil
}

// decodeStructSeq is serde's derived visit_seq: a struct may also come as an array of its
// fields in order.
func (d treeDecoder) decodeStructSeq(a []any, rv reflect.Value, path string) error {
	fields := structFields(rv.Type())
	for i, f := range fields {
		fv := rv.Field(f.index)
		if i >= len(a) {
			if !f.def {
				return &serdeError{path: path, msg: fmt.Sprintf("invalid length %d, expected struct %s with %d elements", i, rv.Type().Name(), len(fields))}
			}
			if fv.Kind() == reflect.Slice && fv.IsNil() {
				fv.Set(reflect.MakeSlice(fv.Type(), 0, 0))
			}
			continue
		}
		if err := d.decode(a[i], fv, fmt.Sprintf("%s[%d]", path, i)); err != nil {
			return err
		}
	}
	if len(a) > len(fields) {
		return &serdeError{path: path, trailing: len(a)}
	}
	return nil
}

// fromValue is serde_json::from_value: a parsed tree into a typed value. Errors carry no path.
func fromValue(tree any, v any) error {
	err := treeDecoder{}.decode(tree, reflect.ValueOf(v).Elem(), "")
	var se *serdeError
	if errors.As(err, &se) {
		if se.trailing > 0 {
			return fmt.Errorf("invalid length %d, expected fewer elements in array", se.trailing)
		}
		return errors.New(se.msg)
	}
	return err
}

// jsonBodyError is how a request body failed to read as JSON: syntax (or end of input), or
// the wrong shape.
type jsonBodyError struct {
	syntax bool
	err    error
}

func (e *jsonBodyError) Error() string {
	if e.syntax {
		return "Failed to parse the request body as JSON: " + e.err.Error()
	}
	return "Failed to deserialize the JSON body into the target type: " + e.err.Error()
}

// decodeJSONBytes reads a request body into v like axum's Json extractor.
func decodeJSONBytes(data []byte, v any) error {
	tree, _, err := parseRaw(data)
	if err != nil {
		return &jsonBodyError{syntax: true, err: err}
	}
	if err := (treeDecoder{raw: true}).decode(tree, reflect.ValueOf(v).Elem(), ""); err != nil {
		var se *serdeError
		if errors.As(err, &se) && se.trailing > 0 {
			// serde_json reports this as a syntax error once the struct is read.
			return &jsonBodyError{syntax: true, err: errors.New("trailing characters")}
		}
		return &jsonBodyError{syntax: errors.As(err, &se) && se.syntax, err: err}
	}
	return nil
}

// ------------------------------------------------------------------ query strings and paths

// rustParseInt gives Rust's `str::parse` messages for whole numbers.
func rustParseInt(s string, signed bool) (int64, uint64, error) {
	if s == "" {
		return 0, 0, errors.New("cannot parse integer from empty string")
	}
	digits := s
	neg := false
	if digits[0] == '+' || digits[0] == '-' {
		neg = digits[0] == '-'
		digits = digits[1:]
		if digits == "" || (neg && !signed) {
			return 0, 0, errors.New("invalid digit found in string")
		}
	}
	for i := 0; i < len(digits); i++ {
		if digits[i] < '0' || digits[i] > '9' {
			return 0, 0, errors.New("invalid digit found in string")
		}
	}
	if signed {
		n, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			if neg {
				return 0, 0, errors.New("number too small to fit in target type")
			}
			return 0, 0, errors.New("number too large to fit in target type")
		}
		return n, 0, nil
	}
	u, err := strconv.ParseUint(strings.TrimPrefix(s, "+"), 10, 64)
	if err != nil {
		return 0, 0, errors.New("number too large to fit in target type")
	}
	return 0, u, nil
}

// decodeQuery reads a query string into v like serde_urlencoded (through axum's Query).
func decodeQuery(raw string, v any) error {
	pairs := map[string]string{}
	for _, part := range strings.Split(raw, "&") {
		if part == "" {
			continue
		}
		k, val, _ := strings.Cut(part, "=")
		k = queryUnescape(k)
		if _, dup := pairs[k]; dup {
			return fmt.Errorf("duplicate field `%s`", k)
		}
		pairs[k] = queryUnescape(val)
	}
	rv := reflect.ValueOf(v).Elem()
	for _, f := range structFields(rv.Type()) {
		s, ok := pairs[f.name]
		fv := rv.Field(f.index)
		if !ok {
			if !f.optional {
				return fmt.Errorf("missing field `%s`", f.name)
			}
			continue
		}
		target := fv
		if fv.Kind() == reflect.Pointer {
			target = reflect.New(fv.Type().Elem()).Elem()
		}
		switch target.Kind() {
		case reflect.String:
			if check := checkedTypes[target.Type()]; check != nil {
				if err := check(s); err != nil {
					return err
				}
			}
			target.SetString(s)
		case reflect.Int64:
			n, _, err := rustParseInt(s, true)
			if err != nil {
				return err
			}
			target.SetInt(n)
		case reflect.Int:
			_, u, err := rustParseInt(s, false)
			if err != nil {
				return err
			}
			if u > math.MaxInt {
				return errors.New("number too large to fit in target type")
			}
			target.SetInt(int64(u))
		case reflect.Uint64:
			_, u, err := rustParseInt(s, false)
			if err != nil {
				return err
			}
			target.SetUint(u)
		case reflect.Bool:
			switch s {
			case "true":
				target.SetBool(true)
			case "false":
				target.SetBool(false)
			default:
				return errors.New("provided string was not `true` or `false`")
			}
		default:
			return fmt.Errorf("unsupported query field %s", f.name)
		}
		if fv.Kind() == reflect.Pointer {
			p := reflect.New(fv.Type().Elem())
			p.Elem().Set(target)
			fv.Set(p)
		}
	}
	return nil
}

// queryUnescape is form-urlencoded decoding: '+' is a space and bad escapes stay as they are.
func queryUnescape(s string) string {
	s = strings.ReplaceAll(s, "+", " ")
	if !strings.Contains(s, "%") {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '%' && i+2 < len(s) && isHex(s[i+1]) && isHex(s[i+2]) {
			v, _ := strconv.ParseUint(s[i+1:i+3], 16, 8)
			b.WriteByte(byte(v))
			i += 2
			continue
		}
		b.WriteByte(s[i])
	}
	return strings.ToValidUTF8(b.String(), "\ufffd")
}

func isHex(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F'
}
