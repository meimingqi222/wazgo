package complete

import (
	"os"
	"path/filepath"
	"strings"
	"time"
)

func init() {
	registerGenerator(cargoBins, "cargo_bins", "bin_list", "read_manifest")
	registerGenerator(rustupTargets, "target_list")
	registerGenerator(cargoFeatures, "features_generators")
	registerGenerator(cargoTestTargets, "test_targets", "test_list")
	registerGenerator(cargoInstalledPackages, "spec")
}

func cargoBins(cwd string) []Suggestion {
	data, err := readFileLimit(filepath.Join(cwd, "Cargo.toml"), maxCompletionFileSize)
	if err != nil {
		return nil
	}
	// Minimal parse: package name plus any [[bin]]/examples not needed for MVP.
	var out []Suggestion
	inPackage := false
	for _, line := range strings.Split(string(data), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "[") {
			inPackage = trimmed == "[package]"
			continue
		}
		if inPackage && strings.HasPrefix(trimmed, "name") {
			if _, val, ok := strings.Cut(trimmed, "="); ok {
				name := strings.Trim(strings.TrimSpace(val), `"`)
				out = append(out, Suggestion{Value: name, Display: name, Description: "package", Type: TypeArgument})
			}
		}
	}
	if entries, err := os.ReadDir(filepath.Join(cwd, "src", "bin")); err == nil {
		for _, e := range entries {
			name := strings.TrimSuffix(e.Name(), ".rs")
			out = append(out, Suggestion{Value: name, Display: name, Description: "bin target", Type: TypeArgument})
		}
	}
	return out
}

func rustupTargets(cwd string) []Suggestion {
	out := cachedGlobalCommand(5*time.Minute, cwd, "rustup", "target", "list", "--installed")
	return linesToSuggestions(out, "installed target")
}

func cargoTomlSection(cwd, section string) []string {
	data, err := readFileLimit(filepath.Join(cwd, "Cargo.toml"), maxCompletionFileSize)
	if err != nil {
		return nil
	}
	var keys []string
	inSection := false
	for _, line := range strings.Split(string(data), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "[") {
			inSection = trimmed == "["+section+"]"
			continue
		}
		if inSection {
			if key, _, ok := strings.Cut(trimmed, "="); ok {
				key = strings.Trim(strings.TrimSpace(key), `"`)
				if key != "" && !strings.Contains(key, " ") {
					keys = append(keys, key)
				}
			}
		}
	}
	return keys
}

func cargoFeatures(cwd string) []Suggestion {
	var out []Suggestion
	for _, f := range cargoTomlSection(cwd, "features") {
		out = append(out, Suggestion{Value: f, Display: f, Description: "feature", Type: TypeArgument})
	}
	return out
}

func cargoTestTargets(cwd string) []Suggestion {
	var out []Suggestion
	for _, dir := range []string{"tests", "benches", "examples"} {
		entries, err := os.ReadDir(filepath.Join(cwd, dir))
		if err != nil {
			continue
		}
		for _, e := range entries {
			if strings.HasSuffix(e.Name(), ".rs") {
				name := strings.TrimSuffix(e.Name(), ".rs")
				out = append(out, Suggestion{Value: name, Display: name, Description: strings.TrimSuffix(dir, "s"), Type: TypeArgument})
			}
		}
	}
	return out
}

func cargoInstalledPackages(cwd string) []Suggestion {
	out := cachedGlobalCommand(5*time.Minute, cwd, "cargo", "install", "--list")
	var res []Suggestion
	for _, line := range strings.Split(out, "\n") {
		if line == "" || strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) > 0 {
			res = append(res, Suggestion{Value: fields[0], Display: line, Description: "installed crate", Type: TypeArgument})
		}
	}
	return res
}
