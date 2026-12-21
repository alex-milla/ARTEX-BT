package db

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"embed"
	"encoding/hex"
	"fmt"
	"io/fs"
	"log"
	"path"
	"regexp"
	"sort"
	"strconv"
)

// Versioned migrations, applied by Open after schema.sql (rules in the package
// comment, db.go).
//
//go:embed migrations/*.sql
var embeddedMigrationFiles embed.FS

// Original migrations for the LLM records and usage tables.
const (
	llmRecordsMigration = "0001_llm_records.sql"
	llmUsageMigration   = "0002_llm_usage.sql"
)

// migrationsFS is the embedded migrations directory, rooted so file names are
// the bare NNNN_slug.sql names.
func migrationsFS() fs.FS {
	sub, err := fs.Sub(embeddedMigrationFiles, "migrations")
	if err != nil {
		panic(err) // the embed pattern guarantees the directory exists
	}
	return sub
}

const schemaMigrationsTable = `
CREATE TABLE IF NOT EXISTS schema_migrations (
    version    INTEGER PRIMARY KEY,
    name       TEXT,
    checksum   TEXT,
    applied_at TIMESTAMPTZ DEFAULT now()
);
`

var migrationNameRE = regexp.MustCompile(`^([0-9]{4})_[a-z0-9_]+\.sql$`)

// legacyMigrationRenames maps a migration file name that an earlier build of this
// fork published under a lower number to the name that file carries now.
//
// The reports migration shipped as 0018_reports.sql, then as 0027_reports.sql
// after upstream reserved 0018..0026, then as 0033_reports.sql after upstream
// added 0027..0032. Upstream has since added 0033..0049, so the file moved to
// 0050_reports.sql. An install created by any earlier build still records its
// old version under the old name; renaming that row is lossless because the file
// content (and therefore its checksum) is unchanged.
var legacyMigrationRenames = map[string]string{
	"0018_reports.sql": "0050_reports.sql",
	"0027_reports.sql": "0050_reports.sql",
	"0033_reports.sql": "0050_reports.sql",
}

// appliedRow is one recorded migration in schema_migrations.
type appliedRow struct{ name, checksum string }

// reconcileLegacyMigrations moves rows recorded under a legacy name to the version
// their file carries now. It reports whether it changed anything, which lets
// applyMigrations skip the out-of-order refusal for the backlog the rename exposes.
func reconcileLegacyMigrations(ctx context.Context, conn *sql.Conn, byName map[string]migration, applied map[int]appliedRow, appliedVersions []int) (map[int]appliedRow, []int, bool, error) {
	changed := false
	for oldName, newName := range legacyMigrationRenames {
		target, ok := byName[newName]
		if !ok {
			continue // this build does not ship the renamed file
		}
		oldVersion := -1
		for v, r := range applied {
			if r.name == oldName {
				oldVersion = v
				break
			}
		}
		if oldVersion < 0 || oldVersion == target.version {
			continue
		}
		if _, taken := applied[target.version]; taken {
			return nil, nil, false, fmt.Errorf("migration %s (recorded as %04d) cannot be renumbered to %04d: %s is already applied", oldName, oldVersion, target.version, target.name)
		}
		res, err := conn.ExecContext(ctx,
			`UPDATE schema_migrations SET version = $1, name = $2, checksum = $3 WHERE version = $4 AND name = $5`,
			target.version, target.name, target.checksum, oldVersion, oldName)
		if err != nil {
			return nil, nil, false, fmt.Errorf("renumber migration %s to %04d (%s): %w", oldName, target.version, target.name, err)
		}
		if n, err := res.RowsAffected(); err == nil && n != 1 {
			return nil, nil, false, fmt.Errorf("renumber migration %s to %04d (%s): %d rows updated, want 1", oldName, target.version, target.name, n)
		}
		delete(applied, oldVersion)
		applied[target.version] = appliedRow{name: target.name, checksum: target.checksum}
		for i, v := range appliedVersions {
			if v == oldVersion {
				appliedVersions[i] = target.version
			}
		}
		sort.Ints(appliedVersions)
		log.Printf("[db] renumbered applied migration %s (%04d) to %s (%04d): upstream reserved the old number", oldName, oldVersion, target.name, target.version)
		changed = true
	}
	return applied, appliedVersions, changed, nil
}

type migration struct {
	version  int
	name     string // file name, e.g. 0001_llm_records.sql
	sql      string
	checksum string // hex SHA-256 of the file content
	// accepted are the checksums a database row may carry for this file: the
	// content's own hash first, then the hash of the same text with LF and with
	// CRLF line endings (see checksumVariants).
	accepted []string
}

// acceptsChecksum reports whether stored is a recorded checksum of this migration.
func (m migration) acceptsChecksum(stored string) bool {
	for _, c := range m.accepted {
		if c == stored {
			return true
		}
	}
	return false
}

// checksumVariants returns the hex SHA-256 of content and of the same text with
// LF and with CRLF line endings, deduplicated.
//
// A migration file checked out on Windows with core.autocrlf embeds CRLF bytes;
// the same file built on Linux embeds LF. Both describe the same migration, and a
// database migrated by one build must not refuse to start on the other with
// "checksum changed since it was applied". A real edit to the file still hashes
// differently in every variant, so the guard keeps its meaning.
func checksumVariants(content []byte) []string {
	out := []string{sha256Hex(content)}
	add := func(b []byte) {
		sum := sha256Hex(b)
		for _, have := range out {
			if have == sum {
				return
			}
		}
		out = append(out, sum)
	}
	lf := bytes.ReplaceAll(content, []byte("\r\n"), []byte("\n"))
	add(lf)
	// The same text with the other line ending; add dedupes when it is already one
	// of the variants above.
	add(bytes.ReplaceAll(lf, []byte("\n"), []byte("\r\n")))
	return out
}

func sha256Hex(content []byte) string {
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}

// loadMigrations reads every *.sql file at the root of fsys, sorted by version.
// A .sql file that does not follow NNNN_slug.sql, or a duplicated version, is
// an error so a typo cannot silently skip a migration.
func loadMigrations(fsys fs.FS) ([]migration, error) {
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return nil, fmt.Errorf("read migrations: %w", err)
	}
	var out []migration
	seen := map[int]string{}
	for _, e := range entries {
		if e.IsDir() || path.Ext(e.Name()) != ".sql" {
			continue
		}
		m := migrationNameRE.FindStringSubmatch(e.Name())
		if m == nil {
			return nil, fmt.Errorf("migration file %s: name must be NNNN_slug.sql", e.Name())
		}
		version, _ := strconv.Atoi(m[1])
		if version == 0 {
			return nil, fmt.Errorf("migration file %s: version must be > 0", e.Name())
		}
		if prev, dup := seen[version]; dup {
			return nil, fmt.Errorf("migration version %04d is used by both %s and %s", version, prev, e.Name())
		}
		seen[version] = e.Name()
		content, err := fs.ReadFile(fsys, e.Name())
		if err != nil {
			return nil, fmt.Errorf("read migration %s: %w", e.Name(), err)
		}
		sum := sha256.Sum256(content)
		out = append(out, migration{
			version: version, name: e.Name(), sql: string(content),
			checksum: hex.EncodeToString(sum[:]), accepted: checksumVariants(content),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].version < out[j].version })
	return out, nil
}

// applyMigrations brings the database up to the migrations in fsys. conn must
// be the connection that holds the schema advisory lock (see Open); every
// statement runs on it, so nothing here waits on that lock again.
//
// It fails closed before applying anything when the database records a version
// this binary does not ship, or an applied migration whose name or checksum
// differs from the file, or a pending migration is older than the newest
// applied one. Each pending migration then runs in its own
// transaction together with its schema_migrations row; a failure rolls that one
// back and stops, leaving earlier migrations applied.
func applyMigrations(ctx context.Context, conn *sql.Conn, fsys fs.FS) error {
	migrations, err := loadMigrations(fsys)
	if err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, schemaMigrationsTable); err != nil {
		return fmt.Errorf("create schema_migrations: %w", err)
	}

	applied := map[int]appliedRow{}
	rows, err := conn.QueryContext(ctx, `SELECT version, COALESCE(name,''), COALESCE(checksum,'') FROM schema_migrations ORDER BY version`)
	if err != nil {
		return fmt.Errorf("read schema_migrations: %w", err)
	}
	var appliedVersions []int
	for rows.Next() {
		var v int
		var r appliedRow
		if err := rows.Scan(&v, &r.name, &r.checksum); err != nil {
			rows.Close()
			return fmt.Errorf("read schema_migrations: %w", err)
		}
		applied[v] = r
		appliedVersions = append(appliedVersions, v)
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("read schema_migrations: %w", err)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("read schema_migrations: %w", err)
	}

	byVersion := map[int]migration{}
	byName := map[string]migration{}
	for _, m := range migrations {
		byVersion[m.version] = m
		byName[m.name] = m
	}

	// Renumber the rows an earlier build of this fork wrote under a version an
	// upstream migration now needs (see legacyMigrationRenames). This must run
	// before the fail-closed checks below, which would otherwise reject the row
	// as "database records file X but this binary has Y".
	applied, appliedVersions, renumbered, err := reconcileLegacyMigrations(ctx, conn, byName, applied, appliedVersions)
	if err != nil {
		return err
	}

	for _, v := range appliedVersions {
		r := applied[v]
		m, ok := byVersion[v]
		if !ok {
			return fmt.Errorf("migration %04d (%s) is applied in the database but missing from this binary", v, r.name)
		}
		if r.name != m.name {
			return fmt.Errorf("migration %04d: database records file %s but this binary has %s", v, r.name, m.name)
		}
		if !m.acceptsChecksum(r.checksum) {
			return fmt.Errorf("migration %04d (%s): checksum changed since it was applied (database %s, file %s); published migrations must not be edited", v, m.name, r.checksum, m.checksum)
		}
	}

	// A pending version below the newest applied one would run out of order on
	// this database: refuse it before writing anything. A renumbered install is
	// the one exception: its highest row was moved forward by the rename above, so
	// the migrations that now sit below it are pending only because of that move,
	// and they are applied in ascending order like any other backlog.
	if len(appliedVersions) > 0 && !renumbered {
		maxVersion := appliedVersions[len(appliedVersions)-1]
		for _, m := range migrations {
			if _, done := applied[m.version]; !done && m.version < maxVersion {
				return fmt.Errorf("migration %s (%04d) is older than the applied migration %s (%04d); migrations must be appended, never inserted",
					m.name, m.version, applied[maxVersion].name, maxVersion)
			}
		}
	}

	for _, m := range migrations {
		if _, done := applied[m.version]; done {
			continue
		}
		if err := applyMigration(ctx, conn, m); err != nil {
			return fmt.Errorf("migration %04d (%s): %w", m.version, m.name, err)
		}
	}
	return nil
}

func applyMigration(ctx context.Context, conn *sql.Conn, m migration) error {
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit
	// No args: pgx sends it over the simple protocol, which allows several statements.
	if _, err := tx.ExecContext(ctx, m.sql); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO schema_migrations(version, name, checksum) VALUES ($1, $2, $3)`, m.version, m.name, m.checksum); err != nil {
		return fmt.Errorf("record: %w", err)
	}
	return tx.Commit()
}

// execEmbeddedMigration re-runs an idempotent migration without changing its record.
func (d *DB) execEmbeddedMigration(name string) error {
	content, err := fs.ReadFile(migrationsFS(), name)
	if err != nil {
		return err
	}
	return d.execSchemaDDL(string(content))
}

// execSchemaDDL runs on-demand setup in its own transaction under the schema
// lock. Never call it from Open while the same lock is held on another connection.
func (d *DB) execSchemaDDL(ddl string) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck
	if err := coordinateWithSchemaMigration(tx); err != nil {
		return err
	}
	if _, err := tx.Exec(ddl); err != nil {
		return err
	}
	return tx.Commit()
}
