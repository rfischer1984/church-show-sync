package server

// Passwords, device tokens, sign-in and password changes.

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"math/big"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"
)

// Argon2id with the Rust argon2 crate's defaults (m=19456 KiB, t=2, p=1, 32-byte hash,
// 16-byte salt), written as a PHC string, so hashes move between the servers unchanged.
const (
	argonMemory  = 19456
	argonTime    = 2
	argonThreads = 1
	argonKeyLen  = 32
)

var b64 = base64.RawStdEncoding

// HashPassword is an argon2id hash in the PHC form the Rust server writes.
func HashPassword(pw string) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("couldn't hash the password: %w", err)
	}
	key := argon2.IDKey([]byte(pw), salt, argonTime, argonMemory, argonThreads, argonKeyLen)
	return fmt.Sprintf("$argon2id$v=19$m=%d,t=%d,p=%d$%s$%s", argonMemory, argonTime, argonThreads, b64.EncodeToString(salt), b64.EncodeToString(key)), nil
}

func verifyPassword(pw, hash string) bool {
	parts := strings.Split(hash, "$")
	// "", alg, [v=19], params, salt, hash
	if len(parts) < 5 || parts[0] != "" {
		return false
	}
	alg := parts[1]
	rest := parts[2:]
	version := 0x10
	if strings.HasPrefix(rest[0], "v=") {
		v, err := strconv.Atoi(rest[0][2:])
		if err != nil {
			return false
		}
		version = v
		rest = rest[1:]
	}
	if len(rest) != 3 || version != 19 {
		return false
	}
	var m, t, p uint64
	for _, kv := range strings.Split(rest[0], ",") {
		k, v, _ := strings.Cut(kv, "=")
		n, err := strconv.ParseUint(v, 10, 32)
		if err != nil {
			continue
		}
		switch k {
		case "m":
			m = n
		case "t":
			t = n
		case "p":
			p = n
		}
	}
	salt, err1 := b64.DecodeString(rest[1])
	want, err2 := b64.DecodeString(rest[2])
	if err1 != nil || err2 != nil || m == 0 || t == 0 || p == 0 || p > 255 || len(want) == 0 {
		return false
	}
	var got []byte
	switch alg {
	case "argon2id":
		got = argon2.IDKey([]byte(pw), salt, uint32(t), uint32(m), uint8(p), uint32(len(want)))
	case "argon2i":
		got = argon2.Key([]byte(pw), salt, uint32(t), uint32(m), uint8(p), uint32(len(want)))
	default:
		return false
	}
	return subtle.ConstantTimeCompare(got, want) == 1
}

var dummyHash = sync.OnceValue(func() string {
	h, _ := HashPassword("not-a-real-password")
	return h
})

// CheckNewPassword gives the server's message for a password that's too short or long.
func CheckNewPassword(pw string) error {
	n := utf8.RuneCountInString(pw)
	if n < PasswordMin {
		return fmt.Errorf("Use at least %d characters for the password.", PasswordMin)
	}
	if n > PasswordMax {
		return fmt.Errorf("Use at most %d characters for the password.", PasswordMax)
	}
	return nil
}

// GeneratePassword is a readable random password for the admin tool to hand out.
func GeneratePassword() string {
	const chars = "abcdefghjkmnpqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	s := randomText(chars, 16)
	return s[0:4] + "-" + s[4:8] + "-" + s[8:12] + "-" + s[12:16]
}

// randomText is n characters picked from chars, too random to guess.
func randomText(chars string, n int) string {
	b := make([]byte, n)
	for i := range b {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(chars))))
		if err != nil {
			panic(err)
		}
		b[i] = chars[n.Int64()]
	}
	return string(b)
}

// newToken is a new device token. Only its hash is stored.
func newToken() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func tokenHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// Passwords: hashing takes ~19 MB and a CPU core each, so only a few run at once.
type Passwords struct{ sem chan struct{} }

func newPasswords() *Passwords { return &Passwords{sem: make(chan struct{}, PasswordChecks)} }

// authError is an AuthError from Rust: too many attempts (429), wrong (401), refused (403),
// bad (400); anything else is unexpected.
type authKind int

const (
	authWait authKind = iota
	authWrong
	authRefused
	authBad
)

func authErr(kind authKind, msg string) *APIError {
	codes := map[authKind]int{authWait: 429, authWrong: 401, authRefused: 403, authBad: 400}
	return &APIError{Code: codes[kind], Msg: msg}
}

const busy = "The sync server is busy. Try again in a moment."

// run runs password work, waiting at most a few seconds for a turn. The turn is held by the
// work itself, so a client that hangs up mid-way doesn't free it while the hash is still
// running.
func (p *Passwords) run(f func()) error {
	select {
	case p.sem <- struct{}{}:
	case <-time.After(5 * time.Second):
		return authErr(authWait, busy)
	}
	done := make(chan struct{})
	var failed any
	go func() {
		defer func() {
			// A panic here would end the whole server: report it to the caller instead.
			failed = recover()
			<-p.sem
			close(done)
		}()
		f()
	}()
	<-done
	if failed != nil {
		return fmt.Errorf("password work failed: %v", failed)
	}
	return nil
}

// Limiter counts sign-in attempts per address and per account, over 15 minutes. An attempt
// counts before the password is checked, so parallel guesses can't get past the limit.
//
// The address is checked first: an address that's over its limit is turned away without
// touching any account's count, so one address can't lock others out or grow the table.
// Refused attempts don't count, so a lockout ends 15 minutes after the last real guess.
type Limiter struct {
	mu     sync.Mutex
	hits   map[string][]time.Time
	pruned time.Time
	window time.Duration
}

const (
	PerAccount = 10
	PerAddress = 50
	// Past this many tracked addresses and accounts, new ones aren't tracked (their attempts
	// still go through the few-at-a-time password checks), so filling the table can't lock
	// everyone out.
	maxKeys = 100_000
)

func NewLimiter() *Limiter {
	return &Limiter{hits: map[string][]time.Time{}, pruned: time.Now(), window: 15 * time.Minute}
}

// Attempt counts an attempt. False when the address or the account is over its limit.
func (l *Limiter) Attempt(ip, email string) bool {
	return l.attempt(limit{"ip:" + ip, PerAddress}, limit{"acct:" + email, PerAccount})
}

// AttemptFrom counts an attempt that isn't for any account, so only the address has a limit.
func (l *Limiter) AttemptFrom(ip string) bool {
	return l.attempt(limit{"ip:" + ip, PerAddress})
}

// limit is how many recent attempts one key can have.
type limit struct {
	key string
	max int
}

func (l *Limiter) attempt(limits ...limit) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	w := l.window
	if time.Since(l.pruned) > time.Minute {
		for k, v := range l.hits {
			keep := false
			for _, t := range v {
				if time.Since(t) < w {
					keep = true
					break
				}
			}
			if !keep {
				delete(l.hits, k)
			}
		}
		l.pruned = time.Now()
	}
	recent := func(key string) int {
		n := 0
		for _, t := range l.hits[key] {
			if time.Since(t) < w {
				n++
			}
		}
		return n
	}
	for _, lim := range limits {
		if recent(lim.key) >= lim.max {
			return false
		}
	}
	for _, lim := range limits {
		key := lim.key
		v, ok := l.hits[key]
		if len(l.hits) >= maxKeys && !ok {
			continue
		}
		kept := v[:0]
		for _, t := range v {
			if time.Since(t) < w {
				kept = append(kept, t)
			}
		}
		l.hits[key] = append(kept, time.Now())
	}
	return true
}

func (l *Limiter) Succeeded(email string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.hits, "acct:"+email)
}

func login(a *App, req LoginRequest, ip string) (*LoginResponse, error) {
	const wrong = "That email and password don't match an account."
	email := normalizeEmail(req.Email)
	if utf8.RuneCountInString(email) > EmailChars || utf8.RuneCountInString(req.Password) > PasswordMax {
		return nil, authErr(authWrong, wrong)
	}
	if !a.Limiter.Attempt(ip, email) {
		return nil, authErr(authWait, "Too many sign-in attempts. Wait 15 minutes and try again.")
	}
	var found *User
	var hash string
	if err := a.DB.Run(func(c *Conn) (err error) { found, hash, err = accountsUserByEmail(c, email); return }); err != nil {
		return nil, err
	}
	var user *User
	err := a.Passwords.run(func() {
		if found != nil {
			if verifyPassword(req.Password, hash) && !found.Disabled {
				user = found
			}
		} else {
			verifyPassword(req.Password, dummyHash())
		}
	})
	if err != nil {
		return nil, err
	}
	if user == nil {
		return nil, authErr(authWrong, wrong)
	}
	a.Limiter.Succeeded(email)
	device := takeChars(strings.TrimSpace(req.Device), DeviceChars)
	if device == "" {
		device = "Unnamed device"
	}
	token := newToken()
	th := tokenHash(token)
	var deviceID ID
	if err := a.DB.Run(func(c *Conn) (err error) {
		deviceID, err = accountsCreateDevice(c, user.ID, req.App, device, th)
		return
	}); err != nil {
		return nil, err
	}
	return &LoginResponse{Token: token, DeviceID: deviceID, User: *user}, nil
}

func takeChars(s string, n int) string {
	i := 0
	for pos := range s {
		if i == n {
			return s[:pos]
		}
		i++
	}
	return s
}

// hashSlow hashes a new password on the few-at-a-time password turns.
func hashSlow(a *App, pw string) (string, error) {
	var h string
	var herr error
	if err := a.Passwords.run(func() { h, herr = HashPassword(pw) }); err != nil {
		return "", err
	}
	return h, herr
}

// changePassword changes the password and signs out every other device. Wrong current
// passwords count against the same limits as sign-in, so a stolen device can't guess the
// password.
func changePassword(a *App, s *Session, ip, old, new string) error {
	if err := CheckNewPassword(new); err != nil {
		return authErr(authBad, err.Error())
	}
	if utf8.RuneCountInString(old) > PasswordMax {
		return authErr(authRefused, "The current password isn't right.")
	}
	if !a.Limiter.Attempt(ip, s.User.Email) {
		return authErr(authWait, "Too many tries. Wait 15 minutes and try again.")
	}
	var current string
	if err := a.DB.Run(func(c *Conn) (err error) { current, err = accountsUserPassword(c, s.User.ID); return }); err != nil {
		return err
	}
	var hash string
	var herr error
	ok := false
	if err := a.Passwords.run(func() {
		if verifyPassword(old, current) {
			ok = true
			hash, herr = HashPassword(new)
		}
	}); err != nil {
		return err
	}
	if herr != nil {
		return herr
	}
	if !ok {
		return authErr(authRefused, "The current password isn't right.")
	}
	a.Limiter.Succeeded(s.User.Email)
	keep := s.DeviceID
	return a.DB.Run(func(c *Conn) error { return accountsSetPassword(c, s.User.ID, hash, &keep) })
}
