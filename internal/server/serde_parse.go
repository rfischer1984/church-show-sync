package server

// The JSON reader behind decodeJSONBytes and parseJSONTree, with serde_json's input rules.
//
// serde_json reads a body in one pass, driven by the type it fills, so what it checks depends
// on where a value sits:
//   - a value that's read (a struct field, a serde_json::Value, a list item) must have valid
//     strings (no lone surrogate in a \u escape, valid UTF-8) and numbers in f64 range, and
//     may be nested at most 127 containers deep, counted from the top of the body;
//   - a value that's skipped (an unknown field) is only checked for syntax: control
//     characters and bad escapes, not surrogates, UTF-8, number range or depth;
//   - object keys of a struct are always read, so a bad key fails even for an unknown field;
//   - a struct field given twice is refused; a serde_json::Value object keeps the last.
//
// parseRaw does the syntax pass and keeps what can only be judged later in the tree: strings
// it can't accept (badString), containers past the depth limit (tooDeep), objects with their
// keys in order and duplicates kept (*rawObject), and numbers unchecked. decodeTree and
// materialize then fail only on what they actually read.

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// jsonDepthLimit is serde_json's recursion limit: the 128th nested container fails.
const jsonDepthLimit = 128

// rawObject is an object as written: keys in order, duplicates kept. keyErr[i] is set when
// key i isn't a string serde_json accepts.
type rawObject struct {
	keys   []string
	keyErr []*rawError
	vals   []any
}

// badString is a string serde_json refuses once it reads it.
type badString struct{ err *rawError }

// tooDeep is a container past the recursion limit, skipped by the parser.
type tooDeep struct{ err *rawError }

// rawError is a syntax error with serde_json's wording and position.
type rawError struct {
	msg       string
	line, col int
}

func (e *rawError) Error() string {
	return fmt.Sprintf("%s at line %d column %d", e.msg, e.line, e.col)
}

type rawParser struct {
	data []byte
	pos  int
}

func (p *rawParser) errAt(pos int, msg string) *rawError {
	line, col := 1, 0
	for i := 0; i < pos && i < len(p.data); i++ {
		if p.data[i] == '\n' {
			line, col = line+1, 0
		} else {
			col++
		}
	}
	return &rawError{msg, line, col}
}

func (p *rawParser) fail(msg string) *rawError { return p.errAt(p.pos, msg) }

func (p *rawParser) skipSpace() {
	for p.pos < len(p.data) {
		switch p.data[p.pos] {
		case ' ', '\t', '\n', '\r':
			p.pos++
		default:
			return
		}
	}
}

// parseRaw reads the first JSON value in data and returns it with the offset just after it.
func parseRaw(data []byte) (any, int, error) {
	p := &rawParser{data: data}
	v, err := p.value(1)
	if err != nil {
		return nil, 0, err
	}
	return v, p.pos, nil
}

// value reads one value; depth is the nesting level a container here would have.
func (p *rawParser) value(depth int) (any, error) {
	p.skipSpace()
	if p.pos >= len(p.data) {
		return nil, p.fail("EOF while parsing a value")
	}
	switch c := p.data[p.pos]; {
	case c == '{' || c == '[':
		if depth >= jsonDepthLimit {
			at := p.pos + 1
			if err := p.skipDeep(); err != nil {
				return nil, err
			}
			return tooDeep{p.errAt(at, "recursion limit exceeded")}, nil
		}
		if c == '[' {
			return p.array(depth)
		}
		return p.object(depth)
	case c == '"':
		s, bad, err := p.str()
		if err != nil {
			return nil, err
		}
		if bad != nil {
			return badString{bad}, nil
		}
		return s, nil
	case c == 't':
		return true, p.ident("true")
	case c == 'f':
		return false, p.ident("false")
	case c == 'n':
		return nil, p.ident("null")
	case c == '-' || c >= '0' && c <= '9':
		return p.number()
	}
	return nil, p.fail("expected value")
}

func (p *rawParser) ident(word string) error {
	for i := 0; i < len(word); i++ {
		if p.pos >= len(p.data) {
			return p.fail("EOF while parsing a value")
		}
		if p.data[p.pos] != word[i] {
			return p.fail("expected ident")
		}
		p.pos++
	}
	return nil
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

func (p *rawParser) number() (any, error) {
	start := p.pos
	if p.data[p.pos] == '-' {
		p.pos++
	}
	digits := func() bool {
		n := 0
		for p.pos < len(p.data) && isDigit(p.data[p.pos]) {
			p.pos++
			n++
		}
		return n > 0
	}
	if p.pos >= len(p.data) {
		return nil, p.fail("EOF while parsing a value")
	}
	if p.data[p.pos] == '0' {
		p.pos++
		if p.pos < len(p.data) && isDigit(p.data[p.pos]) {
			return nil, p.fail("invalid number")
		}
	} else if !digits() {
		return nil, p.fail("invalid number")
	}
	if p.pos < len(p.data) && p.data[p.pos] == '.' {
		p.pos++
		if !digits() {
			return nil, p.fail("invalid number")
		}
	}
	if p.pos < len(p.data) && (p.data[p.pos] == 'e' || p.data[p.pos] == 'E') {
		p.pos++
		if p.pos < len(p.data) && (p.data[p.pos] == '+' || p.data[p.pos] == '-') {
			p.pos++
		}
		if !digits() {
			return nil, p.fail("invalid number")
		}
	}
	return json.Number(p.data[start:p.pos]), nil
}

func (p *rawParser) array(depth int) (any, error) {
	p.pos++ // [
	out := []any{}
	p.skipSpace()
	if p.pos < len(p.data) && p.data[p.pos] == ']' {
		p.pos++
		return out, nil
	}
	for {
		v, err := p.value(depth + 1)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
		p.skipSpace()
		if p.pos >= len(p.data) {
			return nil, p.fail("EOF while parsing a list")
		}
		switch p.data[p.pos] {
		case ',':
			p.pos++
		case ']':
			p.pos++
			return out, nil
		default:
			return nil, p.fail("expected `,` or `]`")
		}
	}
}

func (p *rawParser) object(depth int) (any, error) {
	p.pos++ // {
	out := &rawObject{}
	p.skipSpace()
	if p.pos < len(p.data) && p.data[p.pos] == '}' {
		p.pos++
		return out, nil
	}
	for {
		p.skipSpace()
		if p.pos >= len(p.data) {
			return nil, p.fail("EOF while parsing an object")
		}
		if p.data[p.pos] != '"' {
			return nil, p.fail("key must be a string")
		}
		k, bad, err := p.str()
		if err != nil {
			return nil, err
		}
		p.skipSpace()
		if p.pos >= len(p.data) {
			return nil, p.fail("EOF while parsing an object")
		}
		if p.data[p.pos] != ':' {
			return nil, p.fail("expected `:`")
		}
		p.pos++
		v, err := p.value(depth + 1)
		if err != nil {
			return nil, err
		}
		out.keys = append(out.keys, k)
		out.keyErr = append(out.keyErr, bad)
		out.vals = append(out.vals, v)
		p.skipSpace()
		if p.pos >= len(p.data) {
			return nil, p.fail("EOF while parsing an object")
		}
		switch p.data[p.pos] {
		case ',':
			p.pos++
		case '}':
			p.pos++
			return out, nil
		default:
			return nil, p.fail("expected `,` or `}`")
		}
	}
}

// hex4 reads the four hex digits of a \u escape.
func (p *rawParser) hex4() (rune, error) {
	var n rune
	for range 4 {
		if p.pos >= len(p.data) {
			return 0, p.fail("EOF while parsing a string")
		}
		c := p.data[p.pos]
		var d byte
		switch {
		case isDigit(c):
			d = c - '0'
		case c >= 'a' && c <= 'f':
			d = c - 'a' + 10
		case c >= 'A' && c <= 'F':
			d = c - 'A' + 10
		default:
			return 0, p.fail("invalid escape")
		}
		n = n<<4 | rune(d)
		p.pos++
	}
	return n, nil
}

// str reads a string at p.pos (on the opening quote). A syntax error (control character,
// bad escape, end of input) fails at once; a lone surrogate or invalid UTF-8 comes back as
// bad, to fail only if the string is read.
func (p *rawParser) str() (string, *rawError, error) {
	p.pos++ // "
	var b strings.Builder
	var bad *rawError
	markBad := func(msg string) {
		if bad == nil {
			bad = p.fail(msg)
		}
	}
	for {
		if p.pos >= len(p.data) {
			return "", nil, p.fail("EOF while parsing a string")
		}
		c := p.data[p.pos]
		switch {
		case c == '"':
			p.pos++
			return b.String(), bad, nil
		case c < 0x20:
			return "", nil, p.fail("control character (\\u0000-\\u001F) found while parsing a string")
		case c == '\\':
			p.pos++
			if p.pos >= len(p.data) {
				return "", nil, p.fail("EOF while parsing a string")
			}
			e := p.data[p.pos]
			p.pos++
			switch e {
			case '"', '\\', '/':
				b.WriteByte(e)
			case 'b':
				b.WriteByte('\b')
			case 'f':
				b.WriteByte('\f')
			case 'n':
				b.WriteByte('\n')
			case 'r':
				b.WriteByte('\r')
			case 't':
				b.WriteByte('\t')
			case 'u':
				r, err := p.hex4()
				if err != nil {
					return "", nil, err
				}
				switch {
				case r >= 0xDC00 && r <= 0xDFFF:
					markBad("lone leading surrogate in hex escape")
				case r >= 0xD800 && r <= 0xDBFF:
					if p.pos+1 >= len(p.data) || p.data[p.pos] != '\\' || p.data[p.pos+1] != 'u' {
						markBad("unexpected end of hex escape")
						continue
					}
					p.pos += 2
					r2, err := p.hex4()
					if err != nil {
						return "", nil, err
					}
					if r2 < 0xDC00 || r2 > 0xDFFF {
						markBad("lone leading surrogate in hex escape")
						continue
					}
					b.WriteRune(utf16.DecodeRune(r, r2))
				default:
					b.WriteRune(r)
				}
			default:
				p.pos--
				return "", nil, p.fail("invalid escape")
			}
		case c < utf8.RuneSelf:
			b.WriteByte(c)
			p.pos++
		default:
			r, size := utf8.DecodeRune(p.data[p.pos:])
			if r == utf8.RuneError && size <= 1 {
				markBad("invalid unicode code point")
				p.pos++
				continue
			}
			b.Write(p.data[p.pos : p.pos+size])
			p.pos += size
		}
	}
}

// skipDeep steps over a container without building it (serde_json's ignore_value does the
// same without a depth limit), checking only its syntax. It keeps a stack rather than
// recursing, so a body nested millions deep can't exhaust the goroutine's stack.
func (p *rawParser) skipDeep() error {
	var stack []byte // the closing bracket of each open container
	for {
		// A value is expected here.
		p.skipSpace()
		if p.pos >= len(p.data) {
			return p.fail("EOF while parsing a value")
		}
		switch c := p.data[p.pos]; c {
		case '[', '{':
			p.pos++
			closer := byte(']')
			if c == '{' {
				closer = '}'
			}
			stack = append(stack, closer)
			p.skipSpace()
			if p.pos < len(p.data) && p.data[p.pos] == closer {
				p.pos++
				stack = stack[:len(stack)-1]
				break
			}
			if closer == '}' {
				if err := p.skipKey(); err != nil {
					return err
				}
			}
			continue
		default:
			if _, err := p.value(0); err != nil {
				return err
			}
		}
		// After a value: close containers or move to the next item.
		for {
			if len(stack) == 0 {
				return nil
			}
			p.skipSpace()
			if p.pos >= len(p.data) {
				return p.fail("EOF while parsing a value")
			}
			c := p.data[p.pos]
			closer := stack[len(stack)-1]
			if c == closer {
				p.pos++
				stack = stack[:len(stack)-1]
				continue
			}
			if c != ',' {
				return p.fail(fmt.Sprintf("expected `,` or `%c`", closer))
			}
			p.pos++
			if closer == '}' {
				if err := p.skipKey(); err != nil {
					return err
				}
			}
			break
		}
	}
}

func (p *rawParser) skipKey() error {
	p.skipSpace()
	if p.pos >= len(p.data) {
		return p.fail("EOF while parsing an object")
	}
	if p.data[p.pos] != '"' {
		return p.fail("key must be a string")
	}
	if _, _, err := p.str(); err != nil {
		return err
	}
	p.skipSpace()
	if p.pos >= len(p.data) || p.data[p.pos] != ':' {
		return p.fail("expected `:`")
	}
	p.pos++
	return nil
}

// syntaxError is a serde_json syntax-class error met while reading a value (bad string,
// too deep, number out of range).
type syntaxError struct{ err error }

func (e *syntaxError) Error() string { return e.err.Error() }

// materialize turns a value from parseRaw into the plain tree a Value holds (nil, bool,
// string, json.Number, []any, map[string]any), failing on what serde_json refuses when it
// reads a serde_json::Value. Arrays are rewritten in place: only call it on a fresh parse.
func materialize(node any) (any, error) {
	switch t := node.(type) {
	case badString:
		return nil, &syntaxError{t.err}
	case tooDeep:
		return nil, &syntaxError{t.err}
	case json.Number:
		if _, err := classifyNumber(string(t)); err != nil {
			return nil, &syntaxError{err}
		}
		return t, nil
	case []any:
		for i, e := range t {
			v, err := materialize(e)
			if err != nil {
				return nil, err
			}
			t[i] = v
		}
		return t, nil
	case *rawObject:
		m := make(map[string]any, len(t.keys))
		for i, k := range t.keys {
			if t.keyErr[i] != nil {
				return nil, &syntaxError{t.keyErr[i]}
			}
			v, err := materialize(t.vals[i])
			if err != nil {
				return nil, err
			}
			m[k] = v // a repeated key keeps the last value, as serde_json's Map does
		}
		return m, nil
	}
	return node, nil
}
