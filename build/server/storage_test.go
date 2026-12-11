package server

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDirSize(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "a", "b"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "a", "one.txt"), []byte("12345"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "a", "b", "two.txt"), []byte("123"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := dirSize(context.Background(), root); err != nil || got != 8 {
		t.Fatalf("dirSize = %d, %v; want 8", got, err)
	}
	if got, err := dirSize(context.Background(), filepath.Join(root, "missing")); err != nil || got != 0 {
		t.Fatalf("missing dir = %d, %v; want 0", got, err)
	}
}

func TestSettingIntDefaults(t *testing.T) {
	if got := settingInt(nil, "x", 42, 100); got != 42 {
		t.Fatalf("nil db = %d, want the default 42", got)
	}
	if got := serverLogsRetentionDays(nil); got != defaultServerLogsRetentionDays {
		t.Fatalf("default retention = %d", got)
	}
	if got := serverLogsMaxRows(nil); got != defaultServerLogsMaxRows {
		t.Fatalf("default max rows = %d", got)
	}
}

func TestStorageRESTAPI(t *testing.T) {
	skipWithoutDSN(t)
	dataDir := t.TempDir()
	installDir := t.TempDir()
	t.Setenv("ARTEX_INSTALL_DIR", installDir)

	backups := updateBackupsRoot(installDir)
	for _, name := range []string{"backup_20260101_000000", "backup_20260102_000000"} {
		if err := os.MkdirAll(filepath.Join(backups, name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(backups, name, "payload"), []byte("0123456789"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	tmp := filepath.Join(installDir, updateStateDir, "tmp")
	if err := os.MkdirAll(tmp, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmp, "partial.zip"), []byte("zip"), 0o644); err != nil {
		t.Fatal(err)
	}

	m, err := NewManager(dataDir, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.Close() })
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s := New(ctx, m, t.TempDir(), dataDir, t.TempDir())
	h := s.Handler()
	token, err := signJWT(s.jwtKey)
	if err != nil {
		t.Fatal(err)
	}
	do := func(method, path, body string, auth bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		if auth {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	t.Cleanup(func() {
		m.pg.Exec(`DELETE FROM settings WHERE key IN ($1,$2)`, settingServerLogsRetentionDays, settingServerLogsMaxRows)
	})

	if w := do("GET", "/api/system/storage", "", false); w.Code != 401 {
		t.Fatalf("GET without auth: HTTP %d, want 401", w.Code)
	}
	w := do("GET", "/api/system/storage", "", true)
	if w.Code != 200 {
		t.Fatalf("GET storage: HTTP %d %s", w.Code, w.Body.String())
	}
	var status storageStatus
	if err := json.Unmarshal(w.Body.Bytes(), &status); err != nil {
		t.Fatal(err)
	}
	if status.Disk.TotalBytes == 0 {
		t.Error("disk total_bytes = 0")
	}
	if status.Update.BackupsCount != 2 || status.Update.BackupsBytes < 20 || status.Update.TempBytes != 3 {
		t.Errorf("update breakdown = %+v", status.Update)
	}
	if status.Settings.ServerLogsRetentionDays != defaultServerLogsRetentionDays || status.Settings.ServerLogsMaxRows != defaultServerLogsMaxRows {
		t.Errorf("settings defaults = %+v", status.Settings)
	}

	if w := do("PUT", "/api/system/storage/config", `{"server_logs_retention_days":-1}`, true); w.Code != 400 {
		t.Fatalf("negative retention: HTTP %d, want 400", w.Code)
	}
	if w := do("PUT", "/api/system/storage/config", `{"server_logs_retention_days":1,"server_logs_max_rows":1000}`, true); w.Code != 200 {
		t.Fatalf("save config: HTTP %d %s", w.Code, w.Body.String())
	}
	if got := serverLogsMaxRows(m.pg); got != 1000 {
		t.Fatalf("stored max rows = %d, want 1000", got)
	}

	// A few persisted log rows: the cleanup with all=true empties the table.
	for i := 0; i < 5; i++ {
		if _, err := m.pg.InsertLog("info", "test", "row"); err != nil {
			t.Fatal(err)
		}
	}
	w = do("POST", "/api/system/storage/cleanup", `{"action":"server_logs","all":true}`, true)
	if w.Code != 200 {
		t.Fatalf("cleanup server_logs: HTTP %d %s", w.Code, w.Body.String())
	}
	if st, err := m.pg.ServerLogStats(context.Background()); err != nil || st.Rows != 0 {
		t.Fatalf("server_logs rows after cleanup = %d, %v; want 0", st.Rows, err)
	}

	// With a row limit, the prune keeps exactly that many newest rows.
	for i := 0; i < 7; i++ {
		if _, err := m.pg.InsertLog("info", "test", "row"); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.pg.SetSetting(settingServerLogsMaxRows, "3"); err != nil {
		t.Fatal(err)
	}
	w = do("POST", "/api/system/storage/cleanup", `{"action":"server_logs"}`, true)
	if w.Code != 200 {
		t.Fatalf("cleanup server_logs with limit: HTTP %d %s", w.Code, w.Body.String())
	}
	if st, err := m.pg.ServerLogStats(context.Background()); err != nil || st.Rows != 3 {
		t.Fatalf("server_logs rows after limited prune = %d, %v; want 3", st.Rows, err)
	}

	w = do("POST", "/api/system/storage/cleanup", `{"action":"update_backups","keep":1}`, true)
	if w.Code != 200 {
		t.Fatalf("cleanup update_backups: HTTP %d %s", w.Code, w.Body.String())
	}
	names, err := listUpdateBackupsFrom(backups)
	if err != nil || len(names) != 1 || names[0] != "backup_20260102_000000" {
		t.Fatalf("backups after cleanup = %v, %v", names, err)
	}

	if w := do("POST", "/api/system/storage/cleanup", `{"action":"update_tmp"}`, true); w.Code != 200 {
		t.Fatalf("cleanup update_tmp: HTTP %d %s", w.Code, w.Body.String())
	}
	if _, err := os.Stat(tmp); !os.IsNotExist(err) {
		t.Fatalf("update tmp still exists: %v", err)
	}

	if w := do("POST", "/api/system/storage/cleanup", `{"action":"nope"}`, true); w.Code != 400 {
		t.Fatalf("unknown action: HTTP %d, want 400", w.Code)
	}
}
