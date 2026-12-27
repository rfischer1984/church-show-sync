package server

// Signals: telling a computer that there's a change or a release to fetch. It asks with
// GET /v1/wait, and the request is held until there's something to say
// (docs/adr/0001-held-requests-for-signals.md). Handlers say who a change is for with the
// signal functions at the end. All of this is in memory: after a restart every computer is
// told to check everything once.

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// WaitMax is the longest a request is held, in seconds. Proxies commonly give up after 60.
const WaitMax = 50

// Signals is who is waiting, and what each person has to hear about.
type Signals struct {
	mu     sync.Mutex
	people map[ID]*person
	// releases numbers the releases to hear about, which are for everyone.
	releases uint64
	// stopping is closed when the server is stopping.
	stopping chan struct{}
	stop     sync.Once
}

// person is someone who has asked for signals since the server started.
type person struct {
	// tag is new each time the server starts, so an older marker is recognised.
	tag string
	// count numbers this person's changes. It counts nobody else's, so a marker says nothing
	// about how busy others are.
	count   uint64
	library map[Name]latest // by app: apps can't see each other's items
	teams   latest
	held    map[ID]*heldRequest // by computer: one each
}

// latest is the number of the latest change and the computer that made it, and the number of
// the latest one that computer didn't make.
type latest struct {
	n      uint64
	by     ID
	others uint64
}

func (l *latest) add(n uint64, by ID) {
	if l.by != by {
		l.others = l.n
	}
	l.n, l.by = n, by
}

// notBy is the number of the latest change this computer didn't make itself.
func (l latest) notBy(device ID) uint64 {
	if l.by == device {
		return l.others
	}
	return l.n
}

type heldRequest struct {
	wake     chan struct{}
	replaced chan struct{}
}

func newSignals() *Signals {
	return &Signals{people: map[ID]*person{}, stopping: make(chan struct{})}
}

// Signal is the answer to a held request: what may be new, and the marker to send next time.
type Signal struct {
	Marker   string `json:"marker"`
	Library  bool   `json:"library"`
	Teams    bool   `json:"teams"`
	Releases bool   `json:"releases"`
}

func (s Signal) any() bool { return s.Library || s.Teams || s.Releases }

// wait answers when there's something this computer hasn't heard about, or after hold. check
// is asked again before a held request is answered, so a computer that was signed out in the
// meantime gets that error instead.
func (g *Signals) wait(ctx context.Context, s *Session, since string, hold time.Duration, check func() error) (Signal, error) {
	select {
	case <-g.stopping:
		return Signal{}, apiErr(http.StatusServiceUnavailable, "The server is stopping. Try again in a minute.")
	default:
	}
	h, release := g.hold(s)
	defer release()
	if out := g.look(s, since); out.any() {
		return out, nil
	}
	timer := time.NewTimer(hold)
	defer timer.Stop()
	for last := false; ; {
		// The first time round, this catches a sign-out from just before the request was held.
		if err := check(); err != nil {
			return Signal{}, err
		}
		if out := g.look(s, since); last || out.any() {
			return out, nil
		}
		select {
		case <-h.wake:
		case <-timer.C:
			last = true
		case <-h.replaced:
			return Signal{Marker: since}, nil
		case <-g.stopping:
			return Signal{Marker: since}, nil
		case <-ctx.Done():
			return Signal{Marker: since}, nil
		}
	}
}

// hold registers a computer's request in place of any it already had.
func (g *Signals) hold(s *Session) (h *heldRequest, release func()) {
	h = &heldRequest{wake: make(chan struct{}, 1), replaced: make(chan struct{})}
	g.mu.Lock()
	defer g.mu.Unlock()
	p := g.people[s.User.ID]
	if p == nil {
		p = &person{tag: string(NewID()), library: map[Name]latest{}, held: map[ID]*heldRequest{}}
		g.people[s.User.ID] = p
	}
	if old := p.held[s.DeviceID]; old != nil {
		close(old.replaced)
	}
	p.held[s.DeviceID] = h
	return h, func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		if p.held[s.DeviceID] == h {
			delete(p.held, s.DeviceID)
		}
	}
}

// look is what's new for a computer since its marker: everything, when the marker isn't one
// this run of the server gave this person.
func (g *Signals) look(s *Session, since string) Signal {
	g.mu.Lock()
	defer g.mu.Unlock()
	p := g.people[s.User.ID]
	out := Signal{Marker: fmt.Sprintf("%s.%d.%d", p.tag, p.count, g.releases)}
	changes, releases, ok := p.heard(since)
	out.Library = !ok || p.library[s.App].notBy(s.DeviceID) > changes
	out.Teams = !ok || p.teams.notBy(s.DeviceID) > changes
	out.Releases = !ok || g.releases > releases
	return out
}

// heard reads a marker: the last change and the last release it covers. Not ok when it isn't
// one this run of the server gave this person.
func (p *person) heard(marker string) (changes, releases uint64, ok bool) {
	parts := strings.Split(marker, ".")
	if len(parts) != 3 || parts[0] != p.tag {
		return 0, 0, false
	}
	changes, err1 := strconv.ParseUint(parts[1], 10, 64)
	releases, err2 := strconv.ParseUint(parts[2], 10, 64)
	return changes, releases, err1 == nil && err2 == nil
}

// changed records a change for these people, made by one computer ("" for none), and wakes
// their held requests. note adds it to a person under its number.
func (g *Signals) changed(who []ID, note func(p *person, n uint64)) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, id := range who {
		p := g.people[id]
		if p == nil {
			continue // Never asked. Their first request is told to check everything.
		}
		p.count++
		note(p, p.count)
		p.wake()
	}
}

// released records that there's a release to hear about, and wakes everyone.
func (g *Signals) released() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.releases++
	for _, p := range g.people {
		p.wake()
	}
}

// mayHaveSignedOut checks the sign-in of this person's held requests now, and answers those
// of computers that were signed out.
func (g *Signals) mayHaveSignedOut(user ID) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if p := g.people[user]; p != nil {
		p.wake()
	}
}

// Stop answers every held request, so that the server can finish. Call it before waiting for
// requests to end.
func (g *Signals) Stop() { g.stop.Do(func() { close(g.stopping) }) }

// wake makes this person's held requests check their sign-in and look again.
func (p *person) wake() {
	for _, h := range p.held {
		select {
		case h.wake <- struct{}{}:
		default:
		}
	}
}

// ------------------------------------------------------------------ the route

func waitForSignal(a *App, w http.ResponseWriter, r *http.Request) error {
	s, err := listeningSession(a, r)
	if err != nil {
		return err
	}
	var q WaitQuery
	if err := queryArgs(r, &q); err != nil {
		return err
	}
	seconds, since := int64(WaitMax), ""
	if q.Seconds != nil {
		seconds = min(max(*q.Seconds, 1), WaitMax)
	}
	if q.Since != nil {
		since = *q.Since
	}
	out, err := a.Signals.wait(r.Context(), s, since, time.Duration(seconds)*time.Second, func() error {
		_, err := listeningSession(a, r)
		return err
	})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

// ------------------------------------------------------------------ who a change is for

// Call these once a change is saved, before answering. A change is saved whether or not its
// signal can be sent: computers also check on their own.

// signalSpaces tells everyone who can see these spaces, and also the people named, that an
// app's items or folders changed.
func (a *App) signalSpaces(app Name, by ID, spaces []ID, also ...ID) {
	a.signalPeople(func(c *Conn) ([]ID, error) { return spacesPeople(c, spaces) }, also, libraryChange(app, by))
}

// signalOwnerRenamed tells everyone who sees this person's shared folders, which carry the
// owner's name.
func (a *App) signalOwnerRenamed(owner, by ID) {
	a.signalPeople(func(c *Conn) ([]ID, error) { return sharesOwnerPeople(c, owner) }, nil, libraryChange(sharesApp, by))
}

func libraryChange(app Name, by ID) func(p *person, n uint64) {
	return func(p *person, n uint64) {
		l := p.library[app]
		l.add(n, by)
		p.library[app] = l
	}
}

// signalTeams tells everyone in these teams, and also the people named, that a team, service,
// template or comment changed.
func (a *App) signalTeams(by ID, teams []ID, also ...ID) {
	a.signalPeople(func(c *Conn) ([]ID, error) { return teamsPeople(c, teams) }, also, teamsChange(by))
}

// signalRead tells a person's other computers that they read some comments.
func (a *App) signalRead(s *Session) {
	a.Signals.changed([]ID{s.User.ID}, teamsChange(s.DeviceID))
}

func teamsChange(by ID) func(p *person, n uint64) {
	return func(p *person, n uint64) { p.teams.add(n, by) }
}

func (a *App) signalPeople(find func(c *Conn) ([]ID, error), also []ID, note func(p *person, n uint64)) {
	var who []ID
	if err := a.DB.Run(func(c *Conn) (err error) { who, err = find(c); return }); err != nil {
		slog.Warn(fmt.Sprintf("Could not tell computers about a change: %v", err))
	}
	a.Signals.changed(append(who, also...), note)
}

// ------------------------------------------------------------------ releases and Service Mode

// serviceWatch is whether Service Mode was on when last looked at, and the timer for its end:
// it can run out without anyone saving anything.
type serviceWatch struct {
	mu    sync.Mutex
	on    bool
	timer *time.Timer
}

// signalReleases tells everyone that a release was added or removed. During Service Mode
// that waits until it ends.
func (a *App) signalReleases() { a.watchServiceMode(true) }

// followServiceMode is for when the server starts, and when Service Mode is started or ended.
// Everyone is told when it ends, because releases may have been added or removed meanwhile.
func (a *App) followServiceMode() { a.watchServiceMode(false) }

func (a *App) watchServiceMode(released bool) {
	watch := &a.serviceWatch
	watch.mu.Lock()
	defer watch.mu.Unlock()
	var row *serviceModeRow
	err := a.DB.Run(func(c *Conn) (err error) { row, err = serviceModeOn(c, now()); return })
	again := time.Minute
	if err != nil {
		slog.Warn("Could not check Service Mode; trying again in a minute: " + err.Error())
	} else if row != nil {
		again = time.Until(time.Unix(row.Ends, 0))
	}
	wasOn := watch.on
	watch.on = err != nil || row != nil
	if watch.timer != nil {
		watch.timer.Stop()
	}
	if watch.on {
		watch.timer = time.AfterFunc(again, func() { guarded("following Service Mode", a.followServiceMode) })
	} else if wasOn || released {
		a.Signals.released()
	}
}
