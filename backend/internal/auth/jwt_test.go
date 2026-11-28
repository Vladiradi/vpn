package auth

import "testing"

func TestTokenTypesAreNotInterchangeable(t *testing.T) {
	t.Parallel()

	service := NewTokenService("test-secret-with-at-least-32-characters")
	pair, err := service.GenerateTokenPair("user-id", "user@example.com", "user")
	if err != nil {
		t.Fatalf("GenerateTokenPair() error = %v", err)
	}

	access, err := service.ValidateToken(pair.AccessToken)
	if err != nil {
		t.Fatalf("ValidateToken(access) error = %v", err)
	}
	if access.TokenType != TokenTypeAccess || access.UserID != "user-id" {
		t.Fatalf("unexpected access claims: %+v", access)
	}

	refresh, err := service.ValidateRefreshToken(pair.RefreshToken)
	if err != nil {
		t.Fatalf("ValidateRefreshToken(refresh) error = %v", err)
	}
	if refresh.TokenType != TokenTypeRefresh || refresh.ExpiresAt == nil {
		t.Fatalf("unexpected refresh claims: %+v", refresh)
	}

	if _, err := service.ValidateToken(pair.RefreshToken); err == nil {
		t.Fatal("ValidateToken() accepted a refresh token")
	}
	if _, err := service.ValidateRefreshToken(pair.AccessToken); err == nil {
		t.Fatal("ValidateRefreshToken() accepted an access token")
	}
}

func TestTokenRejectsDifferentSecret(t *testing.T) {
	t.Parallel()

	issuer := NewTokenService("issuer-secret-with-at-least-32-characters")
	pair, err := issuer.GenerateTokenPair("user-id", "user@example.com", "user")
	if err != nil {
		t.Fatalf("GenerateTokenPair() error = %v", err)
	}

	other := NewTokenService("other-secret-with-at-least-32-characters")
	if _, err := other.ValidateToken(pair.AccessToken); err == nil {
		t.Fatal("ValidateToken() accepted token signed with another secret")
	}
}
