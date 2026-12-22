package store

import (
	"context"
	_ "embed"
	"fmt"
	"strconv"
	"strings"

	"github.com/yexca/recordtree/internal/domain"
)

const (
	// SchemaVersion is the version InitializeSchema leaves a database at.
	SchemaVersion = 3
	// OldestSupportedSchemaVersion is the oldest version InitializeSchema upgrades. Older
	// databases were written for another workbook format.
	OldestSupportedSchemaVersion = 3
)

// schemaSQL creates a fresh database. It is a copy of recordtree/schema.sql.
//
//go:embed schema.sql
var schemaSQL string

// InitializeSchema creates the schema or upgrades an existing database in place. A database
// outside the supported range is a ConfigError and stays unchanged.
func (db *DB) InitializeSchema(ctx context.Context) error {
	return db.Write(ctx, func(tx *Tx) error {
		if err := tx.requireSupportedSchema(ctx, db.path); err != nil {
			return err
		}
		// The schema is a script, which a prepared statement cannot hold.
		if _, err := tx.statements.transaction.ExecContext(ctx, schemaSQL); err != nil {
			return fmt.Errorf("create schema: %w", err)
		}
		if err := tx.migrateSchema(ctx); err != nil {
			return err
		}
		_, err := tx.exec(ctx, `
			INSERT INTO schema_meta (key, value, updated_at)
			VALUES ('schema_version', ?, datetime('now'))
			ON CONFLICT(key) DO UPDATE SET
				value = excluded.value,
				updated_at = excluded.updated_at
		`, strconv.Itoa(SchemaVersion))
		return err
	})
}

// migrateSchema applies idempotent upgrade steps to databases created at an older supported
// version. The current range needs none.
func (tx *Tx) migrateSchema(context.Context) error { return nil }

// RequireSupportedSchema returns a ConfigError when this release cannot use the database. A
// database without a schema passes.
func (db *DB) RequireSupportedSchema(ctx context.Context) error {
	return db.requireSupportedSchema(ctx, db.path)
}

func (r Reader) requireSupportedSchema(ctx context.Context, path string) error {
	stored, err := r.StoredSchemaVersion(ctx)
	if err != nil {
		return err
	}
	version, err := strconv.Atoi(strings.TrimSpace(stored))
	known := err == nil
	if known && version > SchemaVersion {
		return &domain.ConfigError{Message: fmt.Sprintf(
			"Database %s uses schema version %d, which is newer than supported version %d. Open it with a newer RecordTree release.",
			path, version, SchemaVersion,
		)}
	}
	hasRecords, err := r.hasTable(ctx, "record_groups")
	if err != nil {
		return err
	}
	if !hasRecords || known && version >= OldestSupportedSchemaVersion {
		return nil
	}
	name := "unknown"
	if known {
		name = strconv.Itoa(version)
	}
	return &domain.ConfigError{Message: fmt.Sprintf(
		"Database %s uses schema version %s, which this release cannot upgrade. Move it aside and import the workbook into a new database.",
		path, name,
	)}
}

// StoredSchemaVersion returns the schema version the database records, or an empty string when it
// records none.
func (r Reader) StoredSchemaVersion(ctx context.Context) (string, error) {
	exists, err := r.hasTable(ctx, "schema_meta")
	if err != nil || !exists {
		return "", err
	}
	version, err := selectOne(ctx, r, column[string], `SELECT value FROM schema_meta WHERE key = 'schema_version'`)
	if err != nil || version == nil {
		return "", err
	}
	return *version, nil
}

func (r Reader) hasTable(ctx context.Context, name string) (bool, error) {
	count, err := r.selectCount(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, name)
	return count > 0, err
}
