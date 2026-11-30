package agent

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"
)

func canonicalForTest(t *testing.T, config map[string]any) ([]byte, string) {
	t.Helper()
	canonical, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256(canonical)
	return canonical, hex.EncodeToString(hash[:])
}

func payloadForTest(t *testing.T, revision any, config map[string]any) map[string]any {
	t.Helper()
	_, hash := canonicalForTest(t, config)
	return map[string]any{
		"node_id":     "node-1",
		"revision":    revision,
		"hash":        hash,
		"xray_config": config,
	}
}

func TestParseConfigPayloadCanonicalHash(t *testing.T) {
	config := map[string]any{
		"z": float64(1),
		"a": map[string]any{"second": true, "first": "value"},
	}
	payload := payloadForTest(t, json.Number("9223372036854775807"), config)

	cfg, err := ParseConfigPayload(payload)
	if err != nil {
		t.Fatalf("ParseConfigPayload() error = %v", err)
	}
	if cfg.Revision != 9223372036854775807 {
		t.Fatalf("revision = %d", cfg.Revision)
	}
	_, expectedHash := canonicalForTest(t, config)
	if cfg.Hash != expectedHash {
		t.Fatalf("hash = %q, want %q", cfg.Hash, expectedHash)
	}
}

func TestParseConfigPayloadRejectsInvalidSnapshots(t *testing.T) {
	config := map[string]any{"private_key": "never-include-this-secret"}
	valid := payloadForTest(t, json.Number("1"), config)
	validHash := valid["hash"].(string)

	tests := []struct {
		name    string
		mutate  func(map[string]any)
		wantErr string
	}{
		{name: "missing revision", mutate: func(p map[string]any) { delete(p, "revision") }, wantErr: "revision"},
		{name: "zero revision", mutate: func(p map[string]any) { p["revision"] = json.Number("0") }, wantErr: "greater than zero"},
		{name: "fractional revision", mutate: func(p map[string]any) { p["revision"] = json.Number("1.5") }, wantErr: "integer"},
		{name: "string revision", mutate: func(p map[string]any) { p["revision"] = "1" }, wantErr: "number"},
		{name: "missing hash", mutate: func(p map[string]any) { delete(p, "hash") }, wantErr: "hash is required"},
		{name: "uppercase hash", mutate: func(p map[string]any) { p["hash"] = strings.ToUpper(validHash) }, wantErr: "lowercase"},
		{name: "wrong hash", mutate: func(p map[string]any) { p["hash"] = strings.Repeat("0", 64) }, wantErr: "mismatch"},
		{name: "missing config", mutate: func(p map[string]any) { delete(p, "xray_config") }, wantErr: "JSON object"},
		{name: "non-object config", mutate: func(p map[string]any) { p["xray_config"] = []any{} }, wantErr: "JSON object"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			payload := payloadForTest(t, json.Number("1"), config)
			tt.mutate(payload)
			_, err := ParseConfigPayload(payload)
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("error = %v, want substring %q", err, tt.wantErr)
			}
			if strings.Contains(err.Error(), "never-include-this-secret") {
				t.Fatalf("error leaked config secret: %v", err)
			}
		})
	}
}

func TestParseConfigPayloadRetainsAckIdentityOnFailure(t *testing.T) {
	config := map[string]any{"inbounds": []any{}}
	payload := payloadForTest(t, json.Number("7"), config)
	payload["xray_config"] = nil

	cfg, err := ParseConfigPayload(payload)
	if err == nil {
		t.Fatal("expected error")
	}
	if cfg.Revision != 7 || cfg.Hash != payload["hash"] {
		t.Fatalf("ack identity = revision %d, hash %q", cfg.Revision, cfg.Hash)
	}
}
