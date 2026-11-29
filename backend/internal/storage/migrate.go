package storage

import (
	"embed"
	"errors"
	"fmt"
	"strings"

	"github.com/golang-migrate/migrate/v4"
	_ "github.com/golang-migrate/migrate/v4/database/pgx"
	"github.com/golang-migrate/migrate/v4/source/iofs"
)

//go:embed all:migrations all:migrations-admin
var migrationsFS embed.FS

// MigrateUp runs all pending service database migrations.
func MigrateUp(dsn string) error {
	return withMigrator(dsn, "migrations", func(m *migrate.Migrate) error {
		if err := m.Up(); err != nil && !errors.Is(err, migrate.ErrNoChange) {
			return fmt.Errorf("migrate service up: %w", err)
		}
		return nil
	})
}

func withMigrator(dsn, directory string, operation func(*migrate.Migrate) error) (err error) {
	driver, err := iofs.New(migrationsFS, directory)
	if err != nil {
		return fmt.Errorf("create %s migration source: %w", directory, err)
	}

	m, err := migrate.NewWithSourceInstance("iofs", driver, toPgxDSN(dsn))
	if err != nil {
		return fmt.Errorf("create %s migrate instance: %w", directory, err)
	}
	defer func() {
		sourceErr, databaseErr := m.Close()
		if closeErr := errors.Join(sourceErr, databaseErr); closeErr != nil {
			err = errors.Join(err, fmt.Errorf("close %s migrator: %w", directory, closeErr))
		}
	}()

	return operation(m)
}

func toPgxDSN(dsn string) string {
	// golang-migrate pgx driver expects pgx:// scheme.
	if strings.HasPrefix(dsn, "postgres://") {
		return "pgx://" + strings.TrimPrefix(dsn, "postgres://")
	}
	if strings.HasPrefix(dsn, "postgresql://") {
		return "pgx://" + strings.TrimPrefix(dsn, "postgresql://")
	}
	return dsn
}
