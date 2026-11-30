package storage

import (
	"context"
	"net"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

func TestMigratePanelRequiresExplicitDSNs(t *testing.T) {
	if err := MigratePanel("", "postgres://unused"); err == nil {
		t.Fatal("MigratePanel accepted an empty admin DSN")
	}
	if err := MigratePanel("postgres://unused", ""); err == nil {
		t.Fatal("MigratePanel accepted an empty service DSN")
	}
	if err := MigratePanel("postgres://unused", "postgres://unused"); err == nil ||
		!strings.Contains(err.Error(), "must be different") {
		t.Fatalf("MigratePanel identical DSN error = %v, want literal DSN rejection", err)
	}
	if err := MigrateAdminUp(""); err == nil {
		t.Fatal("MigrateAdminUp accepted an empty DSN")
	}
	if err := MigrateServiceToVersion8(""); err == nil {
		t.Fatal("MigrateServiceToVersion8 accepted an empty DSN")
	}
}

func TestMigratePanelPostgresIntegration(t *testing.T) {
	controlDSN := migrationTestDSN(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	t.Run("fresh two databases with postgresql scheme", func(t *testing.T) {
		adminDSN := migrationDSNWithScheme(t, createMigrationTestDatabase(t, ctx, controlDSN), "postgresql")
		serviceDSN := createMigrationTestDatabase(t, ctx, controlDSN)

		if err := MigratePanel(adminDSN, serviceDSN); err != nil {
			t.Fatalf("migrate fresh panel databases: %v", err)
		}

		admin := connectMigrationTestDatabase(t, ctx, adminDSN)
		defer admin.Close(context.Background())
		service := connectMigrationTestDatabase(t, ctx, serviceDSN)
		defer service.Close(context.Background())

		assertMigrationVersion(t, ctx, admin, 1)
		assertMigrationVersion(t, ctx, service, 10)
		assertFreshSchema(t, ctx, service)
		assertFreshAdminSchema(t, ctx, admin)
		assertDatabaseInvariant(t, ctx, service, "admin tables must not exist in service database", `
			SELECT to_regclass('public.admins') IS NULL
			   AND to_regclass('public.admin_audit_log') IS NULL`)
		requireCheckViolation(t, ctx, service, "users_role_check", `
			INSERT INTO users (email, password_hash, role)
			VALUES ('forbidden-admin@example.com', 'hash', 'admin')`)

		if err := MigratePanel(adminDSN, serviceDSN); err != nil {
			t.Fatalf("retry fresh panel migration: %v", err)
		}
		assertMigrationVersion(t, ctx, admin, 1)
		assertMigrationVersion(t, ctx, service, 10)
	})

	t.Run("legacy admin and customer data", func(t *testing.T) {
		adminDSN := createMigrationTestDatabase(t, ctx, controlDSN)
		serviceDSN := createMigrationTestDatabase(t, ctx, controlDSN)
		runInitialMigrations(t, serviceDSN, 8)
		service := connectMigrationTestDatabase(t, ctx, serviceDSN)
		defer service.Close(context.Background())

		data := seedLegacyPanelData(t, ctx, service)
		if err := MigratePanel(adminDSN, serviceDSN); err != nil {
			t.Fatalf("migrate legacy panel databases: %v", err)
		}
		admin := connectMigrationTestDatabase(t, ctx, adminDSN)
		defer admin.Close(context.Background())

		assertMigrationVersion(t, ctx, admin, 1)
		assertMigrationVersion(t, ctx, service, 10)
		assertCopiedLegacyAdmins(t, ctx, admin, data)
		assertCopiedLegacyAdminSessions(t, ctx, admin, data)
		assertCopiedLegacyAdminAudit(t, ctx, admin, data)
		assertLegacyCustomerPreserved(t, ctx, service, data)

		assertDatabaseInvariant(t, ctx, service, "legacy admin removed from service users",
			`SELECT COUNT(*) = 0 FROM users WHERE id = $1`, data.adminID)
		assertDatabaseInvariant(t, ctx, service, "legacy admin sessions removed from service database",
			`SELECT COUNT(*) = 0 FROM auth_sessions WHERE user_id = $1`, data.adminID)
		assertDatabaseInvariant(t, ctx, service, "legacy admin audit removed from service database",
			`SELECT COUNT(*) = 0 FROM audit_log WHERE id = $1`, data.adminAuditID)
		requireCheckViolation(t, ctx, service, "users_role_check", `
			INSERT INTO users (email, password_hash, role)
			VALUES ('another-admin@example.com', 'hash', 'admin')`)

		if err := MigratePanel(adminDSN, serviceDSN); err != nil {
			t.Fatalf("retry legacy panel migration: %v", err)
		}
		assertDatabaseInvariant(t, ctx, admin, "admin copy remains idempotent",
			`SELECT COUNT(*) = 1 FROM admins`)
		assertDatabaseInvariant(t, ctx, admin, "admin session copy remains idempotent",
			`SELECT COUNT(*) = 2 FROM auth_sessions`)
		assertDatabaseInvariant(t, ctx, admin, "admin audit copy remains idempotent",
			`SELECT COUNT(*) = 1 FROM admin_audit_log`)
		assertMigrationVersion(t, ctx, service, 10)
	})

	t.Run("blocked OAuth-only legacy admin", func(t *testing.T) {
		adminDSN := createMigrationTestDatabase(t, ctx, controlDSN)
		serviceDSN := createMigrationTestDatabase(t, ctx, controlDSN)
		runInitialMigrations(t, serviceDSN, 8)
		service := connectMigrationTestDatabase(t, ctx, serviceDSN)
		defer service.Close(context.Background())

		if _, err := service.Exec(ctx, `
			INSERT INTO users (id, email, password_hash, role, google_id)
			VALUES
				('eeeeeeee-eeee-4eee-8eee-eeeeeeeeeee1', 'password-admin@example.com', 'hash', 'admin', NULL),
				('eeeeeeee-eeee-4eee-8eee-eeeeeeeeeee2', 'oauth-only@example.com', NULL, 'admin', 'google-subject')`); err != nil {
			t.Fatalf("seed OAuth-only legacy admin: %v", err)
		}

		err := MigratePanel(adminDSN, serviceDSN)
		requireErrorContains(t, err, "OAuth-only", "NULL password_hash", "set a local password")
		admin := connectMigrationTestDatabase(t, ctx, adminDSN)
		defer admin.Close(context.Background())
		assertAdminDatabaseUntouched(t, ctx, admin)
		assertMigrationVersion(t, ctx, service, 8)
		assertDatabaseInvariant(t, ctx, service, "blocked OAuth preflight preserves all legacy admins",
			`SELECT COUNT(*) = 2 FROM users WHERE role = 'admin'`)
	})

	for _, test := range []struct {
		resource   string
		errorCount string
	}{
		{resource: "devices", errorCount: "devices=1"},
		{resource: "subscriptions", errorCount: "current subscriptions=1"},
		{resource: "legacy_subscriptions", errorCount: "legacy subscriptions=1"},
	} {
		resource := test.resource
		t.Run("blocked admin-owned "+resource, func(t *testing.T) {
			adminDSN := createMigrationTestDatabase(t, ctx, controlDSN)
			serviceDSN := createMigrationTestDatabase(t, ctx, controlDSN)
			runInitialMigrations(t, serviceDSN, 8)
			service := connectMigrationTestDatabase(t, ctx, serviceDSN)
			defer service.Close(context.Background())
			const adminID = "ffffffff-ffff-4fff-8fff-fffffffffff1"
			seedLegacyAdminWithVPNResource(t, ctx, service, adminID, resource)

			err := MigratePanel(adminDSN, serviceDSN)
			requireErrorContains(t, err, "legacy admins own VPN resources", test.errorCount)
			admin := connectMigrationTestDatabase(t, ctx, adminDSN)
			defer admin.Close(context.Background())
			assertAdminDatabaseUntouched(t, ctx, admin)
			assertMigrationVersion(t, ctx, service, 8)
			assertDatabaseInvariant(t, ctx, service, "resource preflight preserves legacy admin",
				`SELECT COUNT(*) = 1 FROM users WHERE id = $1 AND role = 'admin'`, adminID)
			assertDatabaseInvariant(t, ctx, service, "resource preflight preserves admin-owned "+resource,
				`SELECT COUNT(*) = 1 FROM `+resource+` WHERE user_id = $1`, adminID)

			// Bypass MigratePanel to prove migration 009 independently blocks cascades.
			err = MigrateUp(serviceDSN)
			requireErrorContains(t, err, "cannot split admin identity", "legacy admins own VPN resources")
			assertDatabaseInvariant(t, ctx, service, "SQL guard preserves admin-owned "+resource,
				`SELECT COUNT(*) = 1 FROM `+resource+` WHERE user_id = $1`, adminID)
		})
	}

	t.Run("same physical database through aliases", func(t *testing.T) {
		serviceDSN := createMigrationTestDatabase(t, ctx, controlDSN)
		adminDSN := migrationDSNAlias(t, serviceDSN)

		err := MigratePanel(adminDSN, serviceDSN)
		requireErrorContains(t, err, "same physical database", "configure separate databases")
		service := connectMigrationTestDatabase(t, ctx, serviceDSN)
		defer service.Close(context.Background())
		assertDatabaseInvariant(t, ctx, service, "same-database rejection happens before migrations",
			`SELECT to_regclass('public.schema_migrations') IS NULL`)
	})
}

func requireErrorContains(t *testing.T, err error, parts ...string) {
	t.Helper()
	if err == nil {
		t.Fatal("operation unexpectedly succeeded")
	}
	for _, part := range parts {
		if !strings.Contains(err.Error(), part) {
			t.Fatalf("error = %q, want substring %q", err, part)
		}
	}
}

func migrationDSNWithScheme(t *testing.T, dsn, scheme string) string {
	t.Helper()
	parsed, err := url.Parse(dsn)
	if err != nil {
		t.Fatalf("parse migration test DSN: %v", err)
	}
	parsed.Scheme = scheme
	return parsed.String()
}

func migrationDSNAlias(t *testing.T, dsn string) string {
	t.Helper()
	parsed, err := url.Parse(migrationDSNWithScheme(t, dsn, "postgresql"))
	if err != nil {
		t.Fatalf("parse migration test DSN alias: %v", err)
	}
	hostname := parsed.Hostname()
	if hostname == "localhost" {
		hostname = "127.0.0.1"
	} else {
		hostname = "localhost"
	}
	if port := parsed.Port(); port != "" {
		parsed.Host = net.JoinHostPort(hostname, port)
	} else {
		parsed.Host = hostname
	}
	query := parsed.Query()
	query.Set("application_name", "storage_migration_alias")
	parsed.RawQuery = query.Encode()
	return parsed.String()
}

func assertAdminDatabaseUntouched(t *testing.T, ctx context.Context, conn *pgx.Conn) {
	t.Helper()
	assertDatabaseInvariant(t, ctx, conn, "admin database must remain uninitialized", `
		SELECT to_regclass('public.schema_migrations') IS NULL
		   AND to_regclass('public.admins') IS NULL
		   AND to_regclass('public.auth_sessions') IS NULL
		   AND to_regclass('public.admin_audit_log') IS NULL`)
}

func seedLegacyAdminWithVPNResource(t *testing.T, ctx context.Context, conn *pgx.Conn, adminID, resource string) {
	t.Helper()
	if _, err := conn.Exec(ctx, `
		INSERT INTO users (id, email, password_hash, role)
		VALUES ($1, 'resource-admin@example.com', 'hash', 'admin')`, adminID); err != nil {
		t.Fatalf("seed admin with VPN resource: %v", err)
	}

	var err error
	switch resource {
	case "devices":
		_, err = conn.Exec(ctx, `INSERT INTO devices (user_id, name) VALUES ($1, 'admin-device')`, adminID)
	case "subscriptions":
		_, err = conn.Exec(ctx, `
			INSERT INTO subscriptions (user_id, offering_id)
			SELECT $1, id FROM offerings ORDER BY id LIMIT 1`, adminID)
	case "legacy_subscriptions":
		_, err = conn.Exec(ctx, `
			INSERT INTO legacy_subscriptions (user_id, token_hash)
			VALUES ($1, 'admin-legacy-token')`, adminID)
	default:
		t.Fatalf("unknown VPN resource table %q", resource)
	}
	if err != nil {
		t.Fatalf("seed admin-owned %s: %v", resource, err)
	}
}

type legacyPanelData struct {
	adminID             string
	customerID          string
	adminOldSessionID   string
	adminSessionID      string
	customerSessionID   string
	adminAuditID        string
	customerAuditID     string
	adminCreatedAt      time.Time
	adminUpdatedAt      time.Time
	adminSessionExpires time.Time
	adminSessionCreated time.Time
	adminSessionRevoked time.Time
	adminAuditCreated   time.Time
	customerCreatedAt   time.Time
}

func seedLegacyPanelData(t *testing.T, ctx context.Context, conn *pgx.Conn) legacyPanelData {
	t.Helper()
	data := legacyPanelData{
		adminID:             "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaa1",
		customerID:          "cccccccc-cccc-4ccc-8ccc-ccccccccccc1",
		adminOldSessionID:   "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbb1",
		adminSessionID:      "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbb2",
		customerSessionID:   "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbb3",
		adminAuditID:        "dddddddd-dddd-4ddd-8ddd-ddddddddddd1",
		customerAuditID:     "dddddddd-dddd-4ddd-8ddd-ddddddddddd2",
		adminCreatedAt:      time.Date(2024, time.January, 2, 3, 4, 5, 0, time.UTC),
		adminUpdatedAt:      time.Date(2024, time.February, 3, 4, 5, 6, 0, time.UTC),
		adminSessionExpires: time.Date(2032, time.March, 4, 5, 6, 7, 0, time.UTC),
		adminSessionCreated: time.Date(2025, time.April, 5, 6, 7, 8, 0, time.UTC),
		adminSessionRevoked: time.Date(2025, time.May, 6, 7, 8, 9, 0, time.UTC),
		adminAuditCreated:   time.Date(2025, time.June, 7, 8, 9, 10, 0, time.UTC),
		customerCreatedAt:   time.Date(2024, time.July, 8, 9, 10, 11, 0, time.UTC),
	}

	statements := []struct {
		sql  string
		args []any
	}{
		{
			sql: `INSERT INTO users
				(id, email, password_hash, role, status, totp_secret, created_at, updated_at)
				VALUES ($1, 'legacy-admin@example.com', 'admin-hash', 'admin', 'active', 'admin-totp', $2, $3)`,
			args: []any{data.adminID, data.adminCreatedAt, data.adminUpdatedAt},
		},
		{
			sql: `INSERT INTO users (id, email, password_hash, role, telegram_id, created_at)
				VALUES ($1, 'customer@example.com', 'customer-hash', 'user', 123456789, $2)`,
			args: []any{data.customerID, data.customerCreatedAt},
		},
		{
			sql: `INSERT INTO auth_sessions
				(id, user_id, refresh_token_hash, expires_at, created_at, revoked_at, replaced_by)
				VALUES ($1, $2, $3, $4, $5, $6, $7)`,
			args: []any{data.adminOldSessionID, data.adminID, strings.Repeat("a", 64),
				data.adminSessionExpires, data.adminSessionCreated, data.adminSessionRevoked, data.adminSessionID},
		},
		{
			sql: `INSERT INTO auth_sessions
				(id, user_id, refresh_token_hash, expires_at, created_at)
				VALUES ($1, $2, $3, $4, $5)`,
			args: []any{data.adminSessionID, data.adminID, strings.Repeat("b", 64),
				data.adminSessionExpires, data.adminSessionCreated},
		},
		{
			sql: `INSERT INTO auth_sessions
				(id, user_id, refresh_token_hash, expires_at, created_at)
				VALUES ($1, $2, $3, $4, $5)`,
			args: []any{data.customerSessionID, data.customerID, strings.Repeat("c", 64),
				data.adminSessionExpires, data.adminSessionCreated},
		},
		{
			sql: `INSERT INTO audit_log (id, actor_id, action, payload, ts)
				VALUES ($1, $2, 'node.update', '{"source":"legacy"}'::jsonb, $3)`,
			args: []any{data.adminAuditID, data.adminID, data.adminAuditCreated},
		},
		{
			sql: `INSERT INTO audit_log (id, actor_id, action, payload, ts)
				VALUES ($1, $2, 'profile.update', '{"source":"customer"}'::jsonb, $3)`,
			args: []any{data.customerAuditID, data.customerID, data.adminAuditCreated},
		},
	}
	for _, statement := range statements {
		if _, err := conn.Exec(ctx, statement.sql, statement.args...); err != nil {
			t.Fatalf("seed legacy panel data: %v", err)
		}
	}
	return data
}

func connectMigrationTestDatabase(t *testing.T, ctx context.Context, dsn string) *pgx.Conn {
	t.Helper()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect to migration test database: %v", err)
	}
	return conn
}

func assertFreshAdminSchema(t *testing.T, ctx context.Context, conn *pgx.Conn) {
	t.Helper()
	columns := []struct {
		table, name, dataType, nullable string
		maxLength                       int
	}{
		{table: "admins", name: "id", dataType: "uuid", nullable: "NO"},
		{table: "admins", name: "email", dataType: "character varying", nullable: "NO", maxLength: 255},
		{table: "admins", name: "password_hash", dataType: "character varying", nullable: "YES", maxLength: 255},
		{table: "admins", name: "totp_secret", dataType: "character varying", nullable: "YES", maxLength: 255},
		{table: "auth_sessions", name: "user_id", dataType: "uuid", nullable: "NO"},
		{table: "auth_sessions", name: "refresh_token_hash", dataType: "character", nullable: "NO", maxLength: 64},
		{table: "auth_sessions", name: "replaced_by", dataType: "uuid", nullable: "YES"},
		{table: "admin_audit_log", name: "actor_admin_id", dataType: "uuid", nullable: "YES"},
		{table: "admin_audit_log", name: "target_type", dataType: "character varying", nullable: "YES", maxLength: 255},
		{table: "admin_audit_log", name: "target_id", dataType: "uuid", nullable: "YES"},
		{table: "admin_audit_log", name: "payload_json", dataType: "jsonb", nullable: "YES"},
	}
	for _, want := range columns {
		var gotType, gotNullable string
		var gotLength *int
		err := conn.QueryRow(ctx, `
			SELECT data_type, is_nullable, character_maximum_length
			FROM information_schema.columns
			WHERE table_schema = 'public' AND table_name = $1 AND column_name = $2`, want.table, want.name).
			Scan(&gotType, &gotNullable, &gotLength)
		if err != nil {
			t.Fatalf("read admin column %s.%s: %v", want.table, want.name, err)
		}
		if gotType != want.dataType || gotNullable != want.nullable {
			t.Errorf("admin column %s.%s = (%s, %s), want (%s, %s)",
				want.table, want.name, gotType, gotNullable, want.dataType, want.nullable)
		}
		if want.maxLength != 0 && (gotLength == nil || *gotLength != want.maxLength) {
			t.Errorf("admin column %s.%s maximum length = %v, want %d", want.table, want.name, gotLength, want.maxLength)
		}
	}
}

func assertCopiedLegacyAdmins(t *testing.T, ctx context.Context, conn *pgx.Conn, data legacyPanelData) {
	t.Helper()
	var email, status, totpSecret string
	var createdAt, updatedAt time.Time
	if err := conn.QueryRow(ctx, `
		SELECT email, status, totp_secret, created_at, updated_at
		FROM admins WHERE id = $1`, data.adminID).
		Scan(&email, &status, &totpSecret, &createdAt, &updatedAt); err != nil {
		t.Fatalf("read copied legacy admin: %v", err)
	}
	if email != "legacy-admin@example.com" || status != "active" || totpSecret != "admin-totp" ||
		!createdAt.Equal(data.adminCreatedAt) || !updatedAt.Equal(data.adminUpdatedAt) {
		t.Fatalf("copied admin changed: email=%q status=%q totp=%q created=%s updated=%s",
			email, status, totpSecret, createdAt, updatedAt)
	}
	assertDatabaseInvariant(t, ctx, conn, "password-bearing legacy admin remains able to authenticate",
		`SELECT password_hash = 'admin-hash' FROM admins WHERE id = $1`, data.adminID)
	assertDatabaseInvariant(t, ctx, conn, "customer not copied to admin database",
		`SELECT COUNT(*) = 0 FROM admins WHERE id = $1`, data.customerID)
}

func assertCopiedLegacyAdminSessions(t *testing.T, ctx context.Context, conn *pgx.Conn, data legacyPanelData) {
	t.Helper()
	var userID, tokenHash string
	var replacedBy *string
	var expiresAt, createdAt time.Time
	var revokedAt *time.Time
	if err := conn.QueryRow(ctx, `
		SELECT user_id, refresh_token_hash, expires_at, created_at, revoked_at, replaced_by
		FROM auth_sessions WHERE id = $1`, data.adminOldSessionID).
		Scan(&userID, &tokenHash, &expiresAt, &createdAt, &revokedAt, &replacedBy); err != nil {
		t.Fatalf("read copied legacy admin session: %v", err)
	}
	if userID != data.adminID || tokenHash != strings.Repeat("a", 64) ||
		!expiresAt.Equal(data.adminSessionExpires) || !createdAt.Equal(data.adminSessionCreated) ||
		revokedAt == nil || !revokedAt.Equal(data.adminSessionRevoked) ||
		replacedBy == nil || *replacedBy != data.adminSessionID {
		t.Fatalf("copied admin session changed")
	}
}

func assertCopiedLegacyAdminAudit(t *testing.T, ctx context.Context, conn *pgx.Conn, data legacyPanelData) {
	t.Helper()
	var actorID, action string
	var targetType, targetID *string
	var payloadMatches bool
	var createdAt time.Time
	if err := conn.QueryRow(ctx, `
		SELECT actor_admin_id, action, target_type, target_id, created_at,
		       payload_json = '{"source":"legacy"}'::jsonb
		FROM admin_audit_log WHERE id = $1`, data.adminAuditID).
		Scan(&actorID, &action, &targetType, &targetID, &createdAt, &payloadMatches); err != nil {
		t.Fatalf("read copied legacy admin audit: %v", err)
	}
	if actorID != data.adminID || action != "node.update" || !payloadMatches ||
		!createdAt.Equal(data.adminAuditCreated) || targetType != nil || targetID != nil {
		t.Fatalf("copied admin audit changed: actor=%q action=%q payloadMatches=%t created=%s targetType=%v targetID=%v",
			actorID, action, payloadMatches, createdAt, targetType, targetID)
	}
}

func assertLegacyCustomerPreserved(t *testing.T, ctx context.Context, conn *pgx.Conn, data legacyPanelData) {
	t.Helper()
	var email, role string
	var telegramID int64
	var createdAt time.Time
	if err := conn.QueryRow(ctx, `
		SELECT email, role, telegram_id, created_at FROM users WHERE id = $1`, data.customerID).
		Scan(&email, &role, &telegramID, &createdAt); err != nil {
		t.Fatalf("read preserved customer: %v", err)
	}
	if email != "customer@example.com" || role != "user" || telegramID != 123456789 || !createdAt.Equal(data.customerCreatedAt) {
		t.Fatalf("customer changed: email=%q role=%q telegram=%d created=%s", email, role, telegramID, createdAt)
	}
	assertDatabaseInvariant(t, ctx, conn, "customer session preserved",
		`SELECT COUNT(*) = 1 FROM auth_sessions
		 WHERE id = $1 AND user_id = $2 AND refresh_token_hash = $3`,
		data.customerSessionID, data.customerID, strings.Repeat("c", 64))
	assertDatabaseInvariant(t, ctx, conn, "customer audit preserved",
		`SELECT COUNT(*) = 1 FROM audit_log
		 WHERE id = $1 AND actor_id = $2 AND action = 'profile.update'
		   AND payload = '{"source":"customer"}'::jsonb`, data.customerAuditID, data.customerID)
}
