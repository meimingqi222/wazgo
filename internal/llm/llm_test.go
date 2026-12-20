package llm

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCleanResponse(t *testing.T) {
	cases := map[string]string{
		"git push\n":                "git push",
		"`git push`":                "git push",
		"\"git push\"":              "git push",
		"'git push'":                "git push",
		"$ git push":                "git push",
		"git push\ngit pull":        "git push",
		"  git push  \n":            "git push",
		"docker compose up -d":      "docker compose up -d",
		"`git checkout -b feature`": "git checkout -b feature",
		"git commit -m 'fix bug'":   "git commit -m 'fix bug'",
		"find . -name '*.go'":       "find . -name '*.go'",
		"echo \"done\"":             "echo \"done\"",
		"'git' 'status'":            "'git' 'status'",
		"\"git\" \"status\"":        "\"git\" \"status\"",
		"`git push":                 "git push",
		"\"git push":                "git push",
		"'git push":                 "git push",
		"git push`":                 "git push",
		"git push\"":                "git push",
		"git push'":                 "git push",
		"git commit -m 'x'":         "git commit -m 'x'",
		"`git push` extra":          "`git push` extra",
	}
	for in, want := range cases {
		if got := cleanResponse(in); got != want {
			t.Errorf("cleanResponse(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestBuildPrompt(t *testing.T) {
	p := BuildPrompt([]string{"git status", "git add ."}, "/repo", "")
	if !strings.Contains(p, "$ git status") || !strings.Contains(p, "Current directory: /repo") {
		t.Fatalf("prompt missing context: %s", p)
	}
	if strings.Contains(p, "started typing") {
		t.Fatal("empty prefix must not include the typing hint")
	}
	p2 := BuildPrompt(nil, "/repo", "git ch")
	if !strings.Contains(p2, "started typing: git ch") {
		t.Fatal("prefix hint missing")
	}
}

func TestOpenAIWireFormat(t *testing.T) {
	var gotAuth, gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		raw, _ := io.ReadAll(r.Body)
		gotBody = string(raw)
		w.Write([]byte(`{"choices":[{"message":{"content":"git push"}}]}`))
	}))
	defer srv.Close()
	p := &Provider{Kind: "openai", BaseURL: srv.URL, Model: "test-model", APIKey: "sk-test"}
	out, err := p.Complete("prompt text")
	if err != nil || out != "git push" {
		t.Fatalf("got %q err %v", out, err)
	}
	if gotAuth != "Bearer sk-test" {
		t.Fatalf("bad auth header %q", gotAuth)
	}
	if !strings.Contains(gotBody, `"model":"test-model"`) || !strings.Contains(gotBody, "prompt text") {
		t.Fatalf("bad body %s", gotBody)
	}
	if !strings.Contains(gotBody, `"role":"system"`) {
		t.Fatal("system prompt missing")
	}
}

func TestAnthropicWireFormat(t *testing.T) {
	var gotKey, gotVersion, gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/v1/messages") {
			t.Errorf("bad path %s", r.URL.Path)
		}
		gotKey = r.Header.Get("x-api-key")
		gotVersion = r.Header.Get("anthropic-version")
		raw, _ := io.ReadAll(r.Body)
		gotBody = string(raw)
		w.Write([]byte(`{"content":[{"text":"cargo test"}]}`))
	}))
	defer srv.Close()
	p := &Provider{Kind: "anthropic", BaseURL: srv.URL, Model: "claude-test", APIKey: "key"}
	out, err := p.Complete("p")
	if err != nil || out != "cargo test" {
		t.Fatalf("got %q err %v", out, err)
	}
	if gotKey != "key" || gotVersion == "" {
		t.Fatalf("bad headers %q %q", gotKey, gotVersion)
	}
	if !strings.Contains(gotBody, `"system"`) {
		t.Fatal("system field missing")
	}
}

func TestGeminiWireFormat(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.URL.Path, "/models/gemini-test:generateContent") {
			t.Errorf("bad path %s", r.URL.Path)
		}
		if r.URL.Query().Get("key") != "gk" {
			t.Errorf("missing key query param")
		}
		w.Write([]byte(`{"candidates":[{"content":{"parts":[{"text":"ls -la"}]}}]}`))
	}))
	defer srv.Close()
	p := &Provider{Kind: "gemini", BaseURL: srv.URL, Model: "gemini-test", APIKey: "gk"}
	out, err := p.Complete("p")
	if err != nil || out != "ls -la" {
		t.Fatalf("got %q err %v", out, err)
	}
}

func TestGeminiEscapesQueryAndModel(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("key") != "a&b+c" {
			t.Errorf("escaped key decoded incorrectly: %q", r.URL.RawQuery)
		}
		if r.URL.EscapedPath() != "/models/a%2Fb:generateContent" {
			t.Errorf("bad escaped model path %s", r.URL.EscapedPath())
		}
		w.Write([]byte(`{"candidates":[{"content":{"parts":[{"text":"ls"}]}}]}`))
	}))
	defer srv.Close()
	p := &Provider{Kind: "gemini", BaseURL: srv.URL, Model: "a/b", APIKey: "a&b+c"}
	if _, err := p.Complete("p"); err != nil {
		t.Fatal(err)
	}
}

func TestUnknownProviderKind(t *testing.T) {
	p := &Provider{Kind: "antropic", BaseURL: "http://example.invalid", Model: "m"}
	if _, err := p.Complete("p"); err == nil || !strings.Contains(err.Error(), "unknown llm protocol") {
		t.Fatalf("expected unknown protocol error, got %v", err)
	}
}

func TestOllamaWireFormat(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/generate" {
			t.Errorf("bad path %s", r.URL.Path)
		}
		w.Write([]byte(`{"response":"make build"}`))
	}))
	defer srv.Close()
	p := &Provider{Kind: "ollama", BaseURL: srv.URL, Model: "llama"}
	out, err := p.Complete("p")
	if err != nil || out != "make build" {
		t.Fatalf("got %q err %v", out, err)
	}
}

func TestErrorOnHTTPFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(500)
	}))
	defer srv.Close()
	p := &Provider{Kind: "openai", BaseURL: srv.URL, Model: "m"}
	if _, err := p.Complete("p"); err == nil {
		t.Fatal("expected error on http 500")
	}
}

func TestErrorOnMalformedResponse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"unexpected":true}`))
	}))
	defer srv.Close()
	p := &Provider{Kind: "openai", BaseURL: srv.URL, Model: "m"}
	if _, err := p.Complete("p"); err == nil {
		t.Fatal("expected error on empty choices")
	}
}

func TestConfigFromEnvPriority(t *testing.T) {
	t.Setenv("WAZGO_LLM_BASE_URL", "http://x")
	t.Setenv("WAZGO_LLM_MODEL", "custom")
	if p := ConfigFromEnv(); p == nil || p.Model != "custom" || p.Kind != "openai" {
		t.Fatal("explicit config broken")
	}
}

func TestConfigFromEnvVendorKeys(t *testing.T) {
	t.Setenv("DEEPSEEK_API_KEY", "")
	t.Setenv("OPENAI_API_KEY", "sk-x")
	p := ConfigFromEnv()
	if p == nil || p.Kind != "openai" || p.APIKey != "sk-x" {
		t.Fatal("openai key config broken")
	}
}

func TestConfigNoneWithoutKeys(t *testing.T) {
	// Sessions may carry real vendor keys in the environment; force them empty.
	for _, k := range []string{"OPENAI_API_KEY", "DEEPSEEK_API_KEY", "ANTHROPIC_API_KEY", "GEMINI_API_KEY", "WAZGO_OLLAMA", "OLLAMA_HOST", "WAZGO_LLM_BASE_URL"} {
		t.Setenv(k, "")
	}
	if p := ConfigFromEnv(); p != nil {
		t.Fatal("expected nil provider")
	}
}

func TestJSONBodyShapes(t *testing.T) {
	// Guard against accidental wire-format regressions: the exact JSON keys
	// each provider expects.
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		json.Unmarshal(raw, &body)
		w.Write([]byte(`{"choices":[{"message":{"content":"x"}}]}`))
	}))
	defer srv.Close()
	p := &Provider{Kind: "openai", BaseURL: srv.URL, Model: "m"}
	p.Complete("user prompt")
	msgs, ok := body["messages"].([]any)
	if !ok || len(msgs) != 2 {
		t.Fatalf("openai messages shape wrong: %v", body)
	}
	if _, ok := body["temperature"]; !ok {
		t.Fatal("temperature missing")
	}
}
