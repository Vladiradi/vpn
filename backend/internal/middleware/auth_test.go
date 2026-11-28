package middleware

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/vpn-project/backend/internal/auth"
)

type fakeUserLookup struct {
	email  string
	role   string
	status string
	err    error
}

func (f fakeUserLookup) GetAuthIdentity(context.Context, string) (string, string, string, error) {
	return f.email, f.role, f.status, f.err
}

func TestAuthRefreshesIdentityFromDatabase(t *testing.T) {
	tokens := auth.NewTokenService("test-secret-with-at-least-32-characters")
	pair, err := tokens.GenerateTokenPair("user-id", "old@example.com", "user")
	if err != nil {
		t.Fatal(err)
	}

	lookup := fakeUserLookup{email: "new@example.com", role: "admin", status: "active"}
	nextCalled := false
	handler := Auth(tokens, lookup)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		nextCalled = true
		claims, ok := UserFromContext(r.Context())
		if !ok || claims.Email != "new@example.com" || claims.Role != "admin" {
			t.Fatalf("claims were not refreshed: %+v", claims)
		}
	}))

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Authorization", "Bearer "+pair.AccessToken)
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)

	if res.Code != http.StatusOK || !nextCalled {
		t.Fatalf("status = %d, nextCalled = %v", res.Code, nextCalled)
	}
}

func TestAuthRejectsNonActiveOrMissingUser(t *testing.T) {
	tokens := auth.NewTokenService("test-secret-with-at-least-32-characters")
	pair, err := tokens.GenerateTokenPair("user-id", "user@example.com", "user")
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name   string
		lookup fakeUserLookup
	}{
		{name: "blocked", lookup: fakeUserLookup{status: "blocked"}},
		{name: "missing", lookup: fakeUserLookup{err: errors.New("not found")}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			handler := Auth(tokens, tt.lookup)(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
				t.Fatal("next handler must not be called")
			}))
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.Header.Set("Authorization", "Bearer "+pair.AccessToken)
			res := httptest.NewRecorder()
			handler.ServeHTTP(res, req)
			if res.Code != http.StatusUnauthorized {
				t.Fatalf("status = %d, want %d", res.Code, http.StatusUnauthorized)
			}
		})
	}
}
