//go:build !unix

package server

import "errors"

// defaultRestartProcess has no portable "replace this process" off unix: Windows
// services and console sessions manage restarts differently, and starting a second
// copy would compete for the port. The installer still swaps the binary; the
// operator restarts the service (the GUI says so).
func defaultRestartProcess() error {
	return errors.New("automatic in-place restart is not supported on this platform")
}
