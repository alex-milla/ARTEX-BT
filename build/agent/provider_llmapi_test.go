package agent

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// recordingTransport keeps the request body it received.
type recordingTransport struct{ body string }

func (r *recordingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	b, _ := io.ReadAll(req.Body)
	r.body = string(b)
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("{}")), Header: http.Header{}, Request: req}, nil
}

func TestApplyLocalThinkingOff(t *testing.T) {
	const body = `{"model":"m","messages":[]}`
	send := func(host, thinking string) string {
		rec := &recordingTransport{}
		tr := quotaAwareTransport{base: rec, thinkingType: thinking}
		req := httptest.NewRequest(http.MethodPost, "http://"+host+"/v1/chat/completions", strings.NewReader(body))
		if _, err := tr.RoundTrip(req); err != nil {
			t.Fatal(err)
		}
		return rec.body
	}
	if got := send("127.0.0.1:8080", "disabled"); !strings.Contains(got, `"chat_template_kwargs"`) {
		t.Errorf("local disabled thinking must add the template switch: %s", got)
	}
	if got := send("10.0.0.198:8080", "disabled"); !strings.Contains(got, `"enable_thinking":false`) {
		t.Errorf("LAN disabled thinking must add the template switch: %s", got)
	}
	if got := send("api.openai.com:443", "disabled"); strings.Contains(got, "chat_template_kwargs") {
		t.Errorf("cloud host must not get the template switch: %s", got)
	}
	if got := send("127.0.0.1:8080", "enabled"); strings.Contains(got, "chat_template_kwargs") {
		t.Errorf("enabled thinking must not get the switch: %s", got)
	}
	if got := send("127.0.0.1:8080", "disabled"); got == body {
		t.Errorf("body was not rewritten")
	}
}

func TestNormalizeOllamaBaseURL(t *testing.T) {
	cases := []struct{ in, want string }{
		{"", DefaultOllamaBaseURL},
		{"http://host:11434", "http://host:11434/v1"},
		{"http://host:11434/", "http://host:11434/v1"},
		{"http://host:11434/v1", "http://host:11434/v1"},
		{"http://host:11434/api/chat", "http://host:11434/v1"},
		{"http://host:11434/api/tags", "http://host:11434/v1"},
		{"http://host:11434/v1/chat/completions", "http://host:11434/v1"},
		{"http://host:11434/chat/completions", "http://host:11434/v1"},
	}
	for _, c := range cases {
		if got := normalizeOllamaBaseURL(c.in); got != c.want {
			t.Errorf("normalizeOllamaBaseURL(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestNormalizeOpenAICompatibleBaseURL(t *testing.T) {
	cases := []struct{ in, want string }{
		{"http://10.0.0.198:8080", "http://10.0.0.198:8080"},
		{"http://10.0.0.198:8080/v1/", "http://10.0.0.198:8080/v1"},
		{"http://10.0.0.198:8080/v1/chat/completions", "http://10.0.0.198:8080/v1"},
		{"https://api.openai.com/v1/responses", "https://api.openai.com/v1"},
		{"https://generativelanguage.googleapis.com", "https://generativelanguage.googleapis.com/v1beta/openai"},
		{"https://generativelanguage.googleapis.com/v1beta", "https://generativelanguage.googleapis.com/v1beta/openai"},
		{"https://generativelanguage.googleapis.com/v1beta/openai", "https://generativelanguage.googleapis.com/v1beta/openai"},
		{"https://api.example.com/custom", "https://api.example.com/custom"},
	}
	for _, c := range cases {
		if got := normalizeOpenAICompatibleBaseURL(c.in); got != c.want {
			t.Errorf("normalizeOpenAICompatibleBaseURL(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestProviderErrorText(t *testing.T) {
	html := `<!DOCTYPE html><html><head><title>502 Bad Gateway</title></head><body>proxy</body></html>`
	if got := ProviderErrorText(html); got != "the server returned an HTML page: 502 Bad Gateway" {
		t.Errorf("html = %q", got)
	}
	ctxErr := `{"error":{"message":"request exceeds context","code":400},"n_prompt_tokens":2100,"n_ctx":1536}`
	if got := ProviderErrorText(ctxErr); got != ctxErr+` [n_prompt_tokens=2100, n_ctx=1536]` {
		t.Errorf("context error = %q", got)
	}
	plain := "LLM API Error (401): unauthorized"
	if got := ProviderErrorText(plain); got != plain {
		t.Errorf("plain text changed: %q", got)
	}
}
