package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/vpn-project/backend/internal/agentstream"
	"github.com/vpn-project/backend/internal/auth"
	"github.com/vpn-project/backend/internal/config"
	"github.com/vpn-project/backend/internal/middleware"
	"github.com/vpn-project/backend/internal/storage"
)

const (
	testUserSecret  = "user-test-secret-with-at-least-32-characters"
	testAdminSecret = "admin-test-secret-with-at-least-32-characters"
)

func TestRoutesKeepAdminAndCustomerTokensSeparate(t *testing.T) {
	userTokens := auth.NewTokenService(testUserSecret)
	adminTokens := auth.NewAdminTokenService(testAdminSecret)
	srv := newTestServer(userTokens, adminTokens)
	userToken := mustAccessToken(t, userTokens, "user-id", "user@example.com", "user")
	adminToken := mustAccessToken(t, adminTokens, "admin-id", "admin@example.com", "admin")

	tests := []struct {
		name  string
		path  string
		token string
	}{
		{name: "admin me rejects customer token", path: "/api/v1/admin/me", token: userToken},
		{name: "dashboard rejects customer token", path: "/api/v1/admin/dashboard", token: userToken},
		{name: "traffic rejects customer token", path: "/api/v1/admin/traffic", token: userToken},
		{name: "node traffic rejects customer token", path: "/api/v1/admin/nodes/node-id/traffic", token: userToken},
		{name: "nodes reject customer token", path: "/api/v1/nodes", token: userToken},
		{name: "node by id rejects customer token", path: "/api/v1/nodes/node-id", token: userToken},
		{name: "node config rejects customer token", path: "/api/v1/nodes/node-id/config", token: userToken},
		{name: "users reject customer token", path: "/api/v1/users", token: userToken},
		{name: "user by id rejects customer token", path: "/api/v1/users/user-id", token: userToken},
		{name: "user status rejects customer token", path: "/api/v1/users/user-id/status", token: userToken},
		{name: "admin device creation rejects customer token", path: "/api/v1/users/user-id/devices", token: userToken},
		{name: "offerings reject customer token", path: "/api/v1/offerings", token: userToken},
		{name: "offering by id rejects customer token", path: "/api/v1/offerings/offering-id", token: userToken},
		{name: "all subscriptions reject customer token", path: "/api/v1/admin/subscriptions", token: userToken},
		{name: "subscription activation rejects customer token", path: "/api/v1/admin/subscriptions/subscription-id/activate", token: userToken},
		{name: "customer me rejects admin token", path: "/api/v1/me", token: adminToken},
		{name: "customer devices reject admin token", path: "/api/v1/me/devices", token: adminToken},
		{name: "customer device rejects admin token", path: "/api/v1/me/devices/device-id", token: adminToken},
		{name: "customer config rejects admin token", path: "/api/v1/me/devices/device-id/config", token: adminToken},
		{name: "customer QR rejects admin token", path: "/api/v1/me/devices/device-id/qr", token: adminToken},
		{name: "customer file rejects admin token", path: "/api/v1/me/devices/device-id/file", token: adminToken},
		{name: "customer subscriptions reject admin token", path: "/api/v1/subscriptions", token: adminToken},
		{name: "customer subscription rejects admin token", path: "/api/v1/subscriptions/subscription-id", token: adminToken},
		{name: "customer payment rejects admin token", path: "/api/v1/subscriptions/subscription-id/pay", token: adminToken},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tt.path, nil)
			req.Header.Set("Authorization", "Bearer "+tt.token)
			res := httptest.NewRecorder()

			srv.Handler().ServeHTTP(res, req)

			if res.Code != http.StatusUnauthorized {
				t.Fatalf("status = %d, want %d", res.Code, http.StatusUnauthorized)
			}
		})
	}
}

func TestAdminAuthEndpointsAreRegistered(t *testing.T) {
	srv := newTestServer(auth.NewTokenService(testUserSecret), auth.NewAdminTokenService(testAdminSecret))
	for _, path := range []string{
		"/api/v1/auth/admin/login",
		"/api/v1/auth/admin/refresh",
		"/api/v1/auth/admin/logout",
	} {
		t.Run(path, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{}`))
			res := httptest.NewRecorder()

			srv.Handler().ServeHTTP(res, req)

			if res.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want %d", res.Code, http.StatusBadRequest)
			}
		})
	}
}

func TestPublicAndAgentRoutesDoNotRequireJWT(t *testing.T) {
	srv := newTestServer(auth.NewTokenService(testUserSecret), auth.NewAdminTokenService(testAdminSecret))
	for _, path := range []string{"/api/v1/info", "/api/v1/client-apps"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		res := httptest.NewRecorder()
		srv.Handler().ServeHTTP(res, req)
		if res.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, want %d", path, res.Code, http.StatusOK)
		}
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/nodes/stream", nil)
	res := httptest.NewRecorder()
	srv.Handler().ServeHTTP(res, req)
	if res.Code != http.StatusBadRequest {
		t.Fatalf("agent handshake status = %d, want %d", res.Code, http.StatusBadRequest)
	}
}

func TestAdminMeReturnsCurrentAdminIdentity(t *testing.T) {
	adminTokens := auth.NewAdminTokenService(testAdminSecret)
	lookup := &fakeIdentityLookup{email: "current-admin@example.com", role: "admin", status: "active"}
	srv := &Server{}
	handler := middleware.Auth(adminTokens, lookup)(
		middleware.AdminOnly(http.HandlerFunc(srv.handleAdminMe)),
	)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/me", nil)
	req.Header.Set("Authorization", "Bearer "+mustAccessToken(t, adminTokens, "admin-id", "stale@example.com", "admin"))
	res := httptest.NewRecorder()

	handler.ServeHTTP(res, req)

	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d: %s", res.Code, http.StatusOK, res.Body.String())
	}
	if lookup.userID != "admin-id" {
		t.Fatalf("lookup user ID = %q, want admin-id", lookup.userID)
	}
	var identity struct {
		UserID string `json:"user_id"`
		Email  string `json:"email"`
		Role   string `json:"role"`
	}
	if err := json.NewDecoder(res.Body).Decode(&identity); err != nil {
		t.Fatalf("decode identity: %v", err)
	}
	if identity.UserID != "admin-id" || identity.Email != lookup.email || identity.Role != "admin" {
		t.Fatalf("identity = %+v", identity)
	}
}

type fakeIdentityLookup struct {
	userID string
	email  string
	role   string
	status string
}

func (f *fakeIdentityLookup) GetAuthIdentity(_ context.Context, userID string) (string, string, string, error) {
	f.userID = userID
	return f.email, f.role, f.status, nil
}

func newTestServer(userTokens, adminTokens *auth.TokenService) *Server {
	return New(
		&config.Config{PaymentProvider: "stub"},
		&storage.Storage{Postgres: &storage.Postgres{}, AdminPostgres: &storage.Postgres{}},
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		userTokens,
		adminTokens,
		agentstream.NewHandler(nil, nil, nil, nil, nil),
		nil,
	)
}

func mustAccessToken(t *testing.T, tokens *auth.TokenService, userID, email, role string) string {
	t.Helper()
	pair, err := tokens.GenerateTokenPair(userID, email, role)
	if err != nil {
		t.Fatalf("generate token pair: %v", err)
	}
	return pair.AccessToken
}
