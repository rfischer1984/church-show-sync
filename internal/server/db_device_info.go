package server

// Each computer's sync details for the admin page's Devices page: the Church Show version,
// operating system and processor from its User-Agent ("ChurchShow/0.81.0 (macOS 27.2.1;
// arm64)"; older Church Show sends "ChurchShow/<version>" only), the free space it reports in
// X-Free-Space, and the address its requests come from (Config.ClientIP, which believes a
// forwarded address only from a trusted proxy or Cloudflare).
//
// They're noted when a request signs in with the computer's token (accountsAuthenticate), in
// the same database call: the row comes with the device, and it's written with last_seen. A row is written at most once a minute per computer, like
// last_seen, or at once when Church Show reports a new version, operating system or
// processor (an update). Free space and the address wait for the next minute's write: free
// space moves a little on every request, and a computer with both IPv4 and IPv6 may switch
// between them from one request to the next, so neither ever costs a write per request.
//
// Kept in a Go-only table (goOnlyTables), so user_version stays 7. There's no foreign key to
// devices (the Rust server deletes devices without knowing this table), so rows of signed-out
// computers are dropped wherever the Go server deletes devices, and when the database opens,
// for computers the Rust server signed out (deviceInfoForget…).

import (
	"net/http"
	"strconv"
	"strings"
)

const deviceInfoTable = `CREATE TABLE IF NOT EXISTS device_info(
             device_id TEXT PRIMARY KEY, version TEXT, os TEXT, arch TEXT, free_bytes INTEGER, free_at INTEGER,
             ip TEXT, ip_at INTEGER, updated INTEGER NOT NULL)`

// DeviceInfo is what a computer last told the server about itself, as the admin page shows
// it. A field is null when the computer never reported it.
type DeviceInfo struct {
	Version   *string `json:"version"`
	OS        *string `json:"os"`
	Arch      *string `json:"arch"`
	FreeBytes *int64  `json:"free_bytes"`
	FreeAt    *int64  `json:"free_at"`
	IP        *string `json:"ip"`
	IPAt      *int64  `json:"ip_at"`
}

// deviceSeen is what one request says about its computer.
type deviceSeen struct {
	// app is nil when the User-Agent isn't Church Show's; then the stored version, OS and
	// processor are kept.
	app *churchShowAgent
	// free is the free space in bytes, nil when the request didn't say.
	free *int64
	// ip is the caller's address, "" when it isn't known.
	ip string
}

// churchShowAgent is a Church Show User-Agent's parts; os and arch are "" when it doesn't
// have them (Church Show before 0.81.0).
type churchShowAgent struct{ version, os, arch string }

// Longest parts kept from a User-Agent; a longer part is dropped.
const (
	agentChars   = 256
	versionChars = 32
	osChars      = 64
	archChars    = 16
	// maxFreeBytes is the most free space believed: 2^53, the largest whole number the
	// admin page's JavaScript reads exactly (8 PB).
	maxFreeBytes = 1 << 53
)

// requestSeen is what request r says about its computer.
func requestSeen(a *App, r *http.Request) *deviceSeen {
	seen := &deviceSeen{app: parseChurchShowAgent(r.Header.Get("User-Agent")), free: parseFreeSpace(r.Header.Get("X-Free-Space"))}
	if ip := clientAddr(a, r); ip.IsValid() && !ip.IsUnspecified() {
		seen.ip = ip.String()
	}
	return seen
}

// parseChurchShowAgent reads "ChurchShow/<version>" with an optional " (<os>; <arch>)", or nil
// when ua isn't that (a browser, garbage, too long). An OS or processor with characters
// outside the safe set, or too long, is left out; the version must be safe or nothing counts.
func parseChurchShowAgent(ua string) *churchShowAgent {
	rest, ok := strings.CutPrefix(ua, "ChurchShow/")
	if !ok || len(ua) > agentChars {
		return nil
	}
	version, rest, _ := strings.Cut(rest, " ")
	if len(version) > versionChars || !safeText(version, "0123456789", ".+-") {
		return nil
	}
	out := &churchShowAgent{version: version}
	inner, ok := strings.CutPrefix(rest, "(")
	if !ok {
		return out
	}
	inner, _, ok = strings.Cut(inner, ")")
	osText, arch, two := strings.Cut(inner, ";")
	if !ok || !two {
		return out
	}
	osText, arch = strings.TrimSpace(osText), strings.TrimSpace(arch)
	if len(osText) <= osChars && safeText(osText, "", " ._-") {
		out.os = osText
	}
	if len(arch) <= archChars && safeText(arch, "", "_") {
		out.arch = arch
	}
	return out
}

// safeText: s isn't empty and has only ASCII letters, digits and the extra characters.
// first, when not "", is the characters s may start with.
func safeText(s, first, extra string) bool {
	if s == "" || (first != "" && !strings.ContainsRune(first, rune(s[0]))) {
		return false
	}
	for i := 0; i < len(s); i++ {
		b := s[i]
		if !('a' <= b && b <= 'z' || 'A' <= b && b <= 'Z' || '0' <= b && b <= '9' || strings.IndexByte(extra, b) >= 0) {
			return false
		}
	}
	return true
}

// parseFreeSpace reads X-Free-Space: digits only, at most maxFreeBytes; nil otherwise.
func parseFreeSpace(s string) *int64 {
	if s == "" || len(s) > 16 || strings.Trim(s, "0123456789") != "" {
		return nil
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n > maxFreeBytes {
		return nil
	}
	return &n
}

// storedDeviceInfo is a device_info row.
type storedDeviceInfo struct {
	DeviceInfo
	updated int64
}

// deviceInfoCols are a device_info row (alias i) for scanDeviceInfo, LEFT JOINed to a device.
const deviceInfoCols = "i.updated, i.version, i.os, i.arch, i.free_bytes, i.free_at, i.ip, i.ip_at"

// deviceInfoDest are the scan targets for deviceInfoCols; done gives the row, nil when the
// device has none.
func deviceInfoDest() (dest []any, done func() *storedDeviceInfo) {
	var i storedDeviceInfo
	var updated *int64
	return []any{&updated, &i.Version, &i.OS, &i.Arch, &i.FreeBytes, &i.FreeAt, &i.IP, &i.IPAt}, func() *storedDeviceInfo {
		if updated == nil {
			return nil
		}
		i.updated = *updated
		return &i
	}
}

// sameText: the stored text p is s ("" for nil).
func sameText(p *string, s string) bool {
	return (p == nil && s == "") || (p != nil && *p == s)
}

func textOrNil(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// deviceInfoNext is the row after a request at time t reports seen, and whether to write it
// now: at most once a minute (as last_seen), or at once when the version, OS or processor
// changed.
func deviceInfoNext(old *storedDeviceInfo, seen *deviceSeen, t int64) (storedDeviceInfo, bool) {
	if old == nil && seen.app == nil && seen.ip == "" && seen.free == nil {
		return storedDeviceInfo{}, false
	}
	var n storedDeviceInfo
	if old != nil {
		n = *old
	}
	changed := old == nil
	if a := seen.app; a != nil {
		changed = changed || !sameText(n.Version, a.version) || !sameText(n.OS, a.os) || !sameText(n.Arch, a.arch)
		n.Version, n.OS, n.Arch = textOrNil(a.version), textOrNil(a.os), textOrNil(a.arch)
	}
	if seen.ip != "" {
		n.IP, n.IPAt = &seen.ip, &t
	}
	if seen.free != nil {
		n.FreeBytes, n.FreeAt = seen.free, &t
	}
	if !changed && t-n.updated <= 60 {
		return n, false
	}
	n.updated = t
	return n, true
}

// deviceInfoWrite stores a row deviceInfoNext made.
func deviceInfoWrite(c *Conn, id ID, n *storedDeviceInfo) error {
	_, err := c.Exec(`INSERT OR REPLACE INTO device_info(device_id, version, os, arch, free_bytes, free_at, ip, ip_at, updated)
                     VALUES(?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9)`,
		id, n.Version, n.OS, n.Arch, n.FreeBytes, n.FreeAt, n.IP, n.IPAt, n.updated)
	return err
}

// deviceInfoForgetDevice drops one signed-out computer's row, in the same database call that
// deletes its device.
func deviceInfoForgetDevice(c *Conn, id ID) error {
	_, err := c.Exec("DELETE FROM device_info WHERE device_id = ?1", id)
	return err
}

// deviceInfoForgetUser drops the rows of the account's computers except keep, just before
// they're deleted (a password change, an account turned off).
func deviceInfoForgetUser(c *Conn, user ID, keep *ID) error {
	_, err := c.Exec("DELETE FROM device_info WHERE device_id IN (SELECT id FROM devices WHERE user_id = ?1 AND id IS NOT ?2)", user, nullable(keep))
	return err
}

// deviceInfoForget drops the rows of every computer that isn't signed in any more: when the
// database opens (computers the Rust server signed out) and in the nightly housekeeping,
// which signs out unused computers.
func deviceInfoForget(c *Conn) error {
	_, err := c.Exec("DELETE FROM device_info WHERE device_id NOT IN (SELECT id FROM devices)")
	return err
}
