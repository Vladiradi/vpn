package middleware

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/vpn-project/backend/internal/auth"
)

type contextKey string

const contextUserKey contextKey = "user"

// UserLookup loads current identity data instead of trusting stale JWT roles/status.
type UserLookup interface {
	GetAuthIdentity(ctx context.Context, userID string) (email, role, status string, err error)
}

// Auth creates middleware that validates an access token and current user status.
func Auth(tokenService *auth.TokenService, userLookup UserLookup) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			authHeader := r.Header.Get("Authorization")
			if authHeader == "" {
				respondUnauthorized(w, "missing authorization header")
				return
			}

			parts := strings.SplitN(authHeader, " ", 2)
			if len(parts) != 2 || strings.ToLower(parts[0]) != "bearer" {
				respondUnauthorized(w, "invalid authorization header")
				return
			}

			claims, err := tokenService.ValidateToken(parts[1])
			if err != nil {
				respondUnauthorized(w, "invalid or expired token")
				return
			}
			if userLookup == nil {
				respondUnauthorized(w, "user lookup is not configured")
				return
			}

			email, role, status, err := userLookup.GetAuthIdentity(r.Context(), claims.UserID)
			if err != nil || status != "active" {
				respondUnauthorized(w, "user is not active")
				return
			}
			claims.Email = email
			claims.Role = role

			ctx := context.WithValue(r.Context(), contextUserKey, claims)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// AdminOnly restricts access to admin users.
func AdminOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		claims, ok := UserFromContext(r.Context())
		if !ok || claims.Role != "admin" {
			respondForbidden(w, "admin access required")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// UserFromContext extracts user claims from request context.
func UserFromContext(ctx context.Context) (*auth.Claims, bool) {
	claims, ok := ctx.Value(contextUserKey).(*auth.Claims)
	return claims, ok
}

func respondUnauthorized(w http.ResponseWriter, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusUnauthorized)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": message})
}

func respondForbidden(w http.ResponseWriter, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusForbidden)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": message})
}
