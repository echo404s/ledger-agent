package database

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/echo404/ledger-agent/internal/config"
)

const retryInterval = 500 * time.Millisecond

// Open creates a PostgreSQL pool and waits until the database accepts
// connections or the configured startup timeout expires.
func Open(ctx context.Context, cfg config.Database, logger *slog.Logger) (*pgxpool.Pool, error) {
	poolConfig, err := pgxpool.ParseConfig(cfg.ConnectionString())
	if err != nil {
		return nil, fmt.Errorf("parse database config: %w", err)
	}
	poolConfig.MaxConns = cfg.MaxConns
	poolConfig.MinConns = 0
	poolConfig.ConnConfig.ConnectTimeout = cfg.ConnectTimeout

	pool, err := pgxpool.NewWithConfig(ctx, poolConfig)
	if err != nil {
		return nil, fmt.Errorf("create database pool: %w", err)
	}

	deadline := time.NewTimer(cfg.ConnectTimeout)
	defer deadline.Stop()
	ticker := time.NewTicker(retryInterval)
	defer ticker.Stop()

	var lastErr error
	for attempt := 1; ; attempt++ {
		pingCtx, cancel := context.WithTimeout(ctx, cfg.HealthTimeout)
		lastErr = pool.Ping(pingCtx)
		cancel()
		if lastErr == nil {
			logger.Info("database connection established", "attempt", attempt, "max_conns", cfg.MaxConns)
			return pool, nil
		}

		select {
		case <-ctx.Done():
			pool.Close()
			return nil, fmt.Errorf("connect to database: %w", ctx.Err())
		case <-deadline.C:
			pool.Close()
			return nil, fmt.Errorf("database not ready within %s: %w", cfg.ConnectTimeout, lastErr)
		case <-ticker.C:
		}
	}
}

// Checker implements the HTTP readiness probe.
type Checker struct {
	Pool    *pgxpool.Pool
	Timeout time.Duration
}

// Check verifies that a database connection can be acquired and queried.
func (c Checker) Check(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, c.Timeout)
	defer cancel()
	return c.Pool.Ping(ctx)
}
