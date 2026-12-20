// Package llm provides a minimal multi-provider completion client used for
// the LLM prediction tier. Supported wire protocols: OpenAI-compatible chat
// completions (also DeepSeek/Groq/OpenRouter/xAI/LM Studio/vLLM), Anthropic
// messages, Gemini generateContent, and native Ollama.
package llm

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

const systemPrompt = "You are a shell command predictor. Respond with ONLY the predicted command, nothing else. No explanation, no quotes, no markdown."

// Provider is a configured LLM endpoint.
type Provider struct {
	Kind       string // openai, anthropic, gemini, ollama
	BaseURL    string
	Model      string
	APIKey     string
	Timeout    time.Duration
	HTTPClient *http.Client
}

// ConfigFromEnv builds a provider from environment variables alone, or nil.
// Priority: WAZGO_LLM_* explicit config, then well-known vendor keys. Most
// callers want Load, which also honours llm.json and `wazgo llm off`.
func ConfigFromEnv() *Provider {
	if base := os.Getenv("WAZGO_LLM_BASE_URL"); base != "" {
		return &Provider{
			Kind:    envOr("WAZGO_LLM_KIND", "openai"),
			BaseURL: base,
			Model:   envOr("WAZGO_LLM_MODEL", "gpt-4o-mini"),
			APIKey:  os.Getenv("WAZGO_LLM_API_KEY"),
		}
	}
	p, _, _ := vendorFromEnv()
	return p
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

// BuildPrompt formats the prediction prompt from recent commands and context.
func BuildPrompt(recentCommands []string, cwd, prefix string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Current directory: %s\n", cwd)
	b.WriteString("Recent commands (oldest first):\n")
	for _, c := range recentCommands {
		fmt.Fprintf(&b, "$ %s\n", c)
	}
	if prefix != "" {
		fmt.Fprintf(&b, "\nThe user has started typing: %s\nComplete it to a full command. It must start with exactly that text.\n", prefix)
	} else {
		b.WriteString("\nPredict the single next command the user is most likely to run.\n")
	}
	return b.String()
}

// Interactive use demands a short budget: ghost text that arrives seconds
// late is worthless. WAZGO_LLM_TIMEOUT_MS overrides the default.
func timeoutFromEnv() time.Duration {
	if v := os.Getenv("WAZGO_LLM_TIMEOUT_MS"); v != "" {
		if ms, err := strconv.Atoi(v); err == nil && ms > 0 {
			return time.Duration(ms) * time.Millisecond
		}
	}
	return 2500 * time.Millisecond
}

func (p *Provider) httpClient() *http.Client {
	if p.HTTPClient != nil {
		return p.HTTPClient
	}
	timeout := p.Timeout
	if timeout <= 0 {
		timeout = timeoutFromEnv()
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: http.DefaultTransport,
	}
}

// Complete returns a single predicted command string.
func (p *Provider) Complete(prompt string) (string, error) {
	var out string
	var err error
	switch p.Kind {
	case "openai":
		out, err = p.callOpenAI(prompt)
	case "anthropic":
		out, err = p.callAnthropic(prompt)
	case "gemini":
		out, err = p.callGemini(prompt)
	case "ollama":
		out, err = p.callOllama(prompt)
	default:
		return "", fmt.Errorf("unknown llm protocol kind %q", p.Kind)
	}
	if err != nil {
		return "", err
	}
	return cleanResponse(out), nil
}

func cleanResponse(s string) string {
	s = strings.TrimSpace(s)
	if idx := strings.IndexByte(s, '\n'); idx >= 0 {
		s = s[:idx]
	}
	s = strings.TrimSpace(s)
	if len(s) > 1 && isWrappedInQuote(s) {
		s = strings.TrimSpace(s[1 : len(s)-1])
	} else if len(s) > 1 && isQuoteByte(s[0]) && !strings.ContainsRune(s[1:], rune(s[0])) {
		// Unclosed leading quote/backtick, e.g. "`git status": drop it so
		// the prediction is still usable instead of passing through raw.
		s = strings.TrimSpace(s[1:])
	} else if len(s) > 1 && isQuoteByte(s[len(s)-1]) && !strings.ContainsRune(s[:len(s)-1], rune(s[len(s)-1])) {
		// Likewise, drop an unmatched trailing quote/backtick while keeping
		// balanced interior quotes such as `git commit -m 'fix bug'`.
		s = strings.TrimSpace(s[:len(s)-1])
	}
	s = strings.TrimPrefix(s, "$ ")
	return strings.TrimSpace(s)
}

func isQuoteByte(c byte) bool {
	return c == '`' || c == '"' || c == '\''
}

func isWrappedInQuote(s string) bool {
	quote := s[0]
	if quote != '`' && quote != '"' && quote != '\'' {
		return false
	}
	escaped := false
	for i := 1; i < len(s); i++ {
		if escaped {
			escaped = false
			continue
		}
		if quote != '\'' && s[i] == '\\' {
			escaped = true
			continue
		}
		if s[i] == quote {
			return i == len(s)-1
		}
	}
	return false
}

func (p *Provider) doJSON(req *http.Request, body any) ([]byte, error) {
	data, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	req.Body = io.NopCloser(bytes.NewReader(data))
	req.ContentLength = int64(len(data))
	req.Header.Set("Content-Type", "application/json")
	resp, err := p.httpClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode/100 != 2 {
		return nil, fmt.Errorf("llm http %d: %.200s", resp.StatusCode, raw)
	}
	return raw, nil
}

func (p *Provider) callOpenAI(prompt string) (string, error) {
	url := strings.TrimRight(p.BaseURL, "/") + "/chat/completions"
	req, err := http.NewRequest("POST", url, nil)
	if err != nil {
		return "", err
	}
	if p.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+p.APIKey)
	}
	body := map[string]any{
		"model": p.Model,
		"messages": []map[string]string{
			{"role": "system", "content": systemPrompt},
			{"role": "user", "content": prompt},
		},
		"temperature": 0.1,
		"max_tokens":  100,
		"stop":        []string{"\n"},
	}
	raw, err := p.doJSON(req, body)
	if err != nil {
		return "", err
	}
	var parsed struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if json.Unmarshal(raw, &parsed) != nil || len(parsed.Choices) == 0 {
		return "", fmt.Errorf("bad openai response")
	}
	return parsed.Choices[0].Message.Content, nil
}

func (p *Provider) callAnthropic(prompt string) (string, error) {
	url := strings.TrimRight(p.BaseURL, "/") + "/v1/messages"
	req, err := http.NewRequest("POST", url, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("x-api-key", p.APIKey)
	req.Header.Set("anthropic-version", "2023-06-01")
	body := map[string]any{
		"model":      p.Model,
		"max_tokens": 100,
		"system":     systemPrompt,
		"messages":   []map[string]string{{"role": "user", "content": prompt}},
	}
	raw, err := p.doJSON(req, body)
	if err != nil {
		return "", err
	}
	var parsed struct {
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
	}
	if json.Unmarshal(raw, &parsed) != nil || len(parsed.Content) == 0 {
		return "", fmt.Errorf("bad anthropic response")
	}
	return parsed.Content[0].Text, nil
}

func (p *Provider) callGemini(prompt string) (string, error) {
	query := url.Values{}
	query.Set("key", p.APIKey)
	url := fmt.Sprintf("%s/models/%s:generateContent?%s",
		strings.TrimRight(p.BaseURL, "/"), url.PathEscape(p.Model), query.Encode())
	req, err := http.NewRequest("POST", url, nil)
	if err != nil {
		return "", err
	}
	body := map[string]any{
		"contents": []map[string]any{
			{"parts": []map[string]string{{"text": systemPrompt + "\n\n" + prompt}}},
		},
		"generationConfig": map[string]any{
			"temperature":     0.1,
			"maxOutputTokens": 100,
			"stopSequences":   []string{"\n"},
		},
	}
	raw, err := p.doJSON(req, body)
	if err != nil {
		return "", err
	}
	var parsed struct {
		Candidates []struct {
			Content struct {
				Parts []struct {
					Text string `json:"text"`
				} `json:"parts"`
			} `json:"content"`
		} `json:"candidates"`
	}
	if json.Unmarshal(raw, &parsed) != nil || len(parsed.Candidates) == 0 ||
		len(parsed.Candidates[0].Content.Parts) == 0 {
		return "", fmt.Errorf("bad gemini response")
	}
	return parsed.Candidates[0].Content.Parts[0].Text, nil
}

func (p *Provider) callOllama(prompt string) (string, error) {
	url := strings.TrimRight(p.BaseURL, "/") + "/api/generate"
	req, err := http.NewRequest("POST", url, nil)
	if err != nil {
		return "", err
	}
	body := map[string]any{
		"model":  p.Model,
		"prompt": systemPrompt + "\n\n" + prompt,
		"stream": false,
		"options": map[string]any{
			"temperature": 0.1,
			"num_predict": 100,
			"stop":        []string{"\n"},
		},
	}
	raw, err := p.doJSON(req, body)
	if err != nil {
		return "", err
	}
	var parsed struct {
		Response string `json:"response"`
	}
	if json.Unmarshal(raw, &parsed) != nil {
		return "", fmt.Errorf("bad ollama response")
	}
	return parsed.Response, nil
}
