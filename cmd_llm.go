package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/meimingqi222/wazgo/internal/llm"
	"golang.org/x/term"
)

const llmUsage = `usage:
  wazgo llm set <provider> [--model M] [--base-url U]   save provider; asks for the API key
  wazgo llm show                                      show the active provider (key masked)
  wazgo llm test                                      send one real request and report it
  wazgo llm off                                       turn the LLM tier off (set turns it on)
providers: `

func cmdLLM(args []string) error {
	if len(args) == 0 {
		return errors.New(llmUsage + presetNames())
	}
	switch args[0] {
	case "set":
		return cmdLLMSet(args[1:])
	case "show":
		return cmdLLMShow()
	case "test":
		return cmdLLMTest()
	case "off":
		return cmdLLMOff()
	}
	return fmt.Errorf("unknown llm command %q\n%s%s", args[0], llmUsage, presetNames())
}

func presetNames() string {
	names := make([]string, 0, len(llm.Presets))
	for n := range llm.Presets {
		names = append(names, n)
	}
	sort.Strings(names)
	return strings.Join(names, ", ")
}

func cmdLLMSet(args []string) error {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return errors.New("llm set needs a provider: " + presetNames())
	}
	name := args[0]
	preset, ok := llm.Presets[name]
	if !ok {
		return fmt.Errorf("unknown provider %q (choose from %s)", name, presetNames())
	}
	fs := flag.NewFlagSet("llm set", flag.ContinueOnError)
	model := fs.String("model", "", "model name (default: "+preset.Model+")")
	baseURL := fs.String("base-url", "", "API base URL (default: "+preset.BaseURL+")")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if name == "openai-compatible" && (*baseURL == "" || *model == "") {
		return errors.New("openai-compatible needs --base-url and --model")
	}

	old, err := llm.LoadFile()
	if err != nil {
		return err
	}
	cfg := llm.FileConfig{Provider: name, BaseURL: *baseURL, Model: *model}
	if name != "ollama" {
		key, err := readAPIKey(name, preset.KeyEnv, old.Provider == name && old.APIKey != "")
		if err != nil {
			return err
		}
		switch {
		case key != "":
			cfg.APIKey = key
		case old.Provider == name:
			cfg.APIKey = old.APIKey // Enter keeps the saved key
		case preset.KeyEnv == "" || os.Getenv(preset.KeyEnv) == "":
			return fmt.Errorf("no API key given for %s", name)
		}
	}
	if err := llm.SaveFile(cfg); err != nil {
		return err
	}
	fmt.Printf("Saved %s to %s.\n", name, llm.ConfigPath())
	if os.Getenv("WAZGO_LLM_BASE_URL") != "" {
		fmt.Println("Note: $WAZGO_LLM_BASE_URL is set and takes precedence; unset it to use this provider.")
	}
	fmt.Println("Run `wazgo llm test` to check it.")
	return nil
}

// readAPIKey reads the key without echo from a terminal, or as one line from
// piped stdin, so it never lands in shell history.
func readAPIKey(name, keyEnv string, haveSaved bool) (string, error) {
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil {
			if errors.Is(err, io.EOF) {
				return strings.TrimSpace(line), nil
			}
			return "", err
		}
		return strings.TrimSpace(line), nil
	}
	hint := ""
	switch {
	case haveSaved:
		hint = ", Enter keeps the saved key"
	case keyEnv != "" && os.Getenv(keyEnv) != "":
		hint = ", Enter uses $" + keyEnv
	}
	fmt.Fprintf(os.Stderr, "API key for %s (input hidden%s): ", name, hint)
	b, err := term.ReadPassword(fd)
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(b)), nil
}

func cmdLLMShow() error {
	r, err := llm.Resolve()
	if err != nil {
		return err
	}
	fmt.Printf("config:   %s\n", llm.ConfigPath())
	switch {
	case r.Disabled:
		fmt.Println("status:   off (`wazgo llm set <provider>` turns it back on)")
		return nil
	case r.Provider == nil:
		fmt.Println("status:   not configured (`wazgo llm set deepseek`, for example)")
		return nil
	}
	p := r.Provider
	fmt.Printf("status:   on, from %s\n", r.Source)
	fmt.Printf("provider: %s (%s protocol)\n", r.Name, p.Kind)
	fmt.Printf("base url: %s\n", p.BaseURL)
	fmt.Printf("model:    %s\n", p.Model)
	switch {
	case p.APIKey != "":
		fmt.Printf("api key:  %s (from %s)\n", llm.MaskKey(p.APIKey), r.KeySource)
	case p.Kind == "ollama":
		fmt.Println("api key:  not needed")
	default:
		fmt.Println("api key:  missing")
	}
	return nil
}

func cmdLLMTest() error {
	r, err := llm.Resolve()
	if err != nil {
		return err
	}
	if r.Provider == nil {
		if r.Disabled {
			return errors.New("LLM is off; run `wazgo llm set <provider>` first")
		}
		return errors.New("no LLM configured; run `wazgo llm set <provider>` first")
	}
	p := *r.Provider
	p.Timeout = 20 * time.Second // a cold first request can be slow; predictions use the short budget
	cwd, _ := os.Getwd()
	prompt := llm.BuildPrompt([]string{"git status", "git add -A"}, cwd, "")
	fmt.Printf("Asking %s (%s) for a prediction after `git status; git add -A`...\n", r.Name, p.Model)
	start := time.Now()
	out, err := p.Complete(prompt)
	elapsed := time.Since(start).Round(time.Millisecond)
	if err != nil {
		return fmt.Errorf("request failed after %s: %v", elapsed, err)
	}
	fmt.Printf("OK in %s: %s\n", elapsed, out)
	if budget := os.Getenv("WAZGO_LLM_TIMEOUT_MS"); budget == "" && elapsed > 2500*time.Millisecond {
		fmt.Println("Note: slower than the 2.5s prediction budget; raise WAZGO_LLM_TIMEOUT_MS or pick a faster model.")
	}
	return nil
}

func cmdLLMOff() error {
	cfg, err := llm.LoadFile()
	if err != nil {
		return err
	}
	cfg.Disabled = true
	if err := llm.SaveFile(cfg); err != nil {
		return err
	}
	fmt.Println("LLM tier is off, including API keys in the environment.")
	return nil
}
