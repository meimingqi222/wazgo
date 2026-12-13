package complete

import (
	"os"
	"strings"

	"github.com/meimingqi222/wazgo/internal/shellutil"
)

// variableSuggestions produces environment variable completions when query
// looks like a shell variable reference:
//   - POSIX (zsh/bash/fish): $VAR or ${VAR
//   - PowerShell:            $env:VAR (case-insensitive)
//
// Returns (suggestions, true) when query is a variable token, or (nil, false)
// so callers can continue normal completion.
func (e *Engine) variableSuggestions(query, shell string) ([]Suggestion, bool) {
	if query == "" || !strings.HasPrefix(query, "$") {
		return nil, false
	}

	var prefix, suffix string
	var varQuery string
	if shellutil.IsPowerShell(shell) {
		lower := strings.ToLower(query)
		if !strings.HasPrefix(lower, "$env:") {
			return nil, false
		}
		prefix = query[:5] // preserve user's casing ($env: / $ENV:)
		varQuery = query[5:]
	} else {
		if strings.HasPrefix(query, "${") {
			if strings.Contains(query, "}") {
				return nil, false
			}
			prefix = "${"
			suffix = "}"
			varQuery = query[2:]
		} else {
			if strings.ContainsAny(query[1:], "/\\:=") {
				return nil, false
			}
			prefix = "$"
			varQuery = query[1:]
		}
	}

	environ := os.Environ()
	if e.EnvProvider != nil {
		environ = e.EnvProvider()
	}

	out := make([]Suggestion, 0, len(environ))
	seen := make(map[string]bool, len(environ))
	for _, kv := range environ {
		eq := strings.IndexByte(kv, '=')
		if eq <= 0 {
			continue
		}
		name := kv[:eq]
		val := kv[eq+1:]
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		if varQuery != "" && matchScore(varQuery, name) < 0 {
			continue
		}
		desc := formatEnvDescription(name, val)
		full := prefix + name + suffix
		out = append(out, Suggestion{
			Value:       full,
			Display:     full,
			Description: desc,
			Type:        TypeArgument,
		})
	}
	return out, true
}

func formatEnvDescription(name, val string) string {
	upper := strings.ToUpper(name)
	for _, sensitive := range []string{"KEY", "SECRET", "TOKEN", "PASS", "CREDENTIAL", "AUTH", "COOKIE", "PRIVATE"} {
		if strings.Contains(upper, sensitive) {
			return "environment variable (redacted)"
		}
	}
	val = strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(val, "\n", " "), "\r", " "))
	if val == "" {
		return "environment variable"
	}
	if looksLikeSecretValue(val) {
		return "environment variable (redacted)"
	}
	const maxLen = 48
	if len(val) > maxLen {
		val = val[:maxLen-1] + "…"
	}
	return val
}

func looksLikeSecretValue(val string) bool {
	for _, pfx := range []string{"sk-", "ghp_", "gho_", "ghu_", "ghs_", "github_pat_", "glpat-", "xoxb-", "xoxp-", "AIza", "AKIA", "Bearer ", "eyJ"} {
		if strings.HasPrefix(val, pfx) && len(val) >= len(pfx)+8 {
			return true
		}
	}
	return false
}
