package nodes

import "time"

// Status represents a node connection status.
type Status string

const (
	StatusOnline  Status = "online"
	StatusOffline Status = "offline"
	StatusSyncing Status = "syncing"
)

// Node represents a VPN node.
type Node struct {
	ID                string     `json:"id"`
	Name              string     `json:"name"`
	Hostname          string     `json:"hostname"`
	CountryCode       string     `json:"country_code"`
	PublicIP          *string    `json:"public_ip,omitempty"`
	Status            Status     `json:"status"`
	TokenHash         string     `json:"-"`
	APIToken          string     `json:"-"`
	RealityDest       *string    `json:"reality_dest,omitempty"`
	RealityPrivateKey *string    `json:"-"`
	RealityPublicKey  *string    `json:"reality_public_key,omitempty"`
	RealityShortIDs   []string   `json:"reality_short_ids,omitempty"`
	DecoyHost         *string    `json:"decoy_host,omitempty"`
	DesiredRevision   int64      `json:"desired_revision"`
	DesiredHash       string     `json:"desired_hash"`
	AppliedRevision   int64      `json:"applied_revision"`
	AppliedHash       string     `json:"applied_hash"`
	LastConfigError   *string    `json:"last_config_error,omitempty"`
	LastSeenAt        *time.Time `json:"last_seen_at,omitempty"`
	CreatedAt         time.Time  `json:"created_at"`
	UpdatedAt         time.Time  `json:"updated_at"`
}
