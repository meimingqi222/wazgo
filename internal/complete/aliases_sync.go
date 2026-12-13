package complete

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/meimingqi222/wazgo/internal/shellutil"
)

// ParseShellAliasOutput parses the output of `alias` (bash/zsh/fish) or
// `Get-Alias` (PowerShell) into a normalized alias->expansion map.
func ParseShellAliasOutput(shell, raw string) map[string]string {
	out := make(map[string]string)
	sh := strings.ToLower(strings.TrimSpace(shell))
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		switch sh {
		case "powershell", "pwsh", "ps1":
			// Tab-separated `Name\tDefinition` emitted by our pwsh query.
			parts := strings.SplitN(line, "\t", 2)
			if len(parts) != 2 {
				continue
			}
			k := strings.TrimSpace(parts[0])
			v := strings.TrimSpace(parts[1])
			if isValidAliasPair(k, v) {
				out[k] = v
			}
		case "fish":
			// `alias ll 'ls -la'` or `alias g='git'`
			if !strings.HasPrefix(line, "alias ") {
				continue
			}
			rest := strings.TrimSpace(strings.TrimPrefix(line, "alias "))
			if idx := strings.IndexByte(rest, '='); idx > 0 && !strings.ContainsAny(rest[:idx], " \t") {
				k := strings.TrimSpace(rest[:idx])
				v := unquoteShellAliasValue(strings.TrimSpace(rest[idx+1:]))
				if isValidAliasPair(k, v) {
					out[k] = v
				}
				continue
			}
			if idx := strings.IndexAny(rest, " \t"); idx > 0 {
				k := strings.TrimSpace(rest[:idx])
				v := unquoteShellAliasValue(strings.TrimSpace(rest[idx+1:]))
				if isValidAliasPair(k, v) {
					out[k] = v
				}
			}
		default:
			// bash: `alias g='git'` ; zsh: `g=git` or `g='git status'`
			rest := strings.TrimPrefix(line, "alias ")
			idx := strings.IndexByte(rest, '=')
			if idx <= 0 {
				continue
			}
			k := strings.TrimSpace(rest[:idx])
			v := unquoteShellAliasValue(strings.TrimSpace(rest[idx+1:]))
			if isValidAliasPair(k, v) {
				out[k] = v
			}
		}
	}
	return out
}

func isValidAliasPair(k, v string) bool {
	if k == "" || v == "" || k == v {
		return false
	}
	if strings.ContainsAny(k, " \t\r\n'\"`$();|&<>") {
		return false
	}
	if strings.ContainsAny(v, "\r\n") {
		return false
	}
	if shellutil.IsSensitiveCommand(v) {
		return false
	}
	return true
}

func unquoteShellAliasValue(v string) string {
	if len(v) >= 2 && v[0] == '\'' && v[len(v)-1] == '\'' {
		inner := v[1 : len(v)-1]
		inner = strings.ReplaceAll(inner, `'\''`, `'`)
		return strings.TrimSpace(inner)
	}
	if len(v) >= 2 && v[0] == '"' && v[len(v)-1] == '"' {
		inner := v[1 : len(v)-1]
		inner = strings.ReplaceAll(inner, `\"`, `"`)
		return strings.TrimSpace(inner)
	}
	return strings.TrimSpace(v)
}

// DiscoverShellAliases invokes the target shell (with a 3s timeout) to collect
// its active alias definitions.
func DiscoverShellAliases(shell string) (map[string]string, error) {
	sh := strings.ToLower(strings.TrimSpace(shell))
	if sh == "" {
		if runtime.GOOS == "windows" {
			sh = "pwsh"
		} else {
			sh = filepath.Base(os.Getenv("SHELL"))
			if sh == "" {
				sh = "zsh"
			}
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	var cmd *exec.Cmd
	switch sh {
	case "bash":
		cmd = exec.CommandContext(ctx, "bash", "-ic", "alias")
	case "zsh":
		cmd = exec.CommandContext(ctx, "zsh", "-ic", "alias")
	case "fish":
		cmd = exec.CommandContext(ctx, "fish", "-c", "alias")
	case "powershell", "pwsh", "ps1":
		bin := "pwsh"
		if _, err := exec.LookPath(bin); err != nil {
			bin = "powershell"
		}
		// Only export aliases targeting executables/specs that differ from built-in cmdlets,
		// or user-defined aliases from the profile.
		script := `Get-Alias | Where-Object { $_.Options -notmatch 'ReadOnly|Constant' } | ForEach-Object { "$($_.Name)` + "`t" + `$($_.Definition)" }`
		cmd = exec.CommandContext(ctx, bin, "-Command", script)
	default:
		return nil, fmt.Errorf("unsupported shell for alias sync: %s", sh)
	}

	out, err := cmd.Output()
	if err != nil && len(out) == 0 {
		return nil, fmt.Errorf("failed to query %s aliases: %w", sh, err)
	}
	return ParseShellAliasOutput(sh, string(out)), nil
}

// SyncShellAliases discovers aliases from the specified shell and merges them
// into DefaultAliasesFile() without overwriting existing user entries.
func SyncShellAliases(shell string) (added int, total int, filePath string, err error) {
	discovered, err := DiscoverShellAliases(shell)
	if err != nil {
		return 0, 0, "", err
	}
	filePath = DefaultAliasesFile()
	if filePath == "" {
		return 0, 0, "", fmt.Errorf("cannot determine aliases.json path")
	}

	existing := make(map[string]string)
	if raw, readErr := os.ReadFile(filePath); readErr == nil {
		_ = json.Unmarshal(raw, &existing)
	}

	for k, v := range discovered {
		if _, exists := existing[k]; !exists {
			existing[k] = v
			added++
		}
	}

	if err := os.MkdirAll(filepath.Dir(filePath), 0o755); err != nil {
		return 0, 0, filePath, err
	}
	// Deterministic sorted JSON output.
	keys := make([]string, 0, len(existing))
	for k := range existing {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	ordered := make(map[string]string, len(existing))
	for _, k := range keys {
		ordered[k] = existing[k]
	}
	encoded, err := json.MarshalIndent(ordered, "", "  ")
	if err != nil {
		return 0, 0, filePath, err
	}
	encoded = append(encoded, '\n')
	if err := os.WriteFile(filePath, encoded, 0o644); err != nil {
		return 0, 0, filePath, err
	}
	// Invalidate alias file cache so subsequent calls in this process see updates.
	aliasFileMu.Lock()
	aliasFileChecked = time.Time{}
	aliasFileModTime = time.Time{}
	aliasFileMu.Unlock()

	return added, len(existing), filePath, nil
}

// LoadAllUserAliases returns a copy of all active user aliases (aliases.json + WAZGO_ALIASES).
func LoadAllUserAliases() map[string]string {
	aliases := loadUserAliases()
	if len(aliases) == 0 {
		return nil
	}
	cp := make(map[string]string, len(aliases))
	for k, v := range aliases {
		cp[k] = v
	}
	return cp
}
