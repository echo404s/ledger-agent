// Package dao owns persistence details: the GORM database handle, queries,
// transactions, and schema migrations. Upper layers never access *gorm.DB.
package dao

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"time"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"

	"github.com/echo404/ledger-agent/internal/config"
)

const retryInterval = 500 * time.Millisecond

// Postgres is the GORM persistence gateway. Both the ORM handle and its
// underlying sql.DB stay private so upper layers cannot bypass DAO methods.
type Postgres struct {
	db    *gorm.DB
	sqlDB *sql.DB
}

// OpenPostgres opens a GORM PostgreSQL connection pool and waits until the
// database accepts connections or the configured startup timeout expires.
func OpenPostgres(ctx context.Context, cfg config.Database, logger *slog.Logger) (*Postgres, error) {
	db, err := gorm.Open(postgres.Open(cfg.ConnectionString()), &gorm.Config{
		Logger:         gormlogger.Default.LogMode(gormlogger.Warn),
		TranslateError: true,
	})
	if err != nil {
		return nil, fmt.Errorf("open GORM PostgreSQL connection: %w", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		return nil, fmt.Errorf("get underlying sql.DB: %w", err)
	}
	sqlDB.SetMaxOpenConns(int(cfg.MaxConns))
	maxIdle := int(cfg.MaxConns) / 2
	if maxIdle < 1 {
		maxIdle = 1
	}
	sqlDB.SetMaxIdleConns(maxIdle)
	sqlDB.SetConnMaxIdleTime(5 * time.Minute)
	sqlDB.SetConnMaxLifetime(30 * time.Minute)

	deadline := time.NewTimer(cfg.ConnectTimeout)
	defer deadline.Stop()
	ticker := time.NewTicker(retryInterval)
	defer ticker.Stop()

	var lastErr error
	for attempt := 1; ; attempt++ {
		pingCtx, cancel := context.WithTimeout(ctx, cfg.HealthTimeout)
		lastErr = sqlDB.PingContext(pingCtx)
		cancel()
		if lastErr == nil {
			logger.Info("database connection established", "attempt", attempt, "max_conns", cfg.MaxConns, "driver", "gorm-postgres")
			return &Postgres{db: db, sqlDB: sqlDB}, nil
		}

		select {
		case <-ctx.Done():
			_ = sqlDB.Close()
			return nil, fmt.Errorf("connect to database: %w", ctx.Err())
		case <-deadline.C:
			_ = sqlDB.Close()
			return nil, fmt.Errorf("database not ready within %s: %w", cfg.ConnectTimeout, lastErr)
		case <-ticker.C:
		}
	}
}

// Ping verifies that a database connection can be acquired and queried. The
// caller controls cancellation and the per-probe timeout.
func (p *Postgres) Ping(ctx context.Context) error {
	return p.sqlDB.PingContext(ctx)
}

// Close releases all pooled connections.
func (p *Postgres) Close() {
	if p != nil && p.sqlDB != nil {
		_ = p.sqlDB.Close()
	}
}
