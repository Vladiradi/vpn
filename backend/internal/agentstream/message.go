package agentstream

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
)

// MessageType defines the kind of message exchanged between panel and agent.
type MessageType string

const (
	// Agent → Panel
	MessageTypeHello     MessageType = "hello"
	MessageTypeHeartbeat MessageType = "heartbeat"
	MessageTypeStats     MessageType = "stats"
	MessageTypeConfigAck MessageType = "config_ack"

	// Panel → Agent
	MessageTypeConfig MessageType = "config"
	MessageTypePing   MessageType = "ping"
	MessageTypeError  MessageType = "error"
)

// Message is the envelope for all websocket messages.
type Message struct {
	Type MessageType `json:"type"`
	// Payload is type-specific JSON data.
	Payload map[string]any `json:"payload,omitempty"`
}

// HelloPayload is sent by the agent on connection.
type HelloPayload struct {
	Token    string `json:"token"`
	PublicIP string `json:"public_ip"`
	Version  string `json:"version"`
}

// ConfigPayload is sent by the panel to configure XRay.
type ConfigPayload struct {
	NodeID     string         `json:"node_id"`
	Revision   int64          `json:"revision"`
	Hash       string         `json:"hash"`
	XRayConfig map[string]any `json:"xray_config"`
}

// ConfigAckStatus describes the result of applying a configuration revision.
type ConfigAckStatus string

const (
	ConfigAckApplied ConfigAckStatus = "applied"
	ConfigAckFailed  ConfigAckStatus = "failed"
)

// ConfigAckPayload is sent by the agent after applying or rejecting a config.
type ConfigAckPayload struct {
	Revision int64           `json:"revision"`
	Hash     string          `json:"hash"`
	Status   ConfigAckStatus `json:"status"`
	Error    string          `json:"error,omitempty"`
}

// HashXRayConfig returns the lowercase SHA-256 of the compact canonical JSON encoding.
func HashXRayConfig(config map[string]any) (string, error) {
	encoded, err := json.Marshal(config)
	if err != nil {
		return "", fmt.Errorf("marshal XRay config: %w", err)
	}
	digest := sha256.Sum256(encoded)
	return hex.EncodeToString(digest[:]), nil
}

// ParseConfigAck decodes and validates an agent acknowledgement.
func ParseConfigAck(payload map[string]any) (ConfigAckPayload, error) {
	encoded, err := json.Marshal(payload)
	if err != nil {
		return ConfigAckPayload{}, fmt.Errorf("marshal config ack: %w", err)
	}
	var ack ConfigAckPayload
	if err := json.Unmarshal(encoded, &ack); err != nil {
		return ConfigAckPayload{}, fmt.Errorf("decode config ack: %w", err)
	}
	if ack.Revision <= 0 {
		return ConfigAckPayload{}, fmt.Errorf("config ack revision must be positive")
	}
	decodedHash, err := hex.DecodeString(ack.Hash)
	if err != nil || len(decodedHash) != sha256.Size || ack.Hash != strings.ToLower(ack.Hash) {
		return ConfigAckPayload{}, fmt.Errorf("config ack hash must be lowercase SHA-256 hex")
	}
	if ack.Status != ConfigAckApplied && ack.Status != ConfigAckFailed {
		return ConfigAckPayload{}, fmt.Errorf("invalid config ack status %q", ack.Status)
	}
	return ack, nil
}

// HeartbeatPayload is sent periodically by the agent.
type HeartbeatPayload struct {
	Status string `json:"status"`
}

// StatsPayload is sent periodically by the agent with traffic data.
type StatsPayload struct {
	NodeID   string       `json:"node_id"`
	Uplink   int64        `json:"uplink"`
	Downlink int64        `json:"downlink"`
	Devices  []DeviceStat `json:"devices"`
}

// DeviceStat holds per-device traffic.
type DeviceStat struct {
	UUID     string `json:"uuid"`
	Uplink   int64  `json:"uplink"`
	Downlink int64  `json:"downlink"`
}
