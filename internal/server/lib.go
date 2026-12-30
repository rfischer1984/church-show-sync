// Package server is the Church Show sync server: accounts, sync, Team Libraries and app updates.
// See ../../README.md and ../../docs/DEVELOPING.md.
package server

import (
	"fmt"
	"log/slog"
	"maps"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// VersionString is the server's version.
const VersionString = "0.26.0a"

// Config is the settings, from environment variables (see README.md).
type Config struct {
	Data string
	Addr string
	// Local is whether to accept Local Connections (local_connections.go), on LocalListen, unless
	// an admin chose on the Settings page.
	Local       bool
	LocalListen string
	// LocalAddress is the address and port computers should use for them. Empty: the server's own.
	LocalAddress string
	// LocalAnnounceTo is where the announcement goes (announcement.go). Not valid: to every network
	// the server is on. It's for the tests.
	LocalAnnounceTo netip.AddrPort
	// Proxies (Caddy, a Cloudflare tunnel) whose X-Forwarded-For is believed. Empty: believe
	// nobody.
	TrustedProxies []Cidr
	// Requests arriving from Cloudflare's own addresses carry the visitor's address in
	// CF-Connecting-IP; believe it only from them.
	BehindCloudflare bool
	// Largest single file, in bytes.
	MaxUpload uint64
	// Storage per user, in bytes. nil: no limit. Admins have no limit.
	Quota      *uint64
	BackupDir  string
	BackupKeep int
	// BackupCopyDir is the Second Copy's folder. Empty: none.
	BackupCopyDir string
	// BackupCopyUser and BackupCopyPassword sign in to the computer that shares the Second Copy's
	// folder (share_windows.go). In Docker, whoever mounts the folder does that.
	BackupCopyUser, BackupCopyPassword string
	// Public keys a release must be signed with (base64). Empty: not checked here (apps still
	// check).
	ReleaseKeys []string
	// UpdateCheck is whether to look for a newer server version, by asking UpdateURL.
	UpdateCheck bool
	UpdateURL   string
	// FromEnv names the variables that were set (the rest are defaults), so the admin page's
	// Settings can say where a value comes from.
	FromEnv map[string]bool
	// Unknown is the names in server.env that this version doesn't know.
	Unknown []string
	// Installed: an installer put this server on the computer (installed.go).
	Installed bool
	// ServerName is what computers call this server until an admin names it. Empty: defaultServerName.
	ServerName string
}

// ConfigFromEnv reads the same variables, with the same defaults, as the Rust server. What isn't
// set comes from server.env in the data folder (env_file.go), and then from the installed server's
// defaults (installed.go).
func ConfigFromEnv() (*Config, error) {
	data := DataFolder()
	defaults := installedDefaults()
	if defaults != nil {
		if err := checkInstalledFolder(data); err != nil {
			return nil, err
		}
	}
	file, err := readEnvFile(data)
	if err != nil {
		return nil, err
	}
	c, last, err := configFrom(data, defaults, file)
	if err != nil {
		if _, ok := file[last]; ok && strings.TrimSpace(os.Getenv(last)) == "" {
			err = fmt.Errorf("%s: %w", filepath.Join(data, envFile), err)
		}
		return nil, err
	}
	return c, nil
}

// configFrom also gives the last variable it looked at, which is the wrong one after an error.
func configFrom(data string, defaults *installed, file map[string]string) (_ *Config, last string, _ error) {
	fromEnv := map[string]bool{}
	left := maps.Clone(file)
	v := func(k string) (string, bool) {
		last = k
		delete(left, k)
		s := os.Getenv(k)
		if strings.TrimSpace(s) == "" {
			s = file[k]
		}
		if strings.TrimSpace(s) == "" {
			return "", false
		}
		fromEnv[k] = true
		return s, true
	}
	num := func(k string, def uint64) (uint64, error) {
		s, ok := v(k)
		if !ok {
			return def, nil
		}
		n, err := strconv.ParseUint(strings.TrimSpace(s), 10, 64)
		if err != nil {
			return 0, fmt.Errorf("%s must be a whole number, not \"%s\"", k, s)
		}
		return n, nil
	}
	c := &Config{Data: data, Addr: "0.0.0.0:8099", FromEnv: fromEnv}
	if defaults != nil {
		c.Installed, c.Addr, c.Local, c.ServerName = true, defaults.addr, true, defaults.name
	}
	if s, ok := v("SYNC_TRUSTED_PROXIES"); ok {
		for _, p := range strings.Split(s, ",") {
			p = strings.TrimSpace(p)
			if p == "" {
				continue
			}
			cidr, err := ParseCidr(p)
			if err != nil {
				return nil, last, err
			}
			c.TrustedProxies = append(c.TrustedProxies, cidr)
		}
	}
	quota, err := num("SYNC_QUOTA_MB", 20480)
	if err != nil {
		return nil, last, err
	}
	if s, ok := v("SYNC_ADDR"); ok {
		c.Addr = s
	}
	c.LocalListen = fmt.Sprintf(":%d", LocalPort)
	if s, ok := v("SYNC_LOCAL_LISTEN"); ok {
		c.LocalListen = strings.TrimSpace(s)
	}
	if s, ok := v("SYNC_LOCAL_ADDRESS"); ok {
		if c.LocalAddress, err = parseLocalAddress(s); err != nil {
			return nil, last, err
		}
		c.Local = true
	}
	if s, ok := v("SYNC_LOCAL_ANNOUNCE_TO"); ok {
		if c.LocalAnnounceTo, err = netip.ParseAddrPort(strings.TrimSpace(s)); err != nil {
			return nil, last, fmt.Errorf("SYNC_LOCAL_ANNOUNCE_TO must be an address and port, not \"%s\"", s)
		}
	}
	if s, ok := v("SYNC_LOCAL"); ok {
		c.Local = isOn(s)
	}
	if s, ok := v("SYNC_BEHIND_CLOUDFLARE"); ok {
		c.BehindCloudflare = s == "1" || s == "true" || s == "yes"
	}
	mu, err := num("SYNC_MAX_UPLOAD_MB", 2048)
	if err != nil {
		return nil, last, err
	}
	c.MaxUpload = mu * 1024 * 1024
	if quota > 0 {
		q := quota * 1024 * 1024
		c.Quota = &q
	}
	c.BackupDir = filepath.Join(data, "backups")
	if s, ok := v("SYNC_BACKUP_DIR"); ok {
		c.BackupDir = s
	}
	c.BackupCopyDir, _ = v("SYNC_BACKUP_COPY_DIR")
	c.BackupCopyUser, _ = v("SYNC_BACKUP_COPY_USER")
	c.BackupCopyPassword, _ = v("SYNC_BACKUP_COPY_PASSWORD")
	keep, err := num("SYNC_BACKUP_KEEP", 7)
	if err != nil {
		return nil, last, err
	}
	c.BackupKeep = int(max(keep, 1))
	if s, ok := v("SYNC_RELEASE_KEYS"); ok {
		for _, k := range strings.Split(s, ",") {
			if k = strings.TrimSpace(k); k != "" {
				c.ReleaseKeys = append(c.ReleaseKeys, k)
			}
		}
	}
	c.UpdateCheck, c.UpdateURL = true, updateURL
	if s, ok := v("SYNC_UPDATE_CHECK"); ok {
		c.UpdateCheck = isOn(s)
	}
	if s, ok := v("SYNC_UPDATE_URL"); ok {
		c.UpdateURL = strings.TrimSpace(s)
	}
	c.Unknown = slices.Sorted(maps.Keys(left))
	return c, last, nil
}

func isOn(s string) bool {
	return slices.Contains([]string{"1", "true", "yes", "on"}, strings.ToLower(strings.TrimSpace(s)))
}

// DBPath is the database file.
func (c *Config) DBPath() string { return filepath.Join(c.Data, "sync.sqlite") }

// parseIP reads an address like Rust's IpAddr::from_str (no zones, no brackets).
func parseIP(s string) (netip.Addr, bool) {
	if strings.ContainsAny(s, "%[]") {
		return netip.Addr{}, false
	}
	a, err := netip.ParseAddr(s)
	return a, err == nil
}

// ClientIP is the visitor's address, following only proxies this server trusts: from the
// direct peer, step back through X-Forwarded-For while the hop is trusted, then take
// CF-Connecting-IP if the last hop was Cloudflare (or a trusted tunnel in front of it).
func (c *Config) ClientIP(peer netip.Addr, forwardedFor, cfConnectingIP *string) netip.Addr {
	trusted := func(ip netip.Addr) bool {
		for _, r := range c.TrustedProxies {
			if r.Contains(ip) {
				return true
			}
		}
		return false
	}
	cloudflare := func(ip netip.Addr) bool {
		if !c.BehindCloudflare {
			return false
		}
		for _, r := range cloudflareRanges() {
			if r.Contains(ip) {
				return true
			}
		}
		return false
	}
	ip := peer.Unmap()
	var hops []netip.Addr
	if forwardedFor != nil {
		for _, s := range strings.Split(*forwardedFor, ",") {
			if a, ok := parseIP(strings.TrimSpace(s)); ok {
				hops = append(hops, a.Unmap())
			}
		}
	}
	for i := len(hops) - 1; i >= 0; i-- {
		if !trusted(ip) {
			break
		}
		ip = hops[i]
	}
	if trusted(ip) || cloudflare(ip) {
		if cfConnectingIP != nil && c.BehindCloudflare {
			if a, ok := parseIP(strings.TrimSpace(*cfConnectingIP)); ok {
				return a.Unmap()
			}
		}
	}
	return ip
}

// cloudflareRanges is Cloudflare's published edge ranges (cloudflare.com/ips).
var cloudflareRanges = sync.OnceValue(func() []Cidr {
	var out []Cidr
	for _, s := range []string{
		"173.245.48.0/20", "103.21.244.0/22", "103.22.200.0/22", "103.31.4.0/22", "141.101.64.0/18", "108.162.192.0/18",
		"190.93.240.0/20", "188.114.96.0/20", "197.234.240.0/22", "198.41.128.0/17", "162.158.0.0/15", "104.16.0.0/13",
		"104.24.0.0/14", "172.64.0.0/13", "131.0.72.0/22", "2400:cb00::/32", "2606:4700::/32", "2803:f800::/32",
		"2405:b500::/32", "2405:8100::/32", "2a06:98c0::/29", "2c0f:f248::/32",
	} {
		if c, err := ParseCidr(s); err == nil {
			out = append(out, c)
		}
	}
	return out
})

// LimitKey is the key sign-in limits count under: an IPv4 address, or an IPv6 /64 (one
// home's worth).
func LimitKey(ip netip.Addr) string {
	if ip.Is4() {
		return ip.String()
	}
	b := ip.As16()
	seg := func(i int) uint16 { return uint16(b[2*i])<<8 | uint16(b[2*i+1]) }
	return fmt.Sprintf("%x:%x:%x:%x::/64", seg(0), seg(1), seg(2), seg(3))
}

// Cidr is an address or range, like "172.18.0.0/16" or "192.168.20.5".
type Cidr struct {
	net  netip.Addr
	bits int
}

func ParseCidr(s string) (Cidr, error) {
	ipStr, bitsStr, hasBits := strings.Cut(s, "/")
	net, ok := parseIP(ipStr)
	if !ok {
		return Cidr{}, fmt.Errorf("SYNC_TRUSTED_PROXIES: %s isn't an IP address or range", rustDebug(s))
	}
	maxBits := 128
	if net.Is4() {
		maxBits = 32
	}
	bits := maxBits
	if hasBits {
		n, err := strconv.ParseUint(strings.TrimPrefix(bitsStr, "+"), 10, 8)
		if err != nil || int(n) > maxBits || strings.HasPrefix(bitsStr, "++") {
			return Cidr{}, fmt.Errorf("SYNC_TRUSTED_PROXIES: %s has a bad range size", rustDebug(s))
		}
		bits = int(n)
	}
	return Cidr{net, bits}, nil
}

func (c Cidr) Contains(ip netip.Addr) bool {
	ip = ip.Unmap()
	if c.net.Is4() != ip.Is4() {
		return false
	}
	a, b := c.net.AsSlice(), ip.AsSlice()
	bits := c.bits
	for i := 0; i < len(a) && bits > 0; i++ {
		mask := byte(0xff)
		if bits < 8 {
			mask = byte(0xff << (8 - bits))
		}
		if a[i]&mask != b[i]&mask {
			return false
		}
		bits -= 8
	}
	return true
}

// App is the running server: its data and shared state.
type App struct {
	DB        *DB
	Blobs     *Blobs
	Limiter   *Limiter
	Passwords *Passwords
	Uploads   *UploadSlots
	Signals   *Signals
	// local is Local Connections (local_connections.go).
	local localConnections
	// setupCode is this start's Setup Code, or empty when there were accounts (setup.go).
	setupCode string
	// serviceWatch notices Service Mode ending (signals.go).
	serviceWatch serviceWatch
	Config       *Config
	// settings is the admin page's saved settings over Config (settings.go).
	settings settingsCache
	// backingUp is true while a backup runs (runBackup), nightly or Back Up Now.
	backingUp atomic.Bool
	// mainFolder is held by whatever writes to the main backup folder: a whole backup, or one
	// step of the weekly check (backup_check.go). Never while reading a Second Copy.
	mainFolder sync.Mutex
	// checking is true while the weekly check rereads the backed-up files.
	checking atomic.Bool
	// backupStatus is whether backups are working (backup_status.go).
	backupStatus backupStatuses
	// checkFailed is when a weekly check last ended with an error (only weeklyOnce touches it,
	// while checking is set).
	checkFailed time.Time
	// secondCopy is copying backups to another folder (second_copy.go).
	secondCopy *secondCopy
	// space is whether the backup disks have room for the next backup (disk_space.go).
	space diskSpace
	// emails tells the admins about backups (backup_emails.go).
	emails *emailer
	// housekept is when the nightly job last did its housekeeping (only Nightly touches it).
	housekept time.Time
	// updateWake asks for a look at whether the update check is due (update_check.go).
	updateWake chan struct{}
}

// QuotaFor is this user's storage limit; admins have none.
func (a *App) QuotaFor(user *User) *uint64 {
	if user.Admin {
		return nil
	}
	return a.Settings().Quota()
}

// MaxUpload is the largest single file, in bytes, as set now.
func (a *App) MaxUpload() uint64 { return a.Settings().MaxUpload() }

// StartApp is for the server: puts a pending restore in place and clears unfinished uploads
// first. Only `serve` may call this, never a command run beside a live server.
func StartApp(config *Config) (*App, error) {
	if len(config.Unknown) > 0 {
		slog.Warn("this version doesn't know these settings in " + envFile + ": " + strings.Join(config.Unknown, ", "))
	}
	if err := ensureDir(config.Data); err != nil {
		return nil, err
	}
	if err := applyPendingRestore(config); err != nil {
		return nil, err
	}
	a, err := OpenApp(config)
	if err != nil {
		return nil, err
	}
	if err := a.Blobs.ClearUnfinished(); err != nil {
		return nil, err
	}
	a.Blobs.ClearStalePartials(UnfinishedUploadDays * 24 * time.Hour)
	a.followServiceMode()
	return a, nil
}

// OpenApp is for commands run beside a running server: opens the data, changes nothing on
// its own.
func OpenApp(config *Config) (*App, error) {
	if err := ensureDir(config.Data); err != nil {
		return nil, err
	}
	db, err := OpenDB(config.DBPath())
	if err != nil {
		return nil, err
	}
	blobs, err := OpenBlobs(filepath.Join(config.Data, "blobs"))
	if err != nil {
		db.Close()
		return nil, err
	}
	return &App{DB: db, Blobs: blobs, Limiter: NewLimiter(), Passwords: newPasswords(), Uploads: &UploadSlots{m: map[ID]int{}}, Signals: newSignals(), secondCopy: newSecondCopy(), emails: newEmailer(), updateWake: make(chan struct{}, 1), local: localConnections{wake: make(chan struct{}, 1)}, Config: config}, nil
}

// UploadSlots counts the uploads running now, per user, up to UploadsPerUser each.
type UploadSlots struct {
	mu sync.Mutex
	m  map[ID]int
}

// Take gives a slot and the function that frees it however the upload ends, or ok=false
// when the user has too many running.
func (u *UploadSlots) Take(user ID) (release func(), ok bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.m[user] >= UploadsPerUser {
		return nil, false
	}
	u.m[user]++
	var once sync.Once
	return func() {
		once.Do(func() {
			u.mu.Lock()
			defer u.mu.Unlock()
			u.m[user]--
			if u.m[user] <= 0 {
				delete(u.m, user)
			}
		})
	}, true
}

func ensureDir(p string) error {
	if err := os.MkdirAll(p, 0o777); err != nil {
		return fmt.Errorf("can't make the folder %s: %w", p, err)
	}
	return nil
}

// guarded runs one round of a background loop; a panic is logged and the loop carries on
// (a tokio task's panic stays inside the task in the Rust server).
func guarded(what string, f func()) {
	defer func() {
		if p := recover(); p != nil {
			slog.Error(fmt.Sprintf("%s failed: panic: %v", what, p))
		}
	}()
	f()
}
