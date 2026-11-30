package server

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/Autumn-27/artex/db"
)

// REST layer for the Go update engine. Settings live in PostgreSQL; the GitHub
// token is stored encrypted by db/secrets.go and is never echoed to the GUI.

const (
	settingUpdateRepo   = "update_repo"
	settingUpdateBranch = "update_branch"
	settingUpdateMode   = "update_mode"
	settingUpdateToken  = "update_github_token"

	maxUpdateRequestBytes = 16 << 10
	updateDefaultRepo     = "alex-milla/ARTEX-BT"
)

var gitRemoteURLRE = regexp.MustCompile(`(?:https?://github\.com/|git@github\.com:)([A-Za-z0-9_.-]+)/([A-Za-z0-9_.-]+?)(?:\.git)?/?$`)

// installRoot is the directory holding the executable and config.json, not the
// data directory. ARTEX_INSTALL_DIR overrides it for development and tests.
func installRoot() string {
	if v := strings.TrimSpace(os.Getenv("ARTEX_INSTALL_DIR")); v != "" {
		if abs, err := filepath.Abs(v); err == nil {
			return filepath.Clean(abs)
		}
		return filepath.Clean(v)
	}
	exe, err := os.Executable()
	if err != nil {
		cwd, _ := os.Getwd()
		return cwd
	}
	real, err := filepath.EvalSymlinks(exe)
	if err == nil {
		exe = real
	}
	return filepath.Dir(exe)
}

// detectGitHubRepoFromGit reads the origin URL of a checkout without shelling
// out to git. Both HTTPS and SSH remotes are accepted.
func detectGitHubRepoFromGit(root string) string {
	data, err := os.ReadFile(filepath.Join(root, ".git", "config"))
	if err != nil {
		return ""
	}
	section := ""
	for _, raw := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section = strings.ToLower(line)
			continue
		}
		if section != `[remote "origin"]` {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok || strings.TrimSpace(key) != "url" {
			continue
		}
		m := gitRemoteURLRE.FindStringSubmatch(strings.TrimSpace(value))
		if m != nil {
			return m[1] + "/" + m[2]
		}
	}
	return ""
}

func loadUpdateConfigFromDB(pg *db.DB) UpdateConfig {
	cfg := UpdateConfig{Mode: updateModeRelease, Branch: "main"}
	if pg != nil {
		if v, ok, err := pg.GetSetting(settingUpdateRepo); err == nil && ok {
			cfg.Repo = v
		}
		if v, ok, err := pg.GetSetting(settingUpdateBranch); err == nil && ok {
			cfg.Branch = v
		}
		if v, ok, err := pg.GetSetting(settingUpdateMode); err == nil && ok {
			cfg.Mode = v
		}
		if v, ok, err := pg.GetSetting(settingUpdateToken); err == nil && ok {
			cfg.Token = v
		}
	}
	if cfg.Repo == "" {
		cfg.Repo = detectGitHubRepoFromGit(installRoot())
	}
	if cfg.Repo == "" {
		cfg.Repo = updateDefaultRepo
	}
	if v := strings.TrimSpace(os.Getenv("ARTEX_UPDATE_REPO")); v != "" {
		cfg.Repo = v
	}
	if v := strings.TrimSpace(os.Getenv("ARTEX_UPDATE_BRANCH")); v != "" {
		cfg.Branch = v
	}
	normalized, err := normalizeUpdateConfig(cfg)
	if err != nil {
		return UpdateConfig{Mode: updateModeRelease, Branch: "main"}
	}
	return normalized
}

func (s *Server) updateTokenConfigured() bool {
	if s.m.pg == nil {
		return false
	}
	v, ok, err := s.m.pg.GetSetting(settingUpdateToken)
	return err == nil && ok && strings.TrimSpace(v) != ""
}

func maskedUpdateStatus(st UpdateStatus, tokenConfigured bool) UpdateStatus {
	st.Config.Token = ""
	st.TokenConfigured = tokenConfigured
	return st
}

// persistUpdateConfig writes the non-secret fields; a nil token pointer keeps
// the stored token, an explicit empty string clears it.
func (s *Server) persistUpdateConfig(cfg UpdateConfig, token *string) error {
	if s.m.pg == nil {
		return errors.New("database unavailable")
	}
	values := map[string]string{
		settingUpdateRepo:   cfg.Repo,
		settingUpdateBranch: cfg.Branch,
		settingUpdateMode:   cfg.Mode,
	}
	for key, value := range values {
		if err := s.m.pg.SetSetting(key, value); err != nil {
			return fmt.Errorf("save %s: %w", key, err)
		}
	}
	if token != nil {
		if err := s.m.pg.SetSetting(settingUpdateToken, *token); err != nil {
			return fmt.Errorf("save GitHub token: %w", err)
		}
	}
	return nil
}

func decodeUpdateRequest(w http.ResponseWriter, r *http.Request, value any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxUpdateRequestBytes)
	if err := decode(w, r, value); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return false
	}
	return true
}

// GET /api/system/update/status
//
// The CMS reference this was ported from (md/sistema-actualizaciones-github.md,
// §5 and §8) checks GitHub on every page load/refresh. Do the same here: a
// status request with no cached result (or an explicit ?refresh=1, used by the
// GUI Refresh button) performs Check before answering, so the UI never shows
// a stale "No updates available" after a new release is published.
func (s *Server) updateStatus(w http.ResponseWriter, r *http.Request) {
	status := s.updates.Status()
	force := r.URL.Query().Get("refresh") == "1"
	if force || status.LatestVersion == "" {
		if err := s.updates.Check(r.Context()); err != nil {
			// A transient GitHub/network error must not break the page: report
			// the cached status and let the GUI show the check error on demand.
			_ = err
		}
	}
	writeJSON(w, http.StatusOK, maskedUpdateStatus(s.updates.Status(), s.updateTokenConfigured()))
}

// PUT /api/system/update/config
func (s *Server) updateConfig(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Repo   *string `json:"repo"`
		Branch *string `json:"branch"`
		Mode   *string `json:"mode"`
		Token  *string `json:"token"`
	}
	if !decodeUpdateRequest(w, r, &req) {
		return
	}
	cfg := s.updates.Config()
	if req.Repo != nil {
		cfg.Repo = *req.Repo
	}
	if req.Branch != nil {
		cfg.Branch = *req.Branch
	}
	if req.Mode != nil {
		cfg.Mode = *req.Mode
	}
	if err := s.updates.SetConfig(cfg); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.persistUpdateConfig(s.updates.Config(), req.Token); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	updates.reset() // a different repo must not wait 24 h for the next check
	writeJSON(w, http.StatusOK, maskedUpdateStatus(s.updates.Status(), s.updateTokenConfigured()))
}

// POST /api/system/update/check
func (s *Server) updateCheck(w http.ResponseWriter, r *http.Request) {
	if err := s.updates.Check(r.Context()); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, maskedUpdateStatus(s.updates.Status(), s.updateTokenConfigured()))
}

// POST /api/system/update/install
func (s *Server) updateInstall(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Force bool `json:"force"`
	}
	if !decodeUpdateRequest(w, r, &req) {
		return
	}
	if s.updates.Status().Job.State == "running" {
		writeErr(w, http.StatusConflict, "an update is already running")
		return
	}
	if err := s.updates.Install(r.Context(), req.Force); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, maskedUpdateStatus(s.updates.Status(), s.updateTokenConfigured()))
}

// POST /api/system/update/restore
func (s *Server) updateRestore(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	if !decodeUpdateRequest(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.Name) == "" {
		writeErr(w, http.StatusBadRequest, "backup name is required")
		return
	}
	if s.updates.Status().Job.State == "running" {
		writeErr(w, http.StatusConflict, "an update is already running")
		return
	}
	if err := s.updates.Restore(r.Context(), req.Name); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, maskedUpdateStatus(s.updates.Status(), s.updateTokenConfigured()))
}
