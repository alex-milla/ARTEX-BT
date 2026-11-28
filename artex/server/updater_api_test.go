package server

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/agent"
)

func TestDetectGitHubRepoFromGit(t *testing.T) {
	root := t.TempDir()
	configDir := filepath.Join(root, ".git")
	if err := os.MkdirAll(configDir, 0o755); err != nil {
		t.Fatal(err)
	}
	content := `[core]
	repositoryformatversion = 0
[remote "origin"]
	url = https://github.com/alex-milla/ARTEX.git
	fetch = +refs/heads/*:refs/remotes/origin/*
`
	if err := os.WriteFile(filepath.Join(configDir, "config"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := detectGitHubRepoFromGit(root); got != "alex-milla/ARTEX" {
		t.Fatalf("detected repo = %q", got)
	}
	content = strings.Replace(content, "https://github.com/alex-milla/ARTEX.git", "git@github.com:other/My-Repo.git", 1)
	if err := os.WriteFile(filepath.Join(configDir, "config"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := detectGitHubRepoFromGit(root); got != "other/My-Repo" {
		t.Fatalf("ssh repo = %q", got)
	}
}

func TestUpdateRESTAPI(t *testing.T) {
	skipWithoutDSN(t)
	dataDir := t.TempDir()
	installDir := t.TempDir()
	t.Setenv("ARTEX_INSTALL_DIR", installDir)
	t.Setenv("ARTEX_UPDATE_REPO", "")
	t.Setenv("ARTEX_UPDATE_BRANCH", "")
	writeTestFile(t, filepath.Join(installDir, currentBinaryName()), "old binary")

	oldProvider := updateRepoProvider
	t.Cleanup(func() { updateRepoProvider = oldProvider })
	m, err := NewManager(dataDir, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.Close() })
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s := New(ctx, m, t.TempDir(), dataDir, t.TempDir())
	t.Cleanup(func() { agent.SetToolResolve(nil) })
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
	statusOf := func(rec *httptest.ResponseRecorder) UpdateStatus {
		var st UpdateStatus
		if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
			t.Fatalf("decode %s: %v", rec.Body.String(), err)
		}
		return st
	}

	if rec := do(http.MethodGet, "/api/system/update/status", "", false); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d", rec.Code)
	}

	bad := do(http.MethodPut, "/api/system/update/config", `{"repo":"not-a-repo"}`, true)
	if bad.Code != http.StatusBadRequest {
		t.Fatalf("invalid repo = %d: %s", bad.Code, bad.Body.String())
	}

	cfgBody := `{"repo":"alex-milla/ARTEX","branch":"main","mode":"release","token":"ghp_secret"}`
	rec := do(http.MethodPut, "/api/system/update/config", cfgBody, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("config = %d: %s", rec.Code, rec.Body.String())
	}
	st := statusOf(rec)
	if st.Config.Repo != "alex-milla/ARTEX" || st.Config.Token != "" || !st.TokenConfigured {
		t.Fatalf("config status = %+v", st)
	}
	stored, ok, err := m.PG().GetSetting(settingUpdateToken)
	if err != nil || !ok || stored != "ghp_secret" {
		t.Fatalf("token stored = %q, %v, %v", stored, ok, err)
	}
	var raw string
	if err := m.PG().QueryRow(`SELECT value FROM settings WHERE key=$1`, settingUpdateToken).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(raw, "enc:v1:") {
		t.Fatalf("token is not encrypted at rest: %q", raw)
	}

	// Clearing the token must not clear repo/branch/mode.
	rec = do(http.MethodPut, "/api/system/update/config", `{"token":""}`, true)
	if rec.Code != http.StatusOK || statusOf(rec).TokenConfigured {
		t.Fatalf("clear token = %d: %s", rec.Code, rec.Body.String())
	}
	if st := statusOf(do(http.MethodGet, "/api/system/update/status", "", true)); st.Config.Repo != "alex-milla/ARTEX" {
		t.Fatalf("repo lost after token clear: %+v", st)
	}

	// Serve a fake release and install through HTTP.
	padding := make([]byte, 4096)
	if _, err := rand.Read(padding); err != nil {
		t.Fatal(err)
	}
	zipPath := makeTestZip(t, map[string]string{
		"VERSION":           "4.0.0\n",
		"skills/a/SKILL.md": "new skill\n",
		currentBinaryName(): "brand new binary",
		"README.md":         string(padding),
	})
	zipBytes, err := os.ReadFile(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/alex-milla/ARTEX/releases/latest":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "v4.0.0",
				"assets": []map[string]any{{
					"name": "artex-4.0.0-linux-amd64.zip", "browser_download_url": srv.URL + "/asset.zip",
				}},
			})
		case "/asset.zip":
			_, _ = w.Write(zipBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	withUpdaterTestServer(t, srv)

	checked := do(http.MethodPost, "/api/system/update/check", "", true)
	if checked.Code != http.StatusOK || statusOf(checked).LatestVersion != "v4.0.0" {
		t.Fatalf("check = %d: %s", checked.Code, checked.Body.String())
	}
	installed := do(http.MethodPost, "/api/system/update/install", `{}`, true)
	if installed.Code != http.StatusOK {
		t.Fatalf("install = %d: %s", installed.Code, installed.Body.String())
	}
	st = statusOf(installed)
	if st.Job.State != "completed" || len(st.Backups) != 1 {
		t.Fatalf("install status = %+v", st)
	}
	data, err := os.ReadFile(filepath.Join(installDir, currentBinaryName()))
	if err != nil || string(data) != "brand new binary" {
		t.Fatalf("binary after HTTP install = %q, %v", data, err)
	}

	restored := do(http.MethodPost, "/api/system/update/restore", fmt.Sprintf(`{"name":%q}`, st.Backups[0].Name), true)
	if restored.Code != http.StatusOK {
		t.Fatalf("restore = %d: %s", restored.Code, restored.Body.String())
	}
	data, err = os.ReadFile(filepath.Join(installDir, currentBinaryName()))
	if err != nil || string(data) != "old binary" {
		t.Fatalf("binary after HTTP restore = %q, %v", data, err)
	}

	if badName := do(http.MethodPost, "/api/system/update/restore", `{"name":"../escape"}`, true); badName.Code != http.StatusBadRequest {
		t.Fatalf("invalid restore name = %d", badName.Code)
	}
}
