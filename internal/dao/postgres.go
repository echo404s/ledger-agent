// Package dao owns persistence details: connection pools, queries, and schema
// migrations. Upper layers reach persistence only through this package.
package dao

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/echo404/ledger-agent/internal/config"
)

const retryInterval = 500 * time.Millisecond

// Postgres is the persistence gateway for PostgreSQL. Its pool stays private
// so handlers and services cannot issue arbitrary SQL through it.
type Postgres struct {
	pool *pgxpool.Pool
}

// OpenPostgres creates a connection pool and waits until PostgreSQL accepts
// connections or the configured startup timeout expires.
func OpenPostgres(ctx context.Context, cfg config.Database, logger *slog.Logger) (*Postgres, error) {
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
			return &Postgres{pool: pool}, nil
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

// Ping verifies that a database connection can be acquired and queried. The
// caller controls cancellation and the per-probe timeout.
func (p *Postgres) Ping(ctx context.Context) error {
	return p.pool.Ping(ctx)
}

// Close releases all pooled connections.
func (p *Postgres) Close() {
	if p != nil && p.pool != nil {
		p.pool.Close()
	}
}
