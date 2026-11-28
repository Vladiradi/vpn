package middleware

import (
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

type rateWindow struct {
	startedAt time.Time
	count     int
}

// LimitAuthRequests applies a small fixed-window limit to authentication endpoints.
// Behind a trusted reverse proxy, the rightmost X-Forwarded-For address is the
// address appended by that proxy; RemoteAddr remains the fallback.
func LimitAuthRequests(next http.Handler, limit int, window time.Duration) http.Handler {
	if limit <= 0 || window <= 0 {
		return next
	}
	var mu sync.Mutex
	windows := make(map[string]rateWindow)
	requests := 0

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || !strings.HasPrefix(r.URL.Path, "/api/v1/auth/") {
			next.ServeHTTP(w, r)
			return
		}

		now := time.Now()
		ip := requestIP(r)
		mu.Lock()
		requests++
		if requests%1000 == 0 {
			for key, value := range windows {
				if now.Sub(value.startedAt) >= window {
					delete(windows, key)
				}
			}
		}
		current := windows[ip]
		if current.startedAt.IsZero() || now.Sub(current.startedAt) >= window {
			current = rateWindow{startedAt: now}
		}
		current.count++
		windows[ip] = current
		allowed := current.count <= limit
		mu.Unlock()

		if !allowed {
			w.Header().Set("Retry-After", "60")
			respondErrorWithStatus(w, http.StatusTooManyRequests, "too many authentication attempts")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func requestIP(r *http.Request) string {
	if forwarded := r.Header.Get("X-Forwarded-For"); forwarded != "" {
		parts := strings.Split(forwarded, ",")
		candidate := strings.TrimSpace(parts[len(parts)-1])
		if net.ParseIP(candidate) != nil {
			return candidate
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil {
		return host
	}
	return r.RemoteAddr
}

func respondErrorWithStatus(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(`{"error":"` + message + `"}`))
}
