// Package storage provides database and cache connectivity for the application.
package storage

import (
	"context"
	"fmt"

	"github.com/vpn-project/backend/internal/config"
)

// Storage aggregates all persistent storage connections.
type Storage struct {
	// Postgres is the customer and VPN service database pool.
	Postgres      *Postgres
	AdminPostgres *Postgres
	Redis         *Redis
}

// New initializes all storage backends from configuration.
func New(ctx context.Context, cfg *config.Config) (*Storage, error) {
	servicePG, err := NewPostgres(ctx, cfg.ServiceDatabaseURL)
	if err != nil {
		return nil, fmt.Errorf("service postgres: %w", err)
	}

	adminPG, err := NewPostgres(ctx, cfg.AdminDatabaseURL)
	if err != nil {
		servicePG.Close()
		return nil, fmt.Errorf("admin postgres: %w", err)
	}

	rdb, err := NewRedis(cfg.RedisURL)
	if err != nil {
		adminPG.Close()
		servicePG.Close()
		return nil, fmt.Errorf("redis: %w", err)
	}

	return &Storage{
		Postgres:      servicePG,
		AdminPostgres: adminPG,
		Redis:         rdb,
	}, nil
}

// Close closes all storage connections.
func (s *Storage) Close() {
	if s.Postgres != nil {
		s.Postgres.Close()
	}
	if s.AdminPostgres != nil {
		s.AdminPostgres.Close()
	}
	if s.Redis != nil {
		s.Redis.Close()
	}
}

// Ping checks connectivity to all storage backends.
func (s *Storage) Ping(ctx context.Context) error {
	if err := s.Postgres.Ping(ctx); err != nil {
		return fmt.Errorf("service postgres ping: %w", err)
	}
	if err := s.AdminPostgres.Ping(ctx); err != nil {
		return fmt.Errorf("admin postgres ping: %w", err)
	}
	if err := s.Redis.Ping(ctx); err != nil {
		return fmt.Errorf("redis ping: %w", err)
	}
	return nil
}
