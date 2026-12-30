package server

import (
	"fmt"
	"net"
	"net/netip"
	"testing"
)

func TestTheAnnouncementGoesToEachOwnNetwork(t *testing.T) {
	const up = net.FlagUp | net.FlagBroadcast
	all := []net.Interface{
		{Name: "loopback", Flags: net.FlagUp | net.FlagLoopback},
		{Name: "wired", Flags: up},
		{Name: "wifi", Flags: up},
		{Name: "unplugged", Flags: net.FlagBroadcast},
		{Name: "vpn", Flags: net.FlagUp | net.FlagPointToPoint},
		{Name: "internet", Flags: up},
		{Name: "gone", Flags: up},
	}
	addresses := map[string][]string{
		"loopback":  {"127.0.0.1/8"},
		"wired":     {"192.168.1.20/24", "fd00::5/64", "10.20.30.40/20", "192.168.1.21/24"},
		"wifi":      {"172.16.5.4/16", "169.254.10.10/16", "10.9.9.9/32", "10.9.9.8/31"},
		"unplugged": {"192.168.7.20/24"},
		"vpn":       {"10.8.0.2/24"},
		"internet":  {"203.0.113.9/24"},
	}
	look := func(i *net.Interface) (out []net.Addr, err error) {
		if addresses[i.Name] == nil {
			return nil, net.ErrClosed
		}
		for _, s := range addresses[i.Name] {
			ip, network, _ := net.ParseCIDR(s)
			out = append(out, &net.IPNet{IP: ip, Mask: network.Mask})
		}
		return out, nil
	}
	for listens, want := range map[string]string{
		"::":           "[192.168.1.20>192.168.1.255:47810 10.20.30.40>10.20.31.255:47810 172.16.5.4>172.16.255.255:47810 169.254.10.10>169.254.255.255:47810]",
		"192.168.1.20": "[192.168.1.20>192.168.1.255:47810]",
		"127.0.0.1":    "[]",
	} {
		got := []string{}
		for _, r := range announceRoutes(all, netip.MustParseAddr(listens), look) {
			got = append(got, r.from.String()+">"+r.to.String())
		}
		if fmt.Sprint(got) != want {
			t.Errorf("listening on %s:\n got %v\nwant %s", listens, got, want)
		}
	}
}
