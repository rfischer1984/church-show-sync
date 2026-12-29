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
	"net/netip"
	"sync"
	"time"
)

// doorLimits is how many connections can be open: all of them, strangers, and those from each caller.
// A stranger is a connection that can be dropped to make room: one that hasn't signed in, or one
// more than the account's share.
//
// Church Show opens a connection for each request and one more to wait for signals, and with Docker
// a whole church can come from one address. So each is far above two for every computer.
//
// account is less than each, so one account never keeps out the others at its address. It's plenty
// for one account on every computer, and more of its connections still work while there's room.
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
	// account is whose share this counts in, or "" for a stranger. Guarded by door.mu.
	account ID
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
		if c.account != "" {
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
		slog.Warn(fmt.Sprintf("Local Connections are full: %d are open, and %d of those haven't signed in or are more than one account's share. The most are from %s. New ones take their place.", len(d.conns), total, busiest))
	}
	return oldest[busiest], oldest[busiest] != nil
}

// close drops the strangers and lets nobody else in.
func (d *localDoor) close() {
	var drop []*localConn
	d.mu.Lock()
	d.closed = true
	for c := range d.conns {
		if c.account == "" {
			drop = append(drop, c)
			delete(d.conns, c)
		}
	}
	d.mu.Unlock()
	for _, c := range drop {
		c.Conn.Close()
	}
}

// signedIn keeps the connection from being dropped, if its account has some of its share left.
func (c *localConn) signedIn(account ID) {
	d := c.door
	d.mu.Lock()
	defer d.mu.Unlock()
	if c.account != "" {
		return
	}
	used := 0
	for other := range d.conns {
		if other.account == account {
			used++
		}
	}
	if used < d.limits.account {
		c.account = account
	}
}

func (c *localConn) Close() error {
	c.door.mu.Lock()
	delete(c.door.conns, c)
	c.door.mu.Unlock()
	return c.Conn.Close()
}
