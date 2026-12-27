package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/echo404/ledger-agent/internal/config"
	"github.com/echo404/ledger-agent/internal/dao"
)

func main() {
	if err := run(); err != nil {
		slog.Error("migration stopped with error", "error", err)
		os.Exit(1)
	}
}

func run() error {
	configPath := flag.String("config", "configs/dev/config.yaml", "path to the YAML configuration file")
	direction := flag.String("direction", "up", "migration direction: up or down")
	steps := flag.Int("steps", 1, "number of migrations to roll back when direction is down")
	flag.Parse()

	cfg, err := config.Load(*configPath)
	if err != nil {
		return fmt.Errorf("load configuration: %w", err)
	}
	logger := slog.New(slog.NewTextHandler(os.Stdout, nil))

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	postgres, err := dao.OpenPostgres(ctx, cfg.Database, logger)
	if err != nil {
		return err
	}
	defer postgres.Close()

	var version int64
	switch *direction {
	case "up":
		version, err = postgres.Migrate(ctx)
		if err != nil {
			return fmt.Errorf("migrate up: %w", err)
		}
		logger.Info("migrations applied", "schema_version", version)
	case "down":
		version, err = postgres.Rollback(ctx, *steps)
		if err != nil {
			return fmt.Errorf("migrate down: %w", err)
		}
		logger.Info("migrations rolled back", "remaining_schema_version", version)
	default:
		return fmt.Errorf("unsupported migration direction %q; use up or down", *direction)
	}
	return nil
}
