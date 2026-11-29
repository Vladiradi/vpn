package storage

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/golang-migrate/migrate/v4"
	"github.com/jackc/pgx/v5"
)

const serviceAdminSplitVersion = 8

// MigrateAdminUp runs all pending admin database migrations.
func MigrateAdminUp(dsn string) error {
	dsn = strings.TrimSpace(dsn)
	if dsn == "" {
		return errors.New("admin database DSN is required")
	}
	return withMigrator(dsn, "migrations-admin", func(m *migrate.Migrate) error {
		if err := m.Up(); err != nil && !errors.Is(err, migrate.ErrNoChange) {
			return fmt.Errorf("migrate admin up: %w", err)
		}
		return nil
	})
}

// MigrateServiceToVersion8 brings a legacy service database to the admin split boundary.
// A database already at version 8 or later is left unchanged so MigratePanel can be retried.
func MigrateServiceToVersion8(dsn string) error {
	dsn = strings.TrimSpace(dsn)
	if dsn == "" {
		return errors.New("service database DSN is required")
	}
	return withMigrator(dsn, "migrations", func(m *migrate.Migrate) error {
		version, dirty, err := m.Version()
		if err != nil && !errors.Is(err, migrate.ErrNilVersion) {
			return fmt.Errorf("read service migration version: %w", err)
		}
		if dirty {
			return fmt.Errorf("service migration version %d is dirty", version)
		}
		if err == nil && version >= serviceAdminSplitVersion {
			return nil
		}
		if err := m.Migrate(serviceAdminSplitVersion); err != nil && !errors.Is(err, migrate.ErrNoChange) {
			return fmt.Errorf("migrate service to version %d: %w", serviceAdminSplitVersion, err)
		}
		return nil
	})
}

// MigratePanel migrates both explicit databases, copies legacy admin data, and only then
// removes that data from the service database. Repeating the operation is safe.
func MigratePanel(adminDSN, serviceDSN string) error {
	adminDSN = strings.TrimSpace(adminDSN)
	serviceDSN = strings.TrimSpace(serviceDSN)
	if adminDSN == "" {
		return errors.New("admin database DSN is required")
	}
	if serviceDSN == "" {
		return errors.New("service database DSN is required")
	}
	if adminDSN == serviceDSN {
		return errors.New("admin and service database DSNs must be different")
	}

	ctx := context.Background()
	if err := validateDistinctDatabases(ctx, adminDSN, serviceDSN); err != nil {
		return err
	}
	if err := MigrateServiceToVersion8(serviceDSN); err != nil {
		return fmt.Errorf("prepare service database: %w", err)
	}
	if err := preflightLegacyAdminDatabase(ctx, serviceDSN); err != nil {
		return fmt.Errorf("preflight legacy admin data: %w", err)
	}
	if err := MigrateAdminUp(adminDSN); err != nil {
		return fmt.Errorf("prepare admin database: %w", err)
	}
	if err := copyLegacyAdminData(ctx, adminDSN, serviceDSN); err != nil {
		return fmt.Errorf("copy legacy admin data: %w", err)
	}
	if err := MigrateUp(serviceDSN); err != nil {
		return fmt.Errorf("finish service database migration: %w", err)
	}
	return nil
}

type databaseIdentity struct {
	databaseName     string
	systemIdentifier string
}

func validateDistinctDatabases(ctx context.Context, adminDSN, serviceDSN string) error {
	admin, err := pgx.Connect(ctx, adminDSN)
	if err != nil {
		return fmt.Errorf("connect to admin database for identity check: %w", err)
	}
	defer admin.Close(context.Background())

	service, err := pgx.Connect(ctx, serviceDSN)
	if err != nil {
		return fmt.Errorf("connect to service database for identity check: %w", err)
	}
	defer service.Close(context.Background())

	adminIdentity, err := readDatabaseIdentity(ctx, admin)
	if err != nil {
		return fmt.Errorf("read admin database identity: %w", err)
	}
	serviceIdentity, err := readDatabaseIdentity(ctx, service)
	if err != nil {
		return fmt.Errorf("read service database identity: %w", err)
	}
	if adminIdentity == serviceIdentity {
		return fmt.Errorf(
			"admin and service DSNs resolve to the same physical database %q on PostgreSQL system %s; configure separate databases",
			adminIdentity.databaseName, adminIdentity.systemIdentifier)
	}
	return nil
}

func readDatabaseIdentity(ctx context.Context, conn *pgx.Conn) (databaseIdentity, error) {
	var identity databaseIdentity
	err := conn.QueryRow(ctx, `
		SELECT current_database(), system_identifier::text
		FROM pg_control_system()`).Scan(&identity.databaseName, &identity.systemIdentifier)
	return identity, err
}

type queryRower interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func preflightLegacyAdminDatabase(ctx context.Context, serviceDSN string) error {
	service, err := pgx.Connect(ctx, serviceDSN)
	if err != nil {
		return fmt.Errorf("connect to service database: %w", err)
	}
	defer service.Close(context.Background())
	return preflightLegacyAdminData(ctx, service)
}

func preflightLegacyAdminData(ctx context.Context, service queryRower) error {
	var oauthAdmins, devices, subscriptions, legacySubscriptions int64
	if err := service.QueryRow(ctx, `
		SELECT
			(SELECT COUNT(*) FROM users WHERE role = 'admin' AND password_hash IS NULL),
			(SELECT COUNT(*) FROM devices WHERE user_id IN (SELECT id FROM users WHERE role = 'admin')),
			(SELECT COUNT(*) FROM subscriptions WHERE user_id IN (SELECT id FROM users WHERE role = 'admin')),
			(SELECT COUNT(*) FROM legacy_subscriptions WHERE user_id IN (SELECT id FROM users WHERE role = 'admin'))`).
		Scan(&oauthAdmins, &devices, &subscriptions, &legacySubscriptions); err != nil {
		return fmt.Errorf("inspect legacy admins and VPN resources: %w", err)
	}
	if oauthAdmins > 0 {
		return fmt.Errorf(
			"%d OAuth-only legacy admins have NULL password_hash and cannot authenticate in the control plane; set a local password for each admin before migration",
			oauthAdmins)
	}
	if devices > 0 || subscriptions > 0 || legacySubscriptions > 0 {
		return fmt.Errorf(
			"legacy admins own VPN resources (devices=%d, current subscriptions=%d, legacy subscriptions=%d); reassign or remove these resources before migration",
			devices, subscriptions, legacySubscriptions)
	}
	return nil
}

func copyLegacyAdminData(ctx context.Context, adminDSN, serviceDSN string) error {
	service, err := pgx.Connect(ctx, serviceDSN)
	if err != nil {
		return fmt.Errorf("connect to service database: %w", err)
	}
	defer service.Close(context.Background())

	admin, err := pgx.Connect(ctx, adminDSN)
	if err != nil {
		return fmt.Errorf("connect to admin database: %w", err)
	}
	defer admin.Close(context.Background())

	serviceTx, err := service.BeginTx(ctx, pgx.TxOptions{
		IsoLevel:   pgx.RepeatableRead,
		AccessMode: pgx.ReadOnly,
	})
	if err != nil {
		return fmt.Errorf("begin service snapshot: %w", err)
	}
	defer serviceTx.Rollback(context.Background())

	// Recheck in the copy snapshot before opening an admin transaction. Migration 009
	// remains the final guard against concurrent VPN resource creation.
	if err := preflightLegacyAdminData(ctx, serviceTx); err != nil {
		return err
	}

	adminTx, err := admin.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return fmt.Errorf("begin admin transaction: %w", err)
	}
	defer adminTx.Rollback(context.Background())

	if err := copyLegacyAdmins(ctx, serviceTx, adminTx); err != nil {
		return err
	}
	if err := copyLegacyAdminSessions(ctx, serviceTx, adminTx); err != nil {
		return err
	}
	if err := copyLegacyAdminAudit(ctx, serviceTx, adminTx); err != nil {
		return err
	}

	if err := serviceTx.Commit(ctx); err != nil {
		return fmt.Errorf("finish service snapshot: %w", err)
	}
	if err := adminTx.Commit(ctx); err != nil {
		return fmt.Errorf("commit admin transaction: %w", err)
	}
	return nil
}

func copyLegacyAdmins(ctx context.Context, serviceTx, adminTx pgx.Tx) error {
	rows, err := serviceTx.Query(ctx, `
		SELECT id, email, password_hash, status, totp_secret, created_at, updated_at
		FROM users
		WHERE role = 'admin'
		ORDER BY id`)
	if err != nil {
		return fmt.Errorf("read legacy admins: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var id, email, status string
		var passwordHash, totpSecret *string
		var createdAt, updatedAt time.Time
		if err := rows.Scan(&id, &email, &passwordHash, &status, &totpSecret, &createdAt, &updatedAt); err != nil {
			return fmt.Errorf("scan legacy admin: %w", err)
		}
		if _, err := adminTx.Exec(ctx, `
			INSERT INTO admins (id, email, password_hash, status, totp_secret, created_at, updated_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7)
			ON CONFLICT (id) DO UPDATE SET
				email = EXCLUDED.email,
				password_hash = EXCLUDED.password_hash,
				status = EXCLUDED.status,
				totp_secret = EXCLUDED.totp_secret,
				created_at = EXCLUDED.created_at,
				updated_at = EXCLUDED.updated_at`,
			id, email, passwordHash, status, totpSecret, createdAt, updatedAt); err != nil {
			return fmt.Errorf("copy legacy admin %s: %w", id, err)
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate legacy admins: %w", err)
	}
	return nil
}

func copyLegacyAdminSessions(ctx context.Context, serviceTx, adminTx pgx.Tx) error {
	rows, err := serviceTx.Query(ctx, `
		SELECT s.id, s.user_id, s.refresh_token_hash, s.expires_at,
		       s.created_at, s.revoked_at, s.replaced_by
		FROM auth_sessions AS s
		JOIN users AS u ON u.id = s.user_id
		WHERE u.role = 'admin'
		ORDER BY s.id`)
	if err != nil {
		return fmt.Errorf("read legacy admin sessions: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var id, userID, refreshTokenHash string
		var expiresAt, createdAt time.Time
		var revokedAt *time.Time
		var replacedBy *string
		if err := rows.Scan(&id, &userID, &refreshTokenHash, &expiresAt, &createdAt, &revokedAt, &replacedBy); err != nil {
			return fmt.Errorf("scan legacy admin session: %w", err)
		}
		if _, err := adminTx.Exec(ctx, `
			INSERT INTO auth_sessions
				(id, user_id, refresh_token_hash, expires_at, created_at, revoked_at, replaced_by)
			VALUES ($1, $2, $3, $4, $5, $6, $7)
			ON CONFLICT (id) DO UPDATE SET
				user_id = EXCLUDED.user_id,
				refresh_token_hash = EXCLUDED.refresh_token_hash,
				expires_at = EXCLUDED.expires_at,
				created_at = EXCLUDED.created_at,
				revoked_at = EXCLUDED.revoked_at,
				replaced_by = EXCLUDED.replaced_by`,
			id, userID, refreshTokenHash, expiresAt, createdAt, revokedAt, replacedBy); err != nil {
			return fmt.Errorf("copy legacy admin session %s: %w", id, err)
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate legacy admin sessions: %w", err)
	}
	return nil
}

func copyLegacyAdminAudit(ctx context.Context, serviceTx, adminTx pgx.Tx) error {
	rows, err := serviceTx.Query(ctx, `
		SELECT a.id, a.actor_id, a.action, a.payload, a.ts
		FROM audit_log AS a
		JOIN users AS u ON u.id = a.actor_id
		WHERE u.role = 'admin'
		ORDER BY a.id`)
	if err != nil {
		return fmt.Errorf("read legacy admin audit: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var id, actorID, action string
		var payload []byte
		var createdAt time.Time
		if err := rows.Scan(&id, &actorID, &action, &payload, &createdAt); err != nil {
			return fmt.Errorf("scan legacy admin audit row: %w", err)
		}
		if _, err := adminTx.Exec(ctx, `
			INSERT INTO admin_audit_log
				(id, actor_admin_id, action, payload_json, created_at)
			VALUES ($1, $2, $3, $4, $5)
			ON CONFLICT (id) DO UPDATE SET
				actor_admin_id = EXCLUDED.actor_admin_id,
				action = EXCLUDED.action,
				payload_json = EXCLUDED.payload_json,
				created_at = EXCLUDED.created_at`,
			id, actorID, action, payload, createdAt); err != nil {
			return fmt.Errorf("copy legacy admin audit row %s: %w", id, err)
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate legacy admin audit: %w", err)
	}
	return nil
}
