package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"log"
	"net/http/httptest"
	"strings"
	"testing"
)

// captureLog collects what the standard logger writes while fn runs.
func captureLog(t *testing.T, fn func()) string {
	t.Helper()
	var buf bytes.Buffer
	prev, flags := log.Writer(), log.Flags()
	log.SetOutput(&buf)
	log.SetFlags(0)
	defer func() { log.SetOutput(prev); log.SetFlags(flags) }()
	fn()
	return buf.String()
}

// withManagedContainer describes the host to EnforceIsolation: a managed container
// image (Docker) or a standalone install (systemd/LXC/Windows/macOS).
func withManagedContainer(t *testing.T, v bool) {
	t.Helper()
	prev := managedContainer
	managedContainer = func() bool { return v }
	t.Cleanup(func() { managedContainer = prev })
}

// The start decision, branch by branch.
func TestEnforceIsolation(t *testing.T) {
	cause := errors.New("Bash runs as uid 0, not the executor uid 10001")
	root := ExecPrivilege{Enabled: true, UID: 10001, GID: 10001} // drop on: the server is root
	off := ExecPrivilege{}                                       // not root, or -exec-uid=-1
	const banner = "AGENT ISOLATION IS DEGRADED"

	t.Setenv(StrictIsolationEnv, "")

	// A managed container image keeps upstream's fail-closed start where isolation
	// is expected to work (Linux with the privilege drop).
	var (
		st  IsolationStatus
		err error
	)
	withManagedContainer(t, true)
	for _, c := range []struct {
		goos string
		p    ExecPrivilege
	}{{"linux", root}} {
		out := captureLog(t, func() { st, err = EnforceIsolation(c.goos, c.p, cause, false) })
		if err == nil || !strings.Contains(err.Error(), cause.Error()) || !strings.Contains(err.Error(), AllowUnisolatedEnv+"=1") {
			t.Fatalf("%s drop=%v: err = %v, want fatal error naming cause and %s=1", c.goos, c.p.Enabled, err, AllowUnisolatedEnv)
		}
		if st.Mode != "" || strings.Contains(out, banner) {
			t.Fatalf("%s drop=%v: status %+v, unexpected banner in\n%s", c.goos, c.p.Enabled, st, out)
		}
	}

	// ARTEX_STRICT_ISOLATION=1 asks for a fail-closed start everywhere.
	t.Setenv(StrictIsolationEnv, "1")
	for _, c := range []struct {
		goos string
		p    ExecPrivilege
	}{{"linux", root}, {"linux", off}, {"windows", off}, {"darwin", off}, {"darwin", root}} {
		if _, err = EnforceIsolation(c.goos, c.p, cause, false); err == nil {
			t.Fatalf("%s drop=%v with %s=1: want a fatal error", c.goos, c.p.Enabled, StrictIsolationEnv)
		}
	}
	t.Setenv(StrictIsolationEnv, "")

	// A standalone install starts degraded with the banner instead of entering a
	// restart loop: refusing it would brick every systemd/LXC install after a
	// permission mistake in an update (the 0.0.11-BT lock-down did exactly that).
	for _, managed := range []bool{false, true} {
		withManagedContainer(t, managed)
		for _, c := range []struct {
			goos string
			p    ExecPrivilege
		}{{"linux", off}, {"windows", off}, {"darwin", off}, {"darwin", root}} {
			out := captureLog(t, func() { st, err = EnforceIsolation(c.goos, c.p, cause, false) })
			if err != nil || st.Mode != IsolationDegraded || st.Reason != cause.Error() {
				t.Fatalf("%s drop=%v (managed %v): status %+v err %v, want a degraded start", c.goos, c.p.Enabled, managed, st, err)
			}
			if !strings.Contains(out, banner) {
				t.Fatalf("%s drop=%v (managed %v): degraded start did not log the banner:\n%s", c.goos, c.p.Enabled, managed, out)
			}
		}
	}
	withManagedContainer(t, false)
	out := captureLog(t, func() { st, err = EnforceIsolation("linux", root, cause, false) })
	if err != nil || st.Mode != IsolationDegraded || !strings.Contains(out, banner) || !strings.Contains(out, StrictIsolationEnv+"=1") {
		t.Fatalf("standalone Linux root: status %+v err %v, want degraded with a banner naming %s\n%s", st, err, StrictIsolationEnv, out)
	}

	// Explicit opt-out (ARTEX_ALLOW_UNISOLATED=1): starts degraded with a loud warning banner.
	for _, c := range []struct {
		goos string
		p    ExecPrivilege
	}{{"linux", root}, {"linux", off}, {"darwin", off}} {
		out := captureLog(t, func() { st, err = EnforceIsolation(c.goos, c.p, cause, true) })
		if err != nil || st.Mode != IsolationDegraded || st.Reason != cause.Error() {
			t.Fatalf("%s drop=%v with opt-out: status %+v err %v, want degraded", c.goos, c.p.Enabled, st, err)
		}
		for _, want := range []string{banner, AllowUnisolatedEnv + "=1", "DEVELOPMENT ONLY", cause.Error(), "keys", "database"} {
			if !strings.Contains(out, want) {
				t.Errorf("%s drop=%v opt-out banner lacks %q:\n%s", c.goos, c.p.Enabled, want, out)
			}
		}
	}

	// A passing self-test starts isolated, escape or not, without a banner.
	for _, escape := range []bool{false, true} {
		out = captureLog(t, func() { st, err = EnforceIsolation("linux", root, nil, escape) })
		if err != nil || st.Mode != IsolationIsolated || !strings.Contains(out, "self-test passed") || strings.Contains(out, banner) {
			t.Fatalf("passing self-test (escape %v): status %+v err=%v\n%s", escape, st, err, out)
		}
	}
}

// GET /api/health reports the isolation status to a signed-in caller only: the web
// UI shows the degraded banner from it.
func TestHealthReportsIsolation(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")
	s := &Server{jwtKey: key}
	WithIsolationStatus(IsolationStatus{Mode: IsolationDegraded, Reason: "the server is not root"})(s)

	w := httptest.NewRecorder()
	s.health(w, httptest.NewRequest("GET", "/api/health", nil))
	if got := strings.TrimSpace(w.Body.String()); got != `{"ok":true}` {
		t.Fatalf("no token: %s, want no isolation status", got)
	}

	tok, err := signJWT(key)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("GET", "/api/health", nil)
	r.Header.Set("Authorization", "Bearer "+tok)
	w = httptest.NewRecorder()
	s.health(w, r)
	var body struct {
		Isolation *IsolationStatus `json:"isolation"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || body.Isolation == nil ||
		body.Isolation.Mode != IsolationDegraded || body.Isolation.Reason != "the server is not root" {
		t.Fatalf("signed in: %s, want the degraded status", w.Body.String())
	}
}

// With the drop disabled (the server is not root, -exec-uid=-1, or no credentials
// on this platform) the self-test reports isolation as unavailable.
func TestIsolationSelfTestUnavailableWithoutDrop(t *testing.T) {
	if err := IsolationSelfTest(ExecPrivilege{}, IsolationTargets{}); err == nil {
		t.Fatal("a disabled drop must fail the self-test")
	}
}
