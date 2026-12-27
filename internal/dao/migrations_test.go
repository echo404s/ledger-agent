package dao

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

const initialMigrationChecksum = "6e20b649f63a7513715b4a1457de54ef349702e32a08aad308ae17e5ac558ede"

func TestLoadEmbeddedMigrations(t *testing.T) {
	migrations, err := loadMigrations()
	if err != nil {
		t.Fatalf("loadMigrations: %v", err)
	}
	if len(migrations) != 1 {
		t.Fatalf("len(migrations) = %d, want 1", len(migrations))
	}
	m := migrations[0]
	if m.Version != 1 || m.Name != "create_core_schema" {
		t.Fatalf("unexpected migration: %+v", m)
	}
	if m.Checksum != initialMigrationChecksum {
		t.Fatalf("initial migration changed: checksum = %s; add a new migration instead of editing an applied one", m.Checksum)
	}
	for _, table := range []string{"ledger_entries", "pending_actions", "payment_methods", "categories"} {
		if !strings.Contains(m.SQL, "CREATE TABLE "+table) {
			t.Fatalf("initial migration does not create %s", table)
		}
	}
}

func TestPostgresMigrate(t *testing.T) {
	databaseURL := os.Getenv("TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("TEST_DATABASE_URL is not set; skipping PostgreSQL integration test")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		t.Fatalf("pgxpool.New: %v", err)
	}
	defer pool.Close()
	if err := pool.Ping(ctx); err != nil {
		t.Fatalf("ping PostgreSQL: %v", err)
	}
	database := &Postgres{pool: pool}

	version, err := database.Migrate(ctx)
	if err != nil {
		t.Fatalf("first Migrate: %v", err)
	}
	if version != 1 {
		t.Fatalf("schema version = %d, want 1", version)
	}
	version, err = database.Migrate(ctx)
	if err != nil || version != 1 {
		t.Fatalf("idempotent Migrate = (%d, %v), want (1, nil)", version, err)
	}
	current, err := database.CurrentSchemaVersion(ctx)
	if err != nil || current != 1 {
		t.Fatalf("CurrentSchemaVersion = (%d, %v), want (1, nil)", current, err)
	}
	for _, table := range []string{"users", "ledger_entries", "pending_actions", "payment_methods", "categories"} {
		var exists bool
		if err := pool.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, table).Scan(&exists); err != nil {
			t.Fatalf("check table %s: %v", table, err)
		}
		if !exists {
			t.Fatalf("table %s was not created", table)
		}
	}
}
