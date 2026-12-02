package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
)

// Update engine. Everything is Go: GitHub API client, ZIP handling, SHA-256
// manifest sync, backups/restore and the atomic binary swap. The GUI in Fase 3
// only calls the API that Fase 2 will expose on this manager.

const (
	updateModeRelease = "release"
	updateModeBranch  = "branch"
)

var updateRepoRE = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
var updateBranchRE = regexp.MustCompile(`^[A-Za-z0-9_./-]{1,120}$`)

// The restart command is split into argv and executed without a shell, so shell
// metacharacters can never be interpreted. Tokens are deliberately conservative:
// a plain command such as "systemctl restart artex" is enough for the documented
// use case, and anything requiring quoting or pipelines must be wrapped by the
// operator in their own service unit.
var restartTokenRE = regexp.MustCompile(`^[A-Za-z0-9_./:@-]+$`)

// Test seams. Production values talk to GitHub and to the local toolchain.
var (
	githubAPIBase        = "https://api.github.com"
	updateHTTPClient     = &http.Client{Timeout: 30 * time.Second}
	assertUpdateURL      = assertGitHubURL
	downloadUpdateFile   = defaultDownloadUpdateFile
	runUpdateSmokeTest   = defaultUpdateSmokeTest
	runUpdateSourceBuild = defaultUpdateSourceBuild
	triggerUpdateRestart = defaultUpdateRestart
)

type UpdateConfig struct {
	Repo   string `json:"repo"`
	Branch string `json:"branch"`
	Mode   string `json:"mode"`
	Token  string `json:"token,omitempty"`
}

type UpdateJob struct {
	State      string   `json:"state"`
	Step       string   `json:"step"`
	Logs       []string `json:"logs"`
	Error      string   `json:"error,omitempty"`
	StartedAt  string   `json:"started_at,omitempty"`
	FinishedAt string   `json:"finished_at,omitempty"`
}

type UpdateStatus struct {
	Config          UpdateConfig       `json:"config"`
	TokenConfigured bool               `json:"token_configured"`
	CurrentVersion  string             `json:"current_version"`
	LatestVersion   string             `json:"latest_version"`
	UpdateAvailable bool               `json:"update_available"`
	ReleaseNotes    string             `json:"release_notes"`
	PublishedAt     string             `json:"published_at"`
	Asset           string             `json:"asset"`
	AssetURL        string             `json:"asset_url"`
	ChecksumURL     string             `json:"checksum_url"`
	Job             UpdateJob          `json:"job"`
	Backups         []updateBackupInfo `json:"backups"`
	RestartRequired bool               `json:"restart_required"`
}

type githubReleaseAsset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
	Size               int64  `json:"size"`
}

type githubRelease struct {
	TagName     string               `json:"tag_name"`
	Body        string               `json:"body"`
	PublishedAt string               `json:"published_at"`
	Assets      []githubReleaseAsset `json:"assets"`
	ZipballURL  string               `json:"zipball_url"`
}

type githubTag struct {
	Name string `json:"name"`
}

type githubBranch struct {
	Name   string `json:"name"`
	Commit struct {
		SHA     string `json:"sha"`
		Message string `json:"message"`
	} `json:"commit"`
}

// UpdateManager owns the config, the last check and the in-flight job.
type UpdateManager struct {
	mu     sync.Mutex
	root   string
	status UpdateStatus
}

func NewUpdateManager(root string) *UpdateManager {
	abs, err := filepath.Abs(root)
	if err != nil {
		abs = root
	}
	m := &UpdateManager{root: abs}
	m.status.Config = UpdateConfig{Mode: updateModeRelease, Branch: "main"}
	m.status.Job = UpdateJob{State: "idle", Logs: []string{}}
	m.status.Backups = []updateBackupInfo{}
	return m
}

func normalizeUpdateConfig(in UpdateConfig) (UpdateConfig, error) {
	out := UpdateConfig{
		Repo: strings.TrimSpace(in.Repo), Branch: strings.TrimSpace(in.Branch),
		Mode: strings.ToLower(strings.TrimSpace(in.Mode)), Token: strings.TrimSpace(in.Token),
	}
	if out.Repo != "" && !updateRepoRE.MatchString(out.Repo) {
		return out, errors.New("repository must be owner/repo")
	}
	if out.Branch == "" {
		out.Branch = "main"
	}
	if !updateBranchRE.MatchString(out.Branch) || strings.Contains(out.Branch, "..") {
		return out, errors.New("invalid branch name")
	}
	if out.Mode == "" {
		out.Mode = updateModeRelease
	}
	if out.Mode != updateModeRelease && out.Mode != updateModeBranch {
		return out, errors.New("mode must be release or branch")
	}
	return out, nil
}

// SetConfig stores a normalized configuration. The token is never echoed by
// Status(); Fase 2 will persist it encrypted and report only a boolean.
func (m *UpdateManager) SetConfig(in UpdateConfig) error {
	cfg, err := normalizeUpdateConfig(in)
	if err != nil {
		return err
	}
	m.mu.Lock()
	m.status.Config = cfg
	m.status.LatestVersion = ""
	m.status.UpdateAvailable = false
	m.status.ReleaseNotes = ""
	m.status.Asset = ""
	m.mu.Unlock()
	return nil
}

func (m *UpdateManager) Config() UpdateConfig {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.status.Config
}

func (m *UpdateManager) log(step string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	j := &m.status.Job
	j.Step = step
	if len(j.Logs) > 400 {
		j.Logs = append([]string{}, j.Logs[len(j.Logs)-200:]...)
	}
	j.Logs = append(j.Logs, step)
}

func (m *UpdateManager) beginJob() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.status.Job = UpdateJob{
		State: "running", Step: "starting", Logs: []string{"update started"},
		StartedAt: time.Now().UTC().Format(time.RFC3339),
	}
	m.status.RestartRequired = false
}

func (m *UpdateManager) finishJob(err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	j := &m.status.Job
	j.FinishedAt = time.Now().UTC().Format(time.RFC3339)
	if err != nil {
		j.State = "failed"
		j.Error = err.Error()
		j.Logs = append(j.Logs, "FAILED: "+err.Error())
	} else {
		j.State = "completed"
		j.Error = ""
		j.Logs = append(j.Logs, "update completed; restart required")
	}
}

func (m *UpdateManager) Status() UpdateStatus {
	m.mu.Lock()
	out := m.status
	out.Job.Logs = append([]string{}, out.Job.Logs...)
	m.mu.Unlock()
	backups, err := listUpdateBackups(m.root)
	if err == nil {
		out.Backups = backups
	}
	if out.CurrentVersion == "" {
		out.CurrentVersion = m.currentVersion()
	}
	return out
}

func (m *UpdateManager) currentVersion() string {
	data, err := os.ReadFile(filepath.Join(m.root, updateVersionFile))
	if err == nil && strings.TrimSpace(string(data)) != "" {
		return strings.TrimSpace(string(data))
	}
	return BuildVersion
}

func assertGitHubURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" {
		return errors.New("only HTTPS GitHub URLs are allowed")
	}
	switch strings.ToLower(u.Hostname()) {
	case "api.github.com", "github.com", "codeload.github.com",
		"objects.githubusercontent.com", "release-assets.githubusercontent.com":
		return nil
	default:
		return fmt.Errorf("download host %q is not a GitHub host", u.Hostname())
	}
}

// updateAPIPath builds a GitHub REST path. The repository is "owner/repo": the
// slash between the two segments must stay a literal path separator. Using
// url.PathEscape on the whole value turns it into "owner%2Frepo", which GitHub
// answers with 404 (both /releases/latest and the /tags fallback silently
// fail). The repo is validated by updateRepoRE, so each segment is safe to
// escape on its own.
func updateAPIPath(cfg UpdateConfig, suffix string) string {
	owner, name, ok := strings.Cut(cfg.Repo, "/")
	if !ok || owner == "" || name == "" {
		return "/repos/" + url.PathEscape(cfg.Repo) + suffix
	}
	return "/repos/" + url.PathEscape(owner) + "/" + url.PathEscape(name) + suffix
}

func githubJSON(ctx context.Context, cfg UpdateConfig, path string, out any) error {
	if err := assertUpdateURL(githubAPIBase + path); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, githubAPIBase+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "artex-updater")
	if cfg.Token != "" {
		req.Header.Set("Authorization", "Bearer "+cfg.Token)
	}
	resp, err := updateHTTPClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return os.ErrNotExist
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("GitHub API: %s", resp.Status)
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// Check refreshes the available version. A 404 from releases/latest falls
// back to the latest tag, exactly as the operator's CMS updater does.
func (m *UpdateManager) Check(ctx context.Context) error {
	cfg := m.Config()
	if cfg.Repo == "" {
		return errors.New("GitHub repository is not configured")
	}
	m.log("checking GitHub for updates")
	switch cfg.Mode {
	case updateModeBranch:
		var branch githubBranch
		path := updateAPIPath(cfg, "/branches/"+url.PathEscape(cfg.Branch))
		if err := githubJSON(ctx, cfg, path, &branch); err != nil {
			return err
		}
		sha := branch.Commit.SHA
		if sha == "" {
			return errors.New("GitHub branch has no commit sha")
		}
		short := sha
		if len(short) > 7 {
			short = short[:7]
		}
		current := m.currentVersion()
		m.mu.Lock()
		m.status.LatestVersion = short
		m.status.ReleaseNotes = branch.Commit.Message
		m.status.PublishedAt = ""
		m.status.Asset = cfg.Branch
		m.status.UpdateAvailable = !strings.HasPrefix(current, short)
		m.mu.Unlock()
	case updateModeRelease:
		rel, err := m.latestRelease(ctx, cfg)
		if err != nil {
			return err
		}
		asset := selectReleaseAsset(rel)
		current := m.currentVersion()
		m.mu.Lock()
		m.status.LatestVersion = rel.TagName
		m.status.ReleaseNotes = rel.Body
		m.status.PublishedAt = rel.PublishedAt
		m.status.Asset = asset.Name
		m.status.AssetURL = asset.BrowserDownloadURL
		m.status.ChecksumURL = ""
		for _, candidate := range rel.Assets {
			// Releases ship either "SHA256SUMS" or a versioned name such as
			// "SHA256SUMS-0.0.5-BT". Both are valid checksum manifests.
			if strings.HasPrefix(strings.ToUpper(strings.TrimSpace(candidate.Name)), "SHA256SUMS") {
				m.status.ChecksumURL = candidate.BrowserDownloadURL
				break
			}
		}
		m.status.UpdateAvailable = versionLess(current, rel.TagName) || strings.HasPrefix(current, "dev")
		m.mu.Unlock()
	default:
		return errors.New("unknown update mode")
	}
	return nil
}

func (m *UpdateManager) latestRelease(ctx context.Context, cfg UpdateConfig) (*githubRelease, error) {
	var rel githubRelease
	err := githubJSON(ctx, cfg, updateAPIPath(cfg, "/releases/latest"), &rel)
	if err == nil {
		return &rel, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	var tags []githubTag
	if err := githubJSON(ctx, cfg, updateAPIPath(cfg, "/tags?per_page=1"), &tags); err != nil {
		return nil, err
	}
	if len(tags) == 0 || tags[0].Name == "" {
		return nil, errors.New("repository has no releases or tags")
	}
	tag := tags[0].Name
	rel = githubRelease{TagName: tag, ZipballURL: githubAPIBase + updateAPIPath(cfg, "/zipball/"+url.PathEscape(tag))}
	_ = githubJSON(ctx, cfg, updateAPIPath(cfg, "/releases/tags/"+url.PathEscape(tag)), &rel)
	if rel.TagName == "" {
		rel.TagName = tag
	}
	return &rel, nil
}

func selectReleaseAsset(rel *githubRelease) githubReleaseAsset {
	goos, goarch := runtime.GOOS, runtime.GOARCH
	var fallback githubReleaseAsset
	for _, a := range rel.Assets {
		name := strings.ToLower(a.Name)
		if !strings.HasSuffix(name, ".zip") {
			continue
		}
		if fallback.Name == "" {
			fallback = a
		}
		if strings.Contains(name, "artex-") && strings.Contains(name, goos) && strings.Contains(name, goarch) {
			return a
		}
	}
	return fallback
}

func defaultDownloadUpdateFile(ctx context.Context, rawURL, dest, token string) error {
	if err := assertUpdateURL(rawURL); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "artex-updater")
	if token != "" && strings.Contains(rawURL, "github.com") {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := updateHTTPClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download: %s", resp.Status)
	}
	f, err := os.Create(dest)
	if err != nil {
		return err
	}
	n, err := io.Copy(f, io.LimitReader(resp.Body, maxReleaseZipBytes+1))
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if n > maxReleaseZipBytes {
		return fmt.Errorf("download exceeds %d bytes", maxReleaseZipBytes)
	}
	if n == 0 {
		return errors.New("empty download")
	}
	if strings.HasSuffix(strings.ToLower(rawURL), ".zip") && n < 1024 {
		return errors.New("download is too small to be a release archive")
	}
	return nil
}

// ensureExecutable makes a freshly extracted file runnable on unix. Zip entries
// carry no reliable unix mode: extractReleaseZip writes files as 0644, so a
// binary or shell script would fail with "permission denied" at fork/exec time.
// Only add the execute bits; never remove read/write bits (an operator may have
// tightened them). Windows has no exec-bit semantics, so it is a no-op there.
func ensureExecutable(path string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	fi, err := os.Stat(path)
	if err != nil {
		return err
	}
	if fi.Mode()&0o111 != 0 {
		return nil
	}
	return os.Chmod(path, fi.Mode().Perm()|0o755)
}

func defaultUpdateSmokeTest(path string) error {
	if err := ensureExecutable(path); err != nil {
		return fmt.Errorf("new binary smoke test failed: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, path, "-h").CombinedOutput()
	if err != nil {
		return fmt.Errorf("new binary smoke test failed: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// parseRestartCommand validates ARTEX_UPDATE_RESTART_CMD before it is executed.
// An empty value disables the operator's own restart command (the server then
// restarts itself, see restartProcess). The command is tokenized on whitespace
// only: no shell, no quoting, no pipes, no substitution.
func parseRestartCommand(raw string) ([]string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	if strings.ContainsAny(raw, "\n\r") {
		return nil, errors.New("ARTEX_UPDATE_RESTART_CMD must be a single line")
	}
	argv := strings.Fields(raw)
	if len(argv) == 0 {
		return nil, nil
	}
	if len(argv) > 16 {
		return nil, errors.New("ARTEX_UPDATE_RESTART_CMD has too many arguments (max 16)")
	}
	for _, token := range argv {
		if len(token) > 256 || !restartTokenRE.MatchString(token) {
			return nil, fmt.Errorf("invalid token in ARTEX_UPDATE_RESTART_CMD: %q", token)
		}
	}
	return argv, nil
}

// Seams so a test can observe the restart decision without replacing the test
// process. The delays are variables only for that reason.
var (
	restartProcess     = defaultRestartProcess
	updateRestartDelay = time.Second
	updateRestartGrace = 3 * time.Second
)

// defaultUpdateRestart activates the binary the installer just wrote.
//
// ARTEX_UPDATE_RESTART_CMD (the bootstrap script sets "systemctl restart artex")
// is run first, in a goroutine after a short delay so the HTTP handler can answer.
// It is not the only path: an operator who never configured it, a run under
// start.sh with no systemd, or a restart command that exits without replacing the
// process would otherwise leave the old binary serving and the GUI waiting on
// "Restart required" forever. Whatever happens with the command, the server then
// replaces itself with the new binary (restartProcess), which keeps the same PID
// and needs no supervisor.
func defaultUpdateRestart() error {
	argv, err := parseRestartCommand(os.Getenv("ARTEX_UPDATE_RESTART_CMD"))
	if err != nil {
		return err
	}
	go func() {
		time.Sleep(updateRestartDelay)
		if len(argv) > 0 {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
			runErr := cmd.Run()
			cancel()
			if runErr != nil {
				log.Printf("[update] restart command failed: %v", runErr)
			} else {
				// A supervisor restart stops this process; give it that moment
				// before taking over. If this process survives, the command did
				// not replace it and the fallback below does.
				time.Sleep(updateRestartGrace)
			}
		}
		if err := restartProcess(); err != nil {
			log.Printf("[update] automatic restart failed: %v; restart the artex service to activate the new binary", err)
		}
	}()
	return nil
}

func defaultUpdateSourceBuild(srcRoot, out string, _ UpdateConfig) error {
	abs, err := filepath.Abs(out)
	if err != nil {
		return err
	}
	cmd := exec.Command("bash", "build.sh")
	cmd.Dir = srcRoot
	cmd.Env = append(os.Environ(), "ARTEX_OUTPUT="+abs, "ARTEX_COMPRESS=0")
	data, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("source build failed: %v: %s", err, strings.TrimSpace(string(data)))
	}
	return nil
}

// Install performs a checked update. It never swaps the binary before the new
// one has passed the smoke test, and it always takes a backup first.
func (m *UpdateManager) Install(ctx context.Context, force bool) error {
	cfg := m.Config()
	if cfg.Repo == "" {
		return errors.New("GitHub repository is not configured")
	}
	m.beginJob()
	var err error
	defer func() { m.finishJob(err) }()

	status := m.Status()
	if status.LatestVersion == "" || !status.UpdateAvailable {
		if checkErr := m.Check(ctx); checkErr != nil {
			err = checkErr
			return err
		}
		status = m.Status()
		if !force && !status.UpdateAvailable {
			err = errors.New("already up to date")
			return err
		}
	}
	version := status.LatestVersion
	m.log("backing up current installation")
	if _, err = backupUpdate(m.root, time.Now()); err != nil {
		return err
	}
	tmpRoot := filepath.Join(m.root, updateStateDir, "tmp", fmt.Sprintf("update-%d", time.Now().UnixNano()))
	if err = os.MkdirAll(tmpRoot, 0o750); err != nil {
		return err
	}
	defer os.RemoveAll(tmpRoot)

	var releaseRoot string
	if cfg.Mode == updateModeRelease {
		releaseRoot, err = m.installRelease(ctx, cfg, status, tmpRoot, version)
	} else {
		releaseRoot, err = m.installBranch(ctx, cfg, tmpRoot, version)
	}
	if err != nil {
		return err
	}
	m.log("verifying managed files")
	oldManifest, err := loadUpdateManifest(m.root)
	if err != nil {
		return err
	}
	nextManifest, err := buildUpdateManifest(releaseRoot, version, time.Now())
	if err != nil {
		return err
	}
	syncResult, err := syncUpdateTree(releaseRoot, m.root, oldManifest, nextManifest)
	if err != nil {
		return err
	}
	m.log(fmt.Sprintf("files: %d copied, %d unchanged, %d removed", syncResult.Copied, syncResult.Skipped, syncResult.Deleted))
	newBinary, err := findReleaseBinary(releaseRoot)
	if err != nil {
		return err
	}
	m.log("smoke testing the new binary")
	if err = runUpdateSmokeTest(newBinary); err != nil {
		return err
	}
	m.log("swapping binary atomically")
	data, err := os.ReadFile(newBinary)
	if err != nil {
		return err
	}
	binPath := filepath.Join(m.root, currentBinaryName())
	if err = writeFileAtomic(binPath, data, 0o755); err != nil {
		return err
	}
	if err = writeFileAtomic(filepath.Join(m.root, updateVersionFile), []byte(version+"\n"), 0o644); err != nil {
		return err
	}
	if err = saveUpdateManifest(m.root, nextManifest); err != nil {
		return err
	}
	m.mu.Lock()
	m.status.CurrentVersion = version
	m.status.RestartRequired = true
	m.mu.Unlock()
	m.log("binary replaced; restart the artex service to activate it")
	if restartErr := triggerUpdateRestart(); restartErr != nil {
		m.log("restart trigger failed: " + restartErr.Error())
	}
	return nil
}

func (m *UpdateManager) installRelease(ctx context.Context, cfg UpdateConfig, status UpdateStatus, tmpRoot, version string) (string, error) {
	asset := status.Asset
	if asset == "" || status.AssetURL == "" {
		return "", errors.New("release has no downloadable asset")
	}
	// URLs come from the GitHub release response, never from a model or a path.
	zipPath := filepath.Join(tmpRoot, "release.zip")
	m.log("downloading " + asset)
	if err := downloadUpdateFile(ctx, status.AssetURL, zipPath, cfg.Token); err != nil {
		return "", err
	}
	sumsPath := filepath.Join(tmpRoot, "SHA256SUMS")
	if status.ChecksumURL != "" {
		if err := downloadUpdateFile(ctx, status.ChecksumURL, sumsPath, cfg.Token); err != nil {
			return "", err
		}
	}
	if err := verifyReleaseChecksum(sumsPath, asset, zipPath); err != nil {
		return "", err
	}
	m.log("extracting release archive")
	extractRoot := filepath.Join(tmpRoot, "extracted")
	if err := os.MkdirAll(extractRoot, 0o750); err != nil {
		return "", err
	}
	if err := extractReleaseZip(zipPath, extractRoot); err != nil {
		return "", err
	}
	return findReleaseRoot(extractRoot)
}

func (m *UpdateManager) installBranch(ctx context.Context, cfg UpdateConfig, tmpRoot, _ string) (string, error) {
	zipURL := githubAPIBase + updateAPIPath(cfg, "/zipball/"+url.PathEscape(cfg.Branch))
	zipPath := filepath.Join(tmpRoot, "source.zip")
	m.log("downloading branch source")
	if err := downloadUpdateFile(ctx, zipURL, zipPath, cfg.Token); err != nil {
		return "", err
	}
	extractRoot := filepath.Join(tmpRoot, "source")
	if err := os.MkdirAll(extractRoot, 0o750); err != nil {
		return "", err
	}
	if err := extractReleaseZip(zipPath, extractRoot); err != nil {
		return "", err
	}
	root, err := findReleaseRoot(extractRoot)
	if err != nil {
		return "", err
	}
	m.log("compiling the branch locally")
	out := filepath.Join(tmpRoot, "artex.new")
	if err := runUpdateSourceBuild(root, out, cfg); err != nil {
		return "", err
	}
	data, err := os.ReadFile(out)
	if err != nil {
		return "", err
	}
	if err := writeFileAtomic(filepath.Join(root, currentBinaryName()), data, 0o755); err != nil {
		return "", err
	}
	return root, nil
}

func findReleaseBinary(root string) (string, error) {
	candidates := []string{
		filepath.Join(root, currentBinaryName()),
		filepath.Join(root, "dist", "artex-"+runtime.GOOS+"-"+runtime.GOARCH, currentBinaryName()),
	}
	entries, err := os.ReadDir(filepath.Join(root, "dist"))
	if err == nil {
		for _, e := range entries {
			if e.IsDir() && strings.Contains(e.Name(), runtime.GOOS) && strings.Contains(e.Name(), runtime.GOARCH) {
				candidates = append(candidates, filepath.Join(root, "dist", e.Name(), currentBinaryName()))
			}
		}
	}
	for _, c := range candidates {
		if fi, err := os.Stat(c); err == nil && fi.Mode().IsRegular() && fi.Size() > 0 {
			return c, nil
		}
	}
	return "", errors.New("release archive has no artex binary for this platform")
}

// Restore recovers one of the last maxUpdateBackups snapshots.
func (m *UpdateManager) Restore(_ context.Context, name string) error {
	m.beginJob()
	var err error
	defer func() { m.finishJob(err) }()
	m.log("preparing pre-restore backup")
	if err = restoreUpdateBackup(m.root, name, time.Now()); err != nil {
		return err
	}
	m.mu.Lock()
	m.status.CurrentVersion = m.currentVersion()
	m.status.RestartRequired = true
	m.mu.Unlock()
	m.log("restored " + name + "; restart the artex service")
	if restartErr := triggerUpdateRestart(); restartErr != nil {
		m.log("restart trigger failed: " + restartErr.Error())
	}
	return nil
}
