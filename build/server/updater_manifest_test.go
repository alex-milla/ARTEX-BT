package server

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestUpdatePathAllowed(t *testing.T) {
	allowed := []string{"VERSION", "skills/api-recon/SKILL.md", "skills/a/b/c.txt"}
	for _, p := range allowed {
		if !updatePathAllowed(p) {
			t.Errorf("%q should be managed", p)
		}
	}
	denied := []string{
		"config.json", ".env", "keys/jwt.key", "data/traffic.db", "artex",
		"../escape", "/etc/passwd", "skills/../../keys/jwt.key", "skills/a/../b", "C:\\secret",
	}
	for _, p := range denied {
		if updatePathAllowed(p) {
			t.Errorf("%q must never be managed", p)
		}
	}
}

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestManifestSyncKeepsUserState(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, filepath.Join(root, "VERSION"), "1.0.0\n")
	writeTestFile(t, filepath.Join(root, "skills", "keep", "SKILL.md"), "keep me\n")
	writeTestFile(t, filepath.Join(root, "skills", "remove", "SKILL.md"), "old skill\n")
	writeTestFile(t, filepath.Join(root, "config.json"), `{"password":"secret"}`)

	old, err := buildUpdateManifest(root, "1.0.0", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if len(old.Files) != 3 {
		t.Fatalf("manifest = %+v", old)
	}

	release := t.TempDir()
	writeTestFile(t, filepath.Join(release, "VERSION"), "1.1.0\n")
	writeTestFile(t, filepath.Join(release, "skills", "keep", "SKILL.md"), "keep me updated\n")
	writeTestFile(t, filepath.Join(release, "skills", "new", "SKILL.md"), "new skill\n")
	next, err := buildUpdateManifest(release, "1.1.0", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	result, err := syncUpdateTree(release, root, old, next)
	if err != nil {
		t.Fatal(err)
	}
	if result.Copied != 3 || result.Skipped != 0 || result.Deleted != 1 {
		t.Fatalf("sync = %+v", result)
	}
	data, err := os.ReadFile(filepath.Join(root, "config.json"))
	if err != nil || string(data) != `{"password":"secret"}` {
		t.Fatalf("user config was touched: %q %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(root, "skills", "remove", "SKILL.md")); !os.IsNotExist(err) {
		t.Fatalf("stale managed skill was not removed: %v", err)
	}

	// A file the operator edited after install must never be deleted as stale.
	writeTestFile(t, filepath.Join(root, "skills", "edited", "SKILL.md"), "operator edit\n")
	old2 := &UpdateManifest{Files: map[string]string{
		"skills/edited/SKILL.md": fmt.Sprintf("%x", sha256.Sum256([]byte("original"))),
	}}
	next2 := &UpdateManifest{Files: map[string]string{}}
	if _, err := syncUpdateTree(release, root, old2, next2); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "skills", "edited", "SKILL.md")); err != nil {
		t.Fatalf("operator-edited file was deleted: %v", err)
	}
}

func makeTestZip(t *testing.T, files map[string]string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "release.zip")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestExtractReleaseZipRefusesZipSlip(t *testing.T) {
	dest := t.TempDir()
	zipPath := makeTestZip(t, map[string]string{"../escape.txt": "bad", "skills/a/SKILL.md": "good"})
	if err := extractReleaseZip(zipPath, dest); err == nil || !strings.Contains(err.Error(), "escapes") {
		t.Fatalf("zip slip error = %v", err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(dest), "escape.txt")); !os.IsNotExist(err) {
		t.Fatalf("file escaped the destination: %v", err)
	}

	good := makeTestZip(t, map[string]string{"skills/a/SKILL.md": "good", "VERSION": "1.0.0\n"})
	if err := extractReleaseZip(good, dest); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(dest, "skills", "a", "SKILL.md")); err != nil || string(data) != "good" {
		t.Fatalf("extracted file = %q, %v", data, err)
	}
	if root, err := findReleaseRoot(dest); err != nil || root != dest {
		t.Fatalf("findReleaseRoot = %q, %v", root, err)
	}
}

func TestExtractReleaseZipAcceptsDirectoryEntries(t *testing.T) {
	// zip -r, Compress-Archive and GitHub zipballs all include explicit
	// directory entries ending in "/". The zip-slip check must not mistake the
	// trailing empty path segment for an escape (v0.0.7-BT failed here).
	path := filepath.Join(t.TempDir(), "release.zip")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for _, name := range []string{"artex-0.0.8-BT-linux-amd64/", "artex-0.0.8-BT-linux-amd64/skills/", "artex-0.0.8-BT-linux-amd64/VERSION"} {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasSuffix(name, "/") {
			if _, err := w.Write([]byte("0.0.8-BT\n")); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	dest := t.TempDir()
	if err := extractReleaseZip(path, dest); err != nil {
		t.Fatalf("directory entries must be accepted: %v", err)
	}
	root, err := findReleaseRoot(dest)
	if err != nil || root != filepath.Join(dest, "artex-0.0.8-BT-linux-amd64") {
		t.Fatalf("findReleaseRoot = %q, %v", root, err)
	}
	if data, err := os.ReadFile(filepath.Join(root, "VERSION")); err != nil || string(data) != "0.0.8-BT\n" {
		t.Fatalf("VERSION = %q, %v", data, err)
	}
}

func TestExtractedBinaryIsExecutable(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix exec bits")
	}
	// Regression: zip entries extracted at 0644 made fork/exec fail with
	// "permission denied" in defaultUpdateSmokeTest (v0.0.7/0.0.9 GUI install).
	script := "#!/bin/sh\nexit 0\n"
	zipPath := makeTestZip(t, map[string]string{
		"artex-0.0.10-BT-linux-amd64/" + currentBinaryName(): script,
		"artex-0.0.10-BT-linux-amd64/start.sh":               script,
		"artex-0.0.10-BT-linux-amd64/VERSION":                "0.0.10-BT\n",
	})
	dest := t.TempDir()
	if err := extractReleaseZip(zipPath, dest); err != nil {
		t.Fatal(err)
	}
	root, err := findReleaseRoot(dest)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{currentBinaryName(), "start.sh"} {
		p := filepath.Join(root, name)
		fi, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm()&0o111 == 0 {
			t.Errorf("%s extracted without exec bits: %v", name, fi.Mode().Perm())
		}
	}
	// The real default smoke test (no mock) must now fork/exec successfully.
	if err := defaultUpdateSmokeTest(filepath.Join(root, currentBinaryName())); err != nil {
		t.Fatalf("real smoke test on extracted binary: %v", err)
	}
}

func TestEnsureExecutable(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix exec bits")
	}
	p := filepath.Join(t.TempDir(), "binary")
	if err := os.WriteFile(p, []byte("#!/bin/sh\nexit 0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := ensureExecutable(p); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm()&0o111 == 0 {
		t.Fatalf("ensureExecutable left no exec bits: %v", fi.Mode().Perm())
	}
	// Idempotent: a second call must not change anything.
	if err := ensureExecutable(p); err != nil {
		t.Fatal(err)
	}
}

func TestVerifyReleaseChecksum(t *testing.T) {
	dir := t.TempDir()
	asset := filepath.Join(dir, "artex-1.2.3-linux-amd64.zip")
	content := []byte("release bytes")
	if err := os.WriteFile(asset, content, 0o644); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(content)
	sums := filepath.Join(dir, "SHA256SUMS")
	if err := os.WriteFile(sums, []byte(fmt.Sprintf("%s  artex-1.2.3-linux-amd64.zip\n", hex.EncodeToString(sum[:]))), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := verifyReleaseChecksum(sums, "artex-1.2.3-linux-amd64.zip", asset); err != nil {
		t.Fatal(err)
	}
	if err := verifyReleaseChecksum(sums, "other.zip", asset); err == nil {
		t.Fatal("missing checksum should fail")
	}
}

func TestBackupAndRestoreUpdate(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, filepath.Join(root, "VERSION"), "2.0.0\n")
	writeTestFile(t, filepath.Join(root, "skills", "a", "SKILL.md"), "original skill\n")
	writeTestFile(t, filepath.Join(root, currentBinaryName()), "original binary")
	writeTestFile(t, filepath.Join(root, "config.json"), "keep me")
	manifest, err := buildUpdateManifest(root, "2.0.0", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := saveUpdateManifest(root, manifest); err != nil {
		t.Fatal(err)
	}

	now := time.Now()
	name, err := backupUpdate(root, now)
	if err != nil {
		t.Fatal(err)
	}
	if !updateBackupNameRE.MatchString(name) {
		t.Fatalf("backup name = %q", name)
	}
	backups, err := listUpdateBackups(root)
	if err != nil || len(backups) != 1 || backups[0].Name != name || !backups[0].HasBinary {
		t.Fatalf("backups = %+v, %v", backups, err)
	}

	// Change managed files and user state; restore must bring back only managed.
	writeTestFile(t, filepath.Join(root, "skills", "a", "SKILL.md"), "changed skill\n")
	writeTestFile(t, filepath.Join(root, currentBinaryName()), "changed binary")
	writeTestFile(t, filepath.Join(root, "config.json"), "still keep me")
	if err := restoreUpdateBackup(root, name, now.Add(2*time.Second)); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(root, "skills", "a", "SKILL.md"))
	if err != nil || string(data) != "original skill\n" {
		t.Fatalf("skill after restore = %q, %v", data, err)
	}
	data, err = os.ReadFile(filepath.Join(root, currentBinaryName()))
	if err != nil || string(data) != "original binary" {
		t.Fatalf("binary after restore = %q, %v", data, err)
	}
	data, err = os.ReadFile(filepath.Join(root, "config.json"))
	if err != nil || string(data) != "still keep me" {
		t.Fatalf("user config after restore = %q, %v", data, err)
	}

	if err := restoreUpdateBackup(root, "../outside", now); err == nil {
		t.Fatal("invalid backup name must be rejected")
	}
	if _, err := listUpdateBackups(root); err != nil {
		t.Fatal(err)
	}
}
