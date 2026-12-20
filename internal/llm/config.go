package llm

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// Preset describes a provider `wazgo llm set` knows by name.
type Preset struct {
	Kind    string // wire protocol: openai, anthropic, gemini, ollama
	BaseURL string
	Model   string
	KeyEnv  string // vendor variable used when llm.json holds no key
}

// Presets are the provider names accepted by `wazgo llm set`.
var Presets = map[string]Preset{
	"openai":            {Kind: "openai", BaseURL: "https://api.openai.com/v1", Model: "gpt-4o-mini", KeyEnv: "OPENAI_API_KEY"},
	"deepseek":          {Kind: "openai", BaseURL: "https://api.deepseek.com/v1", Model: "deepseek-chat", KeyEnv: "DEEPSEEK_API_KEY"},
	"anthropic":         {Kind: "anthropic", BaseURL: "https://api.anthropic.com", Model: "claude-sonnet-4-5", KeyEnv: "ANTHROPIC_API_KEY"},
	"gemini":            {Kind: "gemini", BaseURL: "https://generativelanguage.googleapis.com/v1beta", Model: "gemini-2.5-flash-lite", KeyEnv: "GEMINI_API_KEY"},
	"ollama":            {Kind: "ollama", BaseURL: "http://127.0.0.1:11434", Model: "llama3.2"},
	"openai-compatible": {Kind: "openai"},
}

// FileConfig is the on-disk llm.json written by `wazgo llm set/off`.
type FileConfig struct {
	Provider string `json:"provider,omitempty"`
	BaseURL  string `json:"base_url,omitempty"`
	Model    string `json:"model,omitempty"`
	APIKey   string `json:"api_key,omitempty"`
	Disabled bool   `json:"disabled,omitempty"`
}

// Resolved is the provider wazgo will use and where each part came from.
type Resolved struct {
	Provider  *Provider // nil when no LLM is configured or it is turned off
	Name      string    // preset name, or "env" for WAZGO_LLM_*
	Source    string    // what selected the provider
	KeySource string    // where the API key came from
	Disabled  bool      // `wazgo llm off`
}

// ConfigPath returns $WAZGO_LLM_CONFIG, or ~/.config/wazgo/llm.json
// (%APPDATA%\wazgo\llm.json on Windows), next to aliases.json.
func ConfigPath() string {
	if p := strings.TrimSpace(os.Getenv("WAZGO_LLM_CONFIG")); p != "" {
		return p
	}
	if runtime.GOOS == "windows" {
		if appData := os.Getenv("APPDATA"); appData != "" {
			return filepath.Join(appData, "wazgo", "llm.json")
		}
	}
	if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
		return filepath.Join(xdg, "wazgo", "llm.json")
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".config", "wazgo", "llm.json")
}

// LoadFile reads llm.json; a missing file is an empty config.
func LoadFile() (FileConfig, error) {
	var cfg FileConfig
	path := ConfigPath()
	if path == "" {
		return cfg, nil
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return cfg, nil
	}
	if err != nil {
		return cfg, err
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return cfg, fmt.Errorf("%s: %w", path, err)
	}
	return cfg, nil
}

// SaveFile writes llm.json readable only by the user, since it may hold a key.
func SaveFile(cfg FileConfig) error {
	path := ConfigPath()
	if path == "" {
		return errors.New("cannot determine llm.json path")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Chmod(path, 0o600)
}

// Resolve picks the provider in this order: `wazgo llm off`, explicit
// WAZGO_LLM_* variables, llm.json, then vendor keys such as OPENAI_API_KEY.
// llm.json beats vendor keys because those are often set for other tools.
func Resolve() (Resolved, error) {
	file, err := LoadFile()
	if err != nil {
		return Resolved{}, err
	}
	if file.Disabled {
		return Resolved{Disabled: true, Source: ConfigPath()}, nil
	}
	if base := os.Getenv("WAZGO_LLM_BASE_URL"); base != "" {
		kind := envOr("WAZGO_LLM_KIND", "openai")
		if !validKind(kind) {
			return Resolved{}, fmt.Errorf("WAZGO_LLM_KIND: unknown llm protocol kind %q (want openai, anthropic, gemini, or ollama)", kind)
		}
		p := &Provider{
			Kind:    kind,
			BaseURL: base,
			Model:   envOr("WAZGO_LLM_MODEL", "gpt-4o-mini"),
			APIKey:  os.Getenv("WAZGO_LLM_API_KEY"),
		}
		return Resolved{Provider: p, Name: "env", Source: "$WAZGO_LLM_BASE_URL", KeySource: envKeySource("WAZGO_LLM_API_KEY")}, nil
	}
	if file.Provider != "" {
		preset, ok := Presets[file.Provider]
		if !ok {
			return Resolved{}, fmt.Errorf("%s: unknown provider %q", ConfigPath(), file.Provider)
		}
		p := &Provider{
			Kind:    preset.Kind,
			BaseURL: firstNonEmpty(file.BaseURL, preset.BaseURL),
			Model:   firstNonEmpty(file.Model, preset.Model),
			APIKey:  file.APIKey,
		}
		if file.Provider == "openai-compatible" && (p.BaseURL == "" || p.Model == "") {
			return Resolved{}, fmt.Errorf("%s: openai-compatible requires base_url and model", ConfigPath())
		}
		keySource := ConfigPath()
		if p.APIKey == "" && preset.KeyEnv != "" {
			p.APIKey = os.Getenv(preset.KeyEnv)
			keySource = envKeySource(preset.KeyEnv)
		} else if p.APIKey == "" {
			keySource = ""
		}
		return Resolved{Provider: p, Name: file.Provider, Source: ConfigPath(), KeySource: keySource}, nil
	}
	if p, name, keyEnv := vendorFromEnv(); p != nil {
		return Resolved{Provider: p, Name: name, Source: envKeySource(keyEnv), KeySource: envKeySource(keyEnv)}, nil
	}
	return Resolved{}, nil
}

// Load returns the provider to use, or nil when none is configured, it is
// turned off, or llm.json cannot be read.
func Load() *Provider {
	r, err := Resolve()
	if err != nil {
		return nil
	}
	return r.Provider
}

// vendorFromEnv maps well-known vendor variables to a provider.
func vendorFromEnv() (*Provider, string, string) {
	for _, name := range []string{"openai", "deepseek", "anthropic", "gemini"} {
		preset := Presets[name]
		key := os.Getenv(preset.KeyEnv)
		if key == "" {
			continue
		}
		base := preset.BaseURL
		if name == "openai" {
			base = envOr("OPENAI_BASE_URL", base)
		}
		model := envOr(strings.ToUpper(name)+"_MODEL", preset.Model)
		return &Provider{Kind: preset.Kind, BaseURL: base, Model: model, APIKey: key}, name, preset.KeyEnv
	}
	if os.Getenv("WAZGO_OLLAMA") == "1" || os.Getenv("OLLAMA_HOST") != "" {
		preset := Presets["ollama"]
		return &Provider{Kind: "ollama", BaseURL: envOr("OLLAMA_HOST", preset.BaseURL), Model: envOr("WAZGO_OLLAMA_MODEL", preset.Model)}, "ollama", ""
	}
	return nil, "", ""
}

// MaskKey shows enough of a key to recognise it without revealing it.
func MaskKey(key string) string {
	if key == "" {
		return ""
	}
	if len(key) <= 10 {
		return strings.Repeat("*", len(key))
	}
	return key[:3] + "…" + key[len(key)-4:]
}

func validKind(kind string) bool {
	switch kind {
	case "openai", "anthropic", "gemini", "ollama":
		return true
	}
	return false
}

func envKeySource(name string) string {
	if name == "" || os.Getenv(name) == "" {
		return ""
	}
	return "$" + name
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
