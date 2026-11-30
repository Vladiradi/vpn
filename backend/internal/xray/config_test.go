package xray

import (
	"crypto/sha256"
	"encoding/json"
	"testing"
)

func TestConfigBuilder_Build(t *testing.T) {
	cfg, err := NewConfigBuilder(NodeConfig{
		RealityDest:       "www.microsoft.com",
		RealityPrivateKey: "test-private-key",
		RealityShortIDs:   []string{"", "0123456789abcdef"},
		DecoyHost:         "decoy.example.com",
	}, []Client{
		{ID: "a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11", Flow: "xtls-rprx-vision"},
	}).Build()
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}

	// Verify top-level keys exist.
	for _, key := range []string{"log", "api", "inbounds", "outbounds", "routing", "stats", "policy"} {
		if _, ok := cfg[key]; !ok {
			t.Errorf("missing top-level key %q", key)
		}
	}

	// Verify inbound structure (VLESS + API dokodemo-door).
	inbounds, ok := cfg["inbounds"].([]map[string]any)
	if !ok || len(inbounds) != 2 {
		t.Fatalf("expected two inbounds, got %v", cfg["inbounds"])
	}
	inbound := inbounds[0]
	if inbound["port"] != 443 {
		t.Errorf("expected port 443, got %v", inbound["port"])
	}
	if inbound["protocol"] != "vless" {
		t.Errorf("expected vless protocol, got %v", inbound["protocol"])
	}

	streamSettings, ok := inbound["streamSettings"].(map[string]any)
	if !ok {
		t.Fatalf("missing streamSettings")
	}
	if streamSettings["security"] != "reality" {
		t.Errorf("expected reality security, got %v", streamSettings["security"])
	}

	realitySettings, ok := streamSettings["realitySettings"].(map[string]any)
	if !ok {
		t.Fatalf("missing realitySettings")
	}
	if realitySettings["dest"] != "www.microsoft.com:443" {
		t.Errorf("unexpected dest: %v", realitySettings["dest"])
	}

	// Verify config is JSON-serializable.
	if _, err := json.Marshal(cfg); err != nil {
		t.Fatalf("config not JSON-serializable: %v", err)
	}
}

func TestConfigBuilder_Build_MissingDest(t *testing.T) {
	_, err := NewConfigBuilder(NodeConfig{
		RealityPrivateKey: "test-private-key",
		RealityShortIDs:   []string{""},
	}, nil).Build()
	if err == nil {
		t.Fatal("expected error for missing dest")
	}
}

func TestConfigBuilder_Build_MissingPrivateKey(t *testing.T) {
	_, err := NewConfigBuilder(NodeConfig{
		RealityDest:     "www.microsoft.com",
		RealityShortIDs: []string{""},
	}, nil).Build()
	if err == nil {
		t.Fatal("expected error for missing private key")
	}
}

func TestConfigBuilder_Build_MissingShortIDs(t *testing.T) {
	_, err := NewConfigBuilder(NodeConfig{
		RealityDest:       "www.microsoft.com",
		RealityPrivateKey: "test-private-key",
	}, nil).Build()
	if err == nil {
		t.Fatal("expected error for missing short ids")
	}
}

func TestConfigBuilder_EmptyClientsUsesDeterministicPlaceholder(t *testing.T) {
	build := func(privateKey string) map[string]any {
		t.Helper()
		cfg, err := NewConfigBuilder(NodeConfig{
			RealityDest:       "www.microsoft.com",
			RealityPrivateKey: privateKey,
			RealityShortIDs:   []string{"0123456789abcdef"},
		}, nil).Build()
		if err != nil {
			t.Fatal(err)
		}
		return cfg
	}
	placeholderID := func(cfg map[string]any) string {
		t.Helper()
		inbounds := cfg["inbounds"].([]map[string]any)
		settings := inbounds[0]["settings"].(map[string]any)
		clients := settings["clients"].([]map[string]any)
		if len(clients) != 1 || clients[0]["email"] != "unassigned-placeholder" {
			t.Fatalf("unexpected placeholder clients: %+v", clients)
		}
		return clients[0]["id"].(string)
	}

	first := build("test-private-key")
	second := build("test-private-key")
	otherKey := build("other-private-key")
	firstJSON, err := json.Marshal(first)
	if err != nil {
		t.Fatalf("marshal first config: %v", err)
	}
	secondJSON, err := json.Marshal(second)
	if err != nil {
		t.Fatalf("marshal second config: %v", err)
	}
	if string(firstJSON) != string(secondJSON) {
		t.Fatal("identical empty-node settings produced different config JSON")
	}
	if sha256.Sum256(firstJSON) != sha256.Sum256(secondJSON) {
		t.Fatal("identical empty-node settings produced different hashes")
	}

	firstID := placeholderID(first)
	if firstID != placeholderID(second) {
		t.Fatal("identical REALITY private key produced different placeholder UUIDs")
	}
	if firstID == placeholderID(otherKey) {
		t.Fatal("different REALITY private keys produced the same placeholder UUID")
	}
	if len(firstID) != 36 || firstID == "00000000-0000-0000-0000-000000000000" {
		t.Fatalf("unsafe placeholder UUID %q", firstID)
	}
	if firstID[14] != '4' || (firstID[19] != '8' && firstID[19] != '9' && firstID[19] != 'a' && firstID[19] != 'b') {
		t.Fatalf("placeholder UUID has invalid version or variant: %q", firstID)
	}

	inbounds := first["inbounds"].([]map[string]any)
	settings := inbounds[0]["settings"].(map[string]any)
	fallbacks := settings["fallbacks"].([]map[string]any)
	if fallbacks[0]["dest"] != "decoy-site:80" {
		t.Fatalf("default decoy = %v, want decoy-site:80", fallbacks[0]["dest"])
	}
}
