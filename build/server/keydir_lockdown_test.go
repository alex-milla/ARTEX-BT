package server

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// LockDownKeyDir tightens the key directory, and only it. It must never change the
// mode of the install directory: the agent executor (uid 10001) has to traverse it
// to execute the artex binary in the isolation self-test, and doing so is what put
// 0.0.11-BT in a restart loop.
func TestLockDownKeyDirKeepsTheInstallDirTraversable(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX modes are not meaningfully settable on Windows")
	}
	base := t.TempDir()
	if err := os.Chmod(base, 0o755); err != nil {
		t.Fatal(err)
	}
	keyDir := filepath.Join(base, "keys")
	if err := LockDownKeyDir(keyDir); err != nil {
		t.Fatalf("LockDownKeyDir: %v", err)
	}
	if fi, err := os.Stat(keyDir); err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("key dir mode = %v (%v), want 0700", fi.Mode().Perm(), err)
	}
	fi, err := os.Stat(base)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm()&0o001 == 0 {
		t.Fatalf("install dir mode = %v: the executor can no longer traverse it", fi.Mode().Perm())
	}
}
