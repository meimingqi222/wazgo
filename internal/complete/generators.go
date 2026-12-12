package complete

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Generator produces dynamic suggestions in the given working directory.
type Generator func(cwd string) []Suggestion

// builtinGenerators is a best-effort Go implementation of the most impactful
// dynamic generators referenced by name in the command specs. Unknown names
// simply yield no dynamic candidates.
var builtinGenerators = map[string]Generator{
	"local_branches":            gitBranches,
	"branches":                  gitBranches,
	"remotes":                   gitRemotes,
	"listremotes":               gitRemotes,
	"tags":                      gitTags,
	"commits":                   gitCommits,
	"revs":                      gitRevs,
	"staged_files":              gitStagedFiles,
	"modified_files":            gitModifiedFiles,
	"running_docker_containers": dockerRunningContainers,
	"docker_containers":         dockerAllContainers,
	"image_with_tags":           dockerImages,
	"compose_services":          dockerComposeServices,
	"formulae_generator":        brewFormulae,
	"npm_scripts":               npmScripts,
	"get_scripts_generator":     npmScripts,
	"scripts":                   npmScripts,
	"cargo_bins":                cargoBins,
	"bin_list":                  cargoBins,
	"ssh_hosts":                 sshHosts,
	"hosts":                     sshHosts,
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

func gitBranches(cwd string) []Suggestion {
	out := runCommand(cwd, "git", "branch", "--format=%(refname:short)")
	return linesToSuggestions(out, "branch")
}

func gitRemotes(cwd string) []Suggestion {
	return linesToSuggestions(runCommand(cwd, "git", "remote"), "remote")
}

func gitTags(cwd string) []Suggestion {
	return linesToSuggestions(runCommand(cwd, "git", "tag", "--list"), "tag")
}

func gitCommits(cwd string) []Suggestion {
	out := runCommand(cwd, "git", "log", "--format=%h %s", "-n", "50")
	var res []Suggestion
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		hash, subject, _ := strings.Cut(line, " ")
		res = append(res, Suggestion{Value: hash, Display: line, Description: subject, Type: TypeArgument})
	}
	return res
}

func gitRevs(cwd string) []Suggestion {
	return append(gitBranches(cwd), gitTags(cwd)...)
}

func gitStagedFiles(cwd string) []Suggestion {
	out := runCommand(cwd, "git", "diff", "--cached", "--name-only")
	return linesToSuggestions(out, "staged")
}

func gitModifiedFiles(cwd string) []Suggestion {
	out := runCommand(cwd, "git", "diff", "--name-only")
	return linesToSuggestions(out, "modified")
}

func dockerRunningContainers(cwd string) []Suggestion {
	out := runCommand(cwd, "docker", "ps", "--format", "{{.Names}}")
	return linesToSuggestions(out, "running container")
}

func dockerAllContainers(cwd string) []Suggestion {
	out := runCommand(cwd, "docker", "ps", "-a", "--format", "{{.Names}}")
	return linesToSuggestions(out, "container")
}

func dockerImages(cwd string) []Suggestion {
	out := runCommand(cwd, "docker", "images", "--format", "{{.Repository}}:{{.Tag}}")
	var res []Suggestion
	for _, s := range linesToSuggestions(out, "image") {
		if !strings.HasSuffix(s.Value, ":<none>") && s.Value != "<none>:<none>" {
			res = append(res, s)
		}
	}
	return res
}

func dockerComposeServices(cwd string) []Suggestion {
	out := runCommand(cwd, "docker", "compose", "config", "--services")
	return linesToSuggestions(out, "compose service")
}

func brewFormulae(cwd string) []Suggestion {
	out := runCommand(cwd, "brew", "list", "-1")
	return linesToSuggestions(out, "installed formula")
}

func npmScripts(cwd string) []Suggestion {
	data, err := os.ReadFile(filepath.Join(cwd, "package.json"))
	if err != nil {
		return nil
	}
	var pkg struct {
		Scripts map[string]string `json:"scripts"`
	}
	if json.Unmarshal(data, &pkg) != nil {
		return nil
	}
	var out []Suggestion
	for name, cmd := range pkg.Scripts {
		out = append(out, Suggestion{Value: name, Display: name, Description: cmd, Type: TypeArgument})
	}
	return out
}

func cargoBins(cwd string) []Suggestion {
	data, err := os.ReadFile(filepath.Join(cwd, "Cargo.toml"))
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

func sshHosts(cwd string) []Suggestion {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	data, err := os.ReadFile(filepath.Join(home, ".ssh", "config"))
	if err != nil {
		return nil
	}
	var out []Suggestion
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && strings.EqualFold(fields[0], "Host") {
			for _, h := range fields[1:] {
				if !strings.ContainsAny(h, "*?") {
					out = append(out, Suggestion{Value: h, Display: h, Description: "ssh host", Type: TypeArgument})
				}
			}
		}
	}
	return out
}
