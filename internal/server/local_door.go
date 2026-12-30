package server

// How many Local Connections can be open. Anybody on the network can open them, and each uses one
// of the files the system lets the server have open. Without a limit, a stranger could use them all
// and the other listener would stop answering too.

import (
	"context"
	"crypto/tls"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"sync"
	"time"
)

// doorLimits is how many connections can be open: all of them, strangers, and those from each caller.
// A stranger is a connection that can be dropped to make room: one that isn't signed in, or one more
// than a share.
//
// Church Show opens a connection for each request and one more to wait for signals, and with Docker
// a whole church can come from one address. So each is far above two for every computer.
//
// account is how many of one account are kept, and how many from one address. It's less than each, so
// however many accounts somebody has, there are places left at that address. It's plenty for one
// account on every computer, and more connections still work while there's room.
type doorLimits struct{ all, strangers, each, account int }

// doorLimitsFor shares out the open files. Half are kept for the other listener, the database and
// stored files. A stranger can use two, for a connection and the app update it downloads.
func doorLimitsFor(files uint64) doorLimits {
	all := int(min(files/2, 1000))
	return doorLimits{all: all, strangers: all / 4, each: all * 3 / 4, account: all / 2}
}

// localDoor is the open connections.
type localDoor struct {
	limits doorLimits
	mu     sync.Mutex
	conns  map[*localConn]struct{}
	// count numbers the connections, oldest first.
	count  uint64
	closed bool
	// warned is when the log last said that the door was full.
	warned time.Time
}

type localConn struct {
	net.Conn
	door *localDoor
	// from is who the caller is to the limits (LimitKey).
	from   string
	number uint64

	// The rest is guarded by door.mu.

	// account and device are who signed in last, or "".
	account, device ID
	// kept is whether it can't be dropped to make room.
	kept bool
	// waiting is whether it's between two requests.
	waiting bool
	// over is whether to close it after the request that's running.
	over bool
}

// localConnKey is the localConn in a request's context.
type localConnKey struct{}

// withLocalConn puts a connection in the context of its requests.
func withLocalConn(ctx context.Context, conn net.Conn) context.Context {
	return context.WithValue(ctx, localConnKey{}, conn.(*tls.Conn).NetConn())
}

func newLocalDoor(limits doorLimits) *localDoor {
	return &localDoor{limits: limits, conns: map[*localConn]struct{}{}}
}

// admit lets a connection in, or closes it and gives nil. When there's no room, a stranger makes
// it. The others are never dropped.
func (d *localDoor) admit(conn net.Conn, ip netip.Addr) *localConn {
	c := &localConn{Conn: conn, door: d, from: LimitKey(ip.Unmap())}
	d.mu.Lock()
	drop, ok := d.room(c.from)
	if ok {
		if drop != nil {
			delete(d.conns, drop)
		}
		d.count++
		c.number = d.count
		d.conns[c] = struct{}{}
	}
	d.mu.Unlock()
	if drop != nil {
		drop.Conn.Close()
	}
	if !ok {
		conn.Close()
		return nil
	}
	return c
}

// room is whether there's room for one more from this caller, and the stranger to drop for it. If
// the caller has its share, that's its own oldest one. Otherwise it's the oldest of the caller with
// the most. Call it with d.mu held.
func (d *localDoor) room(from string) (drop *localConn, ok bool) {
	if d.closed {
		return nil, false
	}
	each := 0
	strangers, oldest := map[string]int{}, map[string]*localConn{}
	total := 0
	for c := range d.conns {
		if c.from == from {
			each++
		}
		if c.kept {
			continue
		}
		total++
		strangers[c.from]++
		if o := oldest[c.from]; o == nil || c.number < o.number {
			oldest[c.from] = c
		}
	}
	busiest := from
	switch {
	case each >= d.limits.each:
	case total >= d.limits.strangers || len(d.conns) >= d.limits.all:
		for who, n := range strangers {
			if n > strangers[busiest] || n == strangers[busiest] && oldest[who].number < oldest[busiest].number {
				busiest = who
			}
		}
	default:
		return nil, true
	}
	if time.Since(d.warned) > time.Hour {
		d.warned = time.Now()
		slog.Warn(fmt.Sprintf("Local Connections are full: %d are open, and %d of those haven't signed in or are more than one account or address keeps. The most are from %s. New ones take their place.", len(d.conns), total, busiest))
	}
	return oldest[busiest], oldest[busiest] != nil
}

// close drops the strangers and lets nobody else in.
func (d *localDoor) close() {
	var drop []*localConn
	d.mu.Lock()
	d.closed = true
	for c := range d.conns {
		if !c.kept {
			drop = append(drop, c)
			delete(d.conns, c)
		}
	}
	d.mu.Unlock()
	for _, c := range drop {
		c.Conn.Close()
	}
}

// signedIn notes who the connection is, and keeps it from being dropped if there's some share left.
// Places for strangers are never given away, because everybody who comes is one at first.
func (c *localConn) signedIn(account, device ID) {
	d := c.door
	d.mu.Lock()
	defer d.mu.Unlock()
	c.device = device
	if c.kept && c.account == account {
		return
	}
	c.account, c.kept = account, false
	all, ofAccount, ofCaller := 0, 0, 0
	for other := range d.conns {
		if !other.kept {
			continue
		}
		all++
		if other.account == account {
			ofAccount++
		}
		if other.from == c.from {
			ofCaller++
		}
	}
	c.kept = max(ofAccount, ofCaller) < d.limits.account && all < d.limits.all-d.limits.strangers
}

// refused notes that a request on the connection wasn't signed in.
func (c *localConn) refused() {
	c.door.mu.Lock()
	c.kept = false
	c.door.mu.Unlock()
}

// idle notes whether the connection is between two requests, and gives whether it should end now.
func (c *localConn) idle(waiting bool) (end bool) {
	c.door.mu.Lock()
	defer c.door.mu.Unlock()
	c.waiting = waiting
	return waiting && c.over
}

// localConnState is http.Server's ConnState.
func localConnState(conn net.Conn, state http.ConnState) {
	if state != http.StateIdle && state != http.StateActive {
		return
	}
	if conn.(*tls.Conn).NetConn().(*localConn).idle(state == http.StateIdle) {
		conn.Close()
	}
}

// anySignedIn is whether some computer signed in on a connection that's open.
func (d *localDoor) anySignedIn() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	for c := range d.conns {
		if c.device != "" {
			return true
		}
	}
	return false
}

// signOut ends the connections of computers that aren't signed in any more, and gives their
// accounts. One with a request running can be dropped at once, and ends after the answer.
func (d *localDoor) signOut(still func(device ID) bool) []ID {
	var end []*localConn
	var accounts []ID
	d.mu.Lock()
	for c := range d.conns {
		if c.device == "" || c.over || still(c.device) {
			continue
		}
		c.kept, c.over = false, true
		if !slices.Contains(accounts, c.account) {
			accounts = append(accounts, c.account)
		}
		if c.waiting {
			end = append(end, c)
		}
	}
	d.mu.Unlock()
	for _, c := range end {
		c.Close()
	}
	return accounts
}

// mayHaveSignedOut is for after a change that can sign out some of a person's computers. Their held
// requests are answered and their Local Connections end.
func (a *App) mayHaveSignedOut(user ID) {
	a.Signals.mayHaveSignedOut(user)
	a.endSignedOut()
}

// endSignedOut ends the Local Connections of every computer that isn't signed in any more. It also
// runs every localRound, because a command beside the server can sign computers out too.
func (a *App) endSignedOut() {
	a.local.mu.Lock()
	on := a.local.on
	a.local.mu.Unlock()
	if on == nil || !on.door.anySignedIn() {
		return
	}
	var devices map[ID]bool
	if err := a.DB.Run(func(c *Conn) (err error) { devices, err = accountsSignedIn(c); return }); err != nil {
		slog.Error("checking who is signed in failed: " + err.Error())
		return
	}
	for _, user := range on.door.signOut(func(device ID) bool { return devices[device] }) {
		a.Signals.mayHaveSignedOut(user)
	}
}

func (c *localConn) Close() error {
	c.door.mu.Lock()
	delete(c.door.conns, c)
	c.door.mu.Unlock()
	return c.Conn.Close()
}
