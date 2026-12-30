package server

import "testing"

func TestWhenWindowsKeepsOthersOut(t *testing.T) {
	const router, inside, public, private = true, false, true, false
	for _, c := range []struct {
		what     string
		networks []ownNetwork
		want     bool
	}{
		{"no network", nil, false},
		{"the church's network is private", []ownNetwork{{router, private}}, false},
		{"it's public", []ownNetwork{{router, public}}, true},
		{"it's public, and a private tunnel hid that", []ownNetwork{{router, public}, {inside, private}}, true},
		{"it's private, and virtual computers have a public one", []ownNetwork{{router, private}, {inside, public}}, false},
		{"others can use one of the two", []ownNetwork{{router, public}, {router, private}}, false},
		{"a network without a router, and it's public", []ownNetwork{{inside, public}}, true},
	} {
		if got := othersKeptOut(c.networks); got != c.want {
			t.Errorf("%s: %v", c.what, got)
		}
	}
}
