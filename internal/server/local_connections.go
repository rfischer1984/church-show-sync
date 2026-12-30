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
	// localAskTime is how long a computer gets to finish the TLS handshake, then to send each
	// request's headers, and then the body when it isn't signed in. Other bodies and all answers
	// can take longer: a big file or a held request does.
	localAskTime = 10 * time.Second
	// localStallTime is how long a signed-in computer may send nothing in the middle of a body.
	localStallTime = time.Minute
	// localIdleTime is how long a connection stays open between requests.
	localIdleTime = 2 * time.Minute
)

const (
	// localEndTime is how long the requests that are running get to finish once Local Connections
	// are turned off.
	localEndTime = 5 * time.Minute
	// localRound is how often the server announces itself, tries again when it can't listen and looks
	// for computers that were signed out.
	localRound = 5 * time.Second
)

// localConnections is the running server's side. mu also covers saving the settings, so what the
// server does always matches what was saved last. Don't take it inside DB.Run.
type localConnections struct {
	mu       sync.Mutex
	serverID string
	set      localSettings
	on       *localListener // nil while off, and while problem says why it doesn't work
	problem  string
	// ending counts the listeners whose last requests are still running.
	ending sync.WaitGroup
	// wake asks for a round now.
	wake chan struct{}
}

type localListener struct {
	id   *localIdentity
	addr netip.AddrPort
	ln   net.Listener
	door *localDoor
	srv  *http.Server
	// endWaits ends the held requests.
	endWaits context.CancelFunc
}

// StartLocal reads the settings, and turns Local Connections on if they say so. If that doesn't
// work the server goes on without: computers can still use the Web Address.
func (a *App) StartLocal() error {
	l := &a.local
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := a.DB.Run(func(c *Conn) (err error) {
		if l.serverID, err = serverID(c); err != nil {
			return err
		}
		l.set, err = localLoad(c, a.Config)
		return err
	}); err != nil {
		return err
	}
	a.followLocal()
	return nil
}

// LocalConnections announces the server, and tries again when it can't listen, until stop is
// closed. Then it says goodbye, and returns once the requests that are running end.
func LocalConnections(a *App, stop <-chan struct{}) {
	l := &a.local
	said := announcer{to: a.Config.LocalAnnounceTo}
	round := time.NewTicker(localRound)
	defer round.Stop()
	for {
		guarded("announcing the server", func() {
			said.say(a.nextAnnouncement())
		})
		guarded("ending signed-out Local Connections", a.endSignedOut)
		round.Reset(localRound)
		select {
		case <-stop:
			said.say(nil)
			l.mu.Lock()
			a.endLocal()
			l.mu.Unlock()
			l.ending.Wait()
			return
		case <-l.wake:
		case <-round.C:
		}
	}
}

// nextAnnouncement is what to broadcast, once the listener is as the settings say.
func (a *App) nextAnnouncement() *announcement {
	a.local.mu.Lock()
	defer a.local.mu.Unlock()
	a.followLocal()
	return a.local.announcement()
}

// followLocal starts or stops the listener as the settings say. Call it with a.local.mu held.
func (a *App) followLocal() {
	l := &a.local
	if !l.set.On {
		l.problem = ""
		a.endLocal()
		return
	}
	if l.on != nil {
		return
	}
	on, err := a.listenLocally()
	if err != nil {
		if err.Error() != l.problem {
			slog.Error("Local Connections don't work: " + err.Error())
		}
		l.problem = err.Error()
		return
	}
	l.on, l.problem = on, ""
	// The code isn't only on the admin page, because without a Web Address that page may come over a
	// connection somebody else on the network can change.
	slog.Info(fmt.Sprintf("Local Connections are on, port %d. Server Code: %s", on.addr.Port(), on.id.code))
}

func (a *App) listenLocally() (*localListener, error) {
	id, err := openIdentity(a.Config)
	if err != nil {
		return nil, err
	}
	ln, err := net.Listen("tcp", a.Config.LocalListen)
	if err != nil {
		where := a.Config.LocalListen
		if strings.HasPrefix(where, ":") {
			where = "port " + where[1:]
		}
		return nil, fmt.Errorf("The server can't listen on %s. Another program may be using that port. (%w)", where, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	on := &localListener{id: id, addr: ln.Addr().(*net.TCPAddr).AddrPort(), ln: ln, door: newLocalDoor(doorLimitsFor(openFiles())), endWaits: cancel, srv: &http.Server{
		Handler:           LocalRouter(a),
		TLSConfig:         &tls.Config{Certificates: []tls.Certificate{id.cert}, MinVersion: tls.VersionTLS13},
		Protocols:         new(http.Protocols),
		ReadHeaderTimeout: localAskTime,
		IdleTimeout:       localIdleTime,
		BaseContext:       func(net.Listener) context.Context { return ctx },
		ConnContext:       withLocalConn,
		ConnState:         localConnState,
		ErrorLog:          log.New(withoutHandshakes{}, "", 0),
	}}
	// One request at a time on each connection, as on the other listener.
	on.srv.Protocols.SetHTTP1(true)
	go func() {
		err := on.srv.ServeTLS(ownNetworkOnly{ln, on.door}, "", "")
		a.local.mu.Lock()
		defer a.local.mu.Unlock()
		if a.local.on == on { // nobody turned it off; the next round starts it again
			slog.Error("Local Connections stopped: " + err.Error())
			a.endLocal()
		}
	}()
	return on, nil
}

// endLocal stops listening, drops connections that haven't signed in and ends held requests now. The
// other requests that are running get localEndTime. Call it with a.local.mu held.
func (a *App) endLocal() {
	on := a.local.on
	if on == nil {
		return
	}
	a.local.on = nil
	// Here and not only in Shutdown, so the port is free when this returns.
	on.ln.Close()
	on.door.close()
	on.endWaits()
	a.local.ending.Go(func() {
		ctx, cancel := context.WithTimeout(context.Background(), localEndTime)
		defer cancel()
		if on.srv.Shutdown(ctx) != nil {
			on.srv.Close()
		}
	})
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
// open port on a router doesn't publish the server. The others go through the door.
type ownNetworkOnly struct {
	net.Listener
	door *localDoor
}

func (l ownNetworkOnly) Accept() (net.Conn, error) {
	for {
		conn, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		if from, err := netip.ParseAddrPort(conn.RemoteAddr().String()); err == nil && onOwnNetwork(from.Addr()) {
			if c := l.door.admit(conn, from.Addr()); c != nil {
				return c, nil
			}
			continue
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
		limitBodyTime(w, r, localAskTime, localStallTime)
		m.ServeHTTP(w, r)
	})
}

// hello is for a computer that isn't signed in, to tell which server this is.
func hello(a *App, w http.ResponseWriter, _ *http.Request) error {
	a.local.mu.Lock()
	defer a.local.mu.Unlock()
	writeJSON(w, http.StatusOK, Hello{ServerID: a.local.serverID, Name: a.local.set.Name, Version: VersionString})
	return nil
}

// serverInfo is what a signed-in computer needs to find this server again at another address.
func serverInfo(a *App, w http.ResponseWriter, r *http.Request) error {
	if _, err := listeningSession(a, r); err != nil {
		return err
	}
	now, err := a.localNow()
	if err != nil {
		return err
	}
	info := ServerInfo{ServerID: now.serverID, Name: now.set.Name, LocalAddresses: now.addresses}
	if now.id != nil {
		info.ServerCode, info.Key = &now.id.code, &now.id.key
	}
	if now.set.WebAddress != "" {
		info.WebAddress = &now.set.WebAddress
	}
	writeJSON(w, http.StatusOK, info)
	return nil
}

// localState is Local Connections at one moment. id is nil and addresses empty while they don't
// work.
type localState struct {
	serverID  string
	set       localSettings
	problem   string
	id        *localIdentity
	addresses []string
}

func (a *App) localNow() (localState, error) {
	l := &a.local
	l.mu.Lock()
	defer l.mu.Unlock()
	now := localState{serverID: l.serverID, set: l.set, problem: l.problem, addresses: []string{}}
	if l.on == nil {
		return now, nil
	}
	now.id = l.on.id
	var err error
	now.addresses, err = l.on.addresses(a.Config)
	return now, err
}
