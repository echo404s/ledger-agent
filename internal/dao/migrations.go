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

	"gorm.io/gorm"
)

const advisoryLockID int64 = 0x4c45444741 // serializes concurrent migrators

var migrationName = regexp.MustCompile(`^(\d{6})_([a-z0-9_]+)\.(up|down)\.sql$`)

//go:embed sql/*.sql
var migrationFiles embed.FS

// Migration is an immutable, reversible SQL migration embedded in the binary.
type Migration struct {
	Version      int64
	Name         string
	UpFilename   string
	DownFilename string
	Checksum     string
	UpSQL        string
	DownSQL      string
}

type migrationPair struct {
	name     string
	upFile   string
	downFile string
	upSQL    string
	downSQL  string
}

// loadMigrations returns embedded migrations in ascending version order.
// Every up migration must have a matching down migration.
func loadMigrations() ([]Migration, error) {
	entries, err := fs.ReadDir(migrationFiles, "sql")
	if err != nil {
		return nil, fmt.Errorf("read embedded migrations: %w", err)
	}

	pairs := make(map[int64]*migrationPair)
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
		body, err := migrationFiles.ReadFile("sql/" + entry.Name())
		if err != nil {
			return nil, fmt.Errorf("read migration %q: %w", entry.Name(), err)
		}

		pair := pairs[version]
		if pair == nil {
			pair = &migrationPair{name: match[2]}
			pairs[version] = pair
		}
		if pair.name != match[2] {
			return nil, fmt.Errorf("migration version %d uses conflicting names %q and %q", version, pair.name, match[2])
		}
		switch match[3] {
		case "up":
			if pair.upFile != "" {
				return nil, fmt.Errorf("duplicate up migration for version %d", version)
			}
			pair.upFile = entry.Name()
			pair.upSQL = string(body)
		case "down":
			if pair.downFile != "" {
				return nil, fmt.Errorf("duplicate down migration for version %d", version)
			}
			pair.downFile = entry.Name()
			pair.downSQL = string(body)
		}
	}

	migrations := make([]Migration, 0, len(pairs))
	for version, pair := range pairs {
		if pair.upFile == "" || pair.downFile == "" {
			return nil, fmt.Errorf("migration version %d must provide both up and down files", version)
		}
		sum := sha256.Sum256([]byte(pair.upSQL))
		migrations = append(migrations, Migration{
			Version:      version,
			Name:         pair.name,
			UpFilename:   pair.upFile,
			DownFilename: pair.downFile,
			Checksum:     hex.EncodeToString(sum[:]),
			UpSQL:        pair.upSQL,
			DownSQL:      pair.downSQL,
		})
	}
	if len(migrations) == 0 {
		return nil, fmt.Errorf("no embedded migrations found")
	}
	sort.Slice(migrations, func(i, j int) bool { return migrations[i].Version < migrations[j].Version })
	return migrations, nil
}

// Migrate applies all pending migrations in order. Each migration is committed
// in its own GORM transaction and a PostgreSQL advisory lock serializes replicas.
func (p *Postgres) Migrate(ctx context.Context) (int64, error) {
	migrations, err := loadMigrations()
	if err != nil {
		return 0, err
	}
	embedded := indexMigrations(migrations)

	var current int64
	err = p.withMigrationLock(ctx, func(conn *gorm.DB) error {
		if err := ensureMigrationTable(conn); err != nil {
			return err
		}
		applied, err := readApplied(conn)
		if err != nil {
			return err
		}
		if err := verifyApplied(applied, embedded); err != nil {
			return err
		}

		for _, migration := range migrations {
			if _, ok := applied[migration.Version]; ok {
				current = migration.Version
				continue
			}
			if err := applyMigration(conn, migration); err != nil {
				return err
			}
			current = migration.Version
		}
		return nil
	})
	return current, err
}

// Rollback reverts up to steps most recently applied migrations. Each down
// migration and deletion of its schema_migrations record share one transaction.
func (p *Postgres) Rollback(ctx context.Context, steps int) (int64, error) {
	if steps < 1 {
		return 0, fmt.Errorf("rollback steps must be at least 1")
	}
	migrations, err := loadMigrations()
	if err != nil {
		return 0, err
	}
	embedded := indexMigrations(migrations)

	var current int64
	err = p.withMigrationLock(ctx, func(conn *gorm.DB) error {
		if err := ensureMigrationTable(conn); err != nil {
			return err
		}
		applied, err := readApplied(conn)
		if err != nil {
			return err
		}
		if len(applied) == 0 {
			return fmt.Errorf("no applied migrations to roll back")
		}
		if err := verifyApplied(applied, embedded); err != nil {
			return err
		}

		versions := make([]int64, 0, len(applied))
		for version := range applied {
			versions = append(versions, version)
		}
		sort.Slice(versions, func(i, j int) bool { return versions[i] > versions[j] })
		if steps > len(versions) {
			steps = len(versions)
		}
		for _, version := range versions[:steps] {
			if err := rollbackMigration(conn, embedded[version]); err != nil {
				return err
			}
		}
		var result schemaVersionResult
		if err := conn.Model(&appliedMigration{}).
			Select(`COALESCE(MAX(version), 0) AS version`).
			Scan(&result).Error; err != nil {
			return err
		}
		current = result.Version
		return nil
	})
	return current, err
}

func indexMigrations(migrations []Migration) map[int64]Migration {
	embedded := make(map[int64]Migration, len(migrations))
	for _, migration := range migrations {
		embedded[migration.Version] = migration
	}
	return embedded
}

func (p *Postgres) withMigrationLock(ctx context.Context, fn func(*gorm.DB) error) error {
	return p.db.WithContext(ctx).Connection(func(conn *gorm.DB) error {
		if err := conn.Exec(`SELECT pg_advisory_lock(?)`, advisoryLockID).Error; err != nil {
			return fmt.Errorf("acquire migration lock: %w", err)
		}
		defer func() {
			unlockCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = conn.WithContext(unlockCtx).Exec(`SELECT pg_advisory_unlock(?)`, advisoryLockID).Error
		}()
		return fn(conn)
	})
}

func ensureMigrationTable(conn *gorm.DB) error {
	err := conn.Exec(`
		CREATE TABLE IF NOT EXISTS schema_migrations (
			version BIGINT PRIMARY KEY,
			name TEXT NOT NULL,
			checksum TEXT NOT NULL,
			applied_at TIMESTAMPTZ NOT NULL DEFAULT now()
		)`).Error
	if err != nil {
		return fmt.Errorf("create schema_migrations: %w", err)
	}
	return nil
}

func verifyApplied(applied map[int64]appliedMigration, embedded map[int64]Migration) error {
	for version, existing := range applied {
		migration, ok := embedded[version]
		if !ok {
			return fmt.Errorf("database schema version %d is newer than this binary supports", version)
		}
		if existing.Checksum != migration.Checksum {
			return fmt.Errorf("migration %s was modified after it was applied", migration.UpFilename)
		}
	}
	return nil
}

func applyMigration(conn *gorm.DB, migration Migration) error {
	return conn.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec(migration.UpSQL).Error; err != nil {
			return fmt.Errorf("apply migration %s: %w", migration.UpFilename, err)
		}
		record := appliedMigration{
			Version:  migration.Version,
			Name:     migration.Name,
			Checksum: migration.Checksum,
		}
		if err := tx.Create(&record).Error; err != nil {
			return fmt.Errorf("record migration %s: %w", migration.UpFilename, err)
		}
		return nil
	})
}

func rollbackMigration(conn *gorm.DB, migration Migration) error {
	return conn.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec(migration.DownSQL).Error; err != nil {
			return fmt.Errorf("apply rollback %s: %w", migration.DownFilename, err)
		}
		if err := tx.Where(`version = ?`, migration.Version).Delete(&appliedMigration{}).Error; err != nil {
			return fmt.Errorf("remove migration record %d: %w", migration.Version, err)
		}
		return nil
	})
}

type appliedMigration struct {
	Version   int64     `gorm:"column:version;primaryKey"`
	Name      string    `gorm:"column:name"`
	Checksum  string    `gorm:"column:checksum"`
	AppliedAt time.Time `gorm:"column:applied_at;autoCreateTime:false;default:now()"`
}

func (appliedMigration) TableName() string { return "schema_migrations" }

type schemaVersionResult struct {
	Version int64 `gorm:"column:version"`
}

func readApplied(conn *gorm.DB) (map[int64]appliedMigration, error) {
	var rows []appliedMigration
	if err := conn.Select("version", "name", "checksum").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("read schema_migrations: %w", err)
	}
	applied := make(map[int64]appliedMigration, len(rows))
	for _, row := range rows {
		applied[row.Version] = row
	}
	return applied, nil
}

// CurrentSchemaVersion returns the highest applied migration version.
func (p *Postgres) CurrentSchemaVersion(ctx context.Context) (int64, error) {
	var result schemaVersionResult
	if err := p.db.WithContext(ctx).Model(&appliedMigration{}).
		Select(`COALESCE(MAX(version), 0) AS version`).
		Scan(&result).Error; err != nil {
		return 0, fmt.Errorf("read current schema version: %w", err)
	}
	return result.Version, nil
}
