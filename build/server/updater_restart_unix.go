//go:build unix

package server

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// defaultRestartProcess replaces the running image with the binary on disk.
//
// The installer swapped <install dir>/artex atomically, but the process keeps
// executing the old image until it is restarted. syscall.Exec loads the new file
// into the same PID: the supervisor (start.sh waiting on its child, or systemd)
// sees no exit, no listener is left half-closed, and the update is active as soon
// as the new image binds the port. The environment is passed through unchanged;
// the new image seals it again at startup (SealProcessEnv), exactly as a normal
// start does.
func defaultRestartProcess() error {
	path := filepath.Join(installRoot(), currentBinaryName())
	if err := ensureExecutable(path); err != nil {
		return fmt.Errorf("new binary is not executable: %w", err)
	}
	if _, err := os.Stat(path); err != nil {
		return fmt.Errorf("new binary is missing: %w", err)
	}
	argv := os.Args
	if len(argv) == 0 {
		argv = []string{path}
	}
	if err := syscall.Exec(path, argv, os.Environ()); err != nil {
		return fmt.Errorf("exec %s: %w", path, err)
	}
	return nil // unreachable: Exec replaces the process
}
