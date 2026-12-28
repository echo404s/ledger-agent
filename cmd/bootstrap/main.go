package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"

	"github.com/echo404/ledger-agent/internal/config"
	"github.com/echo404/ledger-agent/internal/dao"
	"github.com/echo404/ledger-agent/internal/service"
)

func main() {
	if err := run(); err != nil {
		slog.Error("bootstrap failed", "error", err)
		os.Exit(1)
	}
}

func run() error {
	configPath := flag.String("config", "configs/dev/config.yaml", "path to the YAML configuration file")
	username := flag.String("username", "", "login username (3-32 characters)")
	password := flag.String("password", "", "login password (8-128 characters)")
	flag.Parse()
	cfg, err := config.Load(*configPath)
	if err != nil {
		return fmt.Errorf("load configuration: %w", err)
	}
	logger := slog.New(slog.NewTextHandler(os.Stdout, nil))
	ctx := context.Background()
	postgres, err := dao.OpenPostgres(ctx, cfg.Database, logger)
	if err != nil {
		return err
	}
	defer postgres.Close()
	if _, err := postgres.Migrate(ctx); err != nil {
		return fmt.Errorf("migrate database: %w", err)
	}
	authService := service.NewAuthService(postgres, cfg.Auth.SessionTTL)
	user, err := authService.CreateUser(ctx, *username, *password)
	if err != nil {
		return err
	}
	fmt.Printf("created user %s (%s) with default ledger data\n", user.Username, user.ID)
	return nil
}
