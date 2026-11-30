package agentstream

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestHashXRayConfigCanonicalJSON(t *testing.T) {
	first := map[string]any{
		"nested": map[string]any{"x": true, "b": 2},
		"a":      1,
	}
	second := map[string]any{
		"a":      1,
		"nested": map[string]any{"b": 2, "x": true},
	}

	firstHash, err := HashXRayConfig(first)
	if err != nil {
		t.Fatalf("hash first config: %v", err)
	}
	secondHash, err := HashXRayConfig(second)
	if err != nil {
		t.Fatalf("hash second config: %v", err)
	}
	const want = "3c4acf20e4b86f3471b7e7d664dc10091dfeb62c16bad8375cd6868fd903d77e"
	if firstHash != want || secondHash != want {
		t.Fatalf("hashes = (%q, %q), want %q", firstHash, secondHash, want)
	}

	if _, err := HashXRayConfig(map[string]any{"unsupported": func() {}}); err == nil {
		t.Fatal("HashXRayConfig accepted an unsupported JSON value")
	}
}

func TestConfigPayloadWireContract(t *testing.T) {
	encoded, err := json.Marshal(ConfigPayload{
		NodeID:     "node-1",
		Revision:   7,
		Hash:       strings.Repeat("a", 64),
		XRayConfig: map[string]any{"log": map[string]any{"loglevel": "warning"}},
	})
	if err != nil {
		t.Fatalf("marshal config payload: %v", err)
	}
	want := `{"node_id":"node-1","revision":7,"hash":"` + strings.Repeat("a", 64) + `","xray_config":{"log":{"loglevel":"warning"}}}`
	if string(encoded) != want {
		t.Fatalf("config payload = %s, want %s", encoded, want)
	}
}

func TestParseConfigAck(t *testing.T) {
	hash := strings.Repeat("b", 64)
	for _, status := range []ConfigAckStatus{ConfigAckApplied, ConfigAckFailed} {
		ack, err := ParseConfigAck(map[string]any{
			"revision": 3,
			"hash":     hash,
			"status":   string(status),
			"error":    "test output",
		})
		if err != nil {
			t.Fatalf("parse %s ack: %v", status, err)
		}
		if ack.Revision != 3 || ack.Hash != hash || ack.Status != status || ack.Error != "test output" {
			t.Fatalf("unexpected ack: %+v", ack)
		}
	}
}

func TestParseConfigAckRejectsInvalidPayload(t *testing.T) {
	validHash := strings.Repeat("c", 64)
	tests := []struct {
		name    string
		payload map[string]any
	}{
		{name: "missing revision", payload: map[string]any{"hash": validHash, "status": "applied"}},
		{name: "zero revision", payload: map[string]any{"revision": 0, "hash": validHash, "status": "applied"}},
		{name: "fractional revision", payload: map[string]any{"revision": 1.5, "hash": validHash, "status": "applied"}},
		{name: "invalid hash", payload: map[string]any{"revision": 1, "hash": "not-a-hash", "status": "applied"}},
		{name: "uppercase hash", payload: map[string]any{"revision": 1, "hash": strings.ToUpper(validHash), "status": "applied"}},
		{name: "invalid status", payload: map[string]any{"revision": 1, "hash": validHash, "status": "pending"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := ParseConfigAck(tt.payload); err == nil {
				t.Fatal("ParseConfigAck accepted invalid payload")
			}
		})
	}
}
