package server

import (
	"os"
	"strings"
)

// LLMPrivatePolicyEnv selects how the model URL guard treats private addresses,
// which is the one place where this fork intentionally differs from upstream.
//
// ARTEX is a self-hosted pentest console whose LLM profiles are usually local or
// LAN endpoints (Ollama, vLLM, a gateway on another host). Upstream's 0.7.1 guard
// accepts only public addresses unless the exact host:port is listed in
// ARTEX_LLM_PRIVATE_ENDPOINTS, which silently breaks the Test button and the model
// list for every profile this deployment is actually configured with.
//
//	allow (default here): loopback and RFC1918/ULA endpoints are reachable, so a
//	    saved local profile keeps working exactly as it did before the upgrade.
//	    Link-local, cloud metadata, unspecified, multicast and reserved ranges are
//	    still refused, and redirect/proxy/dial-time checks still apply.
//	strict: upstream's policy. Only public addresses, plus the exact host:port
//	    entries in ARTEX_LLM_PRIVATE_ENDPOINTS.
//
// ARTEX_LLM_PRIVATE_ENDPOINTS keeps working in both modes; in "allow" it simply
// adds nothing that is not already reachable.
const LLMPrivatePolicyEnv = "ARTEX_LLM_PRIVATE_POLICY"

// llmPrivateAllowedByDefault reports the effective policy when the variable is
// unset: this fork allows private model endpoints, upstream's tests pin "strict".
func llmPrivateAllowedByDefault() bool {
	return strings.ToLower(strings.TrimSpace(os.Getenv(LLMPrivatePolicyEnv))) != "strict"
}
