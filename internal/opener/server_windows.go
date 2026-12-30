package opener

// Finding the server's page, and making sure that it's the server's.

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"slices"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
)

const (
	usualPort = 8099 // as in the installed server's defaults
	// answerTime is how long the server gets to answer, and findTime how long to try.
	answerTime = 5 * time.Second
	findTime   = 10 * time.Second
	answerMax  = 1 << 16
)

func statusOf(s windows.Handle) (svc.Status, error) {
	var p windows.SERVICE_STATUS_PROCESS
	var n uint32
	if err := windows.QueryServiceStatusEx(s, windows.SC_STATUS_PROCESS_INFO, (*byte)(unsafe.Pointer(&p)), uint32(unsafe.Sizeof(p)), &n); err != nil {
		return svc.Status{}, err
	}
	return svc.Status{State: svc.State(p.CurrentState), ProcessId: p.ProcessId, Win32ExitCode: p.Win32ExitCode, ServiceSpecificExitCode: p.ServiceSpecificExitCode}, nil
}

// server is the running server's ordinary listener, and whether it still has no accounts.
type server struct {
	at     netip.AddrPort
	needed bool
}

// findServer looks for the page on the ports where the service's process listens. server.env can
// change the address, and only administrators can read that file.
func findServer(process uint32) (server, error) {
	if process == 0 {
		return server{}, errors.New("the service has no process")
	}
	for until := time.Now().Add(findTime); ; time.Sleep(300 * time.Millisecond) {
		s, err := lookForServer(process)
		if err == nil || time.Now().After(until) {
			return s, err
		}
	}
}

func lookForServer(process uint32) (server, error) {
	all, err := tcpConnections()
	if err != nil {
		return server{}, err
	}
	var places []netip.AddrPort
	for _, c := range all {
		if c.process != process || !c.listens {
			continue
		}
		at := c.local
		if at.Addr().IsUnspecified() {
			at = netip.AddrPortFrom(netip.AddrFrom4([4]byte{127, 0, 0, 1}), at.Port())
		}
		if !slices.Contains(places, at) {
			places = append(places, at)
		}
	}
	slices.SortStableFunc(places, func(a, b netip.AddrPort) int {
		rank := func(p netip.AddrPort) int {
			if p.Port() == usualPort {
				return 0
			}
			return 1
		}
		return rank(a) - rank(b)
	})
	err = errors.New("the server has no page open")
	for _, at := range places {
		var s server
		if s, err = askServer(at, process); err == nil {
			return s, nil
		}
	}
	return server{}, err
}

// askServer asks at an address whether the server has accounts, once it's sure that the connection
// it asks on is held by the service's process.
func askServer(at netip.AddrPort, process uint32) (server, error) {
	conn, err := net.DialTimeout("tcp", at.String(), answerTime)
	if err != nil {
		return server{}, err
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(answerTime)); err != nil {
		return server{}, err
	}
	if err := heldBy(conn, process); err != nil {
		return server{}, err
	}
	if _, err := fmt.Fprintf(conn, "GET /v1/setup HTTP/1.0\r\nHost: %s\r\n\r\n", at); err != nil {
		return server{}, err
	}
	answer, err := io.ReadAll(io.LimitReader(conn, answerMax))
	head, body, ok := strings.Cut(string(answer), "\r\n\r\n")
	if !ok || !strings.HasPrefix(head, "HTTP/1.") || !strings.Contains(strings.SplitN(head, "\r\n", 2)[0], " 200 ") {
		return server{}, errors.Join(errors.New("the server gave no good answer"), err)
	}
	var setup struct {
		Needed *bool `json:"needed"`
	}
	if err := json.Unmarshal([]byte(body), &setup); err != nil || setup.Needed == nil {
		return server{}, errors.New("the server gave an answer that isn't its own")
	}
	return server{at, *setup.Needed}, nil
}

// heldBy is an error unless the process has the other end of the connection. Asking who listens on
// the port isn't enough: two programs can, one on every address and one on this address only.
func heldBy(conn net.Conn, process uint32) error {
	mine, err1 := netip.ParseAddrPort(conn.LocalAddr().String())
	theirs, err2 := netip.ParseAddrPort(conn.RemoteAddr().String())
	if err := errors.Join(err1, err2); err != nil {
		return err
	}
	for until := time.Now().Add(time.Second); ; time.Sleep(20 * time.Millisecond) {
		all, err := tcpConnections()
		if err != nil {
			return err
		}
		for _, c := range all {
			if c.listens || c.local != theirs || c.remote != mine || c.process == 0 {
				continue
			}
			if c.process != process {
				return errors.New("another program is using the server's port")
			}
			return nil
		}
		if time.Now().After(until) {
			return errors.New("Windows doesn't say which program answers there")
		}
	}
}

// ------------------------------------------------------------------ Windows's list of connections

type tcpConnection struct {
	local, remote netip.AddrPort
	listens       bool
	process       uint32
}

var getExtendedTCPTable = windows.NewLazySystemDLL("iphlpapi.dll").NewProc("GetExtendedTcpTable")

// tcpConnections is every TCP connection and listener of this computer, with its process.
func tcpConnections() ([]tcpConnection, error) {
	v4, err := tcpTable(windows.AF_INET)
	if err != nil {
		return nil, err
	}
	v6, err := tcpTable(windows.AF_INET6)
	if err != nil {
		return nil, err
	}
	return append(readTCPTable(v4, false), readTCPTable(v6, true)...), nil
}

func tcpTable(family uintptr) ([]byte, error) {
	if err := getExtendedTCPTable.Find(); err != nil {
		return nil, err
	}
	const ownerPIDAll = 5 // TCP_TABLE_OWNER_PID_ALL
	size := uint32(1 << 16)
	for range 10 {
		b := make([]byte, size)
		status, _, _ := getExtendedTCPTable.Call(uintptr(unsafe.Pointer(&b[0])), uintptr(unsafe.Pointer(&size)), 0, family, ownerPIDAll, 0)
		switch windows.Errno(status) {
		case windows.ERROR_SUCCESS:
			return b, nil
		case windows.ERROR_INSUFFICIENT_BUFFER:
			size += 1 << 12 // it may grow before the next try
		default:
			return nil, fmt.Errorf("GetExtendedTcpTable: %w", windows.Errno(status))
		}
	}
	return nil, errors.New("the list of connections keeps growing")
}

// readTCPTable reads a MIB_TCPTABLE_OWNER_PID or a MIB_TCP6TABLE_OWNER_PID: a count and then rows of
// 4-byte numbers. A port is in the first two bytes of its number, the high one first.
func readTCPTable(b []byte, v6 bool) []tcpConnection {
	const listen = 2 // MIB_TCP_STATE_LISTEN
	long := 24       // of a row
	if v6 {
		long = 56
	}
	n := int(binary.LittleEndian.Uint32(b))
	var all []tcpConnection
	for b = b[4:]; n > 0 && len(b) >= long; n, b = n-1, b[long:] {
		place := func(addr, size, port int) netip.AddrPort {
			ip, _ := netip.AddrFromSlice(b[addr : addr+size])
			return netip.AddrPortFrom(ip.Unmap(), binary.BigEndian.Uint16(b[port:]))
		}
		number := func(at int) uint32 { return binary.LittleEndian.Uint32(b[at:]) }
		if v6 {
			all = append(all, tcpConnection{place(0, 16, 20), place(24, 16, 44), number(48) == listen, number(52)})
		} else {
			all = append(all, tcpConnection{place(4, 4, 8), place(12, 4, 16), number(0) == listen, number(20)})
		}
	}
	return all
}
