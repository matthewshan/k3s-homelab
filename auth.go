package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	sessionCookie = "mcc_session"
	sessionTTL    = 30 * 24 * time.Hour
	// Login throttling: after this many failures in the window, refuse
	// logins until the window passes. Global, because behind the gateway
	// every request comes from the same proxy address.
	maxLoginFailures = 5
	failureWindow    = 5 * time.Minute
)

type Auth struct {
	password []byte
	key      []byte
	disabled bool
	insecure bool // allow the cookie over plain HTTP (local testing only)

	mu       sync.Mutex
	failures []time.Time
}

func NewAuth(password string, disabled, insecure bool) *Auth {
	// Sessions are signed with a key derived from the password, so they
	// survive restarts and changing the password logs everyone out.
	mac := hmac.New(sha256.New, []byte("minecraft-console session v1"))
	mac.Write([]byte(password))
	return &Auth{password: []byte(password), key: mac.Sum(nil), disabled: disabled, insecure: insecure}
}

func (a *Auth) sign(exp int64) string {
	buf := make([]byte, 8)
	binary.BigEndian.PutUint64(buf, uint64(exp))
	mac := hmac.New(sha256.New, a.key)
	mac.Write(buf)
	return base64.RawURLEncoding.EncodeToString(append(buf, mac.Sum(nil)...))
}

func (a *Auth) valid(token string) bool {
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || len(raw) != 8+sha256.Size {
		return false
	}
	mac := hmac.New(sha256.New, a.key)
	mac.Write(raw[:8])
	if !hmac.Equal(mac.Sum(nil), raw[8:]) {
		return false
	}
	return time.Now().Unix() < int64(binary.BigEndian.Uint64(raw[:8]))
}

func (a *Auth) Authenticated(r *http.Request) bool {
	if a.disabled {
		return true
	}
	c, err := r.Cookie(sessionCookie)
	return err == nil && a.valid(c.Value)
}

// throttled reports whether logins are currently refused.
func (a *Auth) throttled() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	cutoff := time.Now().Add(-failureWindow)
	kept := a.failures[:0]
	for _, t := range a.failures {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	a.failures = kept
	return len(a.failures) >= maxLoginFailures
}

func (a *Auth) recordFailure() {
	a.mu.Lock()
	a.failures = append(a.failures, time.Now())
	a.mu.Unlock()
}

// Login checks the password and sets the session cookie.
func (a *Auth) Login(w http.ResponseWriter, password string) (ok, throttled bool) {
	if a.throttled() {
		return false, true
	}
	if subtle.ConstantTimeCompare([]byte(password), a.password) != 1 {
		a.recordFailure()
		return false, false
	}
	exp := time.Now().Add(sessionTTL)
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    a.sign(exp.Unix()),
		Path:     "/",
		Expires:  exp,
		HttpOnly: true,
		Secure:   !a.insecure,
		SameSite: http.SameSiteStrictMode,
	})
	return true, false
}

func (a *Auth) Logout(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, Secure: !a.insecure, SameSite: http.SameSiteStrictMode})
}

// clientIP is for the audit log only. Behind the gateway, X-Forwarded-For
// carries the client (for Twingate users, the connector's address).
func clientIP(r *http.Request) string {
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		first, _, _ := strings.Cut(xff, ",")
		return strings.TrimSpace(first)
	}
	return r.RemoteAddr
}
