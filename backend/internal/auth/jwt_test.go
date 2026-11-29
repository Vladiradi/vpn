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

func TestTokenServicesUseSeparateAudiences(t *testing.T) {
	t.Parallel()

	const secret = "shared-secret-with-at-least-32-characters"
	userTokens := NewTokenService(secret)
	adminTokens := NewAdminTokenService(secret)

	tests := []struct {
		name         string
		service      *TokenService
		other        *TokenService
		role         string
		wantIssuer   string
		wantAudience string
	}{
		{
			name:         "customer",
			service:      userTokens,
			other:        adminTokens,
			role:         "user",
			wantIssuer:   "vpn-user",
			wantAudience: "vpn-user",
		},
		{
			name:         "admin",
			service:      adminTokens,
			other:        userTokens,
			role:         "admin",
			wantIssuer:   "vpn-admin",
			wantAudience: "vpn-admin",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pair, err := tt.service.GenerateTokenPair("identity-id", "identity@example.com", tt.role)
			if err != nil {
				t.Fatalf("GenerateTokenPair() error = %v", err)
			}

			access, err := tt.service.ValidateToken(pair.AccessToken)
			if err != nil {
				t.Fatalf("ValidateToken() error = %v", err)
			}
			assertTokenAudience(t, access, tt.wantIssuer, tt.wantAudience)

			refresh, err := tt.service.ValidateRefreshToken(pair.RefreshToken)
			if err != nil {
				t.Fatalf("ValidateRefreshToken() error = %v", err)
			}
			assertTokenAudience(t, refresh, tt.wantIssuer, tt.wantAudience)

			if _, err := tt.other.ValidateToken(pair.AccessToken); err == nil {
				t.Fatal("other audience accepted access token signed with the same secret")
			}
			if _, err := tt.other.ValidateRefreshToken(pair.RefreshToken); err == nil {
				t.Fatal("other audience accepted refresh token signed with the same secret")
			}
		})
	}
}

func assertTokenAudience(t *testing.T, claims *Claims, wantIssuer, wantAudience string) {
	t.Helper()
	if claims.Issuer != wantIssuer {
		t.Fatalf("issuer = %q, want %q", claims.Issuer, wantIssuer)
	}
	if len(claims.Audience) != 1 || claims.Audience[0] != wantAudience {
		t.Fatalf("audience = %v, want [%s]", claims.Audience, wantAudience)
	}
}
