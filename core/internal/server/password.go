package server

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// PasswordHash is "pbkdf2-sha256$<iterations>$<salt b64>$<key b64>".
type PasswordHash string

const pbkdf2Iterations = 600000

func NewPasswordHash(plain string) (PasswordHash, error) {
	salt := make([]byte, 16)
	rand.Read(salt)
	key, err := pbkdf2.Key(sha256.New, plain, salt, pbkdf2Iterations, 32)
	if err != nil {
		return "", err
	}
	b64 := base64.RawStdEncoding.EncodeToString
	return PasswordHash(fmt.Sprintf("pbkdf2-sha256$%d$%s$%s", pbkdf2Iterations, b64(salt), b64(key))), nil
}

func (h PasswordHash) Verify(plain string) bool {
	parts := strings.Split(string(h), "$")
	if len(parts) != 4 || parts[0] != "pbkdf2-sha256" {
		return false
	}
	iter, err1 := strconv.Atoi(parts[1])
	salt, err2 := base64.RawStdEncoding.DecodeString(parts[2])
	want, err3 := base64.RawStdEncoding.DecodeString(parts[3])
	if errors.Join(err1, err2, err3) != nil || iter < 1 || len(want) == 0 {
		return false
	}
	got, err := pbkdf2.Key(sha256.New, plain, salt, iter, len(want))
	return err == nil && subtle.ConstantTimeCompare(got, want) == 1
}

const (
	sessionCookie = "tailbox_session"
	sessionTTL    = 12 * time.Hour
	maxSessions   = 1000
	maxLimitKeys  = 10000
)

var (
	errWrongPassword = errors.New("비밀번호가 맞지 않아요")
	errTooMany       = errors.New("비밀번호를 너무 여러 번 틀렸어요. 1분 뒤에 다시 해 주세요")
)

// sessions maps a session token to its expiry. They live only in memory, so
// restarting the share logs everyone out.
type sessions struct {
	mu sync.Mutex
	m  map[string]time.Time
}

func (s *sessions) add(now time.Time) string {
	tok := randHex(32)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.m == nil {
		s.m = map[string]time.Time{}
	}
	if len(s.m) >= maxSessions {
		oldest := ""
		for t, exp := range s.m {
			if now.After(exp) {
				delete(s.m, t)
			} else if oldest == "" || exp.Before(s.m[oldest]) {
				oldest = t
			}
		}
		if len(s.m) >= maxSessions {
			delete(s.m, oldest)
		}
	}
	s.m[tok] = now.Add(sessionTTL)
	return tok
}

func (s *sessions) valid(tok string, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	exp, ok := s.m[tok]
	if ok && now.After(exp) {
		delete(s.m, tok)
		return false
	}
	return ok
}

func (s *sessions) drop(tok string) {
	s.mu.Lock()
	delete(s.m, tok)
	s.mu.Unlock()
}

// limiter counts login failures per key in fixed one-minute windows. An
// attempt counts as a failure from the moment it starts, so parallel guesses
// cannot all slip in before the first one fails.
type limiter struct {
	mu  sync.Mutex
	win map[string]*window
}

type window struct {
	start time.Time
	n     int
}

func (l *limiter) take(key string, max int, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.win == nil {
		l.win = map[string]*window{}
	}
	w := l.win[key]
	if w == nil || now.Sub(w.start) >= time.Minute {
		if len(l.win) >= maxLimitKeys {
			for k, old := range l.win {
				if now.Sub(old.start) >= time.Minute {
					delete(l.win, k)
				}
			}
		}
		if len(l.win) >= maxLimitKeys {
			return false
		}
		w = &window{start: now}
		l.win[key] = w
	}
	if w.n >= max {
		return false
	}
	w.n++
	return true
}

func (l *limiter) give(key string) {
	l.mu.Lock()
	if w := l.win[key]; w != nil && w.n > 0 {
		w.n--
	}
	l.mu.Unlock()
}

// clientAddr is the visitor's address. tailscaled overwrites X-Forwarded-For
// with the Funnel client's address; the last entry is the one it wrote.
func clientAddr(r *http.Request) string {
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		return strings.TrimSpace(xff[strings.LastIndexByte(xff, ',')+1:])
	}
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	return host
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	if !sameOrigin(r) {
		fail(w, errCrossOrigin)
		return
	}
	var body struct {
		Password string `json:"password"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4<<10)).Decode(&body); err != nil {
		fail(w, errBadParam)
		return
	}
	addr, now := "addr "+clientAddr(r), time.Now()
	if !s.limit.take(addr, 5, now) {
		fail(w, errTooMany)
		return
	}
	if !s.limit.take("all", 60, now) {
		s.limit.give(addr)
		fail(w, errTooMany)
		return
	}
	if !s.cfg.Password.Verify(body.Password) {
		fail(w, errWrongPassword)
		return
	}
	s.limit.give(addr)
	s.limit.give("all")
	http.SetCookie(w, s.cookie(s.sessions.add(now), 0))
	reply(w, 200, map[string]bool{"ok": true})
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if !sameOrigin(r) {
		fail(w, errCrossOrigin)
		return
	}
	if c, err := r.Cookie(sessionCookie); err == nil {
		s.sessions.drop(c.Value)
	}
	http.SetCookie(w, s.cookie("", -1))
	reply(w, 200, map[string]bool{"ok": true})
}

// cookie has no Max-Age so the browser drops it when it closes: the
// visitor may be on someone else's computer.
func (s *Server) cookie(value string, maxAge int) *http.Cookie {
	return &http.Cookie{
		Name: sessionCookie, Value: value, Path: s.cfg.Prefix + "/", MaxAge: maxAge,
		HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode,
	}
}

func (s *Server) loggedIn(r *http.Request) bool {
	c, err := r.Cookie(sessionCookie)
	return err == nil && s.sessions.valid(c.Value, time.Now())
}
