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

// doorLimits is how many connections can be open: all of them, those that haven't signed in
// (strangers), and those from each caller.
//
// Church Show opens a connection for each request and one more to wait for signals, and with Docker
// a whole church can come from one address. So each is far above two for every computer.
type doorLimits struct{ all, strangers, each int }

// doorLimitsFor shares out the open files. Half are kept for the other listener, the database and
// stored files. A stranger can use two, for a connection and the app update it downloads.
func doorLimitsFor(files uint64) doorLimits {
	all := int(min(files/2, 1000))
	return doorLimits{all: all, strangers: all / 4, each: all * 3 / 4}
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
	from     string
	number   uint64
	signedIn bool // guarded by door.mu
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
// it. Computers that signed in are never dropped.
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
		if c.signedIn {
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
		slog.Warn(fmt.Sprintf("Local Connections are full: %d are open, and %d of those haven't signed in. The most are from %s. New ones take the place of the ones that haven't signed in.", len(d.conns), total, busiest))
	}
	return oldest[busiest], oldest[busiest] != nil
}

// close drops the strangers and lets nobody else in.
func (d *localDoor) close() {
	var drop []*localConn
	d.mu.Lock()
	d.closed = true
	for c := range d.conns {
		if !c.signedIn {
			drop = append(drop, c)
			delete(d.conns, c)
		}
	}
	d.mu.Unlock()
	for _, c := range drop {
		c.Conn.Close()
	}
}

func (c *localConn) markSignedIn() {
	c.door.mu.Lock()
	c.signedIn = true
	c.door.mu.Unlock()
}

func (c *localConn) Close() error {
	c.door.mu.Lock()
	delete(c.door.conns, c)
	c.door.mu.Unlock()
	return c.Conn.Close()
}
