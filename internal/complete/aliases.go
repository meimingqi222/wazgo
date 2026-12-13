package complete

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/meimingqi222/wazgo/internal/shellutil"
)

const (
	maxAliasDepth   = 5
	aliasCacheTTL   = 15 * time.Second
)

var (
	aliasFileMu      sync.RWMutex
	aliasFilePath    string
	aliasFileModTime time.Time
	aliasFileChecked time.Time
	aliasFileData    map[string]string
)

// DefaultAliasesFile returns the user-configurable alias map path:
// $WAZGO_ALIASES_FILE, or ~/.config/wazgo/aliases.json (%APPDATA%\wazgo\aliases.json on Windows).
func DefaultAliasesFile() string {
	if p := strings.TrimSpace(os.Getenv("WAZGO_ALIASES_FILE")); p != "" {
		return p
	}
	if runtime.GOOS == "windows" {
		if appData := os.Getenv("APPDATA"); appData != "" {
			return filepath.Join(appData, "wazgo", "aliases.json")
		}
	}
	if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
		return filepath.Join(xdg, "wazgo", "aliases.json")
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".config", "wazgo", "aliases.json")
}

// loadUserAliases loads aliases from the cached aliases.json file and the
// WAZGO_ALIASES environment variable (`g=git;kgp=kubectl get pod` or JSON object).
func loadUserAliases() map[string]string {
	var out map[string]string

	if fileAliases := loadCachedAliasesFile(); len(fileAliases) > 0 {
		out = make(map[string]string, len(fileAliases))
		for k, v := range fileAliases {
			out[k] = v
		}
	}
	if envRaw := strings.TrimSpace(os.Getenv("WAZGO_ALIASES")); envRaw != "" {
		parsed := parseAliasString(envRaw)
		if len(parsed) > 0 {
			if out == nil {
				out = make(map[string]string, len(parsed))
			}
			for k, v := range parsed {
				out[k] = v
			}
		}
	}
	return out
}

// UserAliasNames returns the sorted list of configured user alias keys
// (from aliases.json and WAZGO_ALIASES) so shell init scripts can register
// Tab completion handlers for them alongside built-in spec commands.
func UserAliasNames() []string {
	aliases := loadUserAliases()
	if len(aliases) == 0 {
		return nil
	}
	names := make([]string, 0, len(aliases))
	for k := range aliases {
		if k != "" && !strings.ContainsAny(k, " \t\r\n'\"`$();|&<>") {
			names = append(names, k)
		}
	}
	sort.Strings(names)
	return names
}

func loadCachedAliasesFile() map[string]string {
	path := DefaultAliasesFile()
	if path == "" {
		return nil
	}
	now := time.Now()
	aliasFileMu.RLock()
	if path == aliasFilePath && now.Sub(aliasFileChecked) < aliasCacheTTL {
		data := aliasFileData
		aliasFileMu.RUnlock()
		return data
	}
	aliasFileMu.RUnlock()

	aliasFileMu.Lock()
	defer aliasFileMu.Unlock()
	if path == aliasFilePath && time.Since(aliasFileChecked) < aliasCacheTTL {
		return aliasFileData
	}
	aliasFilePath = path
	aliasFileChecked = time.Now()

	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		aliasFileModTime = time.Time{}
		aliasFileData = nil
		return nil
	}
	if !aliasFileModTime.IsZero() && info.ModTime().Equal(aliasFileModTime) {
		return aliasFileData
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return aliasFileData
	}
	var parsed map[string]string
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return aliasFileData
	}
	clean := make(map[string]string, len(parsed))
	for k, v := range parsed {
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if k != "" && v != "" {
			clean[k] = v
		}
	}
	aliasFileModTime = info.ModTime()
	aliasFileData = clean
	return aliasFileData
}

// parseAliasString parses either a JSON object `{"g":"git"}` or a
// semicolon/newline separated `name=expansion` list.
func parseAliasString(raw string) map[string]string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	if strings.HasPrefix(raw, "{") {
		var m map[string]string
		if err := json.Unmarshal([]byte(raw), &m); err == nil {
			out := make(map[string]string, len(m))
			for k, v := range m {
				k = strings.TrimSpace(k)
				v = strings.TrimSpace(v)
				if k != "" && v != "" {
					out[k] = v
				}
			}
			return out
		}
	}
	out := map[string]string{}
	for _, entry := range strings.FieldsFunc(raw, func(r rune) bool {
		return r == ';' || r == '\n'
	}) {
		entry = strings.TrimSpace(entry)
		eq := strings.IndexByte(entry, '=')
		if eq <= 0 {
			continue
		}
		k := strings.TrimSpace(entry[:eq])
		v := strings.TrimSpace(entry[eq+1:])
		if len(v) >= 2 && ((v[0] == '\'' && v[len(v)-1] == '\'') || (v[0] == '"' && v[len(v)-1] == '"')) {
			v = v[1 : len(v)-1]
		}
		if k != "" && v != "" {
			out[k] = v
		}
	}
	return out
}

func (e *Engine) resolveAliases(req Request) map[string]string {
	if e.Aliases != nil || req.Aliases != nil {
		out := make(map[string]string, len(e.Aliases)+len(req.Aliases))
		for k, v := range e.Aliases {
			out[k] = v
		}
		for k, v := range req.Aliases {
			out[k] = v
		}
		return out
	}
	return loadUserAliases()
}

// expandAliasTokens recursively expands the leading command token when it
// matches an alias and the cursor is past the alias name (mirroring Warp's
// alias expansion semantics with cycle detection and max depth 5).
func expandAliasTokens(completed []string, shell string, aliases map[string]string) []string {
	if len(completed) == 0 || len(aliases) == 0 {
		return completed
	}
	cur := completed
	visited := make(map[string]bool, maxAliasDepth)
	for depth := 0; depth < maxAliasDepth; depth++ {
		name := cur[0]
		if visited[name] {
			break
		}
		expansion, ok := aliases[name]
		if !ok || expansion == "" {
			break
		}
		visited[name] = true
		expanded := shellutil.TokenizeForShell(expansion, shell)
		if len(expanded) == 0 {
			break
		}
		next := make([]string, 0, len(expanded)+len(cur)-1)
		next = append(next, expanded...)
		next = append(next, cur[1:]...)
		cur = next
		if expanded[0] == name {
			break
		}
	}
	return cur
}
