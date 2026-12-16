package server

import (
	"crypto/sha256"
	"encoding/hex"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

type tokenBucket struct {
	tokens float64
	last   time.Time
}

type rateLimiter struct {
	mu         sync.Mutex
	buckets    map[string]*tokenBucket
	ratePerSec float64
	burst      float64
	lastSweep  time.Time
}

func newRateLimiter(perMinute, burst int) *rateLimiter {
	if burst < 1 {
		burst = 1
	}
	return &rateLimiter{
		buckets:    make(map[string]*tokenBucket),
		ratePerSec: float64(perMinute) / 60,
		burst:      float64(burst),
		lastSweep:  time.Now(),
	}
}

func (l *rateLimiter) allow(key string, now time.Time) (bool, int, time.Duration) {
	if l == nil || l.ratePerSec <= 0 {
		return true, int(l.burst), 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if now.Sub(l.lastSweep) > 10*time.Minute || len(l.buckets) > 10000 {
		for k, b := range l.buckets {
			if now.Sub(b.last) > 10*time.Minute {
				delete(l.buckets, k)
			}
		}
		l.lastSweep = now
	}
	b := l.buckets[key]
	if b == nil {
		b = &tokenBucket{tokens: l.burst, last: now}
		l.buckets[key] = b
	}
	b.tokens += now.Sub(b.last).Seconds() * l.ratePerSec
	if b.tokens > l.burst {
		b.tokens = l.burst
	}
	b.last = now
	if b.tokens < 1 {
		reset := time.Duration((1 - b.tokens) / l.ratePerSec * float64(time.Second))
		return false, 0, reset
	}
	b.tokens--
	return true, int(b.tokens), 0
}

func (s *Server) rateLimit(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/api/") &&
			!strings.HasPrefix(r.URL.Path, "/reader/") &&
			r.URL.Path != "/accounts/ClientLogin" && r.URL.Path != "/api/v1/accounts/ClientLogin" {
			next.ServeHTTP(w, r)
			return
		}
		login := r.URL.Path == "/api/v1/auth/login" || r.URL.Path == "/api/v1/auth/tokens" ||
			r.URL.Path == "/api/v1/auth/register" || r.URL.Path == "/api/v1/setup" ||
			r.URL.Path == "/api/v1/auth/password-reset" ||
			r.URL.Path == "/api/v1/auth/password-reset/request" ||
			r.URL.Path == "/accounts/ClientLogin" || r.URL.Path == "/api/v1/accounts/ClientLogin"
		limiter := s.apiLimiter
		limit := s.cfg.RateLimitPerMinute
		if login {
			limiter = s.loginLimiter
			limit = s.cfg.LoginRateLimitPerMinute
		}
		ip := clientIP(r)
		ok, remaining, reset := limiter.allow(ip, time.Now())
		w.Header().Set("X-RateLimit-Limit", intString(limit))
		w.Header().Set("X-RateLimit-Remaining", intString(remaining))
		if reset > 0 {
			w.Header().Set("X-RateLimit-Reset", intString(int(reset.Seconds()+0.999)))
		}
		if !ok {
			secs := int(reset.Seconds() + 0.999)
			if secs < 1 {
				secs = 1
			}
			w.Header().Set("Retry-After", intString(secs))
			if login {
				_ = s.store.RecordAuthAttempt("", "", hashIP(ip), false, "rate_limited")
			}
			writeProblem(w, r, http.StatusTooManyRequests, "rate_limited", "too many requests", nil)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil {
		return host
	}
	return r.RemoteAddr
}

func hashIP(ip string) string {
	sum := sha256.Sum256([]byte(ip))
	return hex.EncodeToString(sum[:])
}

func intString(n int) string {
	if n < 0 {
		n = 0
	}
	return strconvItoa(n)
}

func strconvItoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}
