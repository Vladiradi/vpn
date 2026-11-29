package config

import "testing"

func TestLoadSeparatePanelSecretsAndDatabases(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://service:secret@localhost:5432/service")
	t.Setenv("ADMIN_DATABASE_URL", "postgres://admin:secret@localhost:5432/admin")
	t.Setenv("JWT_SECRET", "customer-secret")
	t.Setenv("ADMIN_JWT_SECRET", "admin-secret")

	cfg := Load()
	if cfg.ServiceDatabaseURL != "postgres://service:secret@localhost:5432/service" {
		t.Fatalf("ServiceDatabaseURL = %q", cfg.ServiceDatabaseURL)
	}
	if cfg.AdminDatabaseURL != "postgres://admin:secret@localhost:5432/admin" {
		t.Fatalf("AdminDatabaseURL = %q", cfg.AdminDatabaseURL)
	}
	if cfg.JWTSecret != "customer-secret" {
		t.Fatalf("JWTSecret = %q", cfg.JWTSecret)
	}
	if cfg.AdminJWTSecret != "admin-secret" {
		t.Fatalf("AdminJWTSecret = %q", cfg.AdminJWTSecret)
	}
}

func TestProductionValidation(t *testing.T) {
	valid := validProductionConfig()
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid production config rejected: %v", err)
	}

	tests := []struct {
		name   string
		mutate func(*Config)
	}{
		{name: "default jwt", mutate: func(c *Config) { c.JWTSecret = "change-me-in-production" }},
		{name: "short jwt", mutate: func(c *Config) { c.JWTSecret = "short" }},
		{name: "default admin jwt", mutate: func(c *Config) { c.AdminJWTSecret = "change-me-in-production" }},
		{name: "short admin jwt", mutate: func(c *Config) { c.AdminJWTSecret = "short" }},
		{name: "matching jwt secrets", mutate: func(c *Config) { c.AdminJWTSecret = c.JWTSecret }},
		{name: "default service database credentials", mutate: func(c *Config) {
			c.ServiceDatabaseURL = "postgres://vpn:vpn@postgres:5432/vpn"
		}},
		{name: "default admin database credentials", mutate: func(c *Config) {
			c.AdminDatabaseURL = "postgresql://vpn:vpn@postgres:5432/vpn_admin"
		}},
		{name: "matching database URLs", mutate: func(c *Config) {
			c.AdminDatabaseURL = c.ServiceDatabaseURL
		}},
		{name: "missing service database URL", mutate: func(c *Config) { c.ServiceDatabaseURL = "" }},
		{name: "missing admin database URL", mutate: func(c *Config) { c.AdminDatabaseURL = "" }},
		{name: "stub payments", mutate: func(c *Config) { c.PaymentProvider = "stub" }},
		{name: "missing payment key", mutate: func(c *Config) { c.PlategaAPIKey = "" }},
		{name: "unknown payment provider", mutate: func(c *Config) { c.PaymentProvider = "stbu" }},
		{name: "empty payment provider", mutate: func(c *Config) { c.PaymentProvider = "" }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := valid
			tt.mutate(&cfg)
			if err := cfg.Validate(); err == nil {
				t.Fatal("Validate() accepted unsafe production config")
			}
		})
	}
}

func TestDevelopmentValidationAllowsStub(t *testing.T) {
	cfg := Config{
		APIMode:            "panel",
		Environment:        "development",
		ServiceDatabaseURL: "postgres://vpn:vpn@localhost:5432/vpn",
		AdminDatabaseURL:   "postgres://vpn:vpn@localhost:5432/vpn_admin",
		PaymentProvider:    "stub",
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("development config rejected: %v", err)
	}
}

func TestDevelopmentValidationRequiresDistinctDatabases(t *testing.T) {
	cfg := Config{
		APIMode:            "panel",
		Environment:        "development",
		ServiceDatabaseURL: " postgres://vpn:vpn@localhost:5432/vpn ",
		AdminDatabaseURL:   "postgres://vpn:vpn@localhost:5432/vpn",
		PaymentProvider:    "stub",
	}
	if err := cfg.Validate(); err == nil {
		t.Fatal("Validate() accepted matching service and admin DSNs")
	}
}

func TestAgentValidationSkipsPanelSettings(t *testing.T) {
	cfg := Config{APIMode: "agent", Environment: "production"}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("agent config rejected: %v", err)
	}
}

func validProductionConfig() Config {
	return Config{
		APIMode:            "panel",
		Environment:        "production",
		JWTSecret:          "user-production-secret-with-at-least-32-characters",
		AdminJWTSecret:     "admin-production-secret-with-at-least-32-characters",
		ServiceDatabaseURL: "postgres://service:strong-password@postgres:5432/vpn?sslmode=disable",
		AdminDatabaseURL:   "postgres://admin:other-strong-password@postgres:5432/vpn_admin?sslmode=disable",
		PaymentProvider:    "platega",
		PlategaAPIKey:      "payment-key",
		PlategaEndpoint:    "https://api.platega.io/v1",
	}
}
