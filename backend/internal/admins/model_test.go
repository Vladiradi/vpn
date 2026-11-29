package admins

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestAdminJSONHidesSecrets(t *testing.T) {
	t.Parallel()

	passwordHash := "secret-password-hash"
	totpSecret := "secret-totp-key"
	payload, err := json.Marshal(Admin{
		ID:           "admin-id",
		Email:        "admin@example.com",
		PasswordHash: &passwordHash,
		TOTPSecret:   &totpSecret,
		Status:       StatusActive,
	})
	if err != nil {
		t.Fatalf("marshal admin: %v", err)
	}

	jsonPayload := string(payload)
	for _, secret := range []string{passwordHash, totpSecret, "password_hash", "totp_secret"} {
		if strings.Contains(jsonPayload, secret) {
			t.Fatalf("admin JSON contains secret %q: %s", secret, jsonPayload)
		}
	}
	if !strings.Contains(jsonPayload, `"email":"admin@example.com"`) {
		t.Fatalf("admin JSON omitted public identity fields: %s", jsonPayload)
	}
}
