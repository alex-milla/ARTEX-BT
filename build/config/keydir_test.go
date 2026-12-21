package config

import (
	"os"
	"path/filepath"
	"testing"
)

// KeyDir must never be the directory that holds the binary: the startup lock-down
// makes the key directory 0700, and agent processes (uid 10001 through the Bash
// shim) have to traverse the install directory to execute it. Releases up to
// 0.0.11-BT used BaseDir() here, which locked the executor out after an update.
func TestKeyDirDefaultsToKeysSubdir(t *testing.T) {
	t.Setenv("ARTEX_JWT_KEY_DIR", "")
	base := BaseDir()
	if abs, err := filepath.Abs(base); err == nil {
		base = abs
	}
	got := KeyDir()
	want := filepath.Join(base, "keys")
	if got != want {
		t.Fatalf("KeyDir() = %q, want %q", got, want)
	}
	if got == base {
		t.Fatalf("KeyDir() must not be the base dir %q: the key lock-down would make it 0700", got)
	}
}

func TestKeyDirHonoursEnv(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("ARTEX_JWT_KEY_DIR", dir)
	if got := KeyDir(); got != dir {
		t.Fatalf("KeyDir() = %q, want the env override %q", got, dir)
	}
}

// defaultKeyDir keeps a legacy install working: when a key file already sits in
// the base directory, moving it would leave the stored secrets unreadable.
func TestDefaultKeyDirUsesKeysSubdir(t *testing.T) {
	base := t.TempDir()
	if got, want := defaultKeyDir(base), filepath.Join(base, "keys"); got != want {
		t.Fatalf("defaultKeyDir = %q, want %q", got, want)
	}
}

func TestDefaultKeyDirKeepsLegacyBaseDir(t *testing.T) {
	for _, name := range []string{"jwt.key", "secret.key"} {
		t.Run(name, func(t *testing.T) {
			base := t.TempDir()
			if err := os.WriteFile(filepath.Join(base, name), []byte("k"), 0o600); err != nil {
				t.Fatal(err)
			}
			if got := defaultKeyDir(base); got != base {
				t.Fatalf("defaultKeyDir = %q, want legacy %q", got, base)
			}
		})
	}
}
