package complete

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const maxCompletionFileSize = 1 << 20

var (
	errCompletionFileTooLarge   = errors.New("completion input file too large")
	errCompletionFileNotRegular = errors.New("completion input is not a regular file")
)

func readFileLimit(path string, limit int64) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errCompletionFileNotRegular
	}
	if info.Size() > limit {
		return nil, errCompletionFileTooLarge
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, errCompletionFileTooLarge
	}
	return data, nil
}

func runCommand(cwd, name string, args ...string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = cwd
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return string(out)
}

type completionCacheEntry struct {
	ExpiresAt int64  `json:"expiresAt"`
	Output    []byte `json:"output"`
}

func completionCacheDir() string {
	if dir := os.Getenv("WAZGO_CACHE_DIR"); dir != "" {
		return filepath.Join(dir, "completion")
	}
	dir, err := os.UserCacheDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "wazgo", "completion")
}

func completionCachePath(key string) string {
	if os.Getenv("WAZGO_COMPLETION_CACHE") == "0" {
		return ""
	}
	dir := completionCacheDir()
	if dir == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(key))
	return filepath.Join(dir, hex.EncodeToString(sum[:])+".json")
}

// cacheRemember persists slow, stable generator output across wazgo's
// short-lived completion processes. Empty output is treated as a miss so a
// temporarily unavailable command does not poison the cache.
func cacheRemember(key string, ttl time.Duration, produce func() string) string {
	path := completionCachePath(key)
	if path == "" || ttl <= 0 {
		return produce()
	}
	if data, err := readFileLimit(path, maxCompletionFileSize*2); err == nil {
		var entry completionCacheEntry
		if json.Unmarshal(data, &entry) == nil && entry.ExpiresAt > time.Now().Unix() {
			return string(entry.Output)
		}
	}
	output := produce()
	if output == "" || len(output) > maxCompletionFileSize {
		return output
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return output
	}
	data, err := json.Marshal(completionCacheEntry{ExpiresAt: time.Now().Add(ttl).Unix(), Output: []byte(output)})
	if err != nil {
		return output
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".completion-*")
	if err != nil {
		return output
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return output
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return output
	}
	// POSIX platforms atomically replace the old cache file. Windows generally
	// cannot, so fall back to remove+rename there; cache misses are harmless.
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(path)
		if err := os.Rename(tmpName, path); err != nil {
			os.Remove(tmpName)
		}
	}
	return output
}

func cachedCommand(ttl time.Duration, cwd, name string, args ...string) string {
	key := "command\x00" + cwd + "\x00" + name + "\x00" + strings.Join(args, "\x00")
	return cacheRemember(key, ttl, func() string {
		return runCommand(cwd, name, args...)
	})
}

func cachedGlobalCommand(ttl time.Duration, cwd, name string, args ...string) string {
	key := "global-command\x00" + name + "\x00" + strings.Join(args, "\x00")
	return cacheRemember(key, ttl, func() string {
		return runCommand(cwd, name, args...)
	})
}

// commandOutputSpec is the table-driven form of the common generator shape:
// run one read-only command and turn its line/NUL-separated output into
// suggestions. More specific parsers should remain ordinary Go functions.
type commandOutputSpec struct {
	description  string
	command      string
	args         []string
	cacheTTL     time.Duration
	globalCache  bool
	nulSeparated bool
}

func (spec commandOutputSpec) output(cwd string) string {
	if spec.cacheTTL > 0 {
		if spec.globalCache {
			return cachedGlobalCommand(spec.cacheTTL, cwd, spec.command, spec.args...)
		}
		return cachedCommand(spec.cacheTTL, cwd, spec.command, spec.args...)
	}
	return runCommand(cwd, spec.command, spec.args...)
}

func commandOutputGenerator(spec commandOutputSpec) Generator {
	return func(cwd string) []Suggestion {
		if spec.nulSeparated {
			return nulSeparatedSuggestions(spec.output(cwd), spec.description)
		}
		return linesToSuggestions(spec.output(cwd), spec.description)
	}
}

func cleanWSLLine(line string) string {
	line = strings.ReplaceAll(line, "\x00", "")
	return strings.TrimSpace(line)
}

func linesToSuggestions(output, desc string) []Suggestion {
	var out []Suggestion
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		out = append(out, Suggestion{Value: line, Display: line, Description: desc, Type: TypeArgument})
	}
	return out
}

func nulSeparatedSuggestions(output, desc string) []Suggestion {
	var out []Suggestion
	for _, value := range strings.Split(output, "\x00") {
		if value != "" {
			out = append(out, Suggestion{Value: value, Display: value, Description: desc, Type: TypeArgument})
		}
	}
	return out
}

func readPackageJSON(cwd string) map[string]any {
	data, err := readFileLimit(filepath.Join(cwd, "package.json"), maxCompletionFileSize)
	if err != nil {
		return nil
	}
	var pkg map[string]any
	if json.Unmarshal(data, &pkg) != nil {
		return nil
	}
	return pkg
}

func requestCommandName(req Request) string {
	tokens, _ := tokenizeForCompletion(req.Line, req.Shell)
	if len(tokens) == 0 {
		return ""
	}
	name := strings.ReplaceAll(tokens[0], "\\", "/")
	if idx := strings.LastIndexByte(name, '/'); idx >= 0 {
		name = name[idx+1:]
	}
	name = strings.TrimSuffix(strings.ToLower(name), ".exe")
	return name
}

func dedupeSuggestions(in []Suggestion) []Suggestion {
	seen := map[string]bool{}
	out := make([]Suggestion, 0, len(in))
	for _, s := range in {
		if s.Value == "" || seen[s.Value] {
			continue
		}
		seen[s.Value] = true
		out = append(out, s)
	}
	return out
}

func pathsEqual(a, b string) bool {
	if filepath.Clean(a) == filepath.Clean(b) {
		return true
	}
	return strings.EqualFold(filepath.Clean(a), filepath.Clean(b)) && os.PathSeparator == '\\'
}

func parentDirList(start string) []string {
	dir, err := filepath.Abs(start)
	if err != nil {
		return nil
	}
	var dirs []string
	for depth := 0; depth < 20; depth++ {
		dirs = append(dirs, dir)
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return dirs
}

func filesWithSuffix(cwd, desc string, suffixes ...string) []Suggestion {
	entries, err := os.ReadDir(cwd)
	if err != nil {
		return nil
	}
	var out []Suggestion
	for _, ent := range entries {
		if ent.IsDir() {
			continue
		}
		name := ent.Name()
		for _, suffix := range suffixes {
			if strings.HasSuffix(name, suffix) {
				out = append(out, Suggestion{Value: name, Display: name, Description: desc, Type: TypeFile})
				break
			}
		}
	}
	return out
}

func expandTildePath(path string) string {
	if path != "~" && !strings.HasPrefix(path, "~/") && !strings.HasPrefix(path, `~\`) {
		return path
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return path
	}
	if path == "~" {
		return home
	}
	return filepath.Join(home, filepath.FromSlash(path[2:]))
}

func staticValues(desc string, values ...string) []Suggestion {
	res := make([]Suggestion, 0, len(values))
	for _, value := range values {
		res = append(res, Suggestion{Value: value, Display: value, Description: desc, Type: TypeArgument})
	}
	return res
}
