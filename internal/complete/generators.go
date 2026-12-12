package complete

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Generator produces dynamic suggestions in the given working directory.
type Generator func(cwd string) []Suggestion

// RequestGenerator produces dynamic suggestions that depend on the command
// line already typed, such as a namespace selected earlier in the input.
type RequestGenerator func(req Request, query string) []Suggestion

var builtinRequestGenerators = map[string]RequestGenerator{
	"namespace":               kubectlNamespacesForRequest,
	"running_pods":            kubectlRunningPodsForRequest,
	"type_or_type_slash_name": kubectlTypeOrNameForRequest,
}

// builtinGenerators is a best-effort Go implementation of the most impactful
// dynamic generators referenced by name in the command specs. Unknown names
// simply yield no dynamic candidates.
var builtinGenerators = map[string]Generator{
	// git
	"local_branches":         gitBranches,
	"branches":               gitBranches,
	"remote_branches":        gitRemoteBranches,
	"refs_remote_branches":   gitRemoteBranches,
	"remotes":                gitRemotes,
	"listremotes":            gitRemotes,
	"tags":                   gitTags,
	"commits":                gitCommits,
	"revs":                   gitRevs,
	"stashes":                gitStashes,
	"staged_files":           gitStagedFiles,
	"modified_files":         gitModifiedFiles,
	"files_for_staging":      gitFilesForStaging,
	"tracked_files":          gitTrackedFiles,
	"worktrees":              gitWorktrees,
	"aliases":                gitAliases,
	"treeish":                gitRevs,
	"local_or_remote_branch": gitAllBranches,
	"push_refspec_branches":  gitBranches,
	"push_refspec_tags":      gitTags,
	// docker
	"running_docker_containers": dockerRunningContainers,
	"docker_containers":         dockerAllContainers,
	"all_docker_containers":     dockerAllContainers,
	"image_with_tags":           dockerImages,
	"compose_services":          dockerComposeServices,
	"list_docker_swarm_nodes":   dockerSwarmNodes,
	"list_docker_services":      dockerSwarmServices,
	"list_docker_plugins":       dockerPlugins,
	"all_docker_contexts":       dockerContexts,
	"docker_images":             dockerImages,
	"paused_docker_containers":  dockerPausedContainers,
	"list_docker_networks":      dockerNetworks,
	"docker_volumes":            dockerVolumes,
	"list_docker_volumes":       dockerVolumes,
	"list_docker_secrets":       dockerSecrets,
	"list_docker_stacks":        dockerStacks,
	// node / package managers
	"npm_scripts":                  npmScripts,
	"get_scripts_generator":        npmScripts,
	"scripts":                      npmScripts,
	"workspace_generator":          npmWorkspaces,
	"workspace_packages_generator": npmWorkspaces,
	"dependencies_generator":       npmDependencies,
	"formulae_generator":           brewFormulae,
	"services":                     brewServices,
	// rust
	"cargo_bins":          cargoBins,
	"bin_list":            cargoBins,
	"target_list":         rustupTargets,
	"features_generators": cargoFeatures,
	"test_targets":        cargoTestTargets,
	// system
	"ssh_hosts":              sshHosts,
	"hosts":                  sshHosts,
	"network_interfaces":     networkInterfaces,
	"netns":                  netnsList,
	"units":                  systemdUnits,
	"python_versions":        pythonVersions,
	"entries":                passEntries,
	"emulators":              androidEmulators,
	"installed_plugins":      asdfPlugins,
	"installed_versions":     asdfVersions,
	"shims":                  asdfShims,
	"list_pr":                ghPrs,
	"context":                kubectlContexts,
	"deployments":            kubectlDeployments,
	"resource_type":          kubectlResources,
	"node":                   kubectlNodes,
	"namespace":              kubectlNamespaces,
	"running_pods":           kubectlRunningPods,
	"cluster":                kubectlClusters,
	"list_prefix":            dpkgPackages,
	"list_packages":          pipPackages,
	"pip_installed_packages": pipPackages,
	"list_targets":           makeTargets,
	"process":                processIDs,
	"process_name":           processNames,
	"signal_name":            signalNames,
	"known_hosts":            sshHosts,
	"cat_ssh_known_hosts":    sshHosts,
	"cat_ssh_config":         sshHosts,
	"address_list":           terraformAddresses,
	// tmux
	"target_session": tmuxSessions,
	"target_client":  tmuxClients,
	"window_name":    tmuxWindows,
	"src_pane":       tmuxPanes,
	"target_pane":    tmuxPanes,
	"buffer_name":    tmuxBuffers,
	// cloud / system inventory
	"resource_groups":         azResourceGroups,
	"resource":                kubectlResources,
	"type_or_type_slash_name": kubectlResources,
	"list_installed_packages": installedPackages,
	"loader":                  esbuildLoaders,
}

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
	out := runCommand(cwd, "git", "diff", "--cached", "--name-only", "-z")
	return nulSeparatedSuggestions(out, "staged")
}

func gitModifiedFiles(cwd string) []Suggestion {
	out := runCommand(cwd, "git", "diff", "--name-only", "-z")
	return nulSeparatedSuggestions(out, "modified")
}

func gitFilesForStaging(cwd string) []Suggestion {
	out := runCommand(cwd, "git", "ls-files", "-z", "--modified", "--others", "--exclude-standard")
	return nulSeparatedSuggestions(out, "file")
}

func gitTrackedFiles(cwd string) []Suggestion {
	return nulSeparatedSuggestions(runCommand(cwd, "git", "ls-files", "-z"), "tracked file")
}

func gitWorktrees(cwd string) []Suggestion {
	out := runCommand(cwd, "git", "worktree", "list", "--porcelain")
	var res []Suggestion
	for _, line := range strings.Split(out, "\n") {
		if path, ok := strings.CutPrefix(line, "worktree "); ok {
			res = append(res, Suggestion{Value: path, Display: path, Description: "worktree", Type: TypeArgument})
		}
	}
	return res
}

func gitAliases(cwd string) []Suggestion {
	out := runCommand(cwd, "git", "config", "--get-regexp", `^alias\.`)
	var res []Suggestion
	for _, line := range strings.Split(out, "\n") {
		key, expansion, _ := strings.Cut(line, " ")
		name := strings.TrimPrefix(key, "alias.")
		if name != "" {
			res = append(res, Suggestion{Value: name, Display: name, Description: expansion, Type: TypeArgument})
		}
	}
	return res
}

func gitAllBranches(cwd string) []Suggestion {
	return append(gitBranches(cwd), gitRemoteBranches(cwd)...)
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

func dockerPausedContainers(cwd string) []Suggestion {
	out := runCommand(cwd, "docker", "ps", "--filter", "status=paused", "--format", "{{.Names}}")
	return linesToSuggestions(out, "paused container")
}

func dockerNetworks(cwd string) []Suggestion {
	out := runCommand(cwd, "docker", "network", "ls", "--format", "{{.Name}}")
	return linesToSuggestions(out, "network")
}

func dockerVolumes(cwd string) []Suggestion {
	out := runCommand(cwd, "docker", "volume", "ls", "--format", "{{.Name}}")
	return linesToSuggestions(out, "volume")
}

func dockerSecrets(cwd string) []Suggestion {
	out := runCommand(cwd, "docker", "secret", "ls", "--format", "{{.Name}}")
	return linesToSuggestions(out, "secret")
}

func dockerStacks(cwd string) []Suggestion {
	out := runCommand(cwd, "docker", "stack", "ls", "--format", "{{.Name}}")
	return linesToSuggestions(out, "stack")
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
	data, err := readFileLimit(filepath.Join(cwd, "package.json"), maxCompletionFileSize)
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

func sshHosts(cwd string) []Suggestion {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	seen := map[string]bool{}
	var out []Suggestion
	add := func(host, desc string) {
		if host != "" && !seen[host] {
			seen[host] = true
			out = append(out, Suggestion{Value: host, Display: host, Description: desc, Type: TypeArgument})
		}
	}
	if data, err := readFileLimit(filepath.Join(home, ".ssh", "config"), maxCompletionFileSize); err == nil {
		for _, line := range strings.Split(string(data), "\n") {
			fields := strings.Fields(line)
			if len(fields) >= 2 && strings.EqualFold(fields[0], "Host") {
				for _, h := range fields[1:] {
					if !strings.ContainsAny(h, "*?") {
						add(h, "ssh host")
					}
				}
			}
		}
	}
	for _, name := range []string{"known_hosts", "known_hosts2"} {
		if data, err := readFileLimit(filepath.Join(home, ".ssh", name), maxCompletionFileSize); err == nil {
			for _, h := range parseKnownHosts(string(data)) {
				add(h, "known host")
			}
		}
	}
	return out
}

func parseKnownHosts(data string) []string {
	seen := map[string]bool{}
	var out []string
	for _, line := range strings.Split(data, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		hosts := fields[0]
		if strings.HasPrefix(hosts, "@") {
			if len(fields) < 4 {
				continue
			}
			hosts = fields[1]
		}
		for _, host := range strings.Split(hosts, ",") {
			if host == "" || strings.HasPrefix(host, "|") || strings.ContainsAny(host, "*?") {
				continue
			}
			if strings.HasPrefix(host, "[") {
				if end := strings.IndexByte(host, ']'); end > 0 {
					host = host[1:end]
				}
			}
			if host != "" && !seen[host] {
				seen[host] = true
				out = append(out, host)
			}
		}
	}
	return out
}

func gitRemoteBranches(cwd string) []Suggestion {
	out := runCommand(cwd, "git", "branch", "-r", "--format=%(refname:short)")
	var res []Suggestion
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.Contains(line, "HEAD") {
			continue
		}
		res = append(res, Suggestion{Value: line, Display: line, Description: "remote branch", Type: TypeArgument})
	}
	return res
}

func gitStashes(cwd string) []Suggestion {
	out := runCommand(cwd, "git", "stash", "list", "--format=%gd %s")
	var res []Suggestion
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		ref, subj, _ := strings.Cut(line, " ")
		res = append(res, Suggestion{Value: ref, Display: line, Description: subj, Type: TypeArgument})
	}
	return res
}

func dockerSwarmNodes(cwd string) []Suggestion {
	return linesToSuggestions(runCommand(cwd, "docker", "node", "ls", "--format", "{{.Hostname}}"), "swarm node")
}

func dockerSwarmServices(cwd string) []Suggestion {
	return linesToSuggestions(runCommand(cwd, "docker", "service", "ls", "--format", "{{.Name}}"), "swarm service")
}

func dockerPlugins(cwd string) []Suggestion {
	return linesToSuggestions(runCommand(cwd, "docker", "plugin", "ls", "--format", "{{.Name}}"), "plugin")
}

func dockerContexts(cwd string) []Suggestion {
	return linesToSuggestions(runCommand(cwd, "docker", "context", "ls", "--format", "{{.Name}}"), "context")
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

func npmWorkspaces(cwd string) []Suggestion {
	pkg := readPackageJSON(cwd)
	if pkg == nil {
		return nil
	}
	var names []string
	switch ws := pkg["workspaces"].(type) {
	case []any:
		for _, w := range ws {
			if s, ok := w.(string); ok {
				names = append(names, s)
			}
		}
	case map[string]any:
		if arr, ok := ws["packages"].([]any); ok {
			for _, w := range arr {
				if s, ok := w.(string); ok {
					names = append(names, s)
				}
			}
		}
	}
	// Workspace globs like "packages/*" — expand one level against the filesystem.
	var out []Suggestion
	for _, pattern := range names {
		matches, _ := filepath.Glob(filepath.Join(cwd, filepath.FromSlash(pattern)))
		if len(matches) == 0 {
			out = append(out, Suggestion{Value: pattern, Display: pattern, Description: "workspace", Type: TypeArgument})
			continue
		}
		for _, m := range matches {
			if sub := readPackageJSON(m); sub != nil {
				if name, ok := sub["name"].(string); ok {
					out = append(out, Suggestion{Value: name, Display: name, Description: "workspace package", Type: TypeArgument})
					continue
				}
			}
			rel, _ := filepath.Rel(cwd, m)
			out = append(out, Suggestion{Value: rel, Display: rel, Description: "workspace", Type: TypeArgument})
		}
	}
	return out
}

func npmDependencies(cwd string) []Suggestion {
	pkg := readPackageJSON(cwd)
	if pkg == nil {
		return nil
	}
	var out []Suggestion
	for _, field := range []string{"dependencies", "devDependencies"} {
		if deps, ok := pkg[field].(map[string]any); ok {
			for name, ver := range deps {
				desc := field
				if v, ok := ver.(string); ok {
					desc = field + " " + v
				}
				out = append(out, Suggestion{Value: name, Display: name, Description: desc, Type: TypeArgument})
			}
		}
	}
	return out
}

func brewServices(cwd string) []Suggestion {
	out := runCommand(cwd, "brew", "services", "list")
	var res []Suggestion
	for i, line := range strings.Split(out, "\n") {
		if i == 0 || strings.TrimSpace(line) == "" {
			continue // header row: Name Status User File
		}
		fields := strings.Fields(line)
		if len(fields) > 0 {
			res = append(res, Suggestion{Value: fields[0], Display: fields[0], Description: "brew service", Type: TypeArgument})
		}
	}
	return res
}

func rustupTargets(cwd string) []Suggestion {
	out := runCommand(cwd, "rustup", "target", "list", "--installed")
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

func networkInterfaces(cwd string) []Suggestion {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var out []Suggestion
	for _, iface := range ifaces {
		out = append(out, Suggestion{Value: iface.Name, Display: iface.Name, Description: "network interface", Type: TypeArgument})
	}
	return out
}

func netnsList(cwd string) []Suggestion {
	return linesToSuggestions(runCommand(cwd, "ip", "netns", "list"), "netns")
}

func systemdUnits(cwd string) []Suggestion {
	out := runCommand(cwd, "systemctl", "list-units", "--all", "--no-legend", "--no-pager")
	var res []Suggestion
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) > 0 && strings.Contains(fields[0], ".") {
			res = append(res, Suggestion{Value: fields[0], Display: fields[0], Description: "unit", Type: TypeArgument})
		}
	}
	return res
}

func pythonVersions(cwd string) []Suggestion {
	seen := map[string]bool{}
	var out []Suggestion
	add := func(v, desc string) {
		if v != "" && !seen[v] {
			seen[v] = true
			out = append(out, Suggestion{Value: v, Display: v, Description: desc, Type: TypeArgument})
		}
	}
	if home, err := os.UserHomeDir(); err == nil {
		if entries, err := os.ReadDir(filepath.Join(home, ".pyenv", "versions")); err == nil {
			for _, e := range entries {
				add(e.Name(), "pyenv version")
			}
		}
	}
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			name := e.Name()
			if name == "python" || name == "python3" || (strings.HasPrefix(name, "python3.") && !strings.HasSuffix(name, "m")) {
				if len(strings.TrimPrefix(name, "python3.")) <= 2 {
					add(name, "python")
				}
			}
		}
	}
	return out
}

func passEntries(cwd string) []Suggestion {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	root := os.Getenv("PASSWORD_STORE_DIR")
	if root == "" {
		root = filepath.Join(home, ".password-store")
	}
	var out []Suggestion
	filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return nil
		}
		if strings.HasSuffix(path, ".gpg") {
			rel, _ := filepath.Rel(root, path)
			name := strings.TrimSuffix(filepath.ToSlash(rel), ".gpg")
			out = append(out, Suggestion{Value: name, Display: name, Description: "password entry", Type: TypeArgument})
		}
		if len(out) > 500 {
			return filepath.SkipAll
		}
		return nil
	})
	return out
}

func androidEmulators(cwd string) []Suggestion {
	return linesToSuggestions(runCommand(cwd, "emulator", "-list-avds"), "emulator")
}

func asdfPlugins(cwd string) []Suggestion {
	return linesToSuggestions(runCommand(cwd, "asdf", "plugin", "list"), "asdf plugin")
}

func asdfVersions(cwd string) []Suggestion {
	out := runCommand(cwd, "asdf", "list")
	var res []Suggestion
	for _, line := range strings.Split(out, "\n") {
		for _, v := range strings.Fields(line) {
			res = append(res, Suggestion{Value: v, Display: v, Description: "installed version", Type: TypeArgument})
		}
	}
	return res
}

func asdfShims(cwd string) []Suggestion {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	entries, err := os.ReadDir(filepath.Join(home, ".asdf", "shims"))
	if err != nil {
		return nil
	}
	var out []Suggestion
	for _, e := range entries {
		out = append(out, Suggestion{Value: e.Name(), Display: e.Name(), Description: "asdf shim", Type: TypeArgument})
	}
	return out
}

func ghPrs(cwd string) []Suggestion {
	out := runCommand(cwd, "gh", "pr", "list", "--limit", "30", "--json", "number,title,headRefName")
	var prs []struct {
		Number int    `json:"number"`
		Title  string `json:"title"`
		Branch string `json:"headRefName"`
	}
	if json.Unmarshal([]byte(out), &prs) != nil {
		return nil
	}
	var res []Suggestion
	for _, pr := range prs {
		num := strconv.Itoa(pr.Number)
		res = append(res, Suggestion{Value: num, Display: num + " " + pr.Title, Description: pr.Branch, Type: TypeArgument})
	}
	return res
}

func kubectlContexts(cwd string) []Suggestion {
	return linesToSuggestions(runCommand(cwd, "kubectl", "config", "get-contexts", "-o", "name"), "context")
}

func kubectlDeployments(cwd string) []Suggestion {
	out := runCommand(cwd, "kubectl", "get", "deployments", "-o", "name")
	var res []Suggestion
	for _, s := range linesToSuggestions(out, "deployment") {
		s.Value = strings.TrimPrefix(s.Value, "deployment.apps/")
		s.Display = s.Value
		res = append(res, s)
	}
	return res
}

func dpkgPackages(cwd string) []Suggestion {
	return linesToSuggestions(runCommand(cwd, "dpkg-query", "-W", "-f=${Package}\n"), "installed package")
}

func terraformAddresses(cwd string) []Suggestion {
	return linesToSuggestions(runCommand(cwd, "terraform", "state", "list"), "resource address")
}

func tmuxSessions(cwd string) []Suggestion {
	return linesToSuggestions(runCommand(cwd, "tmux", "list-sessions", "-F", "#{session_name}"), "session")
}

func tmuxClients(cwd string) []Suggestion {
	return linesToSuggestions(runCommand(cwd, "tmux", "list-clients", "-F", "#{client_name}"), "client")
}

func tmuxWindows(cwd string) []Suggestion {
	return linesToSuggestions(runCommand(cwd, "tmux", "list-windows", "-a", "-F", "#{window_name}"), "window")
}

func tmuxPanes(cwd string) []Suggestion {
	out := runCommand(cwd, "tmux", "list-panes", "-a", "-F", "#{session_name}:#{window_index}.#{pane_index}")
	return linesToSuggestions(out, "pane")
}

func tmuxTargets(cwd string) []Suggestion {
	return append(tmuxSessions(cwd), tmuxWindows(cwd)...)
}

func tmuxBuffers(cwd string) []Suggestion {
	return linesToSuggestions(runCommand(cwd, "tmux", "list-buffers", "-F", "#{buffer_name}"), "buffer")
}

func azResourceGroups(cwd string) []Suggestion {
	out := runCommand(cwd, "az", "group", "list", "--query", "[].name", "-o", "tsv")
	return linesToSuggestions(out, "resource group")
}

func kubectlResources(cwd string) []Suggestion {
	out := runCommand(cwd, "kubectl", "api-resources", "--no-headers", "--cached=true")
	var res []Suggestion
	seen := map[string]bool{}
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 || seen[fields[0]] {
			continue
		}
		seen[fields[0]] = true
		res = append(res, Suggestion{Value: fields[0], Display: fields[0], Description: "resource type", Type: TypeArgument})
	}
	if len(res) == 0 {
		// Fallback static list when the cluster is unreachable.
		for _, r := range []string{"pods", "services", "deployments", "nodes", "namespaces", "configmaps", "secrets", "ingress", "jobs", "cronjobs", "statefulsets", "daemonsets", "persistentvolumeclaims"} {
			res = append(res, Suggestion{Value: r, Display: r, Description: "resource type", Type: TypeArgument})
		}
	}
	return res
}

func pipPackages(cwd string) []Suggestion {
	out := runCommand(cwd, "pip", "list", "--format=freeze")
	if out == "" {
		out = runCommand(cwd, "pip3", "list", "--format=freeze")
	}
	var res []Suggestion
	for _, line := range strings.Split(out, "\n") {
		name, _, _ := strings.Cut(line, "==")
		if name != "" {
			res = append(res, Suggestion{Value: name, Display: name, Description: "installed package", Type: TypeArgument})
		}
	}
	return res
}

func makeTargets(cwd string) []Suggestion {
	var data []byte
	for _, name := range []string{"GNUmakefile", "makefile", "Makefile"} {
		if b, err := readFileLimit(filepath.Join(cwd, name), maxCompletionFileSize); err == nil {
			data = b
			break
		}
	}
	if len(data) == 0 {
		return nil
	}
	seen := map[string]bool{}
	var res []Suggestion
	for _, line := range strings.Split(string(data), "\n") {
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "\t") || strings.HasPrefix(line, " ") || strings.HasPrefix(line, ".") {
			continue
		}
		colon := strings.IndexByte(line, ':')
		equals := strings.IndexByte(line, '=')
		if colon <= 0 || (equals >= 0 && equals < colon) {
			continue
		}
		for _, target := range strings.Fields(line[:colon]) {
			if target == "" || strings.ContainsAny(target, "%$") || seen[target] {
				continue
			}
			seen[target] = true
			res = append(res, Suggestion{Value: target, Display: target, Description: "make target", Type: TypeArgument})
		}
	}
	return res
}

func processIDs(cwd string) []Suggestion {
	out := runCommand(cwd, "ps", "-eo", "pid=,comm=")
	var res []Suggestion
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 {
			res = append(res, Suggestion{Value: fields[0], Display: line, Description: fields[1], Type: TypeArgument})
		}
	}
	return res
}

func processNames(cwd string) []Suggestion {
	seen := map[string]bool{}
	var res []Suggestion
	for _, proc := range processIDs(cwd) {
		if !seen[proc.Description] {
			seen[proc.Description] = true
			res = append(res, Suggestion{Value: proc.Description, Display: proc.Description, Description: "process", Type: TypeArgument})
		}
	}
	return res
}

func signalNames(cwd string) []Suggestion {
	var res []Suggestion
	for _, sig := range []string{"HUP", "INT", "QUIT", "ILL", "TRAP", "ABRT", "BUS", "FPE", "KILL", "USR1", "SEGV", "USR2", "PIPE", "ALRM", "TERM", "STKFLT", "CHLD", "CONT", "STOP", "TSTP", "TTIN", "TTOU", "URG", "XCPU", "XFSZ", "VTALRM", "PROF", "WINCH", "IO", "PWR", "SYS"} {
		res = append(res, Suggestion{Value: sig, Display: sig, Description: "signal", Type: TypeArgument})
	}
	return res
}

func kubectlNames(cwd, resource string, args ...string) []Suggestion {
	argv := []string{"get", resource, "--no-headers", "-o", "custom-columns=NAME:.metadata.name"}
	argv = append(argv, args...)
	return linesToSuggestions(runCommand(cwd, "kubectl", argv...), "resource")
}

func kubectlNodes(cwd string) []Suggestion {
	return kubectlNames(cwd, "nodes")
}

func kubectlNamespaces(cwd string) []Suggestion {
	return kubectlNames(cwd, "namespaces")
}

func kubectlNamespacesForRequest(req Request, query string) []Suggestion {
	return kubectlNames(req.Cwd, "namespaces", kubectlConnectionArgs(req)...)
}

func kubectlRunningPods(cwd string) []Suggestion {
	return kubectlNames(cwd, "pods", "--field-selector=status.phase=Running")
}

func kubectlFlagValues(req Request, longName, shortName string) map[string]string {
	tokens, _ := tokenizeForCompletion(req.Line, req.Shell)
	values := map[string]string{}
	for i, token := range tokens {
		if token == longName || (shortName != "" && token == shortName) {
			if i+1 < len(tokens) {
				values[strings.TrimLeft(longName, "-")] = tokens[i+1]
			}
			continue
		}
		if value, ok := strings.CutPrefix(token, longName+"="); ok {
			values[strings.TrimLeft(longName, "-")] = value
			continue
		}
		if shortName != "" && strings.HasPrefix(token, shortName) && !strings.HasPrefix(token, "--") && len(token) > len(shortName) {
			value := strings.TrimPrefix(token[len(shortName):], "=")
			values[strings.TrimLeft(longName, "-")] = value
		}
	}
	return values
}

func kubectlNamespace(req Request) string {
	return kubectlFlagValues(req, "--namespace", "-n")["namespace"]
}

func kubectlContext(req Request) string {
	return kubectlFlagValues(req, "--context", "")["context"]
}

func kubectlKubeconfig(req Request) string {
	tokens, _ := tokenizeForCompletion(req.Line, req.Shell)
	value := ""
	attached := false
	for i, token := range tokens {
		if token == "--kubeconfig" && i+1 < len(tokens) {
			value = tokens[i+1]
			attached = false
			continue
		}
		if v, ok := strings.CutPrefix(token, "--kubeconfig="); ok {
			value = v
			attached = true
		}
	}
	// Shells expand a tilde when it starts a separate word, but not when it
	// follows `=` inside `--kubeconfig=~/path`.
	if attached {
		return value
	}
	return expandTildePath(value)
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

func kubectlConnectionArgs(req Request) []string {
	var args []string
	if kubeconfig := kubectlKubeconfig(req); kubeconfig != "" {
		args = append(args, "--kubeconfig", kubeconfig)
	}
	if context := kubectlContext(req); context != "" {
		args = append(args, "--context", context)
	}
	if namespace := kubectlNamespace(req); namespace != "" {
		args = append(args, "--namespace", namespace)
	}
	return args
}

func kubectlRunningPodsForRequest(req Request, query string) []Suggestion {
	args := []string{"--field-selector=status.phase=Running"}
	args = append(args, kubectlConnectionArgs(req)...)
	return kubectlNames(req.Cwd, "pods", args...)
}

func kubectlTypeOrNameForRequest(req Request, query string) []Suggestion {
	slash := strings.IndexByte(query, '/')
	if slash <= 0 {
		return kubectlResources(req.Cwd)
	}
	resourceType := query[:slash]
	values := kubectlNames(req.Cwd, resourceType, kubectlConnectionArgs(req)...)
	for i := range values {
		values[i].Value = resourceType + "/" + values[i].Value
	}
	return values
}

func kubectlClusters(cwd string) []Suggestion {
	out := runCommand(cwd, "kubectl", "config", "get-clusters")
	var res []Suggestion
	for i, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || (i == 0 && line == "NAME") {
			continue
		}
		res = append(res, Suggestion{Value: line, Display: line, Description: "cluster", Type: TypeArgument})
	}
	return res
}

func installedPackages(cwd string) []Suggestion {
	if out := runCommand(cwd, "pacman", "-Qq"); out != "" {
		return linesToSuggestions(out, "installed package")
	}
	if out := runCommand(cwd, "rpm", "-qa", "--qf", "%{NAME}\n"); out != "" {
		return linesToSuggestions(out, "installed package")
	}
	return dpkgPackages(cwd)
}

func esbuildLoaders(cwd string) []Suggestion {
	var out []Suggestion
	for _, l := range []string{"js", "ts", "jsx", "tsx", "css", "json", "text", "base64", "dataurl", "file", "binary", "copy", "empty"} {
		out = append(out, Suggestion{Value: l, Display: l, Description: "loader", Type: TypeArgument})
	}
	return out
}
