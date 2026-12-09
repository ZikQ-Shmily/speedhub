package server

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"openwrt-speedhub/internal/store"

	"golang.org/x/crypto/bcrypt"
)

const sessionCookieName = "speedhub_session"

type sessionPayload struct {
	User string `json:"u"`
	Exp  int64  `json:"exp"`
}

type loginAttempt struct {
	count   int
	resetAt time.Time
}

// AuthManager handles admin authentication, signed cookies, and login rate limiting.
type AuthManager struct {
	adminUser     string
	adminPassHash []byte
	sessionSecret []byte
	sessionTTL    time.Duration

	mu       sync.Mutex
	attempts map[string]*loginAttempt
}

// NewAuthManager initializes authentication with bcrypt password hashing and a persistent HMAC key.
func NewAuthManager(adminUser, adminPass, secretEnv, dataDir string) (*AuthManager, error) {
	if strings.TrimSpace(adminUser) == "" {
		adminUser = "admin"
	}
	if adminPass == "" {
		adminPass = "admin123"
	}

	var passHash []byte
	if strings.HasPrefix(adminPass, "$2a$") || strings.HasPrefix(adminPass, "$2b$") {
		passHash = []byte(adminPass)
	} else {
		h, err := bcrypt.GenerateFromPassword([]byte(adminPass), bcrypt.DefaultCost)
		if err != nil {
			return nil, err
		}
		passHash = h
	}

	secret := []byte(strings.TrimSpace(secretEnv))
	if len(secret) < 16 {
		secretPath := filepath.Join(dataDir, ".session_secret")
		if b, err := os.ReadFile(secretPath); err == nil && len(strings.TrimSpace(string(b))) >= 32 {
			secret = []byte(strings.TrimSpace(string(b)))
		} else {
			gen := store.RandomHex(32)
			_ = os.MkdirAll(dataDir, 0o755)
			_ = os.WriteFile(secretPath, []byte(gen), 0o600)
			secret = []byte(gen)
		}
	}

	return &AuthManager{
		adminUser:     adminUser,
		adminPassHash: passHash,
		sessionSecret: secret,
		sessionTTL:    7 * 24 * time.Hour,
		attempts:      make(map[string]*loginAttempt),
	}, nil
}

func clientIP(r *http.Request) string {
	if cf := strings.TrimSpace(r.Header.Get("CF-Connecting-IP")); cf != "" {
		return cf
	}
	if xri := strings.TrimSpace(r.Header.Get("X-Real-IP")); xri != "" {
		return xri
	}
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		parts := strings.Split(xff, ",")
		return strings.TrimSpace(parts[0])
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func (a *AuthManager) checkRateLimit(ip string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := time.Now()
	rec, ok := a.attempts[ip]
	if !ok || now.After(rec.resetAt) {
		return true
	}
	return rec.count < 10
}

func (a *AuthManager) recordFailure(ip string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := time.Now()
	rec, ok := a.attempts[ip]
	if !ok || now.After(rec.resetAt) {
		a.attempts[ip] = &loginAttempt{count: 1, resetAt: now.Add(5 * time.Minute)}
		return
	}
	rec.count++
}

func (a *AuthManager) clearFailures(ip string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.attempts, ip)
}

// VerifyCredentials checks username and password with brute-force throttling.
func (a *AuthManager) VerifyCredentials(r *http.Request, user, pass string) error {
	ip := clientIP(r)
	if !a.checkRateLimit(ip) {
		return errors.New("登录失败次数过多，请 5 分钟后再试")
	}
	if user != a.adminUser || bcrypt.CompareHashAndPassword(a.adminPassHash, []byte(pass)) != nil {
		a.recordFailure(ip)
		return errors.New("用户名或密码错误")
	}
	a.clearFailures(ip)
	return nil
}

func (a *AuthManager) signToken(p sessionPayload) (string, error) {
	raw, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	body := base64.RawURLEncoding.EncodeToString(raw)
	mac := hmac.New(sha256.New, a.sessionSecret)
	mac.Write([]byte(body))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return body + "." + sig, nil
}

func (a *AuthManager) parseToken(token string) (*sessionPayload, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 2 {
		return nil, errors.New("malformed token")
	}
	mac := hmac.New(sha256.New, a.sessionSecret)
	mac.Write([]byte(parts[0]))
	expectedSig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(parts[1]), []byte(expectedSig)) {
		return nil, errors.New("invalid signature")
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, err
	}
	var p sessionPayload
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, err
	}
	if time.Now().Unix() > p.Exp {
		return nil, errors.New("session expired")
	}
	return &p, nil
}

func isHTTPS(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	return strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

// SetSession writes a signed HttpOnly cookie.
func (a *AuthManager) SetSession(w http.ResponseWriter, r *http.Request, user string) error {
	tok, err := a.signToken(sessionPayload{
		User: user,
		Exp:  time.Now().Add(a.sessionTTL).Unix(),
	})
	if err != nil {
		return err
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    tok,
		Path:     "/",
		HttpOnly: true,
		Secure:   isHTTPS(r),
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(a.sessionTTL.Seconds()),
	})
	return nil
}

// ClearSession deletes the session cookie.
func (a *AuthManager) ClearSession(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   isHTTPS(r),
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	})
}

// CurrentUser returns the authenticated admin username or empty string.
func (a *AuthManager) CurrentUser(r *http.Request) string {
	c, err := r.Cookie(sessionCookieName)
	if err != nil || c.Value == "" {
		return ""
	}
	p, err := a.parseToken(c.Value)
	if err != nil {
		return ""
	}
	return p.User
}

// RequireAuth protects admin HTTP handlers.
func (a *AuthManager) RequireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if a.CurrentUser(r) == "" {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "请先登录管理端"})
			return
		}
		next(w, r)
	}
}
