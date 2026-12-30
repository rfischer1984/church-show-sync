package server

// The announcement: a small broadcast on the church's own network, so Church Show can list the
// server. Anyone on the network can read it, so it holds only the server's ID, name and port.

import (
	"cmp"
	"encoding/binary"
	"log/slog"
	"net"
	"net/netip"
	"slices"
)

// announcePort is where Church Show listens for other computers. The server sends from any free
// port, so both can run on one computer.
const announcePort = 47810

// announcement is the broadcast. Church Show reads it, so its fields can't change.
type announcement struct {
	App  string `json:"app"`
	V    int    `json:"v"`
	ID   string `json:"id"`
	Name string `json:"name"`
	Port uint16 `json:"port"`
	// Bye is sent once when the server stops announcing itself.
	Bye bool `json:"bye,omitempty"`
	// from is the address the server listens on.
	from netip.Addr
}

// announcement is what to broadcast now, or nil for nothing. Call it with l.mu held.
func (l *localConnections) announcement() *announcement {
	if l.on == nil || !l.set.Announce {
		return nil
	}
	return &announcement{App: "ChurchShowSync", V: 1, ID: l.serverID, Name: l.set.Name, Port: l.on.addr.Port(), from: l.on.addr.Addr()}
}

// announcer sends the announcements and remembers the last, for its goodbye.
type announcer struct {
	to      netip.AddrPort // Config.LocalAnnounceTo
	last    *announcement
	failing bool
}

// say sends an announcement. nil says goodbye, if there was one before.
func (s *announcer) say(a *announcement) {
	send := a
	if a == nil && s.last != nil {
		bye := *s.last
		bye.Bye = true
		send = &bye
	}
	s.last = a
	if send == nil {
		return
	}
	err := s.send(send)
	if err != nil && !s.failing {
		slog.Warn("couldn't announce the server on the network, and will keep trying: " + err.Error())
	}
	s.failing = err != nil
}

func (s *announcer) send(a *announcement) error {
	b, err := marshalJSON(a)
	if err != nil {
		return err
	}
	routes := []announceRoute{{to: s.to}}
	if !s.to.IsValid() {
		all, err := net.Interfaces()
		if err != nil {
			return err
		}
		routes = announceRoutes(all, a.from, (*net.Interface).Addrs)
	}
	var failed error
	for _, r := range routes {
		failed = cmp.Or(failed, r.send(b))
	}
	return failed
}

// announceRoute is one network: this computer's address there, and the one everybody there hears.
type announceRoute struct {
	from netip.Addr
	to   netip.AddrPort
}

// send sends from the address on that network, so the packet leaves there and names an address the
// others can reach.
func (r announceRoute) send(b []byte) error {
	conn, err := net.DialUDP("udp4", net.UDPAddrFromAddrPort(netip.AddrPortFrom(r.from, 0)), net.UDPAddrFromAddrPort(r.to))
	if err != nil {
		return err
	}
	defer conn.Close()
	_, err = conn.Write(b)
	return err
}

// announceRoutes is the networks to announce on: the private IPv4 ones that take broadcasts. When
// the server listens on only one address, it's that one's.
func announceRoutes(all []net.Interface, listens netip.Addr, addresses func(*net.Interface) ([]net.Addr, error)) []announceRoute {
	var out []announceRoute
	for i := range all {
		if all[i].Flags&net.FlagUp == 0 || all[i].Flags&net.FlagBroadcast == 0 {
			continue
		}
		list, err := addresses(&all[i])
		if err != nil {
			continue // it went away
		}
		for _, a := range list {
			p, err := netip.ParsePrefix(a.String())
			if err != nil {
				continue
			}
			ip := p.Addr()
			if !ip.Is4() || ip.IsLoopback() || !onOwnNetwork(ip) || p.Bits() > 30 || !listens.IsUnspecified() && listens.Unmap() != ip {
				continue
			}
			b := ip.As4()
			binary.BigEndian.PutUint32(b[:], binary.BigEndian.Uint32(b[:])|(1<<(32-p.Bits())-1))
			to := netip.AddrPortFrom(netip.AddrFrom4(b), announcePort)
			if !slices.ContainsFunc(out, func(r announceRoute) bool { return r.to == to }) {
				out = append(out, announceRoute{from: ip, to: to})
			}
		}
	}
	return out
}
