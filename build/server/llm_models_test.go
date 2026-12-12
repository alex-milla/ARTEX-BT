package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
)

func TestPickSuggestedChatModel(t *testing.T) {
	models := []string{"text-embedding-3-large", "bge-reranker-v2", "gpt-4o-mini", "whisper-1"}
	if got := pickSuggestedChatModel(models); got != "gpt-4o-mini" {
		t.Fatalf("suggested = %q, want gpt-4o-mini", got)
	}
	if got := pickSuggestedChatModel(nil); got != "" {
		t.Fatalf("empty list = %q", got)
	}
}

func TestKnownContextWindowK(t *testing.T) {
	cases := map[string]int{
		"gemini-2.5-flash": 1000,
		"claude-sonnet-4":  200,
		"gpt-4o":           128,
		"gpt-4.1":          1000,
		"gpt-5":            200,
		"unknown-model":    0,
	}
	for model, want := range cases {
		if got := knownContextWindowK(model); got != want {
			t.Errorf("knownContextWindowK(%q) = %d, want %d", model, got, want)
		}
	}
}

func TestIsLocalModelHost(t *testing.T) {
	for _, raw := range []string{"http://127.0.0.1:8080", "http://10.0.0.198:8080", "http://localhost:11434", "http://[::1]:8080"} {
		if !isLocalModelHost(raw) {
			t.Errorf("%s should be local", raw)
		}
	}
	for _, raw := range []string{"https://api.openai.com", "https://generativelanguage.googleapis.com", ""} {
		if isLocalModelHost(raw) {
			t.Errorf("%s should not be local", raw)
		}
	}
}

func TestProbeServerContext(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/props" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"n_ctx":131072,"default_generation_settings":{"n_ctx":131072,"n_ctx_per_seq":32768}}`))
	}))
	defer srv.Close()
	if got := probeServerContext(context.Background(), srv.Client(), srv.URL); got != 33 {
		t.Fatalf("probe = %d, want 33 (n_ctx_per_seq wins, rounded up)", got)
	}
}

// The listing returns a chat suggestion, the per-model context metadata and the
// /props window of a local server.
func TestListModelsSuggestedAndContext(t *testing.T) {
	skipWithoutDSN(t)
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/props":
			_, _ = w.Write([]byte(`{"default_generation_settings":{"n_ctx":65536}}`))
		default:
			_, _ = w.Write([]byte(`{"data":[{"id":"nomic-embed-text"},{"id":"qwen2.5:14b","context_length":32768}]}`))
		}
	}))
	t.Cleanup(fake.Close)

	m, err := NewManager(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.Close() })
	if m.pg == nil {
		t.Skip("no PostgreSQL")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s := New(ctx, m, t.TempDir(), t.TempDir(), t.TempDir())
	s.allowLoopbackModels = true

	list := func(provider string) map[string]any {
		body, _ := json.Marshal(map[string]any{"provider": provider, "base_url": fake.URL, "api_key": "sk-test"})
		req := httptest.NewRequest(http.MethodPost, "/api/llm/models", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		s.pgListModels(rec, req)
		var resp map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("bad response %s: %v", rec.Body.String(), err)
		}
		return resp
	}

	resp := list("openai")
	if resp["ok"] != true {
		t.Fatalf("listing failed: %v", resp)
	}
	if resp["suggested"] != "qwen2.5:14b" {
		t.Fatalf("suggested = %v", resp["suggested"])
	}
	// qwen2.5:14b declares 32768, so the /props probe is not needed for it.
	if resp["context"] != float64(32) {
		t.Fatalf("context = %v, want 32", resp["context"])
	}

	// No per-model metadata: the local /props window is used.
	fake2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/props" {
			_, _ = w.Write([]byte(`{"default_generation_settings":{"n_ctx":65536}}`))
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"local-model"}]}`))
	}))
	t.Cleanup(fake2.Close)
	body, _ := json.Marshal(map[string]any{"provider": "openai", "base_url": fake2.URL, "api_key": "sk-test"})
	req := httptest.NewRequest(http.MethodPost, "/api/llm/models", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	s.pgListModels(rec, req)
	var resp2 map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &resp2)
	if resp2["context"] != float64(66) {
		t.Fatalf("props context = %v, want 66 (65536 rounded up)", resp2["context"])
	}
}

// When /v1/models is absent, Ollama's native /api/tags supplies the model list.
func TestListModelsOllamaTagsFallback(t *testing.T) {
	skipWithoutDSN(t)
	var paths []string
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		switch r.URL.Path {
		case "/api/tags":
			_, _ = w.Write([]byte(`{"models":[{"name":"llama3.2:3b"},{"name":"qwen3:8b"}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(fake.Close)

	m, err := NewManager(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.Close() })
	if m.pg == nil {
		t.Skip("no PostgreSQL")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s := New(ctx, m, t.TempDir(), t.TempDir(), t.TempDir())
	s.allowLoopbackModels = true

	body, _ := json.Marshal(map[string]any{"provider": "ollama", "base_url": fake.URL, "api_key": ""})
	req := httptest.NewRequest(http.MethodPost, "/api/llm/models", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	s.pgListModels(rec, req)
	var resp struct {
		OK     bool     `json:"ok"`
		Models []string `json:"models"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if !resp.OK || !slices.Equal(resp.Models, []string{"llama3.2:3b", "qwen3:8b"}) {
		t.Fatalf("tags fallback = %+v (paths %v)", resp, paths)
	}
}
