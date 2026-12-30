package server

// The Settings page's Local Connections card: whether they're on, what computers are told about the
// server, and whether it announces itself. local_connections.go does what's saved here.

import (
	"cmp"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	// defaultServerName is what computers call this server until an admin names it, unless it has
	// its computer's name (Config.ServerName).
	defaultServerName = "Church Show Sync"
	// ServerNameChars keeps the announcement in one small packet.
	ServerNameChars = 100
)

// localSettings is the settings in effect.
type localSettings struct {
	On bool
	// Source is where On comes from: "saved", "env" or "default".
	Source     string
	Announce   bool
	Name       string
	WebAddress string // "" for none
	Updated    *int64
	UpdatedBy  string
}

// serverName is what computers call this server now.
func (a *App) serverName() string {
	a.local.mu.Lock()
	defer a.local.mu.Unlock()
	return a.local.set.Name
}

func (c *Config) serverName() string { return cmp.Or(c.ServerName, defaultServerName) }

// localSetupSource says where the setting comes from when none is saved.
func localSetupSource(cfg *Config) string {
	if cfg.FromEnv["SYNC_LOCAL"] || cfg.FromEnv["SYNC_LOCAL_ADDRESS"] {
		return "env"
	}
	return "default"
}

// LocalInfo is the card. Source and Setup are about On, as in SettingInfo. ServerCode is null and
// Addresses empty while Local Connections don't work; Problem says why when they're on.
type LocalInfo struct {
	On          bool     `json:"on"`
	Source      string   `json:"source"`
	Setup       bool     `json:"setup"`
	SetupSource string   `json:"setup_source"`
	Problem     string   `json:"problem"`
	ServerCode  *string  `json:"server_code"`
	Addresses   []string `json:"addresses"`
	// AddressFromSetup: SYNC_LOCAL_ADDRESS says where computers connect.
	AddressFromSetup bool   `json:"address_from_setup"`
	Name             string `json:"name"`
	Announce         bool   `json:"announce"`
	WebAddress       string `json:"web_address"`
	Updated          *int64 `json:"updated,omitempty"`
	UpdatedBy        string `json:"updated_by,omitempty"`
}

// LocalSave is a save's body. What's left out stays as it is. Clear goes back to the setup file's
// On. An empty Name is the default one, and an empty WebAddress is none.
type LocalSave struct {
	On         *bool   `json:"on" serde:"default"`
	Clear      bool    `json:"clear" serde:"default"`
	Announce   *bool   `json:"announce" serde:"default"`
	Name       *string `json:"name" serde:"default"`
	WebAddress *string `json:"web_address" serde:"default"`
}

// check checks a save and tidies its values.
func (b *LocalSave) check() error {
	if b.On != nil && b.Clear {
		return apiErr(http.StatusBadRequest, "Local Connections can't be changed and cleared at once.")
	}
	if b.Name != nil {
		*b.Name = strings.TrimSpace(*b.Name)
		if utf8.RuneCountInString(*b.Name) > ServerNameChars || hasControl(*b.Name) {
			return apiErr(http.StatusBadRequest, "The server's name can have up to 100 characters, with no line breaks.")
		}
	}
	if b.WebAddress != nil {
		address, err := parseWebAddress(strings.TrimSpace(*b.WebAddress))
		if err != nil {
			return err
		}
		*b.WebAddress = address
	}
	return nil
}

// parseWebAddress is the Web Address the way computers get it: https:// and a name in small
// letters, a port when it isn't 443, and nothing after that.
func parseWebAddress(s string) (string, error) {
	if s == "" {
		return "", nil
	}
	bad := apiErr(http.StatusBadRequest, "The Web Address must be like https://sync.example.org, with nothing after the name.")
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "https" || u.User != nil || strings.TrimSuffix(u.Path, "/") != "" || strings.ContainsAny(s, "?#") {
		return "", bad
	}
	host, port := strings.ToLower(u.Hostname()), u.Port()
	ip, err := netip.ParseAddr(host)
	if err == nil && ip.Zone() == "" && !ip.Is4In6() {
		host = ip.String()
	} else if !webName(host) {
		return "", bad
	}
	if err == nil && onOwnNetwork(ip) || onThisComputer(host) {
		return "", apiErr(http.StatusBadRequest, "That address only works near the server. The Web Address is for computers away from church.")
	}
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if port == "" {
		return "https://" + host, nil
	}
	n, err := strconv.ParseUint(port, 10, 16)
	if err != nil || n == 0 {
		return "", bad
	}
	if n == 443 {
		return "https://" + host, nil
	}
	return "https://" + host + ":" + strconv.FormatUint(n, 10), nil
}

// webName reports whether every program reads host as the same name. Browsers and Church Show take
// one that ends in a number for an IP address, such as 2130706433 for 127.0.0.1.
func webName(host string) bool {
	parts := strings.Split(host, ".")
	last := parts[len(parts)-1]
	return mailHost(host) && !strings.Contains(host, ":") && !slices.Contains(parts, "") && !strings.ContainsAny(last[:1], "0123456789")
}

// ------------------------------------------------------------------ routes

func adminLocal(a *App, w http.ResponseWriter, r *http.Request) error {
	if _, err := requireAdminPage(a, r); err != nil {
		return err
	}
	return writeLocalInfo(a, w)
}

func writeLocalInfo(a *App, w http.ResponseWriter) error {
	now, err := a.localNow()
	if err != nil {
		return err
	}
	set := now.set
	info := LocalInfo{On: set.On, Source: set.Source, Setup: a.Config.Local, SetupSource: localSetupSource(a.Config), Problem: now.problem,
		Addresses: now.addresses, AddressFromSetup: a.Config.LocalAddress != "", Name: set.Name, Announce: set.Announce, WebAddress: set.WebAddress,
		Updated: set.Updated, UpdatedBy: set.UpdatedBy}
	if now.id != nil {
		info.ServerCode = &now.id.code
	}
	writeJSON(w, http.StatusOK, info)
	return nil
}

func adminLocalSave(a *App, w http.ResponseWriter, r *http.Request) error {
	s, err := requireAdminPage(a, r)
	if err != nil {
		return err
	}
	var body LocalSave
	if err := decodeJSON(r, &body, RequestBytes); err != nil {
		return err
	}
	if err := body.check(); err != nil {
		return err
	}
	if err := a.saveLocal(&body, &s.User); err != nil {
		return err
	}
	slog.Info("Local Connections settings changed", slog.String("by", s.User.Email))
	return writeLocalInfo(a, w)
}

// saveLocal saves a checked change and does what it says before it returns.
func (a *App) saveLocal(change *LocalSave, by *User) error {
	l := &a.local
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := a.DB.Run(func(c *Conn) (err error) { l.set, err = localSave(c, a.Config, l.set, change, by, now()); return }); err != nil {
		return err
	}
	a.followLocal()
	select {
	case l.wake <- struct{}{}:
	default:
	}
	return nil
}
