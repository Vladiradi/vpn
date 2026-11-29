// Package config loads application configuration from environment variables.
package config

import (
	"fmt"
	"log"
	"strings"

	"github.com/caarlos0/env/v11"
)

// Config holds all application configuration loaded from environment variables.
type Config struct {
	APIMode     string `env:"API_MODE" envDefault:"panel"` // "panel" or "agent"
	Environment string `env:"APP_ENV" envDefault:"development"`
	Port        string `env:"PORT" envDefault:"8080"`
	LogLevel    string `env:"LOG_LEVEL" envDefault:"info"`

	// Databases / cache (panel only)
	ServiceDatabaseURL string `env:"DATABASE_URL" envDefault:"postgres://vpn:vpn@localhost:5432/vpn?sslmode=disable"`
	AdminDatabaseURL   string `env:"ADMIN_DATABASE_URL" envDefault:"postgres://vpn:vpn@localhost:5432/vpn_admin?sslmode=disable"`
	RedisURL           string `env:"REDIS_URL" envDefault:"redis://localhost:6379"`

	// Auth (panel only)
	JWTSecret      string `env:"JWT_SECRET" envDefault:"change-me-in-production"`
	AdminJWTSecret string `env:"ADMIN_JWT_SECRET" envDefault:"change-me-in-production"`

	// OAuth (panel only)
	GoogleClientID     string `env:"GOOGLE_CLIENT_ID" envDefault:""`
	GoogleClientSecret string `env:"GOOGLE_CLIENT_SECRET" envDefault:""`
	GoogleRedirectURL  string `env:"GOOGLE_REDIRECT_URL" envDefault:""`

	// Telegram Login (panel only)
	TelegramBotToken string `env:"TELEGRAM_BOT_TOKEN" envDefault:""`
	TelegramBotName  string `env:"TELEGRAM_BOT_NAME" envDefault:""`

	// Agent-specific fields
	PanelURL     string `env:"PANEL_URL" envDefault:"http://localhost:8080"`
	NodeToken    string `env:"NODE_TOKEN" envDefault:""`
	NodePublicIP string `env:"NODE_PUBLIC_IP" envDefault:""`

	// Payments (panel only)
	PaymentProvider string `env:"PAYMENT_PROVIDER" envDefault:"stub"` // "stub" or "platega"
	PlategaAPIKey   string `env:"PLATEGA_API_KEY" envDefault:""`
	PlategaEndpoint string `env:"PLATEGA_ENDPOINT" envDefault:"https://api.platega.io/v1"`
}

// Load parses environment variables into Config.
func Load() *Config {
	var cfg Config
	if err := env.Parse(&cfg); err != nil {
		log.Fatalf("failed to parse config: %v", err)
	}
	return &cfg
}

// Validate rejects unsafe panel configuration and unknown payment providers.
func (c *Config) Validate() error {
	if c.APIMode != "panel" {
		return nil
	}

	serviceDSN := strings.TrimSpace(c.ServiceDatabaseURL)
	adminDSN := strings.TrimSpace(c.AdminDatabaseURL)
	if serviceDSN == "" {
		return fmt.Errorf("DATABASE_URL is required")
	}
	if adminDSN == "" {
		return fmt.Errorf("ADMIN_DATABASE_URL is required")
	}
	if serviceDSN == adminDSN {
		return fmt.Errorf("DATABASE_URL and ADMIN_DATABASE_URL must use distinct databases")
	}

	production := strings.EqualFold(c.Environment, "production")
	switch c.PaymentProvider {
	case "stub":
		if production {
			return fmt.Errorf("PAYMENT_PROVIDER=stub is not allowed in production")
		}
	case "platega":
		if c.PlategaAPIKey == "" {
			return fmt.Errorf("PLATEGA_API_KEY is required for the platega provider")
		}
	default:
		return fmt.Errorf("unsupported PAYMENT_PROVIDER %q", c.PaymentProvider)
	}
	if !production {
		return nil
	}

	if err := validateJWTSecret("JWT_SECRET", c.JWTSecret); err != nil {
		return err
	}
	if err := validateJWTSecret("ADMIN_JWT_SECRET", c.AdminJWTSecret); err != nil {
		return err
	}
	if c.JWTSecret == c.AdminJWTSecret {
		return fmt.Errorf("JWT_SECRET and ADMIN_JWT_SECRET must be distinct")
	}
	if hasDefaultDatabaseCredentials(serviceDSN) {
		return fmt.Errorf("DATABASE_URL contains the default development credentials")
	}
	if hasDefaultDatabaseCredentials(adminDSN) {
		return fmt.Errorf("ADMIN_DATABASE_URL contains the default development credentials")
	}
	return nil
}

func validateJWTSecret(name, secret string) error {
	if len(secret) < 32 || strings.Contains(secret, "change-me") || secret == "dev-secret-change-in-production" {
		return fmt.Errorf("%s must be a random value of at least 32 characters", name)
	}
	return nil
}

func hasDefaultDatabaseCredentials(dsn string) bool {
	return strings.Contains(dsn, "postgres://vpn:vpn@") || strings.Contains(dsn, "postgresql://vpn:vpn@")
}
