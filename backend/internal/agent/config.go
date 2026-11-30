// Package agent implements the node agent's XRay process and configuration lifecycle.
package agent

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"strings"
)

// ConfigPayload is a versioned full XRay configuration snapshot from the panel.
type ConfigPayload struct {
	Revision   int64
	Hash       string
	XRayConfig map[string]any
}

// ParseConfigPayload validates the panel payload and its canonical configuration hash.
// Revision and Hash are populated when present even if a later validation step fails,
// so the caller can acknowledge a rejected snapshot without echoing its contents.
func ParseConfigPayload(payload map[string]any) (ConfigPayload, error) {
	var cfg ConfigPayload
	if hash, ok := payload["hash"].(string); ok {
		cfg.Hash = hash
	}

	revision, err := parseRevision(payload["revision"])
	if err != nil {
		return cfg, err
	}
	cfg.Revision = revision

	if cfg.Hash == "" {
		return cfg, fmt.Errorf("config hash is required")
	}
	hash := cfg.Hash
	if !isLowerSHA256(hash) {
		return cfg, fmt.Errorf("config hash must be a lowercase SHA-256 hex string")
	}

	xrayConfig, ok := payload["xray_config"].(map[string]any)
	if !ok || xrayConfig == nil {
		return cfg, fmt.Errorf("xray_config must be a JSON object")
	}
	cfg.XRayConfig = xrayConfig

	canonical, err := json.Marshal(xrayConfig)
	if err != nil {
		return cfg, fmt.Errorf("marshal xray config: %w", err)
	}
	if err := validateConfigHash(hash, canonical); err != nil {
		return cfg, err
	}
	return cfg, nil
}

func parseRevision(value any) (int64, error) {
	var revision int64
	switch v := value.(type) {
	case json.Number:
		parsed, err := v.Int64()
		if err != nil {
			return 0, fmt.Errorf("config revision must be an integer greater than zero")
		}
		revision = parsed
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) || math.Trunc(v) != v || v >= float64(math.MaxInt64) {
			return 0, fmt.Errorf("config revision must be an integer greater than zero")
		}
		revision = int64(v)
	case int:
		revision = int64(v)
	case int64:
		revision = v
	case uint64:
		if v > math.MaxInt64 {
			return 0, fmt.Errorf("config revision must be an integer greater than zero")
		}
		revision = int64(v)
	default:
		return 0, fmt.Errorf("config revision is required and must be a JSON number")
	}
	if revision <= 0 {
		return 0, fmt.Errorf("config revision must be greater than zero")
	}
	return revision, nil
}

func isLowerSHA256(hash string) bool {
	if len(hash) != sha256.Size*2 || hash != strings.ToLower(hash) {
		return false
	}
	decoded, err := hex.DecodeString(hash)
	return err == nil && len(decoded) == sha256.Size
}

func canonicalConfig(config map[string]any) ([]byte, error) {
	if config == nil {
		return nil, fmt.Errorf("xray_config must be a JSON object")
	}
	canonical, err := json.Marshal(config)
	if err != nil {
		return nil, fmt.Errorf("marshal xray config: %w", err)
	}
	return canonical, nil
}

func validateConfigHash(expected string, canonical []byte) error {
	if !isLowerSHA256(expected) {
		return fmt.Errorf("config hash must be a lowercase SHA-256 hex string")
	}
	actual := sha256.Sum256(canonical)
	actualHex := hex.EncodeToString(actual[:])
	if subtle.ConstantTimeCompare([]byte(actualHex), []byte(expected)) != 1 {
		return fmt.Errorf("config hash mismatch: expected %s, calculated %s", expected, actualHex)
	}
	return nil
}

func fileSHA256(data []byte) string {
	hash := sha256.Sum256(data)
	return hex.EncodeToString(hash[:])
}
