package server

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Autumn-27/artex/db"
)

// Disk and storage control: reports what the install, the database and the data
// directory use, and lets the operator reclaim space without touching task or
// finding data. server_logs is pure history and may be pruned; captured traffic
// follows its own retention window; update backups keep the newest ones.

const (
	settingServerLogsRetentionDays = "server_logs_retention_days"
	settingServerLogsMaxRows       = "server_logs_max_rows"

	defaultServerLogsRetentionDays = 7
	defaultServerLogsMaxRows       = 200_000
	maxServerLogsRetentionDays     = 36500 // 100 years
	maxServerLogsRows              = 10_000_000

	storageSweepInterval = time.Hour
	storageWalkTimeout   = 20 * time.Second
)

type storageDiskInfo struct {
	Path        string  `json:"path"`
	TotalBytes  uint64  `json:"total_bytes"`
	FreeBytes   uint64  `json:"free_bytes"`
	UsedBytes   uint64  `json:"used_bytes"`
	UsedPercent float64 `json:"used_percent"`
}

type storageDatabaseInfo struct {
	SizeBytes       int64 `json:"size_bytes"`
	ServerLogsBytes int64 `json:"server_logs_bytes"`
	ServerLogsRows  int64 `json:"server_logs_rows"`
}

type storageUpdateInfo struct {
	BackupsBytes int64 `json:"backups_bytes"`
	BackupsCount int   `json:"backups_count"`
	TempBytes    int64 `json:"temp_bytes"`
}

type storageDataInfo struct {
	TrafficBytes  int64 `json:"traffic_bytes"`
	TasksBytes    int64 `json:"tasks_bytes"`
	SessionsBytes int64 `json:"sessions_bytes"`
	ArchivesBytes int64 `json:"archives_bytes"`
	EvidenceBytes int64 `json:"evidence_bytes"`
}

type storageSystemInfo struct {
	PostgresLogsBytes int64 `json:"postgres_logs_bytes"`
	JournalBytes      int64 `json:"journal_bytes"`
}

type storageSettingsInfo struct {
	ServerLogsRetentionDays int `json:"server_logs_retention_days"` // 0 = no age limit
	ServerLogsMaxRows       int `json:"server_logs_max_rows"`       // 0 = no row limit
}

type storageStatus struct {
	Disk     storageDiskInfo     `json:"disk"`
	Database storageDatabaseInfo `json:"database"`
	Update   storageUpdateInfo   `json:"update"`
	Data     storageDataInfo     `json:"data"`
	System   storageSystemInfo   `json:"system"`
	Settings storageSettingsInfo `json:"settings"`
	// Partial is set when the walk of a directory hit the request deadline, so
	// a size may be a lower bound.
	Partial bool `json:"partial"`
}

// settingInt reads a non-negative integer setting, clamped to [0,max], with def
// for a missing or malformed value.
func settingInt(pg *db.DB, key string, def, max int) int {
	if pg == nil {
		return def
	}
	v, ok, err := pg.GetSetting(key)
	if err != nil || !ok {
		return def
	}
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil || n < 0 || n > max {
		return def
	}
	return n
}

func serverLogsRetentionDays(pg *db.DB) int {
	return settingInt(pg, settingServerLogsRetentionDays, defaultServerLogsRetentionDays, maxServerLogsRetentionDays)
}

func serverLogsMaxRows(pg *db.DB) int {
	return settingInt(pg, settingServerLogsMaxRows, defaultServerLogsMaxRows, maxServerLogsRows)
}

// dirSize sums the regular files under root. Symlinks are not followed, an
// unreadable entry is skipped, and a missing directory is 0. On a deadline it
// returns the partial total with the context error.
func dirSize(ctx context.Context, root string) (int64, error) {
	var total int64
	if strings.TrimSpace(root) == "" {
		return 0, nil
	}
	err := filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil // unreadable entry: skip, best effort
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		if d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil || !info.Mode().IsRegular() {
			return nil
		}
		total += info.Size()
		return nil
	})
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	return total, err
}

// storageStatusFor builds the report. The walks share one bounded context.
func (s *Server) storageStatusFor(ctx context.Context) storageStatus {
	root := installRoot()
	var st storageStatus
	st.Disk.Path = root
	if total, free, err := diskSpace(root); err == nil {
		st.Disk.TotalBytes, st.Disk.FreeBytes = total, free
		st.Disk.UsedBytes = total - free
		if total > 0 {
			st.Disk.UsedPercent = float64(total-free) * 100 / float64(total)
		}
	}
	walk := func(path string) int64 {
		size, err := dirSize(ctx, path)
		if err != nil && errors.Is(err, context.DeadlineExceeded) {
			st.Partial = true
		}
		return size
	}

	if pg := s.m.pg; pg != nil {
		_ = pg.QueryRowContext(ctx, `SELECT pg_database_size(current_database())`).Scan(&st.Database.SizeBytes)
		if logs, err := pg.ServerLogStats(ctx); err == nil {
			st.Database.ServerLogsBytes, st.Database.ServerLogsRows = logs.SizeBytes, logs.Rows
		}
		st.Settings.ServerLogsRetentionDays = serverLogsRetentionDays(pg)
		st.Settings.ServerLogsMaxRows = serverLogsMaxRows(pg)
	}

	backupsRoot := updateBackupsRoot(root)
	st.Update.BackupsBytes = walk(backupsRoot)
	if names, err := listUpdateBackupsFrom(backupsRoot); err == nil {
		st.Update.BackupsCount = len(names)
	}
	st.Update.TempBytes = walk(filepath.Join(root, updateStateDir, "tmp"))

	st.Data.TrafficBytes = walk(filepath.Join(s.dataDir, "traffic"))
	st.Data.TasksBytes = walk(filepath.Join(s.dataDir, "tasks"))
	st.Data.SessionsBytes = walk(filepath.Join(s.dataDir, "sessions"))
	st.Data.ArchivesBytes = walk(filepath.Join(s.dataDir, "archives"))
	st.Data.EvidenceBytes = walk(filepath.Join(s.dataDir, "evidence"))
	st.System.PostgresLogsBytes = walk("/var/log/postgresql")
	st.System.JournalBytes = walk("/var/log/journal")
	return st
}

func (s *Server) storageContext(r *http.Request) (context.Context, context.CancelFunc) {
	return context.WithTimeout(r.Context(), storageWalkTimeout)
}

// getStorageStatus serves GET /api/system/storage.
func (s *Server) getStorageStatus(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := s.storageContext(r)
	defer cancel()
	writeJSON(w, 200, s.storageStatusFor(ctx))
}

// putStorageConfig serves PUT /api/system/storage/config: the retention policy
// for server_logs, applied hourly and by the cleanup action.
func (s *Server) putStorageConfig(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ServerLogsRetentionDays *int `json:"server_logs_retention_days"`
		ServerLogsMaxRows       *int `json:"server_logs_max_rows"`
	}
	if err := decode(w, r, &req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if s.m.pg == nil {
		writeErr(w, 503, "database unavailable")
		return
	}
	if req.ServerLogsRetentionDays != nil {
		n := *req.ServerLogsRetentionDays
		if n < 0 || n > maxServerLogsRetentionDays {
			writeErr(w, 400, "server_logs_retention_days must be between 0 and 36500")
			return
		}
		if err := s.m.pg.SetSetting(settingServerLogsRetentionDays, strconv.Itoa(n)); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	}
	if req.ServerLogsMaxRows != nil {
		n := *req.ServerLogsMaxRows
		if n < 0 || n > maxServerLogsRows {
			writeErr(w, 400, "server_logs_max_rows must be between 0 and 10000000")
			return
		}
		if err := s.m.pg.SetSetting(settingServerLogsMaxRows, strconv.Itoa(n)); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
	}
	s.getStorageStatus(w, r)
}

type storageCleanupResult struct {
	Action      string `json:"action"`
	DeletedRows int64  `json:"deleted_rows"`
	Deleted     int    `json:"deleted"`
	BeforeBytes int64  `json:"before_bytes"`
	AfterBytes  int64  `json:"after_bytes"`
	Message     string `json:"message,omitempty"`
}

// postStorageCleanup serves POST /api/system/storage/cleanup. Actions:
//   - server_logs: prune server_logs to the saved limits (or all rows with
//     {"all":true}) and compact the table, returning the space immediately.
//   - update_backups: keep the newest {keep} update backups (default 1).
//   - update_tmp: empty the updater's staging directory.
//   - traffic: run the configured traffic retention now.
func (s *Server) postStorageCleanup(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Action string `json:"action"`
		Keep   int    `json:"keep"`
		All    bool   `json:"all"`
	}
	if err := decode(w, r, &req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	root := installRoot()
	res := storageCleanupResult{Action: req.Action}
	// The cleanup is a server-side maintenance job: a browser that navigates
	// away or times out must not abort a long VACUUM or a batched prune.
	actx, acancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer acancel()
	switch req.Action {
	case "server_logs":
		if s.m.pg == nil {
			writeErr(w, 503, "database unavailable")
			return
		}
		stats, _ := s.m.pg.ServerLogStats(actx)
		res.BeforeBytes = stats.SizeBytes
		if req.All {
			if err := s.m.pg.TruncateServerLogs(actx); err != nil {
				writeErr(w, 500, err.Error())
				return
			}
		} else {
			keep, days := serverLogsMaxRows(s.m.pg), serverLogsRetentionDays(s.m.pg)
			var cutoff time.Time
			if days > 0 {
				cutoff = time.Now().AddDate(0, 0, -days)
			}
			if keep <= 0 && cutoff.IsZero() {
				writeErr(w, 400, "server log retention is disabled; use {\"all\":true} to empty it")
				return
			}
			n, err := s.m.pg.PruneServerLogs(actx, keep, cutoff)
			if err != nil {
				writeErr(w, 500, err.Error())
				return
			}
			res.DeletedRows = n
		}
		if err := s.m.pg.CompactServerLogs(actx); err != nil {
			res.Message = "rows deleted but compaction failed: " + err.Error()
		}
		if after, err := s.m.pg.ServerLogStats(actx); err == nil {
			res.AfterBytes = after.SizeBytes
		}
	case "update_backups":
		keep := req.Keep
		if keep < 1 {
			keep = 1
		}
		base := updateBackupsRoot(root)
		before, _ := dirSize(actx, base)
		res.BeforeBytes = before
		if names, err := listUpdateBackupsFrom(base); err == nil {
			if keep > len(names) {
				keep = len(names)
			}
			res.Deleted = len(names) - keep
		}
		if err := rotateUpdateBackups(base, keep); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		res.AfterBytes, _ = dirSize(actx, base)
	case "update_tmp":
		tmp := filepath.Join(root, updateStateDir, "tmp")
		res.BeforeBytes, _ = dirSize(actx, tmp)
		if err := os.RemoveAll(tmp); err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		res.AfterBytes = 0
	case "traffic":
		tr := s.m.Traffic()
		if tr == nil {
			writeErr(w, 404, "traffic disabled")
			return
		}
		days := trafficRetentionDays(s.m.pg)
		if days <= 0 {
			writeErr(w, 400, "traffic retention is disabled (set traffic_retention_days)")
			return
		}
		cutoff := trafficRetentionCutoff(days, time.Now())
		if cutoff > 0 {
			n, err := tr.DeleteOlderThan(cutoff)
			if err != nil {
				writeErr(w, 500, err.Error())
				return
			}
			res.DeletedRows = n
		}
	default:
		writeErr(w, 400, "unknown action")
		return
	}
	ctx, cancel := s.storageContext(r)
	defer cancel()
	writeJSON(w, 200, map[string]any{"result": res, "status": s.storageStatusFor(ctx)})
}

// sweepStorage applies the server_logs retention once: age limit and row cap,
// both optional (0 disables one).
func (s *Server) sweepStorage(now time.Time) {
	if s.m.pg == nil {
		return
	}
	keep, days := serverLogsMaxRows(s.m.pg), serverLogsRetentionDays(s.m.pg)
	if keep <= 0 && days <= 0 {
		return
	}
	var cutoff time.Time
	if days > 0 {
		cutoff = now.AddDate(0, 0, -days)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	n, err := s.m.pg.PruneServerLogs(ctx, keep, cutoff)
	if err != nil {
		slog.Error("[storage] server log sweep failed", "err", err)
		return
	}
	if n > 0 {
		slog.Info("[storage] pruned server logs", "deleted", n, "keep_rows", keep, "retention_days", days)
	}
}

// runStorageMaintenance applies the log retention at startup and hourly, like
// the traffic retention beside it.
func (s *Server) runStorageMaintenance(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}
	s.sweepStorage(time.Now())
	ticker := time.NewTicker(storageSweepInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			s.sweepStorage(now)
		}
	}
}
