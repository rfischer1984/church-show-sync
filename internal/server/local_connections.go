package server

// Local Connections: a second listener, for computers on the church's own network. It's TLS with
// the server's own key (identity.go), so it needs no web address. It has the app's routes, with the
// same accounts and permissions, but not the admin page.

import (
	"bytes"
	"context"
	"crypto/tls"
	"fmt"
	"log"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"
)

// LocalPort is the port for Local Connections.
const LocalPort = 47811

const (
	// localAskTime is how long a computer gets to finish the TLS handshake, and then to send each
	// request's headers. Bodies and answers can take longer: a big file or a held request does.
	localAskTime = 10 * time.Second
	// localIdleTime is how long a connection stays open between requests.
	localIdleTime = 2 * time.Minute
)

// serverName is what computers call this server in a list.
const serverName = "Church Show Sync"

// localConnections is the listener, while it's on. It can be started and stopped while the server
// runs.
type localConnections struct {
	mu sync.Mutex
	on *localListener // nil while off
}

type localListener struct {
	id   *localIdentity
	addr netip.AddrPort
	srv  *http.Server
	// endWaits ends the held requests.
	endWaits context.CancelFunc
}

// StartLocal turns Local Connections on.
func (a *App) StartLocal() error {
	a.local.mu.Lock()
	defer a.local.mu.Unlock()
	id, err := openIdentity(a.Config)
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", a.Config.LocalListen)
	if err != nil {
		return fmt.Errorf("can't listen on %s; is something else using that port?: %w", a.Config.LocalListen, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	on := &localListener{id: id, addr: ln.Addr().(*net.TCPAddr).AddrPort(), endWaits: cancel, srv: &http.Server{
		Handler:           LocalRouter(a),
		TLSConfig:         &tls.Config{Certificates: []tls.Certificate{id.cert}, MinVersion: tls.VersionTLS13},
		Protocols:         new(http.Protocols),
		ReadHeaderTimeout: localAskTime,
		IdleTimeout:       localIdleTime,
		BaseContext:       func(net.Listener) context.Context { return ctx },
		ErrorLog:          log.New(withoutHandshakes{}, "", 0),
	}}
	// One request at a time on each connection, as on the other listener.
	on.srv.Protocols.SetHTTP1(true)
	a.local.on = on
	slog.Info(fmt.Sprintf("Local Connections are on, port %d. Server Code: %s", on.addr.Port(), id.code))
	go func() {
		if err := on.srv.ServeTLS(ownNetworkOnly{ln}, "", ""); err != http.ErrServerClosed {
			slog.Error("Local Connections stopped: " + err.Error())
		}
	}()
	return nil
}

// StopLocal turns Local Connections off, once the requests that are running end. Held ones end now.
func (a *App) StopLocal() {
	a.local.mu.Lock()
	on := a.local.on
	a.local.on = nil
	a.local.mu.Unlock()
	if on != nil {
		on.endWaits()
		_ = on.srv.Shutdown(context.Background())
	}
}

// withoutHandshakes logs what net/http reports, except failed TLS handshakes. Anyone on the network
// can cause those, and so does Church Show when it only reads the server's key.
type withoutHandshakes struct{}

func (withoutHandshakes) Write(b []byte) (int, error) {
	if !bytes.HasPrefix(b, []byte("http: TLS handshake error")) {
		slog.Warn("Local Connections: " + strings.TrimSpace(string(b)))
	}
	return len(b), nil
}

// ------------------------------------------------------------------ who may connect

// ownNetworkOnly hangs up on callers from outside the church's own network before TLS starts, so an
// open port on a router doesn't publish the server.
type ownNetworkOnly struct{ net.Listener }

func (l ownNetworkOnly) Accept() (net.Conn, error) {
	for {
		conn, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		if from, err := netip.ParseAddrPort(conn.RemoteAddr().String()); err == nil && onOwnNetwork(from.Addr()) {
			return conn, nil
		}
		conn.Close()
	}
}

// onOwnNetwork: this computer, a private address (RFC 1918, IPv6 unique local) or a link-local one.
// 100.64.0.0/10 doesn't count. Internet providers use it between their customers' routers, so there
// it's other people.
func onOwnNetwork(ip netip.Addr) bool {
	ip = ip.Unmap()
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast()
}

// parseLocalAddress reads SYNC_LOCAL_ADDRESS, an address with or without a port.
func parseLocalAddress(s string) (string, error) {
	s = strings.TrimSpace(s)
	at, err := netip.ParseAddrPort(s)
	if err != nil {
		var ip netip.Addr
		ip, err = netip.ParseAddr(s)
		at = netip.AddrPortFrom(ip, LocalPort)
	}
	if err != nil || at.Port() == 0 || at.Addr().Zone() != "" || !onOwnNetwork(at.Addr()) {
		return "", fmt.Errorf("SYNC_LOCAL_ADDRESS must be an address on your own network, like 192.168.1.20 or 192.168.1.20:%d, not \"%s\"", LocalPort, s)
	}
	return at.String(), nil
}

// addresses is where computers can reach this listener, each with its port, IPv4 first. It looks
// each time, because a computer's addresses change. Link-local ones are left out: they rarely work
// from another computer.
func (l *localListener) addresses(cfg *Config) ([]string, error) {
	if cfg.LocalAddress != "" {
		return []string{cfg.LocalAddress}, nil
	}
	if !l.addr.Addr().IsUnspecified() {
		return []string{l.addr.String()}, nil
	}
	all, err := net.InterfaceAddrs()
	if err != nil {
		return nil, fmt.Errorf("couldn't read this computer's network addresses: %w", err)
	}
	v4, v6 := []string{}, []string{}
	for _, a := range all {
		p, err := netip.ParsePrefix(a.String())
		if err != nil || !p.Addr().Unmap().IsPrivate() {
			continue
		}
		at := netip.AddrPortFrom(p.Addr().Unmap(), l.addr.Port()).String()
		if p.Addr().Unmap().Is4() {
			v4 = append(v4, at)
		} else if l.addr.Addr().Is6() {
			v6 = append(v6, at)
		}
	}
	return append(v4, v6...), nil
}

// ------------------------------------------------------------------ routes

// LocalRouter is every route a Local Connection has. Forwarded addresses are dropped, so the
// caller's address is always the real one, whatever the settings say.
func LocalRouter(a *App) http.Handler {
	m := &Mux{}
	registerApp(m, a)
	m.Route(a, "GET /v1/hello", hello)
	m.HandleFunc("GET /admin", func(w http.ResponseWriter, r *http.Request) {
		_, port, _ := net.SplitHostPort(a.Config.Addr)
		http.Error(w, "The admin page doesn't open over a Local Connection. Open /admin at the server's Web Address, or in a browser on the computer the server runs on, usually at http://localhost:"+port+"/admin", http.StatusForbidden)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Header.Del("X-Forwarded-For")
		r.Header.Del("CF-Connecting-IP")
		m.ServeHTTP(w, r)
	})
}

// hello is for a computer that isn't signed in, to tell which server this is.
func hello(a *App, w http.ResponseWriter, r *http.Request) error {
	return answerRead(a, w, serviceErr, func(c *Conn) (*Hello, error) {
		id, err := serverID(c)
		return &Hello{ServerID: id, Name: serverName, Version: VersionString}, err
	})
}

// serverInfo is what a signed-in computer needs to find this server again at another address.
func serverInfo(a *App, w http.ResponseWriter, r *http.Request) error {
	if _, err := listeningSession(a, r); err != nil {
		return err
	}
	info := &ServerInfo{Name: serverName, LocalAddresses: []string{}}
	a.local.mu.Lock()
	on := a.local.on
	a.local.mu.Unlock()
	if on != nil {
		info.ServerCode, info.Key = &on.id.code, &on.id.key
		var err error
		if info.LocalAddresses, err = on.addresses(a.Config); err != nil {
			return err
		}
	}
	return answerRead(a, w, serviceErr, func(c *Conn) (_ *ServerInfo, err error) {
		info.ServerID, err = serverID(c)
		return info, err
	})
}
