// Package auth implements the admin password hash, signed session tokens and
// a small in-memory login rate limiter. It only uses the Go standard library.
package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	hashScheme       = "pbkdf2-sha256"
	defaultIter      = 210_000
	maxIter          = 10_000_000
	saltSize         = 16
	keySize          = 32
	sessionVersion   = "v2"
	sessionNonceSize = 16
)

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

// HashPassword derives a PBKDF2-HMAC-SHA256 hash string suitable for
// ADMIN_PASSWORD_HASH. Format: pbkdf2-sha256$<iterations>$<salt>$<key>.
func HashPassword(password string) (string, error) {
	if password == "" {
		return "", errors.New("auth: empty password")
	}
	salt := make([]byte, saltSize)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	dk := pbkdf2SHA256([]byte(password), salt, defaultIter, keySize)
	return fmt.Sprintf("%s$%d$%s$%s", hashScheme, defaultIter, b64(salt), b64(dk)), nil
}

// VerifyPassword reports whether password matches the encoded hash, in
// constant time with respect to the stored key.
func VerifyPassword(encoded, password string) bool {
	parts := strings.Split(encoded, "$")
	if len(parts) != 4 || parts[0] != hashScheme {
		return false
	}
	iter, err := strconv.Atoi(parts[1])
	if err != nil || iter < 1 || iter > maxIter {
		return false
	}
	salt, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return false
	}
	want, err := base64.RawURLEncoding.DecodeString(parts[3])
	if err != nil || len(want) == 0 {
		return false
	}
	got := pbkdf2SHA256([]byte(password), salt, iter, len(want))
	return subtle.ConstantTimeCompare(got, want) == 1
}

func pbkdf2SHA256(password, salt []byte, iter, keyLen int) []byte {
	prf := hmac.New(sha256.New, password)
	hashLen := prf.Size()
	numBlocks := (keyLen + hashLen - 1) / hashLen
	dk := make([]byte, 0, numBlocks*hashLen)
	u := make([]byte, hashLen)
	t := make([]byte, hashLen)
	for block := 1; block <= numBlocks; block++ {
		prf.Reset()
		prf.Write(salt)
		prf.Write([]byte{byte(block >> 24), byte(block >> 16), byte(block >> 8), byte(block)})
		u = prf.Sum(u[:0])
		copy(t, u)
		for i := 1; i < iter; i++ {
			prf.Reset()
			prf.Write(u)
			u = prf.Sum(u[:0])
			for j := range t {
				t[j] ^= u[j]
			}
		}
		dk = append(dk, t...)
	}
	return dk[:keyLen]
}

// Sessions issues and verifies HMAC-signed session tokens of the form
// v2.<epoch>.<expUnix>.<nonce>.<signature>. No per-session server-side store is
// needed; bumping Epoch (on password change) invalidates every older token.
type Sessions struct {
	Secret []byte
	TTL    time.Duration
	Now    func() time.Time
	// Epoch is embedded in new tokens; Verify rejects tokens with a different
	// epoch. Use CurrentEpoch/SetEpoch for concurrent access.
	mu    sync.RWMutex
	Epoch uint64
}

// CurrentEpoch returns the current session epoch.
func (s *Sessions) CurrentEpoch() uint64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.Epoch
}

// SetEpoch replaces the session epoch (all tokens issued under other epochs
// stop verifying immediately).
func (s *Sessions) SetEpoch(v uint64) {
	s.mu.Lock()
	s.Epoch = v
	s.mu.Unlock()
}

func (s *Sessions) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Issue returns a new signed token valid for s.TTL.
func (s *Sessions) Issue() (string, error) {
	nonce := make([]byte, sessionNonceSize)
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	payload := fmt.Sprintf("%s.%d.%d.%s", sessionVersion, s.CurrentEpoch(), s.now().Add(s.TTL).Unix(), b64(nonce))
	return payload + "." + b64(sign(s.Secret, payload)), nil
}

// Verify checks the signature and expiry of a token.
func (s *Sessions) Verify(token string) bool {
	if token == "" {
		return false
	}
	idx := strings.LastIndexByte(token, '.')
	if idx <= 0 || idx == len(token)-1 {
		return false
	}
	payload, sig := token[:idx], token[idx+1:]
	got, err := base64.RawURLEncoding.DecodeString(sig)
	if err != nil {
		return false
	}
	want := sign(s.Secret, payload)
	if subtle.ConstantTimeCompare(got, want) != 1 {
		return false
	}
	parts := strings.Split(payload, ".")
	if len(parts) != 4 || parts[0] != sessionVersion {
		return false
	}
	epoch, err := strconv.ParseUint(parts[1], 10, 64)
	if err != nil || epoch != s.CurrentEpoch() {
		return false
	}
	exp, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil {
		return false
	}
	return s.now().Unix() < exp
}

func sign(secret []byte, payload string) []byte {
	m := hmac.New(sha256.New, secret)
	m.Write([]byte(payload))
	return m.Sum(nil)
}

// Limiter blocks a key (client IP) after Max failures inside Window; the
// block lasts Block.
type Limiter struct {
	mu     sync.Mutex
	state  map[string]*attempt
	Max    int
	Window time.Duration
	Block  time.Duration
	Now    func() time.Time
}

type attempt struct {
	fails        int
	first        time.Time
	blockedUntil time.Time
}

func NewLimiter(max int, window, block time.Duration) *Limiter {
	return &Limiter{state: map[string]*attempt{}, Max: max, Window: window, Block: block}
}

func (l *Limiter) now() time.Time {
	if l.Now != nil {
		return l.Now()
	}
	return time.Now()
}

// Allow reports whether key may attempt a login right now.
func (l *Limiter) Allow(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	a, ok := l.state[key]
	if !ok {
		return true
	}
	now := l.now()
	if now.Before(a.blockedUntil) {
		return false
	}
	if a.blockedUntil.IsZero() && now.Sub(a.first) > l.Window {
		delete(l.state, key)
	}
	return true
}

// Fail records one failed attempt for key.
func (l *Limiter) Fail(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	a, ok := l.state[key]
	if !ok {
		a = &attempt{first: now}
		l.state[key] = a
	}
	if now.Sub(a.first) > l.Window {
		a.first = now
		a.fails = 0
	}
	a.fails++
	if a.fails >= l.Max {
		a.blockedUntil = now.Add(l.Block)
		a.fails = 0
		a.first = now
	}
	if len(l.state) > 4096 {
		for k, v := range l.state {
			if now.After(v.blockedUntil) && now.Sub(v.first) > l.Window {
				delete(l.state, k)
			}
		}
	}
}

// Reset clears failures for key after a successful login.
func (l *Limiter) Reset(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.state, key)
}
