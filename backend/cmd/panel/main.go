package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/vpn-project/backend/internal/admins"
	"github.com/vpn-project/backend/internal/agentstream"
	"github.com/vpn-project/backend/internal/auth"
	"github.com/vpn-project/backend/internal/billing"
	"github.com/vpn-project/backend/internal/config"
	"github.com/vpn-project/backend/internal/devices"
	"github.com/vpn-project/backend/internal/middleware"
	"github.com/vpn-project/backend/internal/nodes"
	"github.com/vpn-project/backend/internal/offerings"
	"github.com/vpn-project/backend/internal/server"
	"github.com/vpn-project/backend/internal/storage"
	"github.com/vpn-project/backend/internal/traffic"
	"github.com/vpn-project/backend/internal/users"
)

func main() {
	cfg := config.Load()
	if err := cfg.Validate(); err != nil {
		log.Fatalf("invalid configuration: %v", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := storage.MigratePanel(cfg.AdminDatabaseURL, cfg.ServiceDatabaseURL); err != nil {
		log.Fatalf("migration failed: %v", err)
	}
	log.Println("database migrations applied")

	st, err := storage.New(ctx, cfg)
	if err != nil {
		log.Fatalf("storage init failed: %v", err)
	}
	defer st.Close()

	userRepo := users.NewRepository(st.Postgres.Pool)
	adminRepo := admins.NewRepository(st.AdminPostgres.Pool)
	offeringRepo := offerings.NewRepository(st.Postgres.Pool)
	billingRepo := billing.NewRepository(st.Postgres.Pool)
	nodeRepo := nodes.NewRepository(st.Postgres.Pool)
	deviceRepo := devices.NewRepository(st.Postgres.Pool)
	trafficRepo := traffic.NewRepository(st.Postgres.Pool)
	userTokenService := auth.NewTokenService(cfg.JWTSecret)
	adminTokenService := auth.NewAdminTokenService(cfg.AdminJWTSecret)

	hub := agentstream.NewHub().WithRepository(nodeRepo).WithDevicesRepository(deviceRepo)
	agentWS := agentstream.NewHandler(hub, nodeRepo, deviceRepo, trafficRepo, billingRepo)
	go billing.NewMaintenance(billingRepo, hub).Run(ctx, time.Minute)

	srv := server.New(cfg, st, userRepo, adminRepo, offeringRepo, billingRepo, nodeRepo, deviceRepo, trafficRepo, userTokenService, adminTokenService, agentWS, hub)

	port := cfg.Port
	if port == "" {
		port = "8080"
	}
	httpServer := &http.Server{
		Addr:              ":" + port,
		Handler:           limitRequestBodies(middleware.LimitAuthRequests(srv.Handler(), 10, time.Minute), 1<<20),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := httpServer.Shutdown(shutdownCtx); err != nil {
			log.Printf("server shutdown failed: %v", err)
		}
	}()

	log.Printf("VPN panel starting on :%s", port)
	if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatalf("server failed: %v", err)
	}
}

func limitRequestBodies(next http.Handler, maxBytes int64) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
		next.ServeHTTP(w, r)
	})
}
