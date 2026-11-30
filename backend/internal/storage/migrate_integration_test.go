package storage

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/golang-migrate/migrate/v4"
	"github.com/golang-migrate/migrate/v4/source/iofs"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// TestMigrateUpPostgresIntegration uses TEST_DATABASE_URL only as an administrative
// connection to a loopback PostgreSQL server. Each scenario gets its own fresh,
// uniquely named database, which is dropped when the scenario finishes.
func TestMigrateUpPostgresIntegration(t *testing.T) {
	adminDSN := migrationTestDSN(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	t.Run("fresh database", func(t *testing.T) {
		dsn := createMigrationTestDatabase(t, ctx, adminDSN)
		if err := MigrateUp(dsn); err != nil {
			t.Fatalf("run all migrations: %v", err)
		}

		conn, err := pgx.Connect(ctx, dsn)
		if err != nil {
			t.Fatalf("connect to migrated database: %v", err)
		}
		defer conn.Close(context.Background())

		assertMigrationVersion(t, ctx, conn, 10)
		assertFreshSchema(t, ctx, conn)

		if err := MigrateUp(dsn); err != nil {
			t.Fatalf("run migrations a second time: %v", err)
		}
		assertMigrationVersion(t, ctx, conn, 10)
	})

	t.Run("legacy subscriptions", func(t *testing.T) {
		dsn := createMigrationTestDatabase(t, ctx, adminDSN)
		runInitialMigrations(t, dsn, 4)

		conn, err := pgx.Connect(ctx, dsn)
		if err != nil {
			t.Fatalf("connect to legacy database: %v", err)
		}
		defer conn.Close(context.Background())

		const (
			userID         = "11111111-1111-4111-8111-111111111111"
			subscriptionID = "22222222-2222-4222-8222-222222222222"
			nodeID         = "33333333-3333-4333-8333-333333333333"
			deviceID       = "44444444-4444-4444-8444-444444444444"
			legacyToken    = "legacy-token-hash"
			trafficLimit   = int64(123456789)
		)
		expiresAt := time.Date(2031, time.January, 2, 3, 4, 5, 0, time.UTC)

		seedLegacySchema(t, ctx, conn, userID, subscriptionID, nodeID, deviceID, legacyToken, expiresAt, trafficLimit)

		if err := MigrateUp(dsn); err != nil {
			t.Fatalf("upgrade legacy database: %v", err)
		}
		assertMigrationVersion(t, ctx, conn, 10)

		var gotUserID, gotToken string
		var gotExpiresAt time.Time
		var gotTrafficLimit *int64
		err = conn.QueryRow(ctx, `
			SELECT user_id::text, token_hash, expires_at, traffic_limit_bytes
			FROM legacy_subscriptions
			WHERE id = $1`, subscriptionID).
			Scan(&gotUserID, &gotToken, &gotExpiresAt, &gotTrafficLimit)
		if err != nil {
			t.Fatalf("read preserved legacy subscription: %v", err)
		}
		if gotUserID != userID || gotToken != legacyToken || !gotExpiresAt.Equal(expiresAt) ||
			gotTrafficLimit == nil || *gotTrafficLimit != trafficLimit {
			t.Fatalf("legacy subscription changed: user=%q token=%q expires=%s traffic=%v",
				gotUserID, gotToken, gotExpiresAt, gotTrafficLimit)
		}

		var newSubscriptions int
		if err := conn.QueryRow(ctx, `SELECT COUNT(*) FROM subscriptions`).Scan(&newSubscriptions); err != nil {
			t.Fatalf("count new subscriptions: %v", err)
		}
		if newSubscriptions != 0 {
			t.Fatalf("new subscriptions table contains %d rows, want 0", newSubscriptions)
		}

		var countryCode string
		if err := conn.QueryRow(ctx, `SELECT country_code FROM nodes WHERE id = $1`, nodeID).Scan(&countryCode); err != nil {
			t.Fatalf("read backfilled node country: %v", err)
		}
		if countryCode != "DE" {
			t.Fatalf("legacy node country_code = %q, want DE", countryCode)
		}

		var enabled bool
		var updatedAt time.Time
		if err := conn.QueryRow(ctx, `SELECT enabled, updated_at FROM devices WHERE id = $1`, deviceID).
			Scan(&enabled, &updatedAt); err != nil {
			t.Fatalf("read upgraded legacy device: %v", err)
		}
		if !enabled || updatedAt.IsZero() {
			t.Fatalf("legacy device defaults: enabled=%t updated_at=%s", enabled, updatedAt)
		}
	})
}

func migrationTestDSN(t *testing.T) string {
	t.Helper()

	dsn := strings.TrimSpace(os.Getenv("TEST_DATABASE_URL"))
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL is not set; skipping PostgreSQL migration integration test")
	}

	parsed, err := url.Parse(dsn)
	if err != nil || (parsed.Scheme != "postgres" && parsed.Scheme != "pgx") {
		t.Fatalf("TEST_DATABASE_URL must be a postgres:// URL on a loopback host")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatalf("parse TEST_DATABASE_URL: %v", err)
	}
	if !strings.EqualFold(cfg.Host, "localhost") {
		ip := net.ParseIP(cfg.Host)
		if ip == nil || !ip.IsLoopback() {
			t.Fatalf("refusing non-loopback TEST_DATABASE_URL host %q; use a temporary local PostgreSQL container", cfg.Host)
		}
	}

	return dsn
}

func createMigrationTestDatabase(t *testing.T, ctx context.Context, adminDSN string) string {
	t.Helper()

	suffix := make([]byte, 8)
	if _, err := rand.Read(suffix); err != nil {
		t.Fatalf("generate test database suffix: %v", err)
	}
	databaseName := "storage_migration_" + hex.EncodeToString(suffix)
	quotedName := pgx.Identifier{databaseName}.Sanitize()

	admin, err := pgx.Connect(ctx, adminDSN)
	if err != nil {
		t.Fatalf("connect to local PostgreSQL administrator database: %v", err)
	}
	defer admin.Close(context.Background())
	if _, err := admin.Exec(ctx, `CREATE DATABASE `+quotedName); err != nil {
		t.Fatalf("create fresh test database: %v", err)
	}

	t.Cleanup(func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		admin, err := pgx.Connect(cleanupCtx, adminDSN)
		if err != nil {
			t.Errorf("connect to drop test database %s: %v", databaseName, err)
			return
		}
		defer admin.Close(context.Background())
		if _, err := admin.Exec(cleanupCtx, `DROP DATABASE IF EXISTS `+quotedName+` WITH (FORCE)`); err != nil {
			t.Errorf("drop test database %s: %v", databaseName, err)
		}
	})

	databaseURL, err := url.Parse(adminDSN)
	if err != nil {
		t.Fatalf("parse administrative database URL: %v", err)
	}
	databaseURL.Path = "/" + databaseName
	databaseURL.RawPath = ""
	return databaseURL.String()
}

func runInitialMigrations(t *testing.T, dsn string, steps int) {
	t.Helper()

	source, err := iofs.New(migrationsFS, "migrations")
	if err != nil {
		t.Fatalf("create legacy migration source: %v", err)
	}
	m, err := migrate.NewWithSourceInstance("iofs", source, toPgxDSN(dsn))
	if err != nil {
		t.Fatalf("create legacy migrator: %v", err)
	}
	defer m.Close()
	if err := m.Steps(steps); err != nil {
		t.Fatalf("run first %d migrations: %v", steps, err)
	}
}

func seedLegacySchema(
	t *testing.T,
	ctx context.Context,
	conn *pgx.Conn,
	userID, subscriptionID, nodeID, deviceID, token string,
	expiresAt time.Time,
	trafficLimit int64,
) {
	t.Helper()

	statements := []struct {
		sql  string
		args []any
	}{
		{
			sql:  `INSERT INTO users (id, email, password_hash) VALUES ($1, 'legacy@example.com', 'hash')`,
			args: []any{userID},
		},
		{
			sql: `INSERT INTO subscriptions
				(id, user_id, token_hash, expires_at, traffic_limit_bytes)
				VALUES ($1, $2, $3, $4, $5)`,
			args: []any{subscriptionID, userID, token, expiresAt, trafficLimit},
		},
		{
			sql: `INSERT INTO nodes (id, hostname, ip, status)
				VALUES ($1, 'legacy-node', '192.0.2.1', 'online')`,
			args: []any{nodeID},
		},
		{
			sql: `INSERT INTO devices (id, user_id, name, node_id)
				VALUES ($1, $2, 'legacy-device', $3)`,
			args: []any{deviceID, userID, nodeID},
		},
	}
	for _, statement := range statements {
		if _, err := conn.Exec(ctx, statement.sql, statement.args...); err != nil {
			t.Fatalf("seed legacy schema: %v", err)
		}
	}
}

func assertMigrationVersion(t *testing.T, ctx context.Context, conn *pgx.Conn, want uint) {
	t.Helper()

	var version uint
	var dirty bool
	if err := conn.QueryRow(ctx, `SELECT version, dirty FROM schema_migrations`).Scan(&version, &dirty); err != nil {
		t.Fatalf("read schema migration version: %v", err)
	}
	if version != want || dirty {
		t.Fatalf("schema migration state = (version=%d, dirty=%t), want (%d, false)", version, dirty, want)
	}
}

func assertFreshSchema(t *testing.T, ctx context.Context, conn *pgx.Conn) {
	t.Helper()

	columns := []struct {
		table, name, dataType, nullable string
		maxLength                       int
	}{
		{table: "legacy_subscriptions", name: "token_hash", dataType: "character varying", nullable: "NO", maxLength: 255},
		{table: "subscriptions", name: "offering_id", dataType: "uuid", nullable: "NO"},
		{table: "subscriptions", name: "status", dataType: "character varying", nullable: "NO", maxLength: 20},
		{table: "subscriptions", name: "total_traffic_bytes", dataType: "bigint", nullable: "NO"},
		{table: "subscriptions", name: "subscription_token", dataType: "character varying", nullable: "YES", maxLength: 64},
		{table: "subscriptions", name: "traffic_limit_bytes", dataType: "bigint", nullable: "YES"},
		{table: "devices", name: "subscription_id", dataType: "uuid", nullable: "YES"},
		{table: "devices", name: "updated_at", dataType: "timestamp with time zone", nullable: "NO"},
		{table: "devices", name: "enabled", dataType: "boolean", nullable: "NO"},
		{table: "nodes", name: "country_code", dataType: "character varying", nullable: "NO", maxLength: 2},
		{table: "nodes", name: "desired_revision", dataType: "bigint", nullable: "NO"},
		{table: "nodes", name: "desired_hash", dataType: "character varying", nullable: "NO", maxLength: 64},
		{table: "nodes", name: "applied_revision", dataType: "bigint", nullable: "NO"},
		{table: "nodes", name: "applied_hash", dataType: "character varying", nullable: "NO", maxLength: 64},
		{table: "nodes", name: "last_config_error", dataType: "text", nullable: "YES"},
		{table: "offerings", name: "traffic_limit_bytes", dataType: "bigint", nullable: "YES"},
		{table: "auth_sessions", name: "refresh_token_hash", dataType: "character", nullable: "NO", maxLength: 64},
		{table: "auth_sessions", name: "expires_at", dataType: "timestamp with time zone", nullable: "NO"},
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
			t.Fatalf("read column %s.%s: %v", want.table, want.name, err)
		}
		if gotType != want.dataType || gotNullable != want.nullable {
			t.Errorf("column %s.%s = (%s, %s), want (%s, %s)",
				want.table, want.name, gotType, gotNullable, want.dataType, want.nullable)
		}
		if want.maxLength != 0 && (gotLength == nil || *gotLength != want.maxLength) {
			t.Errorf("column %s.%s maximum length = %v, want %d", want.table, want.name, gotLength, want.maxLength)
		}
	}

	assertDatabaseInvariant(t, ctx, conn, "new subscriptions must not retain legacy token_hash", `
		SELECT NOT EXISTS (
			SELECT 1 FROM information_schema.columns
			WHERE table_schema = 'public' AND table_name = 'subscriptions' AND column_name = 'token_hash'
		)`)

	for _, indexName := range []string{
		"idx_legacy_subscriptions_user_id",
		"idx_devices_subscription_id",
		"idx_nodes_country_status",
		"idx_devices_node_active",
		"idx_subscriptions_expiry",
		"idx_auth_sessions_user_id",
		"idx_auth_sessions_expiry",
	} {
		assertDatabaseInvariant(t, ctx, conn, "missing index "+indexName,
			`SELECT to_regclass($1) IS NOT NULL`, "public."+indexName)
	}

	var seededOfferings int
	if err := conn.QueryRow(ctx, `SELECT COUNT(*) FROM offerings`).Scan(&seededOfferings); err != nil {
		t.Fatalf("count seeded offerings: %v", err)
	}
	if seededOfferings != 4 {
		t.Fatalf("seeded offerings = %d, want 4", seededOfferings)
	}

	var userID, offeringID string
	if err := conn.QueryRow(ctx, `
		INSERT INTO users (email, password_hash)
		VALUES ('fresh@example.com', 'hash')
		RETURNING id::text`).Scan(&userID); err != nil {
		t.Fatalf("create schema verification user: %v", err)
	}
	if err := conn.QueryRow(ctx, `
		INSERT INTO offerings
			(name, duration_months, price_rubles, country_code, country_name, traffic_limit_bytes)
		VALUES ('test', 1, 100, 'DE', 'Germany', 1024)
		RETURNING id::text`).Scan(&offeringID); err != nil {
		t.Fatalf("create schema verification offering: %v", err)
	}

	requireCheckViolation(t, ctx, conn, "offerings_traffic_limit_bytes_check", `
		INSERT INTO offerings
			(name, duration_months, price_rubles, country_code, country_name, traffic_limit_bytes)
		VALUES ('invalid', 1, 100, 'DE', 'Germany', 0)`)
	requireCheckViolation(t, ctx, conn, "subscriptions_traffic_limit_bytes_check", `
		INSERT INTO subscriptions (user_id, offering_id, traffic_limit_bytes)
		VALUES ($1, $2, 0)`, userID, offeringID)

	var enabled bool
	var updatedAt time.Time
	if err := conn.QueryRow(ctx, `
		INSERT INTO devices (user_id, name) VALUES ($1, 'fresh-device')
		RETURNING enabled, updated_at`, userID).Scan(&enabled, &updatedAt); err != nil {
		t.Fatalf("verify device defaults: %v", err)
	}
	if !enabled || updatedAt.IsZero() {
		t.Fatalf("fresh device defaults: enabled=%t updated_at=%s", enabled, updatedAt)
	}
}

func assertDatabaseInvariant(t *testing.T, ctx context.Context, conn *pgx.Conn, description, query string, args ...any) {
	t.Helper()

	var ok bool
	if err := conn.QueryRow(ctx, query, args...).Scan(&ok); err != nil {
		t.Fatalf("check %s: %v", description, err)
	}
	if !ok {
		t.Errorf("schema invariant failed: %s", description)
	}
}

func requireCheckViolation(t *testing.T, ctx context.Context, conn *pgx.Conn, constraint, query string, args ...any) {
	t.Helper()

	_, err := conn.Exec(ctx, query, args...)
	if err == nil {
		t.Fatalf("statement unexpectedly succeeded; want constraint %s violation", constraint)
	}
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23514" || pgErr.ConstraintName != constraint {
		t.Fatalf("constraint error = %v, want check violation from %s", err, constraint)
	}
}
