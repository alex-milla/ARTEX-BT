package server

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Helpers for the model listing (POST /api/llm/models): suggesting a chat model,
// deriving a context window from the provider metadata or from a local server,
// and a conservative window for well-known cloud models. Mirrors the reference
// behaviour documented in md/llm-api.md (sections 3.1, 5.4 and 13.1).

// pickSuggestedChatModel returns the first model that looks like a chat model,
// skipping embeddings, rerankers, speech and image generators: the first id of a
// multi-model cloud listing is often not a chat model. Falls back to the first
// id when every model looks non-chat.
func pickSuggestedChatModel(models []string) string {
	for _, m := range models {
		if !isNonChatModel(m) {
			return m
		}
	}
	if len(models) > 0 {
		return models[0]
	}
	return ""
}

func isNonChatModel(id string) bool {
	m := strings.ToLower(id)
	for _, marker := range []string{
		"embed", "bge-", "rerank", "whisper", "tts", "moderation",
		"dall-e", "imagen", "stable-diffusion", "clip",
	} {
		if strings.Contains(m, marker) {
			return true
		}
	}
	return false
}

// knownContextWindowK is a conservative window (K tokens) for well-known cloud
// models when the provider does not publish one in its model list.
func knownContextWindowK(model string) int {
	m := strings.ToLower(model)
	switch {
	case strings.Contains(m, "gemini"):
		return 1000
	case strings.Contains(m, "claude"):
		return 200
	case strings.Contains(m, "gpt-4.1"):
		return 1000
	case strings.Contains(m, "gpt-4o"):
		return 128
	case strings.Contains(m, "gpt-5"), strings.Contains(m, "o1"), strings.Contains(m, "o3"), strings.Contains(m, "o4"):
		return 200
	case strings.Contains(m, "mistral"), strings.Contains(m, "llama"), strings.Contains(m, "nvidia"):
		return 128
	}
	return 0
}

// isLocalModelHost reports whether rawURL points at a loopback or private host
// (the operator's own LM server), where probing /props is worthwhile.
func isLocalModelHost(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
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
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast()
}

// probeServerContext reads the real context window from a llama.cpp server
// (GET /props, 3 s bound). It returns 0 when the endpoint does not answer with
// numbers, which is the normal case for Ollama and cloud APIs.
func probeServerContext(ctx context.Context, client *http.Client, baseURL string) int {
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || u.Host == "" {
		return 0
	}
	u.Path = "/props"
	u.RawQuery = ""
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return 0
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0
	}
	var body struct {
		NCtx    int `json:"n_ctx"`
		Default struct {
			NCtx       int `json:"n_ctx"`
			NCtxPerSeq int `json:"n_ctx_per_seq"`
		} `json:"default_generation_settings"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&body); err != nil {
		return 0
	}
	n := body.Default.NCtxPerSeq
	if n <= 0 {
		n = body.Default.NCtx
	}
	if n <= 0 {
		n = body.NCtx
	}
	if n <= 0 {
		return 0
	}
	return (n + 999) / 1000
}
