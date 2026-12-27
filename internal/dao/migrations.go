package dao

import (
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"fmt"
	"io/fs"
	"regexp"
	"sort"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

const advisoryLockID int64 = 0x4c45444741 // serializes concurrent migrators

var migrationName = regexp.MustCompile(`^(\d{6})_([a-z0-9_]+)\.sql$`)

//go:embed sql/*.sql
var migrationFiles embed.FS

// Migration is an immutable, ordered SQL migration embedded in the binary.
type Migration struct {
	Version  int64
	Name     string
	Filename string
	Checksum string
	SQL      string
}

// loadMigrations returns embedded migrations in ascending version order.
func loadMigrations() ([]Migration, error) {
	entries, err := fs.ReadDir(migrationFiles, "sql")
	if err != nil {
		return nil, fmt.Errorf("read embedded migrations: %w", err)
	}

	migrations := make([]Migration, 0, len(entries))
	seen := make(map[int64]string, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		match := migrationName.FindStringSubmatch(entry.Name())
		if match == nil {
			return nil, fmt.Errorf("invalid migration filename %q", entry.Name())
		}
		version, err := strconv.ParseInt(match[1], 10, 64)
		if err != nil || version <= 0 {
			return nil, fmt.Errorf("invalid migration version in %q", entry.Name())
		}
		if previous, exists := seen[version]; exists {
			return nil, fmt.Errorf("duplicate migration version %d: %s and %s", version, previous, entry.Name())
		}
		seen[version] = entry.Name()

		body, err := migrationFiles.ReadFile("sql/" + entry.Name())
		if err != nil {
			return nil, fmt.Errorf("read migration %q: %w", entry.Name(), err)
		}
		sum := sha256.Sum256(body)
		migrations = append(migrations, Migration{
			Version:  version,
			Name:     match[2],
			Filename: entry.Name(),
			Checksum: hex.EncodeToString(sum[:]),
			SQL:      string(body),
		})
	}
	if len(migrations) == 0 {
		return nil, fmt.Errorf("no embedded migrations found")
	}
	sort.Slice(migrations, func(i, j int) bool { return migrations[i].Version < migrations[j].Version })
	return migrations, nil
}

// Migrate applies all pending migrations in order. Each migration is committed
// in its own transaction and a PostgreSQL advisory lock serializes replicas.
func (p *Postgres) Migrate(ctx context.Context) (int64, error) {
	migrations, err := loadMigrations()
	if err != nil {
		return 0, err
	}

	conn, err := p.pool.Acquire(ctx)
	if err != nil {
		return 0, fmt.Errorf("acquire migration connection: %w", err)
	}
	defer conn.Release()

	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock($1)`, advisoryLockID); err != nil {
		return 0, fmt.Errorf("acquire migration lock: %w", err)
	}
	defer func() {
		unlockCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_, _ = conn.Exec(unlockCtx, `SELECT pg_advisory_unlock($1)`, advisoryLockID)
	}()

	if _, err := conn.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS schema_migrations (
			version BIGINT PRIMARY KEY,
			name TEXT NOT NULL,
			checksum TEXT NOT NULL,
			applied_at TIMESTAMPTZ NOT NULL DEFAULT now()
		)`); err != nil {
		return 0, fmt.Errorf("create schema_migrations: %w", err)
	}

	applied, err := readApplied(ctx, conn)
	if err != nil {
		return 0, err
	}
	embedded := make(map[int64]Migration, len(migrations))
	for _, migration := range migrations {
		embedded[migration.Version] = migration
	}
	for version := range applied {
		if _, exists := embedded[version]; !exists {
			return 0, fmt.Errorf("database schema version %d is newer than this binary supports", version)
		}
	}

	var current int64
	for _, migration := range migrations {
		if existing, ok := applied[migration.Version]; ok {
			if existing.checksum != migration.Checksum {
				return 0, fmt.Errorf("migration %s was modified after it was applied", migration.Filename)
			}
			if migration.Version > current {
				current = migration.Version
			}
			continue
		}

		tx, err := conn.Begin(ctx)
		if err != nil {
			return 0, fmt.Errorf("begin migration %s: %w", migration.Filename, err)
		}
		if _, err := tx.Exec(ctx, migration.SQL); err != nil {
			_ = tx.Rollback(ctx)
			return 0, fmt.Errorf("apply migration %s: %w", migration.Filename, err)
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO schema_migrations (version, name, checksum) VALUES ($1, $2, $3)`,
			migration.Version, migration.Name, migration.Checksum,
		); err != nil {
			_ = tx.Rollback(ctx)
			return 0, fmt.Errorf("record migration %s: %w", migration.Filename, err)
		}
		if err := tx.Commit(ctx); err != nil {
			return 0, fmt.Errorf("commit migration %s: %w", migration.Filename, err)
		}
		current = migration.Version
	}
	return current, nil
}

type appliedMigration struct {
	checksum string
}

func readApplied(ctx context.Context, conn *pgxpool.Conn) (map[int64]appliedMigration, error) {
	rows, err := conn.Query(ctx, `SELECT version, checksum FROM schema_migrations`)
	if err != nil {
		return nil, fmt.Errorf("read schema_migrations: %w", err)
	}
	defer rows.Close()

	applied := make(map[int64]appliedMigration)
	for rows.Next() {
		var version int64
		var checksum string
		if err := rows.Scan(&version, &checksum); err != nil {
			return nil, fmt.Errorf("scan schema migration: %w", err)
		}
		applied[version] = appliedMigration{checksum: checksum}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate schema migrations: %w", err)
	}
	return applied, nil
}

// CurrentSchemaVersion returns the highest applied migration version.
func (p *Postgres) CurrentSchemaVersion(ctx context.Context) (int64, error) {
	var version int64
	if err := p.pool.QueryRow(ctx, `SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&version); err != nil {
		return 0, fmt.Errorf("read current schema version: %w", err)
	}
	return version, nil
}
