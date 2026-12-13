package complete

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

func init() {
	registerGenerator(wslDistributions, "wsl_distributions")
	registerGenerator(wslDistributionIDs, "wsl_distribution_ids")
	registerGenerator(wslOnlineDistributions, "wsl_online_distributions")
	registerGenerator(pipxPackages, "pipx_packages")
	registerGenerator(chocoPackages, "choco_packages")
	registerGenerator(scoopApps, "scoop_apps")
	registerGenerator(wingetSources, "winget_sources")
	registerGenerator(nugetSources, "nuget_sources")
	registerGenerator(msbuildTargets, "msbuild_targets")
}

func cleanWSLLine(line string) string {
	line = strings.ReplaceAll(line, "\x00", "")
	return strings.TrimSpace(line)
}

func wslDistributions(cwd string) []Suggestion {
	out := cachedGlobalCommand(time.Minute, cwd, "wsl", "--list", "--quiet")
	var res []Suggestion
	for _, line := range strings.Split(out, "\n") {
		name := cleanWSLLine(line)
		if name != "" {
			res = append(res, Suggestion{Value: name, Display: name, Description: "WSL distribution", Type: TypeArgument})
		}
	}
	return res
}

func wslOnlineDistributions(cwd string) []Suggestion {
	out := cachedGlobalCommand(30*time.Minute, cwd, "wsl", "--list", "--online")
	var res []Suggestion
	for _, line := range strings.Split(out, "\n") {
		line = cleanWSLLine(line)
		fields := strings.Fields(line)
		if len(fields) == 0 || strings.EqualFold(fields[0], "NAME") || strings.HasPrefix(line, "The following") || strings.HasPrefix(line, "以下是") {
			continue
		}
		res = append(res, Suggestion{Value: fields[0], Display: line, Description: "online distribution", Type: TypeArgument})
	}
	return res
}

func wslDistributionIDs(cwd string) []Suggestion {
	// wsl.exe does not expose distribution GUIDs in a stable machine-readable
	// list command. Returning none is better than inventing unstable IDs.
	return nil
}

func pipxPackages(cwd string) []Suggestion {
	seen := map[string]bool{}
	var out []Suggestion
	add := func(name string) {
		if name != "" && !seen[name] {
			seen[name] = true
			out = append(out, Suggestion{Value: name, Display: name, Description: "pipx package", Type: TypeArgument})
		}
	}
	for _, line := range strings.Split(cachedGlobalCommand(5*time.Minute, cwd, "pipx", "list", "--short"), "\n") {
		fields := strings.Fields(line)
		if len(fields) > 0 {
			add(fields[0])
		}
	}
	if len(out) == 0 {
		home, err := os.UserHomeDir()
		if err == nil {
			roots := []string{os.Getenv("PIPX_HOME"), filepath.Join(home, "pipx", "venvs"), filepath.Join(home, ".local", "pipx", "venvs")}
			for _, root := range roots {
				if root == "" {
					continue
				}
				if entries, err := os.ReadDir(root); err == nil {
					for _, ent := range entries {
						if ent.IsDir() {
							add(ent.Name())
						}
					}
				}
			}
		}
	}
	return out
}

func chocoPackages(cwd string) []Suggestion {
	seen := map[string]bool{}
	var res []Suggestion
	add := func(name string) {
		if name != "" && !seen[name] {
			seen[name] = true
			res = append(res, Suggestion{Value: name, Display: name, Description: "installed Chocolatey package", Type: TypeArgument})
		}
	}
	// Reading the package directory is much faster than shelling out to choco,
	// whose .NET startup commonly exceeds the completion timeout.
	roots := []string{`C:\ProgramData\chocolatey\lib`}
	if install := os.Getenv("ChocolateyInstall"); install != "" {
		roots = append([]string{filepath.Join(install, "lib")}, roots...)
	}
	for _, root := range roots {
		entries, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		for _, ent := range entries {
			if ent.IsDir() {
				add(ent.Name())
			}
		}
	}
	if len(res) > 0 {
		return res
	}
	for _, line := range strings.Split(cachedGlobalCommand(5*time.Minute, cwd, "choco", "list", "--local-only", "--limit-output"), "\n") {
		name, _, _ := strings.Cut(strings.TrimSpace(line), "|")
		add(name)
	}
	return res
}

func scoopApps(cwd string) []Suggestion {
	root := os.Getenv("SCOOP")
	if root == "" {
		if home, err := os.UserHomeDir(); err == nil {
			root = filepath.Join(home, "scoop")
		}
	}
	entries, err := os.ReadDir(filepath.Join(root, "apps"))
	if err != nil {
		return nil
	}
	var out []Suggestion
	for _, ent := range entries {
		if ent.IsDir() {
			out = append(out, Suggestion{Value: ent.Name(), Display: ent.Name(), Description: "installed Scoop app", Type: TypeArgument})
		}
	}
	return out
}

func wingetSources(cwd string) []Suggestion {
	out := cachedGlobalCommand(5*time.Minute, cwd, "winget", "source", "list")
	var res []Suggestion
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 || strings.EqualFold(fields[0], "name") || strings.HasPrefix(fields[0], "-") {
			continue
		}
		res = append(res, Suggestion{Value: fields[0], Display: strings.TrimSpace(line), Description: "winget source", Type: TypeArgument})
	}
	return dedupeSuggestions(res)
}

var nugetSourceLineRE = regexp.MustCompile(`^\s*\d+\.\s+(.+?)(?:\s+\[(?:Enabled|Disabled)\])?\s*$`)

func nugetSources(cwd string) []Suggestion {
	out := cachedGlobalCommand(5*time.Minute, cwd, "nuget", "sources", "list")
	var res []Suggestion
	for _, line := range strings.Split(out, "\n") {
		if m := nugetSourceLineRE.FindStringSubmatch(line); len(m) == 2 {
			res = append(res, Suggestion{Value: strings.TrimSpace(m[1]), Display: strings.TrimSpace(line), Description: "NuGet source", Type: TypeArgument})
		}
	}
	return dedupeSuggestions(res)
}

var msbuildTargetRE = regexp.MustCompile(`<\s*Target\b[^>]*\bName\s*=\s*['\"]([^'\"]+)`)

func msbuildTargets(cwd string) []Suggestion {
	var files []string
	for _, pattern := range []string{"*.csproj", "*.fsproj", "*.vbproj", "*.proj", "*.targets", "*.sln"} {
		matches, _ := filepath.Glob(filepath.Join(cwd, pattern))
		files = append(files, matches...)
	}
	var res []Suggestion
	for _, file := range files {
		data, err := readFileLimit(file, maxCompletionFileSize)
		if err != nil {
			continue
		}
		for _, m := range msbuildTargetRE.FindAllStringSubmatch(string(data), -1) {
			res = append(res, Suggestion{Value: m[1], Display: m[1], Description: "MSBuild target", Type: TypeArgument})
		}
	}
	return dedupeSuggestions(res)
}
