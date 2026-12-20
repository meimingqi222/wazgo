package llm

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// isolate points llm.json at a temp file and clears every variable Resolve reads.
func isolate(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "llm.json")
	t.Setenv("WAZGO_LLM_CONFIG", path)
	for _, k := range []string{"WAZGO_LLM_BASE_URL", "WAZGO_LLM_API_KEY", "WAZGO_LLM_MODEL", "WAZGO_LLM_KIND",
		"OPENAI_API_KEY", "OPENAI_BASE_URL", "OPENAI_MODEL", "DEEPSEEK_API_KEY", "DEEPSEEK_MODEL",
		"ANTHROPIC_API_KEY", "ANTHROPIC_MODEL", "GEMINI_API_KEY", "GEMINI_MODEL", "WAZGO_OLLAMA", "OLLAMA_HOST"} {
		t.Setenv(k, "")
	}
	return path
}

func TestResolvePriority(t *testing.T) {
	isolate(t)
	t.Setenv("OPENAI_API_KEY", "sk-openai")

	// Vendor key alone.
	if r, _ := Resolve(); r.Provider == nil || r.Name != "openai" {
		t.Fatalf("vendor key: got %+v", r)
	}

	// llm.json beats a vendor key set for some other tool.
	if err := SaveFile(FileConfig{Provider: "deepseek", APIKey: "sk-file"}); err != nil {
		t.Fatal(err)
	}
	r, err := Resolve()
	if err != nil || r.Name != "deepseek" || r.Provider.APIKey != "sk-file" || r.Provider.BaseURL != "https://api.deepseek.com/v1" {
		t.Fatalf("llm.json: got %+v, %v", r, err)
	}

	// Explicit WAZGO_LLM_* beats llm.json.
	t.Setenv("WAZGO_LLM_BASE_URL", "http://local")
	if r, _ := Resolve(); r.Name != "env" || r.Provider.BaseURL != "http://local" {
		t.Fatalf("WAZGO_LLM_BASE_URL: got %+v", r)
	}

	// `off` beats everything.
	if err := SaveFile(FileConfig{Provider: "deepseek", Disabled: true}); err != nil {
		t.Fatal(err)
	}
	if r, _ := Resolve(); r.Provider != nil || !r.Disabled || Load() != nil {
		t.Fatalf("off: got %+v", r)
	}
}

func TestResolveFileWithoutKeyUsesVendorVariable(t *testing.T) {
	isolate(t)
	t.Setenv("DEEPSEEK_API_KEY", "sk-env")
	if err := SaveFile(FileConfig{Provider: "deepseek", Model: "deepseek-reasoner"}); err != nil {
		t.Fatal(err)
	}
	r, err := Resolve()
	if err != nil || r.Provider.APIKey != "sk-env" || r.KeySource != "$DEEPSEEK_API_KEY" || r.Provider.Model != "deepseek-reasoner" {
		t.Fatalf("got %+v, %v", r, err)
	}
}

func TestResolveRejectsUnknownProvider(t *testing.T) {
	path := isolate(t)
	if err := os.WriteFile(path, []byte(`{"provider":"nope"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Resolve(); err == nil {
		t.Fatal("expected an error for an unknown provider")
	}
}

func TestResolveRejectsInvalidLLMKind(t *testing.T) {
	isolate(t)
	t.Setenv("WAZGO_LLM_BASE_URL", "http://local")
	t.Setenv("WAZGO_LLM_KIND", "OpenAI")
	if _, err := Resolve(); err == nil {
		t.Fatal("expected an error for an unknown WAZGO_LLM_KIND")
	}
}

func TestResolveRejectsIncompleteOpenAICompatible(t *testing.T) {
	path := isolate(t)
	if err := os.WriteFile(path, []byte(`{"provider":"openai-compatible"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Resolve(); err == nil {
		t.Fatal("expected an error for an openai-compatible config without base_url/model")
	}
}

func TestSaveFileIsPrivate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permissions")
	}
	path := isolate(t)
	if err := SaveFile(FileConfig{Provider: "openai", APIKey: "sk-secret"}); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("llm.json mode = %o, want 600", perm)
	}
}

func TestMaskKey(t *testing.T) {
	if got := MaskKey("sk-1234567890abcd"); got != "sk-…abcd" {
		t.Fatalf("MaskKey = %q", got)
	}
	if got := MaskKey("short"); got != "*****" {
		t.Fatalf("MaskKey short = %q", got)
	}
}
