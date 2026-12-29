package server

// Emails to the admins when backups or the Second Copy fail and when they work again, and about
// Lost Files and a disk that's too full.
//
// They're sent by a loop of their own, which looks at how things are now (backup_status.go,
// disk_space.go) and compares that with what each admin was told. So a slow or broken mail server
// holds nothing else up, an email that couldn't be sent is only tried again while it's still
// true, and only for the admin who didn't get it.
//
// Only `serve` runs the loop. `suite-sync backup` saves how the backup went, and the server sees
// it there, so there's never a second email from the command.

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	// emailAfterTries is how many tries in a row fail before anyone is emailed.
	emailAfterTries = 2
	// remindEvery is the time between two emails about the same failure, in seconds.
	remindEvery = day
	// roomFor is how long a disk must have had room, in seconds, before low space on it is news
	// again. Free space can go up and down around the limit.
	roomFor = day
	// settleTime is how long after a start reminders wait, in seconds. A backup that failed before
	// the start is tried again right after it, and may work now.
	settleTime = 10 * 60
	// An admin whose email failed is tried again after emailRetryFirst seconds, then after twice
	// as long each time, up to emailRetryMost.
	emailRetryFirst, emailRetryMost = 5 * 60, 60 * 60
	// filesInEmail is how many Lost Files an email names.
	filesInEmail = 20
)

// EmailFailure is email not working: since when, and why the newest try failed.
type EmailFailure struct {
	Since  int64  `json:"since"`
	To     string `json:"to"`
	Reason string `json:"reason"`
}

// emailState is what's saved about emails, so a restart sends none twice.
type emailState struct {
	Told map[ID]*emailTold `json:"told"`
	// Room is since when a disk that an admin was told about has had room again.
	Room map[backupPlace]int64 `json:"room"`
	// Failure stays until an email can be sent.
	Failure *EmailFailure `json:"failure"`
}

// emailTold is what one admin was told and still holds. Failing is when they last got an email
// saying a place's backups fail. Low is the folder they were told has too little room.
type emailTold struct {
	Failing map[backupPlace]int64  `json:"failing"`
	Lost    []BlobHash             `json:"lost"`
	Low     map[backupPlace]string `json:"low"`
}

// emailer is the running server's side of it. The state is only read from the database once,
// because nothing else writes it, so memory has the newest even when a full disk stops saving.
// mu is never held while sending.
type emailer struct {
	mu      sync.Mutex
	wake    chan struct{}
	state   *emailState // nil until it's read
	saved   string      // the state as the database has it
	unsaved bool        // the last save failed
	waits   map[ID]emailWait
	// settings goes up when the email settings change, so a try with the old ones doesn't count.
	settings int
	began    int64 // when the loop started
}

// emailWait is an admin whose last email failed: when to try again, and how long that wait was.
type emailWait struct{ until, length int64 }

func newEmailer() *emailer {
	return &emailer{wake: make(chan struct{}, 1), waits: map[ID]emailWait{}}
}

// look asks for a look now instead of within a minute.
func (e *emailer) look() {
	select {
	case e.wake <- struct{}{}:
	default:
	}
}

// retry ends every wait after a failed email.
func (e *emailer) retry() {
	e.waits = map[ID]emailWait{}
	e.look()
}

// settingsChanged tries again at once with the new settings.
func (e *emailer) settingsChanged() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.settings++
	e.retry()
}

// load reads the saved state the first time. The caller holds mu.
func (e *emailer) load(db *DB) error {
	if e.state != nil {
		return nil
	}
	return db.Run(func(c *Conn) error {
		s, err := emailStateLoad(c)
		if err == nil {
			e.state = s
		}
		return err
	})
}

// save saves the state if it changed, or if it couldn't be saved before. The caller holds mu.
func (e *emailer) save(db *DB) {
	b, err := json.Marshal(e.state)
	text := string(b)
	if err == nil && text == e.saved {
		return
	}
	if err == nil {
		err = db.Run(func(c *Conn) error { return emailStateSave(c, text) })
	}
	if err == nil {
		e.saved = text
	} else if !e.unsaved { // not once a minute on a full disk
		slog.Error("saving which emails were sent failed: " + err.Error())
	}
	e.unsaved = err != nil
}

// failure is what's wrong with email, for the admin page.
func (e *emailer) failure(db *DB) *EmailFailure {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.load(db); err != nil {
		slog.Error("reading which emails were sent failed: " + err.Error())
		return nil
	}
	return e.state.Failure
}

// failed notes an email that couldn't be sent. The caller holds mu.
func (e *emailer) failed(t int64, to string, reason error) {
	f := EmailFailure{Since: t, To: to, Reason: reason.Error()}
	if e.state.Failure != nil {
		f.Since = e.state.Failure.Since
	}
	e.state.Failure = &f
}

// tested notes how Send Test Email went. When it worked, emails that failed before are tried
// again at once.
func (e *emailer) tested(db *DB, to string, err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if errors.Is(err, errEmailOff) {
		return
	}
	if err := e.load(db); err != nil {
		slog.Error("reading which emails were sent failed: " + err.Error())
		return
	}
	if err != nil {
		e.failed(now(), to, err)
	} else {
		e.state.Failure = nil
		e.retry()
	}
	e.save(db)
}

// ------------------------------------------------------------------ the loop

// BackupEmails sends the emails until stop is closed. An email that's being sent then is finished
// and saved first, and serve waits a little for that. It looks when something changed, and once a
// minute for the reminders, the retries and what `suite-sync backup` saved.
func BackupEmails(a *App, stop <-chan struct{}) {
	a.emails.mu.Lock()
	a.emails.began = now()
	a.emails.mu.Unlock()
	minute := time.NewTicker(time.Minute)
	defer minute.Stop()
	for {
		guarded("emailing the admins", func() { a.emailRound(stop, now(), a.SendEmail) })
		select {
		case <-stop:
			return
		case <-a.emails.wake:
		case <-minute.C:
		}
	}
}

// emailFacts is how things are now.
type emailFacts struct {
	on         bool   // email is set up
	admins     []User // whose accounts aren't turned off
	secondCopy bool
	status     map[backupPlace]BackupStatus
	space      map[backupPlace]spaceNow
}

func (a *App) emailFacts() (*emailFacts, error) {
	f := &emailFacts{status: map[backupPlace]BackupStatus{}, space: a.spaceNow()}
	for _, place := range backupPlaces {
		f.status[place] = a.BackupStatus(place)
	}
	err := a.DB.Run(func(c *Conn) error {
		m, err := mailRow(c)
		if err != nil {
			return err
		}
		set, err := secondCopyLoad(c, a.Config)
		if err != nil {
			return err
		}
		f.on, f.secondCopy = m != nil, set.Folder != ""
		users, err := accountsUsers(c)
		f.admins = slices.DeleteFunc(users, func(u User) bool { return !u.Admin || u.Disabled })
		return err
	})
	return f, err
}

// emailRound sends what's due at time t.
func (a *App) emailRound(stop <-chan struct{}, t int64, send func(to, subject, text string) error) {
	start := time.Now()
	f, err := a.emailFacts()
	if err != nil {
		slog.Error("reading who to email failed: " + err.Error())
		return
	}
	due, settings, err := a.emails.due(a.DB, f, t)
	if err != nil {
		slog.Error("reading which emails were sent failed: " + err.Error())
		return
	}
	for _, admin := range f.admins {
		for _, n := range due[admin.ID] {
			select {
			case <-stop:
				return
			default:
			}
			err := send(admin.Email, n.subject, n.text)
			if errors.Is(err, errEmailOff) {
				return
			}
			// Trying many admins on a mail server that doesn't answer takes minutes.
			a.emails.tried(a.DB, admin, n, settings, t+int64(time.Since(start).Seconds()), err)
			if err != nil {
				slog.Warn("email not sent: "+err.Error(), slog.String("subject", n.subject), slog.String("to", admin.Email))
				break
			}
			slog.Info("email sent", slog.String("subject", n.subject), slog.String("to", admin.Email))
		}
	}
}

// notice is one email to one admin. told notes in the admin's record that they got it.
type notice struct {
	subject, text string
	told          func(*emailTold)
}

// due is each admin's emails to send at time t. It also forgets what isn't true any more.
func (e *emailer) due(db *DB, f *emailFacts, t int64) (map[ID][]notice, int, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.load(db); err != nil {
		return nil, 0, err
	}
	s := e.state
	before := s.Told
	s.Told = map[ID]*emailTold{}
	for _, admin := range f.admins {
		told := before[admin.ID]
		if told == nil {
			told = &emailTold{}
		}
		if told.Failing == nil {
			told.Failing = map[backupPlace]int64{}
		}
		if told.Low == nil {
			told.Low = map[backupPlace]string{}
		}
		s.Told[admin.ID] = told
	}
	s.forgetLow(f, t)
	if !f.on {
		s.Failure = nil
	}
	out := map[ID][]notice{}
	for id, told := range s.Told {
		notices := slices.Concat(told.failing(f, t, t-e.began >= settleTime), told.lost(f), told.low(f))
		if !f.on || len(notices) == 0 {
			delete(e.waits, id)
		} else if t >= e.waits[id].until {
			out[id] = notices
		}
	}
	for id := range e.waits {
		if s.Told[id] == nil {
			delete(e.waits, id)
		}
	}
	e.save(db)
	return out, e.settings, nil
}

// tried notes how sending a notice went. A failure with settings that were changed since then
// says nothing about the new ones.
func (e *emailer) tried(db *DB, admin User, n notice, settings int, t int64, err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err == nil {
		n.told(e.state.Told[admin.ID])
		delete(e.waits, admin.ID)
		if len(e.waits) == 0 {
			e.state.Failure = nil
		}
	} else if settings == e.settings {
		length := min(max(2*e.waits[admin.ID].length, emailRetryFirst), emailRetryMost)
		e.waits[admin.ID] = emailWait{t + length, length}
		e.failed(t, admin.Email, err)
	}
	e.save(db)
}

// ------------------------------------------------------------------ what's due

// failing is the emails about failures and recoveries. remind is false while reminders wait. An
// admin who wasn't told of a failure isn't told that it's over.
func (told *emailTold) failing(f *emailFacts, t int64, remind bool) (out []notice) {
	for _, place := range backupPlaces {
		s := f.status[place]
		trouble := s.trouble()
		last, knows := told.Failing[place]
		switch {
		case place == secondCopyBackups && !f.secondCopy:
			delete(told.Failing, place) // turned off, so there's nothing to say
		case trouble != nil && trouble.Tries >= emailAfterTries && (!knows || remind && t-last >= remindEvery):
			n := failingEmail(place, s.LastGood, *trouble, knows)
			n.told = func(told *emailTold) { told.Failing[place] = t }
			out = append(out, n)
		case knows && trouble == nil && s.LastGood != nil: // a new Second Copy folder has no good one yet
			if !f.on {
				delete(told.Failing, place) // it would be old news once email is on
				continue
			}
			n := workingEmail(place, *s.LastGood)
			n.told = func(told *emailTold) { delete(told.Failing, place) }
			out = append(out, n)
		}
	}
	return out
}

// lost is one email about every Lost File the admin wasn't told of, and one about those that the
// Second Copy may have but that couldn't be looked for. There's none while the search is on. An
// admin told that a file may be lost sees on the page how it ends.
func (told *emailTold) lost(f *emailFacts) (out []notice) {
	s := f.status[mainBackups]
	knows, still := newHashSet(told.Lost...), hashSet{}
	var fresh, unchecked []TroubledFile
	for _, file := range s.Lost {
		still[file.Hash] = true
		switch {
		case file.Searching || knows[file.Hash]:
		case file.Unchecked:
			unchecked = append(unchecked, file)
		default:
			fresh = append(fresh, file)
		}
	}
	// A status that couldn't be read is empty, and doesn't mean the files are back.
	if s.LastGood != nil || s.LastCheck != nil {
		told.Lost = slices.DeleteFunc(told.Lost, func(h BlobHash) bool { return !still[h] })
	}
	for _, files := range [][]TroubledFile{fresh, unchecked} {
		if len(files) == 0 {
			continue
		}
		n := lostEmail(files, files[0].Unchecked)
		n.told = func(told *emailTold) {
			for _, file := range files {
				told.Lost = append(told.Lost, file.Hash)
			}
		}
		out = append(out, n)
	}
	return out
}

// low is the emails about disks with too little room. Folders on one disk share an email, also
// when the second one is measured only after it was sent.
func (told *emailTold) low(f *emailFacts) (out []notice) {
	knows := func(place backupPlace) bool {
		return f.space[place].warning != nil && told.Low[place] == f.space[place].folder
	}
	shared := func(place backupPlace) bool { return f.space[place].warning != nil && f.space[place].warning.Shared }
	covered := slices.ContainsFunc(backupPlaces, func(p backupPlace) bool { return shared(p) && knows(p) })
	for _, place := range backupPlaces {
		now := f.space[place]
		if now.warning == nil || knows(place) {
			continue
		}
		if shared(place) && covered {
			told.Low[place] = now.folder
			continue
		}
		about := []backupPlace{place}
		if shared(place) {
			about = slices.DeleteFunc(slices.Clone(backupPlaces), func(p backupPlace) bool { return !shared(p) })
		}
		n := lowEmail(place, *now.warning)
		n.told = func(told *emailTold) {
			for _, p := range about {
				told.Low[p] = f.space[p].folder
			}
		}
		out = append(out, n)
		if shared(place) {
			break // the other folder is on the same disk
		}
	}
	return out
}

// forgetLow makes low space news again on a disk that has had room for a day.
func (s *emailState) forgetLow(f *emailFacts, t int64) {
	if s.Room == nil {
		s.Room = map[backupPlace]int64{}
	}
	for _, place := range backupPlaces {
		anyTold := false
		for _, told := range s.Told {
			anyTold = anyTold || told.Low[place] != ""
		}
		since, had := s.Room[place]
		switch now := f.space[place]; {
		case !anyTold || now.warning != nil:
			delete(s.Room, place)
		case now.room && !had:
			s.Room[place] = t
		case now.room && t-since >= roomFor:
			delete(s.Room, place)
			for _, told := range s.Told {
				delete(told.Low, place)
			}
		}
	}
}

// ------------------------------------------------------------------ the texts

// Reasons can hold folder names on the server. Admins may see those, but a subject shows up in
// places such as a locked phone, so they stay out of it.

const seeBackups = "To see more, open Settings, then Backups, on the server's admin page.\n"

func emailTime(t int64) string { return time.Unix(t, 0).Format("2 January 2006 at 15:04 MST") }

func failingEmail(place backupPlace, lastGood *int64, trouble BackupFailure, again bool) notice {
	words := wordsFor[place]
	subject := words.is + " failing"
	if again {
		subject = words.is + " still failing"
	}
	good := "none recorded yet"
	if lastGood != nil {
		good = emailTime(*lastGood)
	}
	return notice{subject: subject, text: subject + ".\n\n" +
		"Reason: " + trouble.Reason + "\n" +
		"Failing since: " + emailTime(trouble.Since) + " (" + plural(trouble.Tries, "try", "tries") + ")\n" +
		words.lastGood + good + "\n\n" +
		words.fix + "\n\n" + seeBackups + "\nYou'll get one reminder a day until it works again.\n"}
}

func workingEmail(place backupPlace, made int64) notice {
	words := wordsFor[place]
	subject := words.is + " working again"
	return notice{subject: subject, text: subject + ". You don't need to do anything.\n\n" + words.lastGood + emailTime(made) + "\n"}
}

// lostEmail is about files with no good copy. unchecked: the Second Copy couldn't be looked in.
func lostEmail(files []TroubledFile, unchecked bool) notice {
	n := int64(len(files))
	are := plural(n, "uploaded file is", "uploaded files are")
	subject := are + " lost"
	var b strings.Builder
	if unchecked {
		subject = plural(n, "uploaded file", "uploaded files") + " may be lost"
		b.WriteString(are + " gone or damaged on the server, with no good copy in the backup folder. The Second Copy couldn't be checked, and it may still have a good copy.\n\n")
	} else {
		b.WriteString(subject + ": gone or damaged on the server, with no good copy in any backup folder.\n\n")
	}
	for _, f := range files[:min(len(files), filesInEmail)] {
		b.WriteString("- " + fileWords(f) + "\n")
	}
	if more := n - filesInEmail; more > 0 {
		fmt.Fprintf(&b, "- and %d more\n", more)
	}
	b.WriteString("\n")
	if unchecked {
		b.WriteString("Connect the Second Copy's drive. The server looks there by itself every hour, and the warning on the admin page goes away for each file it finds. If one stays lost, upload it again from a computer that still has it. ")
	} else {
		b.WriteString("Upload them again from a computer that still has them. ")
	}
	if slices.ContainsFunc(files, func(f TroubledFile) bool { return f.Damaged }) {
		b.WriteString("A damaged one has to be removed from the server's files first. ")
	}
	b.WriteString("Backups go on without them.\n\n" + seeBackups)
	return notice{subject: subject, text: b.String()}
}

// fileWords is what an admin knows a file by, and its size.
func fileWords(f TroubledFile) string {
	name := oneLine(f.Name)
	if where := oneLine(f.Where); name == "" {
		name = where
	} else if where != "" {
		name += ", " + where
	}
	if name == "" {
		name = "A file with no name to show"
	}
	return name + " (" + byteWords(f.Size) + ")"
}

func lowEmail(place backupPlace, w SpaceWarning) notice {
	words := wordsFor[place]
	next := words.next
	if w.Shared {
		next = "the next backup and its Second Copy need"
	}
	subject := words.disk + " is low on space"
	return notice{subject: subject, text: subject + ".\n\nIt has " + byteWords(w.Free) + " free, and " + next + " about " + byteWords(w.Needed) +
		". Make room on it before the next backup.\n\n" + seeBackups}
}
