package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/echo404/ledger-agent/internal/biztime"
	"github.com/echo404/ledger-agent/internal/config"
	"github.com/echo404/ledger-agent/internal/dao"
	"github.com/echo404/ledger-agent/internal/handler"
	"github.com/echo404/ledger-agent/internal/router"
	"github.com/echo404/ledger-agent/internal/service"
)

// version is overridden at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	configPath := flag.String("config", "configs/dev/config.yaml", "path to the YAML configuration file")
	flag.Parse()
	if err := run(*configPath); err != nil {
		slog.Error("server stopped with error", "error", err)
		os.Exit(1)
	}
}

func run(configPath string) error {
	cfg, err := config.Load(configPath)
	if err != nil {
		return fmt.Errorf("load configuration: %w", err)
	}
	logger := newLogger(cfg)
	slog.SetDefault(logger)
	clock, err := biztime.New(cfg.Timezone)
	if err != nil {
		return fmt.Errorf("load business timezone: %w", err)
	}

	if cfg.Environment == "production" {
		gin.SetMode(gin.ReleaseMode)
	} else {
		gin.SetMode(gin.DebugMode)
	}

	appCtx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	postgres, err := dao.OpenPostgres(appCtx, cfg.Database, logger)
	if err != nil {
		return err
	}
	defer postgres.Close()

	migrationCtx, cancelMigration := context.WithTimeout(appCtx, cfg.Database.ConnectTimeout)
	schemaVersion, err := postgres.Migrate(migrationCtx)
	cancelMigration()
	if err != nil {
		return fmt.Errorf("run database migrations: %w", err)
	}
	logger.Info("database migrations ready", "schema_version", schemaVersion)

	healthService := service.NewHealthService(postgres, cfg.Database.HealthTimeout)
	healthHandler := handler.NewHealthHandler(version, healthService)
	ledgerService := service.NewLedgerService(postgres, clock, 24*time.Hour)
	ledgerHandler := handler.NewLedgerHandler(ledgerService)
	authService := service.NewAuthService(postgres, cfg.Auth.SessionTTL)
	authHandler := handler.NewAuthHandler(authService, handler.AuthHandlerConfig{
		CookieSecure:   cfg.Auth.CookieSecure,
		CookieSameSite: cfg.Auth.CookieSameSite,
	})
	httpRouter := router.New(router.Dependencies{Health: healthHandler, Ledger: ledgerHandler, Auth: authHandler})
	server := &http.Server{
		Addr:              cfg.HTTP.Addr,
		Handler:           httpRouter,
		ReadHeaderTimeout: cfg.HTTP.ReadHeaderTimeout,
		ReadTimeout:       cfg.HTTP.ReadTimeout,
		WriteTimeout:      cfg.HTTP.WriteTimeout,
		IdleTimeout:       cfg.HTTP.IdleTimeout,
	}

	serverErr := make(chan error, 1)
	go func() {
		logger.Info("http server listening", "addr", cfg.HTTP.Addr, "version", version, "environment", cfg.Environment)
		err := server.ListenAndServe()
		if errors.Is(err, http.ErrServerClosed) {
			err = nil
		}
		serverErr <- err
	}()

	select {
	case err := <-serverErr:
		if err != nil {
			return fmt.Errorf("serve http: %w", err)
		}
		return nil
	case <-appCtx.Done():
		logger.Info("shutdown requested")
	}

	shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancelShutdown()
	if err := server.Shutdown(shutdownCtx); err != nil {
		_ = server.Close()
		return fmt.Errorf("graceful shutdown: %w", err)
	}
	if err := <-serverErr; err != nil {
		return fmt.Errorf("serve http during shutdown: %w", err)
	}
	logger.Info("http server stopped")
	return nil
}

func newLogger(cfg config.Config) *slog.Logger {
	level := slog.LevelInfo
	switch cfg.LogLevel {
	case "debug":
		level = slog.LevelDebug
	case "warn":
		level = slog.LevelWarn
	case "error":
		level = slog.LevelError
	}
	options := &slog.HandlerOptions{Level: level}
	if cfg.Environment == "production" {
		return slog.New(slog.NewJSONHandler(os.Stdout, options))
	}
	return slog.New(slog.NewTextHandler(os.Stdout, options))
}
