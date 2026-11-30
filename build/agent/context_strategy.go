package agent

import (
	"net"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
)

// Context strategy separates two very different ways of feeding an LLM:
//
//   - Local / small-VRAM models (Ollama, llama.cpp, vLLM on localhost or LAN,
//     small cloud models). Their usable attention degrades long before their
//     advertised context limit, so ARTEX must compact early, keep the KV prefix
//     stable in VRAM and hand long tool outputs over in bounded pieces.
//   - Cloud / frontier APIs (Anthropic, OpenAI, Bedrock, large gateways). They
//     handle full-history context natively and should keep the historical
//     behaviour (200K default, 32K compaction floor).
//
// The choice is automatic from the profile's format/base URL/model name, and
// can be overridden explicitly with ARTEX_CONTEXT_STRATEGY=local|cloud|auto.
// No database migration is involved: existing profiles keep working unchanged.
const (
	StrategyAuto  = "auto"
	StrategyLocal = "local"
	StrategyCloud = "cloud"

	// localCompactFloorK allows 8K/16K local windows to compact well before the
	// provider refuses the request. The old 32K floor made small models hit a
	// 400 (or silent truncation) without ever compacting.
	localCompactFloorK = 4
	// Windows at or below this size are treated as local for prompt-cache
	// purposes even if the endpoint is not obviously a local address.
	localWindowCeilingK = 64
)

// ContextClass is the resolved regime of one LLM config.
type ContextClass struct {
	Strategy string
	WindowK  int
	Local    bool
	Reason   string
}

var modelParamRE = regexp.MustCompile(`(?i)(?:^|[-_:/])([0-9]+(?:\.[0-9]+)?)\s*b(?:$|[-_:/])`)

// IsLocalEndpoint reports whether baseURL points at a machine on the operator's
// own host/LAN. An empty base URL is local only for the Ollama format (its
// default is 127.0.0.1:11434); for other formats the SDK default is a public
// cloud endpoint, so it must not be classified as local.
func IsLocalEndpoint(baseURL string, format llmFormat) bool {
	raw := strings.TrimSpace(baseURL)
	if raw == "" {
		return format.isOllama()
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return false
	}
	if host == "localhost" || host == "host.docker.internal" || strings.HasSuffix(host, ".local") {
		return true
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast()
}

// llmFormat is the narrow interface needed here; agent.Config.Format satisfies
// it without importing norma's llm package into this file's public signature.
type llmFormat string

func (f llmFormat) isOllama() bool { return string(f) == string(FormatOllama) }

// InferWindowK guesses a conservative window from a model id when the server
// exposes no metadata. 0 means "unknown, keep the cloud default".
func InferWindowK(model string) int {
	m := strings.ToLower(strings.TrimSpace(model))
	if m == "" {
		return 0
	}
	match := modelParamRE.FindStringSubmatch(m)
	if len(match) < 2 {
		return 0
	}
	b, err := strconv.ParseFloat(match[1], 64)
	if err != nil || b <= 0 {
		return 0
	}
	switch {
	case b <= 4:
		return 8
	case b <= 8:
		return 16
	case b <= 24:
		return 32
	case b <= 70:
		return 64
	default:
		return 0
	}
}

// NormalizeStrategy accepts "auto", "local", "cloud" (case-insensitive);
// anything else is auto. Used by both the per-profile config and the env
// override so a bad value never disables the automatic detection.
func NormalizeStrategy(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case StrategyLocal:
		return StrategyLocal
	case StrategyCloud:
		return StrategyCloud
	default:
		return StrategyAuto
	}
}

// Per-profile override wins over the process-wide env override.
func strategyOverride(cfg Config) string {
	if s := NormalizeStrategy(cfg.ContextStrategy); s != StrategyAuto {
		return s
	}
	return NormalizeStrategy(os.Getenv("ARTEX_CONTEXT_STRATEGY"))
}

// ClassifyContext resolves the regime for a config. Explicit user-set
// ContextWindowK always wins over inference; only 0/unset triggers detection.
func ClassifyContext(cfg Config) ContextClass {
	override := strategyOverride(cfg)
	local := false
	reason := "configured window"

	if override != StrategyAuto {
		local = override == StrategyLocal
		reason = "ARTEX_CONTEXT_STRATEGY=" + override
	} else {
		local = cfg.Format == FormatOllama || IsLocalEndpoint(cfg.BaseURL, llmFormat(cfg.Format))
		if local {
			reason = "local endpoint"
		}
	}

	windowK := cfg.ContextWindowK
	if windowK <= 0 {
		if inferred := InferWindowK(cfg.Model); inferred > 0 {
			windowK = inferred
			if local {
				reason += ", model size inferred " + strconv.Itoa(inferred) + "K"
			}
		} else if local {
			windowK = 16 // conservative default for an unnamed local model
			reason += ", conservative local default"
		} else {
			windowK = defaultWindowK
		}
	}
	if windowK > maxWindowK {
		windowK = maxWindowK
	}
	if override == StrategyAuto && !local && windowK <= localWindowCeilingK {
		// A small explicitly configured window on a cloud API still means a
		// small context budget: apply the local context strategy to it. An
		// explicit operator override always wins.
		local = true
		reason = "small configured window"
	}
	return ContextClass{Strategy: map[bool]string{true: StrategyLocal, false: StrategyCloud}[local], WindowK: windowK, Local: local, Reason: reason}
}

// CompactionFloorK returns the minimum window used by the compaction math.
func CompactionFloorK(cfg Config) int {
	if ClassifyContext(cfg).Local {
		return localCompactFloorK
	}
	return minWindowK
}
