package complete

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

func init() {
	registerRequestGenerator(denoTasksForRequest, "deno_tasks")
	registerRequestGenerator(pyprojectScriptsForRequest, "pyproject_scripts")
	registerRequestGenerator(composerScriptsForRequest, "composer_scripts")
	registerRequestGenerator(cmakePresetsForRequest, "cmake_configure_presets", "cmake_build_presets", "cmake_test_presets")
}

// projectPathFlags extracts the flags that affect local project discovery.
func projectPathFlags(req Request, names ...string) map[string]string {
	tokens, _ := tokenizeForCompletion(req.Line, req.Shell)
	return projectPathTokenFlags(tokens, names...)
}

func projectPathTokenFlags(tokens []string, names ...string) map[string]string {
	flags := make(map[string]string, len(names))
	for i := 1; i < len(tokens); i++ {
		if tokens[i] == "--" {
			break
		}
		name, value, attached := strings.Cut(tokens[i], "=")
		for _, want := range names {
			if name == want {
				if !attached && i+1 < len(tokens) && !strings.HasPrefix(tokens[i+1], "-") {
					i++
					value = tokens[i]
				}
				flags[name] = value
				break
			}
			// Only the caller's known single-letter, value-taking flags
			// accept a value without a separator, e.g. -cconfig.json.
			if len(want) == 2 && want[0] == '-' && want[1] != '-' {
				if suffix, ok := strings.CutPrefix(tokens[i], want); ok {
					flags[want] = suffix
					break
				}
			}
		}
	}
	return flags
}

func projectFlagPresent(req Request, flag string) bool {
	tokens, _ := tokenizeForCompletion(req.Line, req.Shell)
	for i := 1; i < len(tokens); i++ {
		if tokens[i] == "--" {
			break
		}
		if tokens[i] == flag {
			return true
		}
	}
	return false
}

func projectPathFrom(cwd, path string) string {
	if filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(cwd, path)
}

// denoTaskClusterConfig normalizes the task-only short config option and
// returns the boolean short options preceding it. After -c the rest of the
// token is its required value, not more short options.
func denoTaskClusterConfig(token string) (option, booleans string, ok bool) {
	if len(token) < 2 || token[0] != '-' {
		return "", "", false
	}
	tail := strings.TrimLeft(token[1:], "qr")
	value, ok := strings.CutPrefix(tail, "c")
	if !ok {
		return "", "", false
	}
	booleans = token[1 : len(token)-len(tail)]
	if value == "" {
		return "-c", booleans, true
	}
	return "-c=" + strings.TrimPrefix(value, "="), booleans, true
}

func denoTasksForRequest(req Request, _ string) []Suggestion {
	if len(req.denoTaskTokens) == 0 {
		return nil
	}
	// The engine resolved the task subcommand. Ignore options outside it,
	// and copy the scoped tokens before normalizing attached config flags.
	tokens := append([]string(nil), req.denoTaskTokens...)
	for i := 1; i < len(tokens); i++ {
		if tokens[i] == "--" {
			break
		}
		if tokens[i] == "--no-config" {
			return nil
		}
		if option, _, ok := denoTaskClusterConfig(tokens[i]); ok {
			tokens[i] = option
		}
	}
	flags := projectPathTokenFlags(tokens, "-c", "--config")
	if len(flags) == 0 {
		return denoTasks(req.Cwd)
	}
	path := flags["--config"]
	if path == "" {
		path = flags["-c"]
	}
	if path == "" {
		return nil
	}
	data, err := readFileLimit(projectPathFrom(req.Cwd, path), maxCompletionFileSize)
	if err != nil {
		return nil
	}
	return parseDenoTasks(data)
}

func pyprojectScriptsForRequest(req Request, _ string) []Suggestion {
	if projectFlagPresent(req, "--no-project") {
		return nil
	}
	flags := projectPathFlags(req, "--directory", "--project")
	cwd := req.Cwd
	for _, opt := range []string{"--directory", "--project"} {
		if path, ok := flags[opt]; ok {
			if path == "" {
				return nil
			}
			cwd = projectPathFrom(cwd, path)
			if info, err := os.Stat(cwd); err != nil || !info.IsDir() {
				return nil
			}
		}
	}
	return pyprojectScripts(cwd)
}

func composerScriptsForRequest(req Request, _ string) []Suggestion {
	flags := projectPathFlags(req, "-d", "--working-dir")
	if len(flags) == 0 {
		return composerScripts(req.Cwd)
	}
	path := flags["--working-dir"]
	if path == "" {
		path = flags["-d"]
	}
	if path == "" {
		return nil
	}
	return composerScripts(projectPathFrom(req.Cwd, path))
}

// denoTasks reads the tasks map from deno.json/deno.jsonc discovered by
// walking up from cwd, mirroring Deno's own config discovery.
func denoTasks(cwd string) []Suggestion {
	for _, dir := range parentDirList(cwd) {
		for _, name := range []string{"deno.json", "deno.jsonc"} {
			data, err := readFileLimit(filepath.Join(dir, name), maxCompletionFileSize)
			if err != nil {
				continue
			}
			return parseDenoTasks(data)
		}
	}
	return nil
}

func parseDenoTasks(data []byte) []Suggestion {
	cleaned := stripJSONComments(data)
	var cfg struct {
		Tasks map[string]json.RawMessage `json:"tasks"`
	}
	if json.Unmarshal(cleaned, &cfg) != nil {
		return nil
	}
	names := make([]string, 0, len(cfg.Tasks))
	for name := range cfg.Tasks {
		names = append(names, name)
	}
	sort.Strings(names)
	var out []Suggestion
	for _, name := range names {
		desc := "deno task"
		var command string
		if json.Unmarshal(cfg.Tasks[name], &command) == nil && command != "" {
			desc = command
		} else {
			var obj struct {
				Command string `json:"command"`
			}
			if json.Unmarshal(cfg.Tasks[name], &obj) == nil && obj.Command != "" {
				desc = obj.Command
			}
		}
		out = append(out, Suggestion{Value: name, Display: name, Description: desc, Type: TypeArgument})
	}
	return out
}

// stripJSONComments removes // and /* */ comments and trailing commas
// (deno.jsonc allows both) while respecting string literals.
func stripJSONComments(data []byte) []byte {
	var out []byte
	inString := false
	for i := 0; i < len(data); i++ {
		c := data[i]
		if inString {
			out = append(out, c)
			if c == '\\' && i+1 < len(data) {
				i++
				out = append(out, data[i])
				continue
			}
			if c == '"' {
				inString = false
			}
			continue
		}
		switch {
		case c == '"':
			inString = true
			out = append(out, c)
		case c == '/' && i+1 < len(data) && data[i+1] == '/':
			for i < len(data) && data[i] != '\n' {
				i++
			}
			if i < len(data) {
				out = append(out, '\n')
			}
		case c == '/' && i+1 < len(data) && data[i+1] == '*':
			i += 2
			for i+1 < len(data) && !(data[i] == '*' && data[i+1] == '/') {
				i++
			}
			i++
		default:
			out = append(out, c)
		}
	}
	// Drop trailing commas (before } or ]) outside strings.
	res := out[:0]
	inString = false
	for i := 0; i < len(out); i++ {
		c := out[i]
		if inString {
			res = append(res, c)
			if c == '\\' && i+1 < len(out) {
				i++
				res = append(res, out[i])
				continue
			}
			if c == '"' {
				inString = false
			}
			continue
		}
		if c == '"' {
			inString = true
			res = append(res, c)
			continue
		}
		if c == ',' {
			j := i + 1
			for j < len(out) && (out[j] == ' ' || out[j] == '\t' || out[j] == '\r' || out[j] == '\n') {
				j++
			}
			if j < len(out) && (out[j] == '}' || out[j] == ']') {
				continue
			}
		}
		res = append(res, c)
	}
	return res
}

// pyprojectScripts returns [project.scripts]/[project.gui-scripts] entry
// points from the nearest pyproject.toml, for `uv run <command>`.
func pyprojectScripts(cwd string) []Suggestion {
	for _, dir := range parentDirList(cwd) {
		data, err := readFileLimit(filepath.Join(dir, "pyproject.toml"), maxCompletionFileSize)
		if err != nil {
			continue
		}
		return parsePyprojectScripts(data)
	}
	return nil
}

func parsePyprojectScripts(data []byte) []Suggestion {
	var out []Suggestion
	seen := map[string]bool{}
	inScripts := false
	for _, line := range strings.Split(string(data), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "[") {
			section := ""
			if end := strings.Index(trimmed, "]"); end > 0 {
				section = strings.TrimSpace(trimmed[1:end])
			}
			inScripts = section == "project.scripts" || section == "project.gui-scripts"
			continue
		}
		if !inScripts || trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		key, val, ok := strings.Cut(trimmed, "=")
		if !ok {
			continue
		}
		name := strings.Trim(strings.TrimSpace(key), `'"`)
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		desc := strings.Trim(strings.TrimSpace(val), `'",`)
		if desc == "" {
			desc = "project script"
		}
		out = append(out, Suggestion{Value: name, Display: name, Description: desc, Type: TypeArgument})
	}
	return out
}

// composerScripts returns the scripts map from composer.json in cwd, for
// `composer run-script <script>`. Composer itself only reads the current
// directory (unlike npm/uv), so do not walk up to parent directories.
func composerScripts(cwd string) []Suggestion {
	data, err := readFileLimit(filepath.Join(cwd, "composer.json"), maxCompletionFileSize)
	if err != nil {
		return nil
	}
	return parseComposerScripts(data)
}

func parseComposerScripts(data []byte) []Suggestion {
	var cfg struct {
		Scripts             map[string]json.RawMessage `json:"scripts"`
		ScriptsDescriptions map[string]string          `json:"scripts-descriptions"`
	}
	if json.Unmarshal(data, &cfg) != nil {
		return nil
	}
	names := make([]string, 0, len(cfg.Scripts))
	for name := range cfg.Scripts {
		names = append(names, name)
	}
	sort.Strings(names)
	var out []Suggestion
	for _, name := range names {
		desc := ""
		if cfg.ScriptsDescriptions != nil {
			desc = cfg.ScriptsDescriptions[name]
		}
		if desc == "" {
			var command string
			if json.Unmarshal(cfg.Scripts[name], &command) == nil {
				desc = command
			} else {
				var commands []string
				if json.Unmarshal(cfg.Scripts[name], &commands) == nil && len(commands) > 0 {
					desc = strings.Join(commands, ", ")
				}
			}
		}
		if desc == "" {
			desc = "composer script"
		}
		out = append(out, Suggestion{Value: name, Display: name, Description: desc, Type: TypeArgument})
	}
	return out
}

// cmakePresetsForRequest picks the preset kind from the command line:
// `cmake --build --preset` uses build presets, `ctest --preset` uses test
// presets, and plain `cmake --preset` uses configure presets. One function
// backs all three generator names because the engine may resolve --preset
// against the top-level spec option even inside `cmake --build ...`.
func cmakePresetsForRequest(req Request, query string) []Suggestion {
	kind := "configure"
	if requestCommandName(req) == "ctest" {
		kind = "test"
	} else if tokens, _ := tokenizeForCompletion(req.Line, req.Shell); len(tokens) > 1 {
		switch {
		case tokens[1] == "--build":
			kind = "build"
		case strings.HasPrefix(tokens[1], "--build="):
			// CMake only enters build mode for the standalone first argument.
			// Don't offer configure presets for the invalid spelling.
			return nil
		}
	}
	return cmakePresets(req.Cwd, kind)
}

// cmakePresets reads CMakePresets.json/CMakeUserPresets.json in cwd (CMake
// only looks in the current working directory); user presets override
// same-named presets from the shared file, and hidden presets are skipped.
func cmakePresets(cwd, kind string) []Suggestion {
	key := kind + "Presets"
	byName := map[string]Suggestion{}
	var names []string
	for _, file := range []string{"CMakePresets.json", "CMakeUserPresets.json"} {
		data, err := readFileLimit(filepath.Join(cwd, file), maxCompletionFileSize)
		if err != nil {
			continue
		}
		var raw map[string]json.RawMessage
		if json.Unmarshal(stripJSONComments(data), &raw) != nil {
			continue
		}
		listRaw, ok := raw[key]
		if !ok {
			continue
		}
		var presets []struct {
			Name        string `json:"name"`
			DisplayName string `json:"displayName"`
			Description string `json:"description"`
			Hidden      bool   `json:"hidden"`
		}
		if json.Unmarshal(listRaw, &presets) != nil {
			continue
		}
		for _, p := range presets {
			if p.Name == "" {
				continue
			}
			if p.Hidden {
				// A hidden user preset removes a same-named shared preset.
				delete(byName, p.Name)
				continue
			}
			desc := p.Description
			if desc == "" {
				desc = p.DisplayName
			}
			if desc == "" {
				desc = "CMake " + kind + " preset"
			}
			if _, exists := byName[p.Name]; !exists {
				names = append(names, p.Name)
			}
			byName[p.Name] = Suggestion{Value: p.Name, Display: p.Name, Description: desc, Type: TypeArgument}
		}
	}
	sort.Strings(names)
	var out []Suggestion
	for _, name := range names {
		if s, ok := byName[name]; ok {
			out = append(out, s)
		}
	}
	return out
}
