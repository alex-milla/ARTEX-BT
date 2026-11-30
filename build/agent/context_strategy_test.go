package agent

import "testing"

func TestIsLocalEndpoint(t *testing.T) {
	cases := []struct {
		format, base string
		want         bool
	}{
		{string(FormatOllama), "", true},
		{string(llmFormatOpenAI), "", false},
		{"openai", "http://127.0.0.1:11434/v1", true},
		{"openai", "http://localhost:8080/v1", true},
		{"openai", "http://10.0.0.5:8000/v1", true},
		{"openai", "http://192.168.1.10:8080/v1", true},
		{"openai", "http://host.docker.internal:11434/v1", true},
		{"openai", "https://api.openai.com/v1", false},
		{"anthropic", "https://api.anthropic.com", false},
		{"openai", "http://169.254.169.254/v1", true},
	}
	for _, tc := range cases {
		got := IsLocalEndpoint(tc.base, llmFormat(tc.format))
		if got != tc.want {
			t.Errorf("IsLocalEndpoint(%q, %q) = %v, want %v", tc.format, tc.base, got, tc.want)
		}
	}
}

// llmFormatOpenAI keeps the empty-base case readable without importing norma's llm here.
const llmFormatOpenAI = "openai"

func TestInferWindowK(t *testing.T) {
	cases := map[string]int{
		"qwen2.5:3b":        8,
		"llama3.1:8b":       16,
		"qwen3:14b":         32,
		"gemma-3-27b-it":    64,
		"claude-sonnet-4-5": 0,
		"gpt-5":             0,
		"":                  0,
	}
	for model, want := range cases {
		if got := InferWindowK(model); got != want {
			t.Errorf("InferWindowK(%q) = %d, want %d", model, got, want)
		}
	}
}

func TestClassifyContext(t *testing.T) {
	t.Setenv("ARTEX_CONTEXT_STRATEGY", "auto")

	local := ClassifyContext(Config{Format: FormatOllama, Model: "qwen2.5:7b"})
	if !local.Local || local.WindowK != 16 || local.Strategy != StrategyLocal {
		t.Fatalf("ollama local = %+v", local)
	}
	if got := (Config{Format: FormatOllama, Model: "qwen2.5:7b"}).CompactionWindow(); got != 16_000 {
		t.Fatalf("local compaction window = %d, want 16000", got)
	}

	cloud := ClassifyContext(Config{Format: "anthropic", BaseURL: "https://api.anthropic.com", Model: "claude-sonnet-4"})
	if cloud.Local || cloud.WindowK != defaultWindowK || cloud.Strategy != StrategyCloud {
		t.Fatalf("cloud = %+v", cloud)
	}
	if got := (Config{Format: "anthropic"}).CompactionWindow(); got != 200_000 {
		t.Fatalf("cloud compaction window = %d, want 200000", got)
	}

	smallCloud := ClassifyContext(Config{Format: "openai", BaseURL: "https://api.example.com/v1", Model: "small", ContextWindowK: 16})
	if !smallCloud.Local || smallCloud.WindowK != 16 {
		t.Fatalf("small configured window should use local strategy: %+v", smallCloud)
	}

	t.Setenv("ARTEX_CONTEXT_STRATEGY", "cloud")
	forced := ClassifyContext(Config{Format: FormatOllama, Model: "qwen2.5:7b"})
	if forced.Local || forced.WindowK != 16 {
		t.Fatalf("explicit cloud override = %+v", forced)
	}

	// Per-profile override wins over the process-wide env override.
	perProfile := ClassifyContext(Config{Format: FormatOllama, Model: "qwen2.5:7b", ContextStrategy: StrategyLocal})
	if !perProfile.Local || perProfile.Strategy != StrategyLocal {
		t.Fatalf("per-profile local override = %+v", perProfile)
	}
	for _, bad := range []string{"", "magic", "AUTO"} {
		if got := NormalizeStrategy(bad); got != StrategyAuto {
			t.Errorf("NormalizeStrategy(%q) = %q, want auto", bad, got)
		}
	}
}

func TestCachePrefixAutoForLocalWindows(t *testing.T) {
	t.Setenv(CachePrefixEnv, "")
	if !cachePrefixEnabled(32_000) {
		t.Fatal("a 32K local window must enable the KV prefix split")
	}
	if cachePrefixEnabled(200_000) {
		t.Fatal("a 200K cloud window must keep the legacy layout")
	}
	t.Setenv(CachePrefixEnv, "0")
	if cachePrefixEnabled(32_000) {
		t.Fatal("explicit ARTEX_CACHE_PREFIX=0 must disable the split")
	}
}
