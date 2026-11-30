package nodes

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var ErrNodeNotFound = errors.New("node not found")

// Repository provides access to node storage.
type Repository struct {
	pool *pgxpool.Pool
}

// NewRepository creates a new node repository.
func NewRepository(pool *pgxpool.Pool) *Repository {
	return &Repository{pool: pool}
}

// Create inserts a new node. Returns the node and the plaintext enroll token.
func (r *Repository) Create(ctx context.Context, name, hostname, countryCode string, publicIP *string) (*Node, string, error) {
	countryCode, ok := normalizeCountryCode(countryCode)
	if !ok {
		return nil, "", fmt.Errorf("invalid country code")
	}

	enrollToken, enrollHash, err := generateTokenAndHash()
	if err != nil {
		return nil, "", fmt.Errorf("generate enroll token: %w", err)
	}

	query := `
		INSERT INTO nodes (name, hostname, country_code, ip, status, token_hash, api_token)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		RETURNING id, name, hostname, country_code, ip, status, token_hash, api_token, created_at, updated_at
	`

	var node Node
	var rawIP *string
	err = r.pool.QueryRow(ctx, query, name, hostname, countryCode, publicIP, StatusOffline, enrollHash, enrollHash).Scan(
		&node.ID, &node.Name, &node.Hostname, &node.CountryCode, &rawIP, &node.Status,
		&node.TokenHash, &node.APIToken, &node.CreatedAt, &node.UpdatedAt,
	)
	if err != nil {
		return nil, "", fmt.Errorf("insert node: %w", err)
	}
	node.PublicIP = rawIP

	return &node, enrollToken, nil
}

// GetByID returns a node by ID.
func (r *Repository) GetByID(ctx context.Context, id string) (*Node, error) {
	query := `
		SELECT id, name, hostname, country_code, ip, status, token_hash, api_token,
		       reality_dest, reality_private_key, reality_public_key, reality_short_ids, decoy_host,
		       desired_revision, desired_hash, applied_revision, applied_hash, last_config_error,
		       last_seen_at, created_at, updated_at
		FROM nodes
		WHERE id = $1
	`

	node, err := r.scanNode(ctx, query, id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNodeNotFound
		}
		return nil, err
	}
	return node, nil
}

// GetByAPITokenHash returns a node by API token hash.
func (r *Repository) GetByAPITokenHash(ctx context.Context, hash string) (*Node, error) {
	query := `
		SELECT id, name, hostname, country_code, ip, status, token_hash, api_token,
		       reality_dest, reality_private_key, reality_public_key, reality_short_ids, decoy_host,
		       desired_revision, desired_hash, applied_revision, applied_hash, last_config_error,
		       last_seen_at, created_at, updated_at
		FROM nodes
		WHERE api_token = $1
	`

	node, err := r.scanNode(ctx, query, hash)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNodeNotFound
		}
		return nil, err
	}
	return node, nil
}

// List returns all nodes.
func (r *Repository) List(ctx context.Context) ([]Node, error) {
	query := `
		SELECT id, name, hostname, country_code, ip, status, token_hash, api_token,
		       reality_dest, reality_private_key, reality_public_key, reality_short_ids, decoy_host,
		       desired_revision, desired_hash, applied_revision, applied_hash, last_config_error,
		       last_seen_at, created_at, updated_at
		FROM nodes
		ORDER BY created_at DESC
	`

	rows, err := r.pool.Query(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("list nodes: %w", err)
	}
	defer rows.Close()

	var nodes []Node
	for rows.Next() {
		node, err := r.scanNodeRow(rows)
		if err != nil {
			return nil, err
		}
		nodes = append(nodes, *node)
	}

	return nodes, rows.Err()
}

// Delete removes a node.
func (r *Repository) Delete(ctx context.Context, id string) error {
	result, err := r.pool.Exec(ctx, "DELETE FROM nodes WHERE id = $1", id)
	if err != nil {
		return fmt.Errorf("delete node: %w", err)
	}
	if result.RowsAffected() == 0 {
		return ErrNodeNotFound
	}
	return nil
}

// UpdateConfig updates editable node configuration.
func (r *Repository) UpdateConfig(ctx context.Context, id string, cfg NodeConfigUpdate) error {
	countryCode, ok := normalizeCountryCode(cfg.CountryCode)
	if !ok {
		return fmt.Errorf("update node config: invalid country code")
	}

	query := `
		UPDATE nodes
		SET country_code = $2,
		    reality_dest = $3,
		    reality_private_key = $4,
		    reality_public_key = $5,
		    reality_short_ids = $6,
		    decoy_host = $7,
		    updated_at = NOW()
		WHERE id = $1
	`

	result, err := r.pool.Exec(ctx, query, id, countryCode, cfg.RealityDest, cfg.RealityPrivateKey,
		cfg.RealityPublicKey, cfg.RealityShortIDs, cfg.DecoyHost)
	if err != nil {
		return fmt.Errorf("update node config: %w", err)
	}
	if result.RowsAffected() == 0 {
		return ErrNodeNotFound
	}
	return nil
}

// FindByCountry returns an online node matching the country.
func (r *Repository) FindByCountry(ctx context.Context, countryCode string) (*Node, error) {
	countryCode, ok := normalizeCountryCode(countryCode)
	if !ok {
		return nil, ErrNodeNotFound
	}

	query := `
		SELECT id, name, hostname, country_code, ip, status, token_hash, api_token,
		       reality_dest, reality_private_key, reality_public_key, reality_short_ids, decoy_host,
		       desired_revision, desired_hash, applied_revision, applied_hash, last_config_error,
		       last_seen_at, created_at, updated_at
		FROM nodes
		WHERE UPPER(country_code) = $1 AND status = $2
		ORDER BY created_at
		LIMIT 1
	`

	node, err := r.scanNode(ctx, query, countryCode, StatusOnline)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNodeNotFound
		}
		return nil, fmt.Errorf("find node by country: %w", err)
	}
	return node, nil
}

// UpdateStatus updates node status and last seen time.
func (r *Repository) UpdateStatus(ctx context.Context, id string, status Status) error {
	_, err := r.pool.Exec(ctx,
		"UPDATE nodes SET status = $2, last_seen_at = NOW(), updated_at = NOW() WHERE id = $1",
		id, status)
	if err != nil {
		return fmt.Errorf("update node status: %w", err)
	}
	return nil
}

// SetDesiredConfig stores the config hash and advances its revision only when it changes.
func (r *Repository) SetDesiredConfig(ctx context.Context, id, hash string) (int64, error) {
	if hash == "" {
		return 0, fmt.Errorf("set desired config: hash is required")
	}

	query := `
		UPDATE nodes
		SET desired_revision = CASE
		        WHEN desired_hash = $2 THEN desired_revision
		        ELSE desired_revision + 1
		    END,
		    desired_hash = $2,
		    last_config_error = CASE
		        WHEN desired_hash = $2 THEN last_config_error
		        ELSE NULL
		    END,
		    updated_at = NOW()
		WHERE id = $1
		RETURNING desired_revision
	`
	var revision int64
	if err := r.pool.QueryRow(ctx, query, id, hash).Scan(&revision); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, ErrNodeNotFound
		}
		return 0, fmt.Errorf("set desired config: %w", err)
	}
	return revision, nil
}

// RecordConfigApplied records a current acknowledgement and ignores stale or mismatched ones.
func (r *Repository) RecordConfigApplied(ctx context.Context, id string, revision int64, hash string) (bool, error) {
	result, err := r.pool.Exec(ctx, `
		UPDATE nodes
		SET applied_revision = $2, applied_hash = $3, last_config_error = NULL, updated_at = NOW()
		WHERE id = $1 AND desired_revision = $2 AND desired_hash = $3
	`, id, revision, hash)
	if err != nil {
		return false, fmt.Errorf("record applied config: %w", err)
	}
	return result.RowsAffected() == 1, nil
}

// RecordConfigFailure records a current pending config error and ignores stale or applied revisions.
func (r *Repository) RecordConfigFailure(ctx context.Context, id string, revision int64, hash, configError string) (bool, error) {
	result, err := r.pool.Exec(ctx, `
		UPDATE nodes
		SET last_config_error = $4, updated_at = NOW()
		WHERE id = $1 AND desired_revision = $2 AND desired_hash = $3
		  AND NOT (applied_revision = $2 AND applied_hash = $3)
	`, id, revision, hash, truncateConfigError(configError))
	if err != nil {
		return false, fmt.Errorf("record config failure: %w", err)
	}
	return result.RowsAffected() == 1, nil
}

func truncateConfigError(configError string) string {
	const maxLength = 4096
	runes := []rune(configError)
	if len(runes) > maxLength {
		return string(runes[:maxLength])
	}
	return configError
}

// NodeConfigUpdate holds editable node configuration fields.
type NodeConfigUpdate struct {
	CountryCode       string
	RealityDest       *string
	RealityPrivateKey *string
	RealityPublicKey  *string
	RealityShortIDs   []string
	DecoyHost         *string
}

func normalizeCountryCode(countryCode string) (string, bool) {
	countryCode = strings.ToUpper(strings.TrimSpace(countryCode))
	if len(countryCode) != 2 || countryCode[0] < 'A' || countryCode[0] > 'Z' ||
		countryCode[1] < 'A' || countryCode[1] > 'Z' {
		return "", false
	}
	return countryCode, true
}

func (r *Repository) scanNode(ctx context.Context, query string, args ...any) (*Node, error) {
	row := r.pool.QueryRow(ctx, query, args...)
	return r.scanNodeRow(row)
}

// nodeScanner abstracts pgx.Row and pgx.Rows scanning.
type nodeScanner interface {
	Scan(dest ...any) error
}

func (r *Repository) scanNodeRow(row nodeScanner) (*Node, error) {
	var node Node
	var rawIP *string

	err := row.Scan(
		&node.ID, &node.Name, &node.Hostname, &node.CountryCode, &rawIP, &node.Status,
		&node.TokenHash, &node.APIToken,
		&node.RealityDest, &node.RealityPrivateKey, &node.RealityPublicKey,
		&node.RealityShortIDs, &node.DecoyHost,
		&node.DesiredRevision, &node.DesiredHash, &node.AppliedRevision, &node.AppliedHash,
		&node.LastConfigError, &node.LastSeenAt, &node.CreatedAt, &node.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	node.PublicIP = rawIP
	return &node, nil
}

func generateTokenAndHash() (string, string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", "", err
	}
	token := hex.EncodeToString(b)
	hash := sha256.Sum256([]byte(token))
	return token, hex.EncodeToString(hash[:]), nil
}

// HashToken returns SHA-256 hash of a token.
func HashToken(token string) string {
	hash := sha256.Sum256([]byte(token))
	return hex.EncodeToString(hash[:])
}
