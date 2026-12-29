package server

// The notice that a newer Server Version is out. At most once a day, the server asks GitHub for
// this project's releases and shows admins the newest one's number and a link. It never updates
// itself.
//
// The question says nothing about this server. The answer isn't trusted: it's limited in size
// and time, and only a valid version number is kept from it. A release counts once its
// compose.yaml is attached, which publishing does last, when the image is ready.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"
)

const (
	// updateURL is where to ask, unless SYNC_UPDATE_URL names another address. GitHub's own
	// "latest release" leaves out pre-releases, and every version is one while this is alpha.
	updateURL = "https://api.github.com/repos/rfischer1984/church-show-sync/releases?per_page=30"
	// updateLink and a version number are the page that says what changed.
	updateLink = "https://github.com/rfischer1984/church-show-sync/releases/tag/v"
	// updateFile is the attached file that says a release is ready.
	updateFile = "compose.yaml"
	// updateBytes is the largest answer read.
	updateBytes = 1 << 20
)

// updateTimeout is how long a whole check may take. A variable for the tests.
var updateTimeout = 20 * time.Second

// ServerVersionInfo is the running version and what the last check that worked found. Newer is
// null when there's nothing newer, or the check is off.
type ServerVersionInfo struct {
	Running    string              `json:"running"`
	On         bool                `json:"on"`
	LastWorked *int64              `json:"last_worked,omitempty"`
	Newer      *NewerServerVersion `json:"newer"`
}

type NewerServerVersion struct {
	Version Version `json:"version"`
	Link    string  `json:"link"`
}

func serverVersionInfo(c *Conn, set *Settings) (*ServerVersionInfo, error) {
	row, err := updateCheckLoad(c)
	if err != nil {
		return nil, err
	}
	info := &ServerVersionInfo{Running: VersionString, On: set.UpdateCheck()}
	if row.worked > 0 {
		info.LastWorked = &row.worked
	}
	if info.On && row.version != "" && Newer(string(row.version), VersionString) > 0 {
		info.Newer = &NewerServerVersion{Version: row.version, Link: updateLink + string(row.version)}
	}
	return info, nil
}

func adminServerVersion(a *App, w http.ResponseWriter, r *http.Request) error {
	if _, err := requireAdminPage(a, r); err != nil {
		return err
	}
	return answerRead(a, w, serviceErr, func(c *Conn) (*ServerVersionInfo, error) {
		set, err := settingsLoad(c, a.Config)
		if err != nil {
			return nil, err
		}
		return serverVersionInfo(c, set)
	})
}

// UpdateChecks checks until stop is closed. It looks every hour whether a check is due, and when
// the settings change.
func UpdateChecks(a *App, stop <-chan struct{}) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { <-stop; cancel() }()
	hour := time.NewTicker(time.Hour)
	defer hour.Stop()
	for {
		guarded("checking for a newer server version", func() { a.updateRound(ctx, now()) })
		select {
		case <-ctx.Done():
			return
		case <-a.updateWake:
		case <-hour.C:
		}
	}
}

// updateDue has UpdateChecks look now instead of at the next hour.
func (a *App) updateDue() {
	select {
	case a.updateWake <- struct{}{}:
	default:
	}
}

// updateRound checks at time t, if the check is on and none was tried in the day before. A check
// that fails is normal for a server without internet: it changes nothing, and waits a day too.
func (a *App) updateRound(ctx context.Context, t int64) {
	if !a.Settings().UpdateCheck() {
		return
	}
	var due bool
	// Saved before asking, so a server that keeps restarting doesn't keep asking.
	err := a.DB.Run(func(c *Conn) (err error) { due, err = updateCheckTry(c, t); return })
	if err == nil && due {
		var ready Version
		if ready, err = newestServerVersion(ctx, a.Config.UpdateURL); err != nil {
			if ctx.Err() == nil {
				slog.Info("couldn't check for a newer server version, and will try again in a day: " + err.Error())
			}
			return
		}
		err = a.DB.Run(func(c *Conn) error { return updateCheckWorked(c, t, ready) })
	}
	if err != nil {
		slog.Error("saving the check for a newer server version failed: " + err.Error())
	}
}

// newestServerVersion asks for the releases: the newest version that's ready, or "" for none.
func newestServerVersion(ctx context.Context, url string) (Version, error) {
	ctx, cancel := context.WithTimeout(ctx, updateTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "church-show-sync")
	req.Header.Set("Accept", "application/vnd.github+json")
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DisableKeepAlives = true
	transport.MaxResponseHeaderBytes = 64 << 10
	client := &http.Client{Transport: transport, CheckRedirect: sameHostOnly}
	res, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("the answer was %d", res.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, updateBytes+1))
	if err != nil {
		return "", err
	}
	if len(body) > updateBytes {
		return "", errors.New("the answer was too big")
	}
	var releases []struct {
		Tag    string `json:"tag_name"`
		Draft  bool   `json:"draft"`
		Assets []struct {
			Name string `json:"name"`
		} `json:"assets"`
	}
	if json.Unmarshal(body, &releases) != nil {
		return "", errors.New("the answer couldn't be read")
	}
	var newest Version
	known := len(releases) == 0
	for _, r := range releases {
		number, ok := strings.CutPrefix(r.Tag, "v")
		version, err := ParseVersion(number)
		if !ok || err != nil {
			continue // a release of something else
		}
		known = true
		ready := false
		for _, f := range r.Assets {
			ready = ready || f.Name == updateFile
		}
		if ready && !r.Draft && (newest == "" || Newer(string(version), string(newest)) > 0) {
			newest = version
		}
	}
	if !known {
		return "", errors.New("the answer had no version number")
	}
	return newest, nil
}

// sameHostOnly follows a few redirects, such as for a renamed project, but none to another host.
func sameHostOnly(req *http.Request, via []*http.Request) error {
	first := via[0].URL
	if len(via) > 3 || req.URL.Scheme != first.Scheme || req.URL.Host != first.Host {
		return errors.New("the answer pointed to another address")
	}
	return nil
}
