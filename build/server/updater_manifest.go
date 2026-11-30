package server

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Update manifest and backup engine, written in Go (no external runtime, no
// shell helpers). It follows the same discipline as the operator's PHP CMS
// updater: a SHA-256 manifest decides which managed files change, user state
// is never touched, and every install is preceded by a restorable backup.
//
// ARTEX differences from that CMS: the application is one compiled binary, so
// the binary is swapped atomically after a smoke test, and "managed files" are
// the versioned skills tree plus VERSION. config.json, keys/, data/, the
// database and any user-created skills are deliberately outside the manifest.

const (
	updateManifestName = ".update_manifest.json"
	updateStateDir     = ".update"
	updateBackupsDir   = "backups"
	updateVersionFile  = "VERSION"
	maxUpdateBackups   = 15
	maxReleaseZipBytes = 512 << 20 // 512 MiB compressed input
	maxReleaseFileSize = 128 << 20 // 128 MiB per extracted file
	maxReleaseTotal    = 768 << 20 // 768 MiB extracted total
)

var updateBackupNameRE = regexp.MustCompile(`^backup_[0-9]{8}_[0-9]{6}$`)

// UpdateManifest is the installed snapshot of the release-managed files.
type UpdateManifest struct {
	Version     string            `json:"version"`
	GeneratedAt string            `json:"generated_at"`
	Files       map[string]string `json:"files"`
}

type updateSyncResult struct {
	Copied  int `json:"copied"`
	Skipped int `json:"skipped"`
	Deleted int `json:"deleted"`
}

// updatePathAllowed is the sensitive-file gate. Only VERSION and the skills
// tree are managed; everything else (config, keys, data, the binary itself)
// is user state or handled separately by the atomic binary swap.
func updatePathAllowed(rel string) bool {
	rel = strings.TrimSpace(rel)
	if rel == "" || strings.ContainsRune(rel, 0) {
		return false
	}
	if filepath.VolumeName(rel) != "" || strings.HasPrefix(rel, "/") {
		return false
	}
	clean := strings.ReplaceAll(rel, "\\", "/")
	segs := strings.Split(clean, "/")
	for _, seg := range segs {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
	}
	if clean == updateVersionFile {
		return true
	}
	return strings.HasPrefix(clean, "skills/")
}

func sha256File(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// buildUpdateManifest hashes the managed files of a release tree. Symlinks are
// rejected so a release cannot make the server write outside its root.
func buildUpdateManifest(root, version string, now time.Time) (*UpdateManifest, error) {
	m := &UpdateManifest{Version: version, GeneratedAt: now.UTC().Format(time.RFC3339), Files: map[string]string{}}
	versionPath := filepath.Join(root, updateVersionFile)
	if fi, err := os.Lstat(versionPath); err == nil {
		if fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() {
			return nil, fmt.Errorf("%s is not a regular file", updateVersionFile)
		}
		sum, err := sha256File(versionPath)
		if err != nil {
			return nil, err
		}
		m.Files[updateVersionFile] = sum
	}
	skillsRoot := filepath.Join(root, "skills")
	if _, err := os.Stat(skillsRoot); errors.Is(err, os.ErrNotExist) {
		return m, nil
	} else if err != nil {
		return nil, err
	}
	err := filepath.WalkDir(skillsRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == ".git" || d.Name() == "node_modules" {
				return fs.SkipDir
			}
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 || !d.Type().IsRegular() {
			return fmt.Errorf("release has an unsupported file %s", path)
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if !updatePathAllowed(rel) {
			return fmt.Errorf("release file %s is not managed", rel)
		}
		sum, err := sha256File(path)
		if err != nil {
			return err
		}
		m.Files[rel] = sum
		return nil
	})
	return m, err
}

func updateManifestPath(root string) string { return filepath.Join(root, updateManifestName) }

func loadUpdateManifest(root string) (*UpdateManifest, error) {
	data, err := os.ReadFile(updateManifestPath(root))
	if errors.Is(err, os.ErrNotExist) {
		return &UpdateManifest{Files: map[string]string{}}, nil
	}
	if err != nil {
		return nil, err
	}
	var m UpdateManifest
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	if m.Files == nil {
		m.Files = map[string]string{}
	}
	return &m, nil
}

func saveUpdateManifest(root string, m *UpdateManifest) error {
	if m == nil || m.Files == nil {
		return errors.New("update manifest is empty")
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(updateManifestPath(root), data, 0o644)
}

func writeFileAtomic(path string, data []byte, mode fs.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".artex-update-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	ok := false
	defer func() {
		tmp.Close()
		if !ok {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	ok = true
	return nil
}

// syncUpdateTree copies only changed managed files, removes managed files that
// disappeared from the release (only when the installed copy still matches the
// old manifest, so operator edits are never deleted), and leaves every
// unmanaged file exactly where it is.
func syncUpdateTree(srcRoot, dstRoot string, old, next *UpdateManifest) (updateSyncResult, error) {
	var out updateSyncResult
	if next == nil {
		return out, errors.New("next manifest is nil")
	}
	if old == nil {
		old = &UpdateManifest{Files: map[string]string{}}
	}
	rels := make([]string, 0, len(next.Files))
	for rel := range next.Files {
		rels = append(rels, rel)
	}
	sort.Strings(rels)
	for _, rel := range rels {
		if !updatePathAllowed(rel) {
			return out, fmt.Errorf("refusing to sync unmanaged path %q", rel)
		}
		src := filepath.Join(srcRoot, filepath.FromSlash(rel))
		sum, err := sha256File(src)
		if err != nil {
			return out, err
		}
		if sum != next.Files[rel] {
			return out, fmt.Errorf("checksum mismatch for %s", rel)
		}
		dst := filepath.Join(dstRoot, filepath.FromSlash(rel))
		if existing, err := sha256File(dst); err == nil && existing == sum {
			out.Skipped++
			continue
		}
		data, err := os.ReadFile(src)
		if err != nil {
			return out, err
		}
		if err := writeFileAtomic(dst, data, 0o644); err != nil {
			return out, err
		}
		out.Copied++
	}
	stale := make([]string, 0)
	for rel := range old.Files {
		if _, ok := next.Files[rel]; !ok {
			stale = append(stale, rel)
		}
	}
	sort.Strings(stale)
	prune := map[string]bool{}
	for _, rel := range stale {
		if !updatePathAllowed(rel) {
			continue
		}
		dst := filepath.Join(dstRoot, filepath.FromSlash(rel))
		sum, err := sha256File(dst)
		if err != nil || sum != old.Files[rel] {
			continue // user changed it since install: never delete their work
		}
		if err := os.Remove(dst); err != nil && !errors.Is(err, os.ErrNotExist) {
			return out, err
		}
		out.Deleted++
		prune[filepath.Dir(dst)] = true
	}
	for dir := range prune {
		for strings.HasPrefix(dir, filepath.Join(dstRoot, "skills")) {
			if err := os.Remove(dir); err != nil {
				break // not empty, or already gone: stop walking up
			}
			dir = filepath.Dir(dir)
		}
	}
	return out, nil
}

// extractReleaseZip unpacks a GitHub release archive, refusing zip-slip paths,
// symlinks, oversized entries and decompression bombs.
func extractReleaseZip(zipPath, destRoot string) error {
	fi, err := os.Stat(zipPath)
	if err != nil {
		return err
	}
	if fi.Size() > maxReleaseZipBytes {
		return fmt.Errorf("release archive exceeds %d bytes", maxReleaseZipBytes)
	}
	r, err := zip.OpenReader(zipPath)
	if err != nil {
		return err
	}
	defer r.Close()
	var total int64
	for _, f := range r.File {
		clean := strings.TrimSpace(strings.ReplaceAll(f.Name, "\\", "/"))
		if clean == "" || strings.ContainsRune(clean, 0) {
			return fmt.Errorf("invalid archive entry %q", f.Name)
		}
		if filepath.IsAbs(clean) || filepath.VolumeName(clean) != "" {
			return fmt.Errorf("archive entry %q is absolute", f.Name)
		}
		// Directory entries in a standard zip end with "/" (e.g.
		// "artex-x/skills/"). Splitting that produces a trailing "" segment,
		// which the zip-slip loop below would reject as "escapes the
		// destination". Strip the trailing slash first: directory entries are
		// handled by f.FileInfo().IsDir() below, and file entries get their
		// parent directories created by MkdirAll.
		clean = strings.TrimSuffix(clean, "/")
		if clean == "" {
			continue // a bare "/" entry is harmless once normalised away
		}
		segs := strings.Split(clean, "/")
		for _, seg := range segs {
			if seg == "" || seg == "." || seg == ".." {
				return fmt.Errorf("archive entry %q escapes the destination", f.Name)
			}
		}
		if f.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("archive entry %q is a symlink", f.Name)
		}
		target := filepath.Join(destRoot, filepath.FromSlash(clean))
		if !isWithinRoot(destRoot, target) {
			return fmt.Errorf("archive entry %q escapes the destination", f.Name)
		}
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
			continue
		}
		if uint64(f.UncompressedSize64) > maxReleaseFileSize {
			return fmt.Errorf("archive entry %q exceeds %d bytes", f.Name, maxReleaseFileSize)
		}
		total += int64(f.UncompressedSize64)
		if total > maxReleaseTotal {
			return fmt.Errorf("release archive expands beyond %d bytes", maxReleaseTotal)
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		src, err := f.Open()
		if err != nil {
			return err
		}
		// Zip entries carry no reliable unix mode. Binaries and shell scripts
		// need the execute bit here already: the smoke test runs the extracted
		// binary in place, and a 0644 file fails with "permission denied".
		mode := os.FileMode(0o644)
		base := strings.ToLower(filepath.Base(clean))
		if base == currentBinaryName() || strings.HasSuffix(base, ".sh") {
			mode = 0o755
		}
		out, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, mode)
		if err != nil {
			src.Close()
			return err
		}
		_, copyErr := io.Copy(out, src)
		closeErr := out.Close()
		src.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
	}
	return nil
}

// findReleaseRoot accepts both a flat archive and GitHub's common
// "<repo>-<sha>/" wrapper, plus ARTEX release archives that hold the files in
// a named directory.
func findReleaseRoot(dir string) (string, error) {
	if _, err := os.Stat(filepath.Join(dir, "skills")); err == nil {
		return dir, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		candidate := filepath.Join(dir, e.Name())
		if _, err := os.Stat(filepath.Join(candidate, "skills")); err == nil {
			return candidate, nil
		}
		grandchildren, err := os.ReadDir(candidate)
		if err != nil {
			continue
		}
		for _, g := range grandchildren {
			if g.IsDir() {
				inner := filepath.Join(candidate, g.Name())
				if _, err := os.Stat(filepath.Join(inner, "skills")); err == nil {
					return inner, nil
				}
			}
		}
	}
	return "", errors.New("release archive has no skills/ directory")
}

// verifyReleaseChecksum checks one SHA256SUMS line against a downloaded file.
func verifyReleaseChecksum(sumsPath, assetName, filePath string) error {
	data, err := os.ReadFile(sumsPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil // no checksum file shipped: the release API still provides TLS
	}
	if err != nil {
		return err
	}
	want := ""
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 || fields[0] == "" {
			continue
		}
		name := strings.TrimPrefix(fields[len(fields)-1], "*")
		if filepath.Base(name) == filepath.Base(assetName) {
			want = strings.ToLower(fields[0])
			break
		}
	}
	if want == "" {
		return fmt.Errorf("no checksum for %s", assetName)
	}
	got, err := sha256File(filePath)
	if err != nil {
		return err
	}
	if got != want {
		return fmt.Errorf("checksum mismatch for %s: got %s want %s", assetName, got, want)
	}
	return nil
}

type updateBackupInfo struct {
	Name      string `json:"name"`
	CreatedAt string `json:"created_at"`
	Version   string `json:"version"`
	HasBinary bool   `json:"has_binary"`
}

type updateBackupMeta struct {
	Version   string `json:"version"`
	CreatedAt string `json:"created_at"`
}

func updateBackupsRoot(root string) string {
	return filepath.Join(root, updateStateDir, updateBackupsDir)
}

func currentBinaryName() string {
	if strings.EqualFold(runtimeGOOS(), "windows") {
		return "artex.exe"
	}
	return "artex"
}

// runtimeGOOS is a seam so tests can exercise both binary names on any host.
var runtimeGOOS = func() string { return runtime.GOOS }

func listUpdateBackups(root string) ([]updateBackupInfo, error) {
	base := updateBackupsRoot(root)
	entries, err := os.ReadDir(base)
	if errors.Is(err, os.ErrNotExist) {
		return []updateBackupInfo{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := []updateBackupInfo{}
	for _, e := range entries {
		if !e.IsDir() || !updateBackupNameRE.MatchString(e.Name()) {
			continue
		}
		var meta updateBackupMeta
		data, err := os.ReadFile(filepath.Join(base, e.Name(), "backup.json"))
		if err == nil {
			_ = json.Unmarshal(data, &meta)
		}
		_, statErr := os.Stat(filepath.Join(base, e.Name(), currentBinaryName()))
		out = append(out, updateBackupInfo{
			Name: e.Name(), CreatedAt: meta.CreatedAt, Version: meta.Version,
			HasBinary: statErr == nil,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name > out[j].Name })
	return out, nil
}

// backupUpdate copies the current binary, managed files and manifest into a
// timestamped directory, then rotates the history to maxUpdateBackups.
func backupUpdate(root string, now time.Time) (string, error) {
	base := updateBackupsRoot(root)
	if err := os.MkdirAll(base, 0o750); err != nil {
		return "", err
	}
	// Two installs in the same second must not collide (a restore always takes
	// a pre-backup right after the install backup, for example).
	name := "backup_" + now.Format("20060102_150405")
	dir := filepath.Join(base, name)
	for i := 0; i < 120; i++ {
		if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
			break
		}
		now = now.Add(time.Second)
		name = "backup_" + now.Format("20060102_150405")
		dir = filepath.Join(base, name)
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return "", err
	}
	manifest, err := loadUpdateManifest(root)
	if err != nil {
		return "", err
	}
	if len(manifest.Files) == 0 {
		// Fresh installs have no manifest yet: snapshot the managed tree as it is.
		manifest, err = buildUpdateManifest(root, "", now)
		if err != nil {
			return "", err
		}
	}
	relPaths := make([]string, 0, len(manifest.Files))
	for rel := range manifest.Files {
		if updatePathAllowed(rel) {
			relPaths = append(relPaths, rel)
		}
	}
	sort.Strings(relPaths)
	for _, rel := range relPaths {
		src := filepath.Join(root, filepath.FromSlash(rel))
		data, err := os.ReadFile(src)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		if err := writeFileAtomic(filepath.Join(dir, filepath.FromSlash(rel)), data, 0o644); err != nil {
			return "", err
		}
	}
	bin := filepath.Join(root, currentBinaryName())
	if fi, err := os.Stat(bin); err == nil && fi.Mode().IsRegular() {
		data, err := os.ReadFile(bin)
		if err != nil {
			return "", err
		}
		if err := writeFileAtomic(filepath.Join(dir, currentBinaryName()), data, fi.Mode().Perm()); err != nil {
			return "", err
		}
	}
	manifestData, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return "", err
	}
	if err := writeFileAtomic(filepath.Join(dir, updateManifestName), manifestData, 0o644); err != nil {
		return "", err
	}
	meta := updateBackupMeta{Version: manifest.Version, CreatedAt: now.UTC().Format(time.RFC3339)}
	data, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return "", err
	}
	if err := writeFileAtomic(filepath.Join(dir, "backup.json"), data, 0o644); err != nil {
		return "", err
	}
	if err := rotateUpdateBackups(base, maxUpdateBackups); err != nil {
		return "", err
	}
	return name, nil
}

func rotateUpdateBackups(base string, keep int) error {
	backups, err := listUpdateBackupsFrom(base)
	if err != nil {
		return err
	}
	for i := keep; i < len(backups); i++ {
		if err := os.RemoveAll(filepath.Join(base, backups[i])); err != nil {
			return err
		}
	}
	return nil
}

func listUpdateBackupsFrom(base string) ([]string, error) {
	entries, err := os.ReadDir(base)
	if errors.Is(err, os.ErrNotExist) {
		return []string{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := []string{}
	for _, e := range entries {
		if e.IsDir() && updateBackupNameRE.MatchString(e.Name()) {
			out = append(out, e.Name())
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(out)))
	return out, nil
}

// restoreUpdateBackup takes a fresh backup of the current state first, then
// restores the selected one. The name is strictly validated and confined.
func restoreUpdateBackup(root, name string, now time.Time) error {
	if !updateBackupNameRE.MatchString(name) {
		return errors.New("invalid backup name")
	}
	base := updateBackupsRoot(root)
	src := filepath.Join(base, name)
	if !isWithinRoot(base, src) {
		return errors.New("invalid backup path")
	}
	fi, err := os.Stat(src)
	if err != nil || !fi.IsDir() {
		return errors.New("backup not found")
	}
	if _, err := backupUpdate(root, now); err != nil {
		return fmt.Errorf("pre-restore backup failed: %w", err)
	}
	manifest, err := loadUpdateManifest(src)
	if err != nil {
		return err
	}
	for rel := range manifest.Files {
		if !updatePathAllowed(rel) {
			continue
		}
		data, err := os.ReadFile(filepath.Join(src, filepath.FromSlash(rel)))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if err := writeFileAtomic(filepath.Join(root, filepath.FromSlash(rel)), data, 0o644); err != nil {
			return err
		}
	}
	bin := filepath.Join(src, currentBinaryName())
	if fi, err := os.Stat(bin); err == nil && fi.Mode().IsRegular() {
		data, err := os.ReadFile(bin)
		if err != nil {
			return err
		}
		// Always restore the binary as executable: a backup taken from a
		// tree whose +x bit was lost must not leave a dead service behind.
		mode := fi.Mode().Perm() | 0o755
		if err := writeFileAtomic(filepath.Join(root, currentBinaryName()), data, mode); err != nil {
			return err
		}
	}
	if _, err := os.Stat(filepath.Join(src, updateManifestName)); err == nil {
		data, err := os.ReadFile(filepath.Join(src, updateManifestName))
		if err != nil {
			return err
		}
		if err := writeFileAtomic(updateManifestPath(root), data, 0o644); err != nil {
			return err
		}
	} else if err := saveUpdateManifest(root, manifest); err != nil {
		return err
	}
	// Keep VERSION consistent with the restored manifest: without this the GUI
	// would report the newer version after rolling a binary back.
	if v := strings.TrimSpace(manifest.Version); v != "" {
		if err := writeFileAtomic(filepath.Join(root, updateVersionFile), []byte(v+"\n"), 0o644); err != nil {
			return err
		}
	}
	return nil
}

// humanSize is shared by the installer logs and the restore table in Fase 3.
func humanUpdateSize(n int64) string {
	if n < 1024 {
		return strconv.FormatInt(n, 10) + " B"
	}
	units := []string{"KB", "MB", "GB"}
	v := float64(n)
	for _, u := range units {
		v /= 1024
		if v < 1024 {
			return fmt.Sprintf("%.1f %s", v, u)
		}
	}
	return fmt.Sprintf("%.1f TB", v/1024)
}
