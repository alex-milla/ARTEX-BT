package db

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// secretKeyHex is a valid 32-byte secret key in hex.
const secretKeyHex = "0011223344556677889900112233445566778899001122334455667788990011"

// An install created before 0.0.12-BT keeps secret.key beside the binary. When the
// key directory moves to <install dir>/keys, the existing key is adopted (never a
// fresh one generated over data the old key encrypted) and the old file is removed.
func TestAdoptLegacySecretKey(t *testing.T) {
	dir := t.TempDir()
	keyDir := filepath.Join(dir, "keys")
	legacy := filepath.Join(dir, "secret.key")
	if err := os.WriteFile(legacy, []byte(secretKeyHex+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	dst := filepath.Join(keyDir, "secret.key")
	if err := adoptLegacySecretKey(keyDir, dst); err != nil {
		t.Fatalf("adopt: %v", err)
	}
	data, err := os.ReadFile(dst)
	if err != nil {
		t.Fatalf("adopted key: %v", err)
	}
	if string(data) != secretKeyHex+"\n" {
		t.Errorf("adopted key = %q, want the legacy bytes", data)
	}
	if fi, err := os.Stat(dst); err != nil || (runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600) {
		t.Errorf("adopted key mode = %v (%v), want 0600", fi.Mode().Perm(), err)
	}
	if _, err := os.Stat(legacy); !os.IsNotExist(err) {
		t.Errorf("legacy key still present: %v", err)
	}

	// Idempotent: nothing to adopt on a second start.
	if err := adoptLegacySecretKey(keyDir, dst); err != nil {
		t.Fatalf("second adopt: %v", err)
	}

	// An unparseable legacy key is refused, not copied (it would fail every
	// decryption later anyway).
	other := t.TempDir()
	if err := os.WriteFile(filepath.Join(other, "secret.key"), []byte("not-a-key"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := adoptLegacySecretKey(filepath.Join(other, "keys"), filepath.Join(other, "keys", "secret.key")); err == nil {
		t.Error("a malformed legacy key must be refused")
	}

	// A key dir that is not named "keys" is left alone: only the documented layout
	// (the install directory beside its keys/ subdirectory) carries a legacy key.
	plain := t.TempDir()
	if err := os.WriteFile(filepath.Join(plain, "secret.key"), []byte(secretKeyHex+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	custom := filepath.Join(plain, "appkeys")
	if err := adoptLegacySecretKey(custom, filepath.Join(custom, "secret.key")); err != nil {
		t.Fatalf("custom key dir: %v", err)
	}
	if _, err := os.Stat(filepath.Join(custom, "secret.key")); !os.IsNotExist(err) {
		t.Error("a key dir that is not <install>/keys must not adopt the file")
	}
}
