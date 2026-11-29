package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

type fakeSessionStore struct {
	createCalls         int
	createdIdentityID   string
	createdRefreshToken string
	createdExpiresAt    time.Time
	rotateCalls         int
	rotatedIdentityID   string
	rotatedOldToken     string
	rotatedNewToken     string
	rotatedExpiresAt    time.Time
	revokeCalls         int
	revokedRefreshToken string
}

func (f *fakeSessionStore) CreateSession(_ context.Context, identityID, refreshToken string, expiresAt time.Time) error {
	f.createCalls++
	f.createdIdentityID = identityID
	f.createdRefreshToken = refreshToken
	f.createdExpiresAt = expiresAt
	return nil
}

func (f *fakeSessionStore) RotateSession(_ context.Context, identityID, oldToken, newToken string, expiresAt time.Time) error {
	f.rotateCalls++
	f.rotatedIdentityID = identityID
	f.rotatedOldToken = oldToken
	f.rotatedNewToken = newToken
	f.rotatedExpiresAt = expiresAt
	return nil
}

func (f *fakeSessionStore) RevokeSession(_ context.Context, refreshToken string) error {
	f.revokeCalls++
	f.revokedRefreshToken = refreshToken
	return nil
}

func TestTokenPairHelpersUseIndependentStores(t *testing.T) {
	t.Parallel()

	const secret = "shared-secret-with-at-least-32-characters"
	userSessions := &fakeSessionStore{}
	adminSessions := &fakeSessionStore{}
	handler := NewHandler(
		nil, nil, nil,
		NewTokenService(secret), NewAdminTokenService(secret),
		userSessions, adminSessions,
	)

	adminPair, err := issueTokenPair(
		context.Background(), handler.adminTokens, handler.adminSessions,
		"admin-id", "admin@example.com", "admin",
	)
	if err != nil {
		t.Fatalf("issue admin token pair: %v", err)
	}
	assertCreatedSession(t, adminSessions, "admin-id", adminPair.RefreshToken)
	if userSessions.createCalls != 0 {
		t.Fatal("admin token pair created a customer session")
	}

	userPair, err := issueTokenPair(
		context.Background(), handler.userTokens, handler.userSessions,
		"user-id", "user@example.com", "user",
	)
	if err != nil {
		t.Fatalf("issue customer token pair: %v", err)
	}
	assertCreatedSession(t, userSessions, "user-id", userPair.RefreshToken)
	if adminSessions.createCalls != 1 {
		t.Fatal("customer token pair changed the admin session store")
	}

	newAdminPair, err := rotateTokenPair(
		context.Background(), handler.adminTokens, handler.adminSessions,
		"admin-id", "admin@example.com", "admin", adminPair.RefreshToken,
	)
	if err != nil {
		t.Fatalf("rotate admin token pair: %v", err)
	}
	assertRotatedSession(t, adminSessions, "admin-id", adminPair.RefreshToken, newAdminPair.RefreshToken)
	if userSessions.rotateCalls != 0 {
		t.Fatal("admin rotation changed the customer session store")
	}

	newUserPair, err := rotateTokenPair(
		context.Background(), handler.userTokens, handler.userSessions,
		"user-id", "user@example.com", "user", userPair.RefreshToken,
	)
	if err != nil {
		t.Fatalf("rotate customer token pair: %v", err)
	}
	assertRotatedSession(t, userSessions, "user-id", userPair.RefreshToken, newUserPair.RefreshToken)
	if adminSessions.rotateCalls != 1 {
		t.Fatal("customer rotation changed the admin session store")
	}
}

func TestRefreshRejectsOtherAudience(t *testing.T) {
	t.Parallel()

	const secret = "shared-secret-with-at-least-32-characters"
	userTokens := NewTokenService(secret)
	adminTokens := NewAdminTokenService(secret)
	userSessions := &fakeSessionStore{}
	adminSessions := &fakeSessionStore{}
	handler := NewHandler(nil, nil, nil, userTokens, adminTokens, userSessions, adminSessions)

	userPair, err := userTokens.GenerateTokenPair("user-id", "user@example.com", "user")
	if err != nil {
		t.Fatal(err)
	}
	adminPair, err := adminTokens.GenerateTokenPair("admin-id", "admin@example.com", "admin")
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name    string
		handler http.HandlerFunc
		token   string
	}{
		{name: "customer refresh rejects admin token", handler: handler.Refresh, token: adminPair.RefreshToken},
		{name: "admin refresh rejects customer token", handler: handler.AdminRefresh, token: userPair.RefreshToken},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res := httptest.NewRecorder()
			tt.handler.ServeHTTP(res, newRefreshRequest(t, tt.token))
			if res.Code != http.StatusUnauthorized {
				t.Fatalf("status = %d, want %d", res.Code, http.StatusUnauthorized)
			}
		})
	}
	if userSessions.rotateCalls != 0 || adminSessions.rotateCalls != 0 {
		t.Fatal("cross-audience refresh rotated a session")
	}
}

func TestLogoutUsesIndependentSessionStores(t *testing.T) {
	t.Parallel()

	userSessions := &fakeSessionStore{}
	adminSessions := &fakeSessionStore{}
	handler := NewHandler(nil, nil, nil, nil, nil, userSessions, adminSessions)

	userResponse := httptest.NewRecorder()
	handler.Logout(userResponse, newRefreshRequest(t, "customer-refresh"))
	if userResponse.Code != http.StatusNoContent {
		t.Fatalf("customer logout status = %d", userResponse.Code)
	}
	if userSessions.revokeCalls != 1 || userSessions.revokedRefreshToken != "customer-refresh" {
		t.Fatalf("unexpected customer revocation: %+v", userSessions)
	}
	if adminSessions.revokeCalls != 0 {
		t.Fatal("customer logout used the admin session store")
	}

	adminResponse := httptest.NewRecorder()
	handler.AdminLogout(adminResponse, newRefreshRequest(t, "admin-refresh"))
	if adminResponse.Code != http.StatusNoContent {
		t.Fatalf("admin logout status = %d", adminResponse.Code)
	}
	if adminSessions.revokeCalls != 1 || adminSessions.revokedRefreshToken != "admin-refresh" {
		t.Fatalf("unexpected admin revocation: %+v", adminSessions)
	}
	if userSessions.revokeCalls != 1 {
		t.Fatal("admin logout used the customer session store")
	}
}

func assertCreatedSession(t *testing.T, store *fakeSessionStore, identityID, refreshToken string) {
	t.Helper()
	if store.createCalls != 1 || store.createdIdentityID != identityID || store.createdRefreshToken != refreshToken {
		t.Fatalf("unexpected created session: %+v", store)
	}
}

func assertRotatedSession(t *testing.T, store *fakeSessionStore, identityID, oldToken, newToken string) {
	t.Helper()
	if store.rotateCalls != 1 || store.rotatedIdentityID != identityID ||
		store.rotatedOldToken != oldToken || store.rotatedNewToken != newToken {
		t.Fatalf("unexpected rotated session: %+v", store)
	}
}

func newRefreshRequest(t *testing.T, refreshToken string) *http.Request {
	t.Helper()
	body, err := json.Marshal(refreshRequest{RefreshToken: refreshToken})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	return req
}
