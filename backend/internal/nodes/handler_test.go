package nodes

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestNormalizeCountryCode(t *testing.T) {
	tests := []struct {
		name   string
		input  string
		want   string
		wantOK bool
	}{
		{name: "lowercase", input: "de", want: "DE", wantOK: true},
		{name: "surrounding whitespace", input: " fr ", want: "FR", wantOK: true},
		{name: "missing", input: "", wantOK: false},
		{name: "too short", input: "D", wantOK: false},
		{name: "too long", input: "DEU", wantOK: false},
		{name: "non-letter", input: "D1", wantOK: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := normalizeCountryCode(tt.input)
			if got != tt.want || ok != tt.wantOK {
				t.Fatalf("normalizeCountryCode(%q) = (%q, %v), want (%q, %v)", tt.input, got, ok, tt.want, tt.wantOK)
			}
		})
	}
}

func TestCreateRejectsInvalidCountryCode(t *testing.T) {
	h := &Handler{}
	req := httptest.NewRequest(http.MethodPost, "/nodes", strings.NewReader(`{"name":"node","hostname":"node.example.com","country_code":"D1"}`))
	res := httptest.NewRecorder()

	h.Create(res, req)

	if res.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d", res.Code, http.StatusBadRequest)
	}
}

func TestUpdateConfigRejectsInvalidCountryCode(t *testing.T) {
	h := &Handler{}
	req := httptest.NewRequest(http.MethodPatch, "/nodes/node-1/config", strings.NewReader(`{"country_code":"USA"}`))
	req.SetPathValue("id", "node-1")
	res := httptest.NewRecorder()

	h.UpdateConfig(res, req)

	if res.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d", res.Code, http.StatusBadRequest)
	}
}

func TestMergeNodeConfigCountryCode(t *testing.T) {
	privateKey := "private"
	publicKey := "public"
	node := &Node{
		CountryCode:       "DE",
		RealityPrivateKey: &privateKey,
		RealityPublicKey:  &publicKey,
		RealityShortIDs:   []string{"short-id"},
	}

	if cfg := mergeNodeConfig(node, UpdateConfigRequest{}); cfg.CountryCode != "DE" {
		t.Fatalf("country code = %q, want DE", cfg.CountryCode)
	}

	countryCode := "FR"
	if cfg := mergeNodeConfig(node, UpdateConfigRequest{CountryCode: &countryCode}); cfg.CountryCode != "FR" {
		t.Fatalf("country code = %q, want FR", cfg.CountryCode)
	}

	suppliedPublicKey := "client-supplied-public-key"
	cfg := mergeNodeConfig(node, UpdateConfigRequest{RealityPublicKey: &suppliedPublicKey})
	if cfg.RealityPrivateKey != &privateKey || cfg.RealityPublicKey != &publicKey {
		t.Fatal("client-supplied public key replaced the existing REALITY keypair")
	}
}

func TestNodeJSONIncludesSyncFieldsAndOmitsSecrets(t *testing.T) {
	privateKey := "private-secret"
	configError := "invalid config"
	node := Node{
		CountryCode:       "DE",
		TokenHash:         "hash-secret",
		APIToken:          "api-secret",
		RealityPrivateKey: &privateKey,
		DesiredRevision:   2,
		DesiredHash:       "desired-hash",
		AppliedRevision:   1,
		AppliedHash:       "applied-hash",
		LastConfigError:   &configError,
	}
	encoded, err := json.Marshal(node)
	if err != nil {
		t.Fatalf("marshal node: %v", err)
	}

	jsonText := string(encoded)
	for _, field := range []string{
		`"country_code":"DE"`,
		`"desired_revision":2`,
		`"desired_hash":"desired-hash"`,
		`"applied_revision":1`,
		`"applied_hash":"applied-hash"`,
		`"last_config_error":"invalid config"`,
	} {
		if !strings.Contains(jsonText, field) {
			t.Errorf("node JSON does not contain %s: %s", field, jsonText)
		}
	}
	for _, secret := range []string{"hash-secret", "api-secret", "private-secret"} {
		if strings.Contains(jsonText, secret) {
			t.Fatalf("node JSON exposes secret %q: %s", secret, jsonText)
		}
	}
}
