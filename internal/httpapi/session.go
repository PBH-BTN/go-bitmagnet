package httpapi

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"golang.org/x/crypto/bcrypt"
	"io"
	"magnetharvester/internal/config"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

type AuthConfig = config.Server
type roleKey struct{}

func isAdmin(ctx context.Context) bool { return ctx.Value(roleKey{}) == "admin" }

const sessionCookie = "mh_session"

type session struct {
	role  string
	until time.Time
}
type attempt struct {
	count int
	until time.Time
}
type access struct {
	cfg      AuthConfig
	mu       sync.Mutex
	sessions map[[32]byte]session
	attempts map[string]attempt
	slots    chan struct{}
}

func newAccess(cfg AuthConfig) *access {
	if cfg.SessionMinutes == 0 {
		cfg.SessionMinutes = 720
	}
	if cfg.Username == "" {
		cfg.Username = "admin"
	}
	if cfg.ReaderUsername == "" {
		cfg.ReaderUsername = "reader"
	}
	return &access{cfg: cfg, sessions: make(map[[32]byte]session), attempts: make(map[string]attempt), slots: make(chan struct{}, 4)}
}
func matches(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	x, y := sha256.Sum256([]byte(a)), sha256.Sum256([]byte(b))
	return subtle.ConstantTimeCompare(x[:], y[:]) == 1
}
func sessionID(r *http.Request) [32]byte {
	c, e := r.Cookie(sessionCookie)
	if e != nil {
		return [32]byte{}
	}
	return sha256.Sum256([]byte(c.Value))
}
func (x *access) role(r *http.Request) string {
	if !x.cfg.Enabled() {
		return "admin"
	}
	token := r.Header.Get("X-API-Key")
	if header := r.Header.Get("Authorization"); header != "" {
		var ok bool
		token, ok = strings.CutPrefix(header, "Bearer ")
		if !ok || token == "" {
			return ""
		}
	} else if token == "" && strings.HasPrefix(r.URL.Path, "/torznab") {
		token = r.URL.Query().Get("apikey")
	}
	if token != "" {
		if matches(x.cfg.Token, token) {
			return "admin"
		}
		if matches(x.cfg.ReaderToken, token) {
			return "reader"
		}
		return ""
	}
	key := sessionID(r)
	x.mu.Lock()
	defer x.mu.Unlock()
	s := x.sessions[key]
	if !time.Now().Before(s.until) {
		delete(x.sessions, key)
		return ""
	}
	return s.role
}
func (a api) auth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		role := a.access.role(r)
		if role == "" {
			if strings.HasPrefix(r.URL.Path, "/torznab") {
				xmlError(w, 100, "Incorrect API key")
				return
			}
			w.Header().Set("WWW-Authenticate", `Bearer realm="MagnetHarvester"`)
			problem(w, 401, "请登录或提供有效的 API 令牌")
			return
		}
		if role != "admin" {
			scope := r.URL.Query().Get("visibility")
			if (r.Method == http.MethodPost && r.URL.Path != "/graphql") || scope != "" && scope != "visible" {
				problem(w, 403, "只读账号无此权限")
				return
			}
		}
		next(w, r.WithContext(context.WithValue(r.Context(), roleKey{}, role)))
	}
}
func (a api) sessionResponse(w http.ResponseWriter, role string) {
	cfg := a.access.cfg
	respond(w, 200, map[string]any{"authenticated": role != "", "role": role, "password_enabled": cfg.PasswordEnabled(), "token_enabled": cfg.Token != "" || cfg.ReaderToken != "", "mode": a.backend.Stats().Mode})
}
func (x *access) ticket(w http.ResponseWriter, r *http.Request, role string) bool {
	x.mu.Lock()
	defer x.mu.Unlock()
	delete(x.sessions, sessionID(r))
	c := &http.Cookie{Name: sessionCookie, Path: "/", HttpOnly: true, Secure: r.TLS != nil || x.cfg.SecureCookie, SameSite: http.SameSiteStrictMode, MaxAge: -1}
	if role != "" {
		now := time.Now()
		for k, s := range x.sessions {
			if !s.until.After(now) {
				delete(x.sessions, k)
			}
		}
		if len(x.sessions) >= 4096 {
			return false
		}
		var bytes [32]byte
		rand.Read(bytes[:])
		c.Value = base64.RawURLEncoding.EncodeToString(bytes[:])
		c.MaxAge = x.cfg.SessionMinutes * 60
		x.sessions[sha256.Sum256([]byte(c.Value))] = session{role, now.Add(time.Duration(c.MaxAge) * time.Second)}
	}
	http.SetCookie(w, c)
	return true
}
func (x *access) allow(ip string) bool {
	x.mu.Lock()
	defer x.mu.Unlock()
	now := time.Now()
	v := x.attempts[ip]
	if !now.Before(v.until) {
		if len(x.attempts) >= 4096 {
			for k, record := range x.attempts {
				if !now.Before(record.until) {
					delete(x.attempts, k)
				}
			}
			if len(x.attempts) >= 4096 {
				return false
			}
		}
		v = attempt{until: now.Add(time.Minute)}
	}
	if v.count >= 10 {
		return false
	}
	v.count++
	x.attempts[ip] = v
	return true
}

func verifyPassword(s, plain, hash string) bool {
	if hash != "" {
		return len(s) <= 72 && bcrypt.CompareHashAndPassword([]byte(hash), []byte(s)) == nil
	}
	return matches(plain, s)
}

func (a api) sessionHandler(w http.ResponseWriter, r *http.Request) {
	x := a.access
	switch r.Method {
	case http.MethodHead, http.MethodGet:
		a.sessionResponse(w, x.role(r))
	case http.MethodDelete:
		x.ticket(w, r, "")
		a.sessionResponse(w, "")
	case http.MethodPost:
		if !x.cfg.PasswordEnabled() {
			problem(w, 403, "未启用密码登录")
			return
		}
		ip, _, _ := net.SplitHostPort(r.RemoteAddr)
		if !x.allow(ip) {
			w.Header().Set("Retry-After", "60")
			problem(w, 429, "登录尝试过多，请稍后再试")
			return
		}
		var in struct{ Username, Password string }
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
		dec.DisallowUnknownFields()
		if dec.Decode(&in) != nil || dec.Decode(new(any)) != io.EOF {
			problem(w, 400, "无效的登录请求")
			return
		}
		select {
		case x.slots <- struct{}{}:
			defer func() { <-x.slots }()
		default:
			problem(w, 429, "请稍后重试")
			return
		}
		role := ""
		if verifyPassword(in.Password, x.cfg.Password, x.cfg.PasswordHash) && matches(x.cfg.Username, in.Username) {
			role = "admin"
		}
		if verifyPassword(in.Password, x.cfg.ReaderPassword, x.cfg.ReaderPasswordHash) && matches(x.cfg.ReaderUsername, in.Username) {
			role = "reader"
		}
		if role == "" {
			problem(w, 401, "用户名或密码不正确")
			return
		}
		x.mu.Lock()
		delete(x.attempts, ip)
		x.mu.Unlock()
		if !x.ticket(w, r, role) {
			problem(w, 503, "登录会话已满")
			return
		}
		a.sessionResponse(w, role)
	default:
		w.WriteHeader(405)
	}
}
