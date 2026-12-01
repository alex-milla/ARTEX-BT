package server

import (
	"context"
	"net/netip"
	"net/url"
	"testing"
)

// The fork default: a private/LAN model endpoint is reachable, because the product
// is deployed with local models, while metadata, link-local and reserved addresses
// stay blocked. TestMain pins ARTEX_LLM_PRIVATE_POLICY=strict for the upstream
// suites, so this test clears it to exercise the shipped default.
func TestLLMPrivatePolicyAllowsLANAndBlocksMetadata(t *testing.T) {
	t.Setenv(LLMPrivatePolicyEnv, "")
	t.Setenv(LLMPrivateEndpointsEnv, "")

	s := &Server{modelLookupIP: func(_ context.Context, host string) ([]netip.Addr, error) {
		switch host {
		case "strata.lan":
			return []netip.Addr{netip.MustParseAddr("10.0.0.198")}, nil
		case "ollama.lan":
			return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
		case "metadata.lan":
			return []netip.Addr{netip.MustParseAddr("169.254.169.254")}, nil
		default:
			return []netip.Addr{netip.MustParseAddr("203.0.113.10")}, nil
		}
	}}
	g := newModelURLGuard(s)

	for _, raw := range []string{
		"http://10.0.0.198:8080/v1",
		"http://127.0.0.1:11434",
		"http://strata.lan:8080/v1",
		"http://ollama.lan:11434",
		"http://localhost:8080",
		"https://api.example.com/v1",
	} {
		if _, err := g.validateURL(context.Background(), raw, "model"); err != nil {
			t.Errorf("%s refused under the default policy: %v", raw, err)
		}
	}

	// Metadata, link-local and unspecified targets are never reachable, allowed
	// policy or not.
	for _, raw := range []string{
		"http://169.254.169.254/latest/meta-data",
		"http://metadata.lan/latest/meta-data",
		"http://100.100.100.200/",
		"http://0.0.0.0:8080/",
	} {
		if _, err := g.validateURL(context.Background(), raw, "model"); err == nil {
			t.Errorf("%s accepted, want a refusal", raw)
		}
	}

	// The dial-time guard applies the same rule to the resolved address.
	for addr, wantRefused := range map[string]bool{
		"10.0.0.198:8080":    false,
		"127.0.0.1:11434":    false,
		"169.254.169.254:80": true,
	} {
		err := g.blockDial("tcp", addr, nil)
		if refused := err != nil; refused != wantRefused {
			t.Errorf("dial to %s: refused=%v (%v), want %v", addr, refused, err, wantRefused)
		}
	}
}

// Strict mode restores upstream's public-only policy.
func TestLLMPrivatePolicyStrictRefusesPrivate(t *testing.T) {
	t.Setenv(LLMPrivatePolicyEnv, "strict")
	t.Setenv(LLMPrivateEndpointsEnv, "")

	g := newModelURLGuard(&Server{})
	for _, raw := range []string{"http://10.0.0.198:8080/v1", "http://127.0.0.1:11434"} {
		if _, err := g.validateURL(context.Background(), raw, "model"); err == nil {
			t.Errorf("%s accepted under strict policy, want a refusal", raw)
		}
	}
}

// The endpoint allow-list still works in strict mode.
func TestLLMPrivatePolicyStrictWithAllowList(t *testing.T) {
	t.Setenv(LLMPrivatePolicyEnv, "strict")
	t.Setenv(LLMPrivateEndpointsEnv, "127.0.0.1:11434")

	g := newModelURLGuard(&Server{})
	u, err := url.Parse("http://127.0.0.1:11434/api")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := g.validateURL(context.Background(), u.String(), "model"); err != nil {
		t.Errorf("listed endpoint refused: %v", err)
	}
}
