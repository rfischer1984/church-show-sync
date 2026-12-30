package server

import (
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// ------------------------------------------------------------------ sleep

var (
	powrprof               = windows.NewLazySystemDLL("powrprof.dll")
	powerGetActiveScheme   = powrprof.NewProc("PowerGetActiveScheme")
	powerReadACValueIndex  = powrprof.NewProc("PowerReadACValueIndex")
	callNtPowerInformation = powrprof.NewProc("CallNtPowerInformation")

	sleepSettings = windows.GUID{Data1: 0x238c9fa8, Data2: 0x0aad, Data3: 0x41ed, Data4: [8]byte{0x83, 0xf4, 0x97, 0xbe, 0x24, 0x2c, 0x8f, 0x20}}
	sleepAfter    = windows.GUID{Data1: 0x29f6c1db, Data2: 0x86da, Data3: 0x48c5, Data4: [8]byte{0x9f, 0xdb, 0xf2, 0xb6, 0x7b, 0x1f, 0x44, 0xda}}
)

// computerSleeps: the active power plan puts this computer to sleep while it's plugged in, and the
// computer can sleep. Many servers and virtual computers can't, whatever the plan says.
func computerSleeps() (bool, error) {
	// SYSTEM_POWER_CAPABILITIES, of which these bytes say which kinds of sleep there are.
	var can [76]byte
	const systemPowerCapabilities, s1, s2, s3, modernStandby = 4, 3, 4, 5, 20
	if status, _, err := call(callNtPowerInformation, systemPowerCapabilities, 0, 0, uintptr(unsafe.Pointer(&can)), unsafe.Sizeof(can)); err != nil || status != 0 {
		return false, failed("CallNtPowerInformation", status, err)
	}
	if can[s1]|can[s2]|can[s3]|can[modernStandby] == 0 {
		return false, nil
	}
	var plan *windows.GUID
	if status, _, err := call(powerGetActiveScheme, 0, uintptr(unsafe.Pointer(&plan))); err != nil || status != 0 {
		return false, failed("PowerGetActiveScheme", status, err)
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(plan)))
	var seconds uint32
	if status, _, err := call(powerReadACValueIndex, 0, uintptr(unsafe.Pointer(plan)), uintptr(unsafe.Pointer(&sleepSettings)),
		uintptr(unsafe.Pointer(&sleepAfter)), uintptr(unsafe.Pointer(&seconds))); err != nil || status != 0 {
		return false, failed("PowerReadACValueIndex", status, err)
	}
	return seconds > 0, nil
}

// call is p.Call without its panic when this Windows doesn't have it.
//
//go:uintptrescapes
func call(p *windows.LazyProc, args ...uintptr) (r1, r2 uintptr, err error) {
	if err := p.Find(); err != nil {
		return 0, 0, err
	}
	r1, r2, _ = p.Call(args...)
	return r1, r2, nil
}

func failed(what string, status uintptr, err error) error {
	if err != nil {
		return err
	}
	return fmt.Errorf("%s answered 0x%x", what, uint32(status))
}

// ------------------------------------------------------------------ networks

// Windows's list of networks is a COM object. These are its numbers, and the places of the functions
// used here in each interface (netlistmgr.h).
var (
	networkListManager  = windows.GUID{Data1: 0xDCB00C01, Data2: 0x570F, Data3: 0x4A9B, Data4: [8]byte{0x8D, 0x69, 0x19, 0x9F, 0xDB, 0xA5, 0x72, 0x3B}}
	iNetworkListManager = windows.GUID{Data1: 0xDCB00000, Data2: 0x570F, Data3: 0x4A9B, Data4: [8]byte{0x8D, 0x69, 0x19, 0x9F, 0xDB, 0xA5, 0x72, 0x3B}}
	coCreateInstance    = windows.NewLazySystemDLL("ole32.dll").NewProc("CoCreateInstance")
)

const (
	comRelease                   = 2
	managerGetNetworkConnections = 9
	connectionsNext              = 8
	connectionGetNetwork         = 7
	connectionGetAdapterID       = 12
	networkGetCategory           = 18

	categoryPublic = 0 // NLM_NETWORK_CATEGORY_PUBLIC
)

type comObject struct{ functions *[32]uintptr }

//go:uintptrescapes
func (o *comObject) call(function int, args ...uintptr) uintptr {
	r, _, _ := syscall.SyscallN(o.functions[function], append([]uintptr{uintptr(unsafe.Pointer(o))}, args...)...)
	return r
}

// onlyPublicNetworks: Windows's firewall keeps other computers on the church's network out. The
// installer's firewall rules are for private and domain networks.
func onlyPublicNetworks() (bool, error) {
	networks, err := ownNetworks()
	if err != nil || !othersKeptOut(networks) {
		return false, err
	}
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Services\SharedAccess\Parameters\FirewallPolicy\PublicProfile`, registry.QUERY_VALUE)
	if err != nil {
		return false, fmt.Errorf("the firewall's settings: %w", err)
	}
	defer k.Close()
	on, _, err := k.GetIntegerValue("EnableFirewall")
	if err != nil {
		return false, fmt.Errorf("the firewall's settings: %w", err)
	}
	return on != 0, nil
}

// ownNetworks is the networks on which this computer has an address that other computers use.
func ownNetworks() ([]ownNetwork, error) {
	public, err := publicAdapters()
	if err != nil {
		return nil, err
	}
	size := uint32(16 << 10)
	var b []byte
	for range 5 {
		b = make([]byte, size)
		err = windows.GetAdaptersAddresses(windows.AF_INET, windows.GAA_FLAG_INCLUDE_GATEWAYS, 0, (*windows.IpAdapterAddresses)(unsafe.Pointer(&b[0])), &size)
		if !errors.Is(err, windows.ERROR_BUFFER_OVERFLOW) {
			break
		}
	}
	if errors.Is(err, windows.ERROR_NO_DATA) {
		return nil, nil // no network at all
	}
	if err != nil {
		return nil, fmt.Errorf("GetAdaptersAddresses: %w", err)
	}
	var found []ownNetwork
	for a := (*windows.IpAdapterAddresses)(unsafe.Pointer(&b[0])); a != nil; a = a.Next {
		isPublic, known := public[strings.ToUpper(windows.BytePtrToString(a.AdapterName))]
		if a.OperStatus != windows.IfOperStatusUp || !known {
			continue
		}
		for u := a.FirstUnicastAddress; u != nil; u = u.Next {
			if ip := u.Address.IP(); ip != nil && ip.IsPrivate() {
				found = append(found, ownNetwork{router: a.FirstGatewayAddress != nil, public: isPublic})
				break
			}
		}
	}
	return found, nil
}

// publicAdapters is each connected adapter, by its ID, and whether its network is a public one.
func publicAdapters() (map[string]bool, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	// S_FALSE means that it was ready already, and it has to be ended all the same.
	if err := windows.CoInitializeEx(0, windows.COINIT_MULTITHREADED); err != nil && !errors.Is(err, syscall.Errno(1)) {
		return nil, fmt.Errorf("CoInitializeEx: %w", err)
	}
	defer windows.CoUninitialize()
	var manager, connections *comObject
	const anyServer = 0x17 // CLSCTX_ALL
	if status, _, err := call(coCreateInstance, uintptr(unsafe.Pointer(&networkListManager)), 0, anyServer,
		uintptr(unsafe.Pointer(&iNetworkListManager)), uintptr(unsafe.Pointer(&manager))); err != nil || status != 0 {
		return nil, failed("CoCreateInstance", status, err)
	}
	defer manager.call(comRelease)
	if status := manager.call(managerGetNetworkConnections, uintptr(unsafe.Pointer(&connections))); status != 0 {
		return nil, failed("GetNetworkConnections", status, nil)
	}
	defer connections.call(comRelease)
	found := map[string]bool{}
	for range 200 {
		var connection *comObject
		var got uint32
		status := connections.call(connectionsNext, 1, uintptr(unsafe.Pointer(&connection)), uintptr(unsafe.Pointer(&got)))
		if status == 1 || status == 0 && got == 0 { // S_FALSE: no more
			return found, nil
		}
		if status != 0 {
			return nil, failed("IEnumNetworkConnections.Next", status, nil)
		}
		adapter, public, err := adapterOf(connection)
		connection.call(comRelease)
		if err != nil {
			return nil, err
		}
		found[strings.ToUpper(adapter.String())] = public
	}
	return nil, errors.New("the list of networks doesn't end")
}

func adapterOf(connection *comObject) (adapter windows.GUID, public bool, err error) {
	if status := connection.call(connectionGetAdapterID, uintptr(unsafe.Pointer(&adapter))); status != 0 {
		return adapter, false, failed("GetAdapterId", status, nil)
	}
	var network *comObject
	if status := connection.call(connectionGetNetwork, uintptr(unsafe.Pointer(&network))); status != 0 {
		return adapter, false, failed("GetNetwork", status, nil)
	}
	defer network.call(comRelease)
	var category uint32
	if status := network.call(networkGetCategory, uintptr(unsafe.Pointer(&category))); status != 0 {
		return adapter, false, failed("GetCategory", status, nil)
	}
	return adapter, category == categoryPublic, nil
}

// ------------------------------------------------------------------ folders

// aboutFolder is more to say about a folder that can't be opened. A drive letter for a network
// folder belongs to the person who made it, and the server can't tell it from a drive that isn't
// connected.
func aboutFolder(folder string) string {
	drive := filepath.VolumeName(folder)
	if strings.HasPrefix(drive, `\\`) {
		return ` The server opens network folders as this computer, not as you, so the folder's own computer has to let this one in. If it needs a name and password, put them in server.env as SYNC_BACKUP_COPY_USER and SYNC_BACKUP_COPY_PASSWORD, with the folder as SYNC_BACKUP_COPY_DIR, and restart the server.`
	}
	root, err := windows.UTF16PtrFromString(drive + `\`)
	if err != nil || len(drive) != 2 || windows.GetDriveType(root) != windows.DRIVE_NO_ROOT_DIR {
		return ""
	}
	return " The server sees no drive " + drive + ` at all. If that's a network folder, type its full path, such as \\server\share, because the server can't see drive letters that a person set up.`
}
