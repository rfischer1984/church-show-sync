package server

// Limits for the ordinary listener, so connections that ask for nothing can't use up the files the
// system lets the server have open.
//
// Most callers come through a proxy, so they all have its address, and a held request looks like any
// other. That's why nobody is refused here and no request that has started is ended.

import (
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"
)

const (
	// webAskTime is how long a caller may take to send a request's headers, also the first one's
	// after connecting.
	webAskTime = 30 * time.Second
	// webIdleTime is how long a connection stays open between requests. Caddy closes its own after 2
	// minutes and Cloudflare's tunnel after 90 seconds. It's best that they do it first, because a
	// request could already be on its way.
	webIdleTime = 3 * time.Minute
)

// WebServer is the server for the ordinary listener.
func WebServer(a *App) *http.Server {
	idle := &idleConns{max: idleLimitFor(openFiles()), conns: map[net.Conn]idleConn{}}
	return &http.Server{Handler: Router(a), ReadHeaderTimeout: webAskTime, IdleTimeout: webIdleTime, ConnState: idle.changed}
}

// idleLimitFor leaves room beside the Local Connections' half (doorLimitsFor) for files.
func idleLimitFor(files uint64) int { return int(min(files/8*3, 2000)) }

// idleConns closes the connection that has been idle longest when more than max are open. Idle is
// between two requests, or before the first one has arrived.
type idleConns struct {
	max    int
	mu     sync.Mutex
	conns  map[net.Conn]idleConn
	count  uint64
	warned time.Time
}

type idleConn struct {
	idle bool
	// number puts the connections in the order they became idle.
	number uint64
}

// changed is http.Server's ConnState.
func (i *idleConns) changed(conn net.Conn, state http.ConnState) {
	i.mu.Lock()
	if state == http.StateClosed || state == http.StateHijacked {
		delete(i.conns, conn)
		i.mu.Unlock()
		return
	}
	i.count++
	i.conns[conn] = idleConn{idle: state != http.StateActive, number: i.count}
	var drop net.Conn
	if state == http.StateNew && len(i.conns) > i.max {
		for c, is := range i.conns {
			if is.idle && c != conn && (drop == nil || is.number < i.conns[drop].number) {
				drop = c
			}
		}
		delete(i.conns, drop)
	}
	warn := drop != nil && time.Since(i.warned) > time.Hour
	if warn {
		i.warned = time.Now()
	}
	i.mu.Unlock()
	if drop != nil {
		drop.Close()
	}
	if warn {
		slog.Warn("Too many connections are open, so ones that aren't asking for anything are being closed. Someone may be trying to hold up the server.")
	}
}
