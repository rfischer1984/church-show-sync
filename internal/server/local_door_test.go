package server

import (
	"fmt"
	"net"
	"net/netip"
	"testing"
)

// closable is a connection that only knows whether it's closed.
type closable struct {
	net.Conn
	closed bool
}

func (c *closable) Close() error {
	c.closed = true
	return nil
}

// doorTest lets callers in by name. A name is the caller's address and a letter, like "5a".
type doorTest struct {
	t     *testing.T
	door  *localDoor
	conns map[string]*localConn
}

func (d *doorTest) come(names ...string) {
	d.t.Helper()
	for _, name := range names {
		near := &closable{}
		from := netip.MustParseAddr("192.168.1." + name[:len(name)-1])
		if c := d.door.admit(near, from); c != nil {
			d.conns[name] = c
		}
	}
}

func (d *doorTest) signIn(names ...string) {
	for _, name := range names {
		d.conns[name].signedIn("account of " + ID(name))
	}
}

// inside checks who is connected.
func (d *doorTest) inside(want ...string) {
	d.t.Helper()
	open := map[string]bool{}
	for name, c := range d.conns {
		if !c.Conn.(*closable).closed {
			open[name] = true
		}
	}
	wanted := map[string]bool{}
	for _, name := range want {
		wanted[name] = true
	}
	if fmt.Sprint(open) != fmt.Sprint(wanted) {
		d.t.Fatalf("inside: %v, want %v", open, wanted)
	}
}

func newDoorTest(t *testing.T, limits doorLimits) *doorTest {
	return &doorTest{t: t, door: newLocalDoor(limits), conns: map[string]*localConn{}}
}

func TestTheOldestStrangerOfTheBusiestCallerMakesRoom(t *testing.T) {
	d := newDoorTest(t, doorLimits{all: 8, strangers: 4, each: 8, account: 8})
	d.come("5a", "6a", "6b", "6c")
	d.inside("5a", "6a", "6b", "6c")
	d.come("7a")
	d.inside("5a", "6b", "6c", "7a")
	d.come("6d")
	d.inside("5a", "6c", "6d", "7a")
}

func TestSignedInComputersKeepTheirConnections(t *testing.T) {
	d := newDoorTest(t, doorLimits{all: 4, strangers: 3, each: 4, account: 4})
	d.come("5a", "6a", "7a")
	d.signIn("5a", "6a", "7a")
	d.come("9a", "9b", "9c")
	d.inside("5a", "6a", "7a", "9c")
	d.signIn("9c")
	d.come("9d")
	d.inside("5a", "6a", "7a", "9c") // full of computers that signed in
	d.conns["5a"].Close()
	d.conns["5a"].Close() // twice, as net/http and TLS do
	d.come("9e", "9f")
	d.inside("6a", "7a", "9c", "9f")
}

func TestOneCallerCantFillEveryPlace(t *testing.T) {
	d := newDoorTest(t, doorLimits{all: 8, strangers: 8, each: 3, account: 3})
	d.come("5a", "5b", "5c")
	d.signIn("5a", "5b")
	d.come("5d")
	d.inside("5a", "5b", "5d")
	d.signIn("5d")
	d.come("5e", "6a")
	d.inside("5a", "5b", "5d", "6a")
}

// What's more than the share works like a stranger's connection: until somebody needs the place.
func TestOneAccountCantFillEveryPlace(t *testing.T) {
	d := newDoorTest(t, doorLimits{all: 5, strangers: 5, each: 5, account: 2})
	d.come("5a", "5b", "5c", "5d", "5e")
	for _, name := range []string{"5a", "5b", "5c", "5d", "5e"} {
		d.conns[name].signedIn("pat")
	}
	d.inside("5a", "5b", "5c", "5d", "5e")
	d.come("5f")
	d.conns["5f"].signedIn("sam")
	d.come("5g")
	d.inside("5a", "5b", "5e", "5f", "5g")
	d.conns["5a"].Close()
	d.conns["5e"].signedIn("pat") // its next request
	d.come("5h", "5i")
	d.inside("5b", "5e", "5f", "5h", "5i")
}

func TestAClosedDoorDropsStrangers(t *testing.T) {
	d := newDoorTest(t, doorLimits{all: 8, strangers: 8, each: 8, account: 8})
	d.come("5a", "6a")
	d.signIn("5a")
	d.door.close()
	d.inside("5a")
	d.come("7a")
	d.inside("5a")
}

func TestDoorLimitsLeaveRoomForTheOtherListener(t *testing.T) {
	for files, want := range map[uint64]doorLimits{
		256:     {all: 128, strangers: 32, each: 96, account: 64},
		1024:    {all: 512, strangers: 128, each: 384, account: 256},
		1 << 20: {all: 1000, strangers: 250, each: 750, account: 500},
		1 << 63: {all: 1000, strangers: 250, each: 750, account: 500},
	} {
		if got := doorLimitsFor(files); got != want {
			t.Errorf("%d open files: %+v, want %+v", files, got, want)
		}
	}
}
