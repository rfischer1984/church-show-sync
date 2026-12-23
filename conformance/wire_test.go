package conformance

// Wire details checked against the Rust server by hand when the Go server was reviewed: how
// floats are written back, which JSON bodies serde_json refuses, and how file downloads
// answer range requests. They pass against both binaries.

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
)

func TestFloatsComeBackAsSerdeWritesThem(t *testing.T) {
	s := newT(t)
	s.user("a@x.org")
	tok := s.login("a@x.org", "churchshow", "Mac")
	space := s.personal(tok)
	floats := `[1e16,2e300,1.2345678901234568e29,1.2345678901234566e16,1e15,1e17,1e-5,1e-6,1e-7,` +
		`0.0001,1.5e-10,1e21,5e-324,1.7976931348623157e308,-1e16,-1e-7,0.1,100.0,12345678901234567.0,-0.0]`
	want := `[1e+16,2e+300,1.2345678901234568e+29,1.2345678901234566e+16,1000000000000000.0,1e+17,0.00001,` +
		`1e-6,1e-7,0.0001,1.5e-10,1e+21,5e-324,1.7976931348623157e+308,-1e+16,-1e-7,0.1,100.0,` +
		`1.2345678901234566e+16,-0.0]`
	body := fmt.Sprintf(`{"ops":[{"op_id":"f1","id":"s1","space":%q,"kind":"song","base_rev":0,"name":"x","body":{"n":%s}}]}`, space, floats)
	first := s.call("POST", "/v1/push", tok, []byte(body))
	eq(t, first.Code, 200, string(first.Bytes))
	eq(t, get(first.V, "results", 0, "status"), "ok")

	r := s.changes(tok, space, 0)
	if !bytes.Contains(r.Bytes, []byte(`"body":{"n":`+want+`}`)) {
		t.Fatalf("floats came back as\n%s\nwant %s", r.Bytes, want)
	}

	// The same op sent again is recognised as the same change.
	again := s.call("POST", "/v1/push", tok, []byte(body))
	eq(t, again.V, first.V)
	eq(t, len(arr(get(s.changes(tok, space, 0).V, "changes"))), 1)
}

func TestBodiesSerdeRefusesAreRefused(t *testing.T) {
	s := newT(t)
	s.user("a@x.org")
	tok := s.login("a@x.org", "churchshow", "Mac")
	space := s.personal(tok)
	op := func(body string) string {
		return fmt.Sprintf(`{"ops":[{"op_id":"o1","id":"s1","space":%q,"kind":"song","base_rev":0,"name":"x","body":%s}]}`, space, body)
	}
	nested := func(n int) string { return strings.Repeat("[", n) + strings.Repeat("]", n) }
	refused := map[string]string{
		// The push body already has 3 levels (object, ops list, op) before the song body.
		"128 levels deep":          op(nested(125)),
		"128 levels at the top":    nested(128),
		"lone leading surrogate":   op(`"\ud800"`),
		"lone trailing surrogate":  op(`"\udc00"`),
		"surrogate then non-low":   op(`"\ud800\u0041"`),
		"invalid UTF-8":            op("\"\xff\""),
		"UTF-8 encoded surrogate":  op("\"\xed\xa0\x80\""),
		"invalid UTF-8 in a key":   op("{\"\xff\":1}"),
		"unknown key not UTF-8":    "{\"ops\":[],\"\xff\":1}",
		"control character":        op("\"a\x01b\""),
		"a field given twice":      `{"ops":[],"ops":[]}`,
		"login field given twice":  `{"email":"a@x.org","email":"a@x.org","password":"` + PW + `","app":"churchshow","device":"Mac"}`,
		"number out of f64 range":  op(`1e999`),
		"garbage before the value": `x{"ops":[]}`,
	}
	for name, body := range refused {
		uri := "/v1/push"
		if strings.HasPrefix(name, "login") {
			uri = "/v1/login"
		}
		r := s.call("POST", uri, tok, []byte(body))
		msg, _ := get(r.V, "error").(string)
		if r.Code != 400 || !strings.HasPrefix(msg, "The request isn't in the expected form: ") {
			t.Errorf("%s: %d %s", name, r.Code, r.Bytes)
		}
	}

	accepted := map[string]string{
		"127 levels deep":                     op(nested(124)),
		"a surrogate pair":                    op(`"\ud83d\ude00"`),
		"a repeated key in a body object":     op(`{"a":1,"a":2}`),
		"a repeated unknown field":            `{"ops":[],"zz":1,"zz":2}`,
		"an unknown field nested deeply":      `{"ops":[],"zz":` + nested(200) + `}`,
		"a lone surrogate in a skipped field": `{"ops":[],"zz":"\ud800"}`,
		"invalid UTF-8 in a skipped field":    "{\"ops\":[],\"zz\":\"\xff\"}",
		"a huge number in a skipped field":    `{"ops":[],"zz":1e999}`,
		"text after the value":                `{"ops":[]} trailing`,
	}
	for name, body := range accepted {
		r := s.call("POST", "/v1/push", tok, []byte(body))
		if r.Code != 200 {
			t.Errorf("%s: %d %s", name, r.Code, r.Bytes)
		}
	}
}

func TestDownloadsAnswerRangesLikeServeFile(t *testing.T) {
	s := newT(t)
	s.user("a@x.org")
	tok := s.login("a@x.org", "churchshow", "Mac")
	file := []byte("hello world, this is a blob")
	code, h := s.upload(tok, file)
	eq(t, code, 201)
	uri := "/v1/blobs/" + h
	size := len(file)

	cases := []struct {
		rng, contentRange string
		code              int
		body              string
	}{
		{"bytes=0-1,3-4", fmt.Sprintf("bytes */%d", size), 416, "Cannot serve multipart range requests"},
		{"bytes=0-1, 3-4", fmt.Sprintf("bytes */%d", size), 416, "Cannot serve multipart range requests"},
		{"bytes=0-1,0-1", fmt.Sprintf("bytes */%d", size), 416, ""},
		{"bytes=100-", fmt.Sprintf("bytes */%d", size), 416, ""},
		{"bytes=27-", fmt.Sprintf("bytes */%d", size), 416, ""},
		{"bytes=5-2", fmt.Sprintf("bytes */%d", size), 416, ""},
		{"bytes=-0", fmt.Sprintf("bytes */%d", size), 416, ""},
		{"bytes=-28", fmt.Sprintf("bytes */%d", size), 416, ""},
		{"bytes=abc", fmt.Sprintf("bytes */%d", size), 416, ""},
		{"items=0-1", fmt.Sprintf("bytes */%d", size), 416, ""},
		{"bytes= 0-1", fmt.Sprintf("bytes */%d", size), 416, ""},
		{"bytes=01-2", fmt.Sprintf("bytes */%d", size), 416, ""},
		{"bytes=-5", fmt.Sprintf("bytes 22-26/%d", size), 206, " blob"},
		{"bytes=-27", fmt.Sprintf("bytes 0-26/%d", size), 206, string(file)},
		{"bytes=26-", fmt.Sprintf("bytes 26-26/%d", size), 206, "b"},
		{"bytes=0-100", fmt.Sprintf("bytes 0-26/%d", size), 206, string(file)},
	}
	for _, c := range cases {
		r := s.do("GET", uri, tok, nil, "range", c.rng)
		if r.Code != c.code || r.Header.Get("content-range") != c.contentRange || string(r.Bytes) != c.body {
			t.Errorf("%s: %d %q %q", c.rng, r.Code, r.Header.Get("content-range"), r.Bytes)
		}
		eq(t, r.Header.Get("accept-ranges"), "bytes", c.rng)
		eq(t, r.Header.Get("content-type"), "application/octet-stream", c.rng)
	}

	// Dates with the wrong weekday are ignored, as the httpdate crate does.
	eq(t, s.do("GET", uri, tok, nil, "if-unmodified-since", "Thu, 21 Dec 2000 15:21:20 GMT").Code, 412)
	eq(t, s.do("GET", uri, tok, nil, "if-unmodified-since", "Mon, 21 Dec 2000 15:21:20 GMT").Code, 200)
	eq(t, s.do("GET", uri, tok, nil, "if-modified-since", "Mon, 21 Dec 2099 15:21:20 GMT").Code, 304)
}

// One push of many ops counts each applied op's body against the quota (4 MB here), frees a
// deleted or replaced body for the ops after it, and refuses the ones that don't fit.
func TestOnePushCountsEveryOpAgainstTheQuota(t *testing.T) {
	s := newT(t)
	s.user("a@x.org")
	tok := s.login("a@x.org", "churchshow", "Mac")
	space := s.personal(tok)
	text := strings.Repeat("x", 200_000)
	body := func(op, id string, base int64) M {
		return M{"op_id": op, "id": id, "space": space, "kind": "song", "base_rev": base, "name": id, "body": M{"t": text}}
	}
	push := func(ops ...any) []any {
		r := s.json("POST", "/v1/push", tok, M{"ops": ops})
		eq(t, r.Code, 200, string(r.Bytes))
		return arr(get(r.V, "results"))
	}
	var ops []any
	for i := range 25 {
		ops = append(ops, body(fmt.Sprintf("op%d", i), fmt.Sprintf("s%d", i), 0))
	}
	results := push(ops...)
	reason := get(results, 20, "reason")
	for i, r := range results {
		want := "ok"
		if i >= 20 {
			want = "denied"
			eq(t, get(r, "reason"), reason, i)
		}
		eq(t, get(r, "status"), want, i)
	}
	if reason == nil {
		t.Fatal("no reason given")
	}

	results = push(
		M{"op_id": "del0", "id": "s0", "space": space, "kind": "song", "base_rev": 1, "deleted": true},
		body("new30", "s30", 0),
		body("new31", "s31", 0),
		body("edit1", "s1", 1),
	)
	eq(t, []any{get(results, 0, "status"), get(results, 1, "status"), get(results, 2, "status"), get(results, 3, "status")},
		[]any{"ok", "ok", "denied", "ok"})
}
