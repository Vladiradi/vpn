package config

import "testing"

func TestProductionValidation(t *testing.T) {
	valid := Config{
		APIMode:         "panel",
		Environment:     "production",
		JWTSecret:       "production-secret-with-at-least-32-characters",
		DatabaseURL:     "postgres://vpn:strong-password@postgres:5432/vpn?sslmode=disable",
		PaymentProvider: "platega",
		PlategaAPIKey:   "payment-key",
		PlategaEndpoint: "https://api.platega.io/v1",
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid production config rejected: %v", err)
	}

	tests := []struct {
		name   string
		mutate func(*Config)
	}{
		{name: "default jwt", mutate: func(c *Config) { c.JWTSecret = "change-me-in-production" }},
		{name: "short jwt", mutate: func(c *Config) { c.JWTSecret = "short" }},
		{name: "default database password", mutate: func(c *Config) { c.DatabaseURL = "postgres://vpn:vpn@postgres:5432/vpn" }},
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
	cfg := Config{APIMode: "panel", Environment: "development", PaymentProvider: "stub"}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("development config rejected: %v", err)
	}
}
