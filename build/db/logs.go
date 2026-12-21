package db

import (
	"context"
	"database/sql"
	"slices"
	"time"
)

// DBLog is one persisted backend log row from the server_logs table.
type DBLog struct {
	ID        int64
	CreatedAt time.Time
	Level     string
	Tag       string
	Text      string
}

// InsertLog appends one log line and returns its auto-assigned id.
func (d *DB) InsertLog(level, tag, text string) (int64, error) {
	return d.InsertLogContext(context.Background(), level, tag, text)
}

// InsertLogContext is InsertLog with a caller-provided context.
func (d *DB) InsertLogContext(ctx context.Context, level, tag, text string) (int64, error) {
	var id int64
	err := d.QueryRowContext(ctx,
		"INSERT INTO server_logs(level,tag,text) VALUES($1,$2,$3) RETURNING id",
		level, tag, text,
	).Scan(&id)
	return id, err
}

// RecentLogs returns the most recent limit rows, oldest-first.
func (d *DB) RecentLogs(limit int) ([]*DBLog, error) {
	return d.RecentLogsContext(context.Background(), limit)
}

// RecentLogsContext is RecentLogs with a caller-provided context.
func (d *DB) RecentLogsContext(ctx context.Context, limit int) ([]*DBLog, error) {
	return d.logsOldestFirst(ctx, `SELECT id, created_at, level, tag, text
		   FROM server_logs
		  ORDER BY id DESC
		  LIMIT $1`, limit)
}

// ListLogsBefore returns up to limit rows with id < beforeID, oldest-first.
func (d *DB) ListLogsBefore(beforeID int64, limit int) ([]*DBLog, error) {
	return d.ListLogsBeforeContext(context.Background(), beforeID, limit)
}

// ListLogsBeforeContext is ListLogsBefore with a caller-provided context.
func (d *DB) ListLogsBeforeContext(ctx context.Context, beforeID int64, limit int) ([]*DBLog, error) {
	return d.logsOldestFirst(ctx, `SELECT id, created_at, level, tag, text
		   FROM server_logs
		  WHERE id < $1
		  ORDER BY id DESC
		  LIMIT $2`, beforeID, limit)
}

func (d *DB) logsOldestFirst(ctx context.Context, q string, args ...any) ([]*DBLog, error) {
	out, err := queryListContext(ctx, d, func(rows *sql.Rows) (*DBLog, error) {
		l := &DBLog{}
		err := rows.Scan(&l.ID, &l.CreatedAt, &l.Level, &l.Tag, &l.Text)
		return l, err
	}, q, args...)
	if err != nil {
		return nil, err
	}
	slices.Reverse(out)
	return out, nil
}

// ServerLogStats is the row count and on-disk size of the persisted log table.
// The table is pure history (the console log page), so it can be pruned freely.
type ServerLogStats struct {
	Rows      int64
	SizeBytes int64
}

// ServerLogStats reports how many rows server_logs holds and how much disk the
// table (with its indexes and TOAST) takes.
func (d *DB) ServerLogStats(ctx context.Context) (ServerLogStats, error) {
	var st ServerLogStats
	err := d.QueryRowContext(ctx,
		`SELECT count(*), pg_total_relation_size('server_logs') FROM server_logs`,
	).Scan(&st.Rows, &st.SizeBytes)
	return st, err
}

// PruneServerLogs deletes old log rows and returns how many were removed.
// keep > 0 keeps only the newest keep rows by id; a zero olderThan imposes no
// age limit. A zero keep and a zero olderThan delete nothing. It deletes in
// batches so a large table (48M rows once) makes progress under a deadline
// instead of holding one long statement.
func (d *DB) PruneServerLogs(ctx context.Context, keep int, olderThan time.Time) (int64, error) {
	if keep <= 0 && olderThan.IsZero() {
		return 0, nil
	}
	age := sql.NullTime{Time: olderThan, Valid: !olderThan.IsZero()}
	var total int64
	for {
		res, err := d.ExecContext(ctx, `
			DELETE FROM server_logs
			 WHERE id IN (
			     SELECT id FROM server_logs
			      WHERE ($1 > 0 AND id <= COALESCE((SELECT max(id) FROM server_logs), 0) - $1)
			         OR ($2::timestamptz IS NOT NULL AND created_at < $2)
			      ORDER BY id
			      LIMIT 50000)`, keep, age)
		if err != nil {
			return total, err
		}
		n, _ := res.RowsAffected()
		total += n
		if n == 0 {
			return total, nil
		}
		if err := ctx.Err(); err != nil {
			return total, err
		}
	}
}

// TruncateServerLogs empties the log table and returns its identity to 1, which
// gives all its disk space back to the operating system at once.
func (d *DB) TruncateServerLogs(ctx context.Context) error {
	_, err := d.ExecContext(ctx, `TRUNCATE TABLE server_logs RESTART IDENTITY`)
	return err
}

// CompactServerLogs rewrites the table to release the space a prune left
// behind. VACUUM FULL takes an exclusive lock, so it must run outside a
// transaction; it is only called from the operator-triggered cleanup.
func (d *DB) CompactServerLogs(ctx context.Context) error {
	_, err := d.ExecContext(ctx, `VACUUM FULL server_logs`)
	return err
}
