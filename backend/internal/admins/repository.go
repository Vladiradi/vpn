package admins

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ErrAdminNotFound is returned when an administrator is not found.
var ErrAdminNotFound = errors.New("admin not found")

// Repository provides access to administrator storage in the admin database.
type Repository struct {
	pool *pgxpool.Pool
}

// NewRepository creates a new administrator repository.
func NewRepository(pool *pgxpool.Pool) *Repository {
	return &Repository{pool: pool}
}

// Create inserts an active administrator into the database.
func (r *Repository) Create(ctx context.Context, email, passwordHash string) (*Admin, error) {
	query := `
		INSERT INTO admins (email, password_hash, status)
		VALUES ($1, $2, $3)
		RETURNING id, email, password_hash, status, totp_secret, created_at, updated_at
	`

	admin, err := scanAdmin(r.pool.QueryRow(ctx, query, email, passwordHash, StatusActive))
	if err != nil {
		return nil, fmt.Errorf("insert admin: %w", err)
	}
	return admin, nil
}

// GetByEmail returns a non-deleted administrator by email address.
func (r *Repository) GetByEmail(ctx context.Context, email string) (*Admin, error) {
	query := `
		SELECT id, email, password_hash, status, totp_secret, created_at, updated_at
		FROM admins
		WHERE email = $1 AND status != $2
	`

	admin, err := scanAdmin(r.pool.QueryRow(ctx, query, email, StatusDeleted))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrAdminNotFound
		}
		return nil, fmt.Errorf("select admin by email: %w", err)
	}
	return admin, nil
}

// GetByID returns a non-deleted administrator by ID.
func (r *Repository) GetByID(ctx context.Context, id string) (*Admin, error) {
	query := `
		SELECT id, email, password_hash, status, totp_secret, created_at, updated_at
		FROM admins
		WHERE id = $1 AND status != $2
	`

	admin, err := scanAdmin(r.pool.QueryRow(ctx, query, id, StatusDeleted))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrAdminNotFound
		}
		return nil, fmt.Errorf("select admin by id: %w", err)
	}
	return admin, nil
}

// Exists reports whether any administrator has ever been registered.
func (r *Repository) Exists(ctx context.Context) (bool, error) {
	var exists bool
	if err := r.pool.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM admins)").Scan(&exists); err != nil {
		return false, fmt.Errorf("check admin exists: %w", err)
	}
	return exists, nil
}

// GetAuthIdentity returns current identity fields for request authorization.
func (r *Repository) GetAuthIdentity(ctx context.Context, id string) (string, string, string, error) {
	var email, status string
	err := r.pool.QueryRow(ctx,
		"SELECT email, status FROM admins WHERE id = $1 AND status != $2",
		id, StatusDeleted,
	).Scan(&email, &status)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", "", "", ErrAdminNotFound
		}
		return "", "", "", fmt.Errorf("select admin auth identity: %w", err)
	}
	return email, RoleAdmin, status, nil
}

type adminScanner interface {
	Scan(dest ...any) error
}

func scanAdmin(row adminScanner) (*Admin, error) {
	var admin Admin
	if err := row.Scan(
		&admin.ID, &admin.Email, &admin.PasswordHash, &admin.Status, &admin.TOTPSecret, &admin.CreatedAt, &admin.UpdatedAt,
	); err != nil {
		return nil, err
	}
	return &admin, nil
}
