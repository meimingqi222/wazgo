package complete

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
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
	"namespace":                kubectlNamespacesForRequest,
	"running_pods":             kubectlRunningPodsForRequest,
	"type_or_type_slash_name":  kubectlTypeOrNameForRequest,
	"user":                     userNamesForRequest,
	"role":                     kubectlRolesForRequest,
	"cluster_role":             kubectlClusterRolesForRequest,
	"mcp_servers":              mcpServersForRequest,
	"list":                     contextListForRequest,
	"list_prefix":              aptAvailablePackagesForRequest,
	"completions":              completionsForRequest,
	"until_package_json_do_cd": packageJSONContextForRequest,
	"until_node_modules_do_cd": nodeModuleBinsForRequest,
	"until_turbo_json_do_cd":   turboTasksForRequest,
	"workspace_list":           terraformWorkspacesForRequest,
	"terraform_workspace_list": terraformWorkspacesForRequest,
	"projects":                 projectsForRequest,
	"log":                      logValuesForRequest,
	"status":                   statusValuesForRequest,
	"variables":                variablesForRequest,
	"ls":                       lsGeneratorForRequest,
	"plugin_list":              pluginListForRequest,
	"nodes":                    nodesForRequest,
	"topics":                   ros2Topics,
	"until_rush_json_do_cd":    rushProjects,
	"npms_search":              npmSearchForRequest,
	"npm_registry_search":      npmSearchForRequest,
}

// builtinGenerators is a best-effort Go implementation of the most impactful
// dynamic generators referenced by name in the command specs. Unknown names
// simply yield no dynamic candidates.
var builtinGenerators = map[string]Generator{
	// git
	"local_branches":            gitBranches,
	"branches":                  gitBranches,
	"remote_branches":           gitRemoteBranches,
	"refs_remote_branches":      gitRemoteBranches,
	"remotes":                   gitRemotes,
	"listremotes":               gitRemotes,
	"tags":                      gitTags,
	"commits":                   gitCommits,
	"revs":                      gitRevs,
	"stashes":                   gitStashes,
	"staged_files":              gitStagedFiles,
	"modified_files":            gitModifiedFiles,
	"files_for_staging":         gitFilesForStaging,
	"tracked_files":             gitTrackedFiles,
	"worktrees":                 gitWorktrees,
	"aliases":                   gitAliases,
	"treeish":                   gitRevs,
	"local_or_remote_branch":    gitAllBranches,
	"push_refspec_branches":     gitBranches,
	"push_refspec_tags":         gitTags,
	"git_branch":                gitBranches,
	"git_remote":                gitRemotes,
	"type_branches":             gitBranches,
	"tag":                       gitTags,
	"settings_generator":        gitConfigSettings,
	"search_branches":           gitBranches,
	"status_staged_or_unstaged": gitFilesForStaging,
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
	"read_manifest":       cargoBins,
	"target_list":         rustupTargets,
	"features_generators": cargoFeatures,
	"test_targets":        cargoTestTargets,
	"spec":                cargoInstalledPackages,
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
	"processes":              processIDs,
	"process_name":           processNames,
	"get_process_names":      processNames,
	"sessions":               screenSessions,
	"session_names":          tmuxSessions,
	"recipes":                justRecipes,
	"user_name":              systemUsers,
	"users":                  systemUsers,
	"users_or_groups":        usersOrGroups,
	"uninstall_cask":         brewCasks,
	"tunnel_interfaces":      networkInterfaces,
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
	"resource_groups":                 azResourceGroups,
	"resource":                        kubectlResources,
	"type_or_type_slash_name":         kubectlResources,
	"list_installed_packages":         installedPackages,
	"list_all_packages":               installedPackages,
	"list_available_packages":         aptAvailablePackages,
	"list_upgradable":                 aptUpgradablePackages,
	"list_all_deb_files_in_cwd":       debFilesInCwd,
	"list_all_pkg_tar_files_in_cwd":   pkgTarFilesInCwd,
	"loader":                          esbuildLoaders,
	"interfaces":                      networkInterfaces,
	"output_list":                     terraformOutputs,
	"state_list":                      terraformStates,
	"version_list":                    pythonVersions,
	"workspace_names_generator":       npmWorkspaces,
	"vp_workspace_packages_generator": npmWorkspaces,
	"vp_tasks_generator":              npmScripts,
	"workspace_targets":               nxProjects,
	"project_dependencies":            uvProjectDependencies,
	"project_aliases":                 firebaseProjectAliases,
	"sysctl_hw_ncpu":                  cpuCounts,
	"vagrant_machines":                vagrantMachines,
	"vagrant_boxes":                   vagrantBoxes,
	"profiles":                        awsProfiles,
	"s3_buckets":                      awsS3Buckets,
	"api_graphql_string_viewer":       ghCurrentRepo,
	"repo_list_owner":                 ghRepos,
	"unknow_dev_null_possible":        batWhenValues,
	"unknow_dev_null_possible_bat":    batWhenValues,
	"unknow_dev_null_possible_color":  batWhenValues,
	"unknow_dev_null_possible_italic": batWhenValues,
	"unknow_dev_null_possible_wrap":   batWrapValues,
	"severity_remaining":              trivySeverities,
	"scanners_remaining":              trivyScanners,
	"sections_remaining":              manSections,
	"unit_types":                      systemdUnitTypes,
	"unit_states":                     systemdUnitStates,
	"user_units":                      systemdUserUnits,
	"timezones":                       timezones,
	"tool_generator":                  goTools,
	"test_list":                       cargoTestTargets,
	"subscriptions":                   azSubscriptions,
	"webapps":                         azWebApps,
	"vms":                             azVMs,
	"storage_accounts":                azStorageAccounts,
	"gcloud_projects":                 gcloudProjects,
	"wsl_distributions":               wslDistributions,
	"wsl_distribution_ids":            wslDistributionIDs,
	"wsl_online_distributions":        wslOnlineDistributions,
	"pipx_packages":                   pipxPackages,
	"choco_packages":                  chocoPackages,
	"scoop_apps":                      scoopApps,
	"winget_sources":                  wingetSources,
	"nuget_sources":                   nugetSources,
	"msbuild_targets":                 msbuildTargets,
	"completions_devices":             ffmpegDevices,
	"completions_bat":                 batLanguages,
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
	return kubeNames(cwd, "kubectl", resource, args...)
}

func kubeNames(cwd, binary, resource string, args ...string) []Suggestion {
	argv := []string{"get", resource, "--no-headers", "-o", "custom-columns=NAME:.metadata.name"}
	argv = append(argv, args...)
	return linesToSuggestions(runCommand(cwd, binary, argv...), "resource")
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

func kubectlBinaryForRequest(req Request) string {
	if requestCommandName(req) == "oc" {
		return "oc"
	}
	return "kubectl"
}

func kubectlRolesForRequest(req Request, query string) []Suggestion {
	return kubeNames(req.Cwd, kubectlBinaryForRequest(req), "roles", kubectlConnectionArgs(req)...)
}

func kubectlClusterRolesForRequest(req Request, query string) []Suggestion {
	return kubeNames(req.Cwd, kubectlBinaryForRequest(req), "clusterroles", kubectlConnectionArgs(req)...)
}

func userNamesForRequest(req Request, query string) []Suggestion {
	switch requestCommandName(req) {
	case "kubectl", "kubecolor", "oc":
		binary := "kubectl"
		if requestCommandName(req) == "oc" {
			binary = "oc"
		}
		out := runCommand(req.Cwd, binary, "config", "view", "-o", "jsonpath={.users[*].name}")
		return linesToSuggestions(out, "kubeconfig user")
	default:
		return systemUsers(req.Cwd)
	}
}

func systemUsers(cwd string) []Suggestion {
	data, err := readFileLimit("/etc/passwd", maxCompletionFileSize)
	if err != nil {
		return nil
	}
	var out []Suggestion
	for _, line := range strings.Split(string(data), "\n") {
		name, _, _ := strings.Cut(line, ":")
		if name != "" && !strings.HasPrefix(name, "#") {
			out = append(out, Suggestion{Value: name, Display: name, Description: "user", Type: TypeArgument})
		}
	}
	return out
}

// mcpServersForRequest reads the documented on-disk configuration formats for
// Claude Code and Codex without launching either CLI.
func mcpServersForRequest(req Request, query string) []Suggestion {
	switch requestCommandName(req) {
	case "claude":
		return claudeMCPServers(req.Cwd)
	case "codex":
		return codexMCPServers(req.Cwd)
	}
	return nil
}

func claudeMCPServers(cwd string) []Suggestion {
	seen := map[string]bool{}
	var out []Suggestion
	addServers := func(data []byte, projectKey string) {
		var cfg struct {
			MCPServers map[string]json.RawMessage `json:"mcpServers"`
			Projects   map[string]struct {
				MCPServers map[string]json.RawMessage `json:"mcpServers"`
			} `json:"projects"`
		}
		if json.Unmarshal(data, &cfg) != nil {
			return
		}
		for name := range cfg.MCPServers {
			if !seen[name] {
				seen[name] = true
				out = append(out, Suggestion{Value: name, Display: name, Description: "MCP server", Type: TypeArgument})
			}
		}
		for path, project := range cfg.Projects {
			if projectKey == "" || pathsEqual(path, projectKey) {
				for name := range project.MCPServers {
					if !seen[name] {
						seen[name] = true
						out = append(out, Suggestion{Value: name, Display: name, Description: "project MCP server", Type: TypeArgument})
					}
				}
			}
		}
	}
	if home, err := os.UserHomeDir(); err == nil {
		configDir := os.Getenv("CLAUDE_CONFIG_DIR")
		if configDir == "" {
			configDir = home
		}
		if data, err := readFileLimit(filepath.Join(configDir, ".claude.json"), maxCompletionFileSize); err == nil {
			addServers(data, cwd)
		}
	}
	for _, dir := range parentDirList(cwd) {
		if data, err := readFileLimit(filepath.Join(dir, ".mcp.json"), maxCompletionFileSize); err == nil {
			addServers(data, "")
			break
		}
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

var codexMCPTableRE = regexp.MustCompile(`^\[mcp_servers\.(?:\"([^\"]+)\"|([A-Za-z0-9_-]+))\]$`)

func codexMCPServers(cwd string) []Suggestion {
	seen := map[string]bool{}
	var out []Suggestion
	addFile := func(path string) {
		data, err := readFileLimit(path, maxCompletionFileSize)
		if err != nil {
			return
		}
		for _, line := range strings.Split(string(data), "\n") {
			line = strings.TrimSpace(line)
			m := codexMCPTableRE.FindStringSubmatch(line)
			if len(m) == 0 {
				continue
			}
			name := m[1]
			if name == "" {
				name = m[2]
			}
			if name != "" && !seen[name] {
				seen[name] = true
				out = append(out, Suggestion{Value: name, Display: name, Description: "MCP server", Type: TypeArgument})
			}
		}
	}
	if home, err := os.UserHomeDir(); err == nil {
		addFile(filepath.Join(home, ".codex", "config.toml"))
	}
	for _, dir := range parentDirList(cwd) {
		path := filepath.Join(dir, ".codex", "config.toml")
		if _, err := os.Stat(path); err == nil {
			addFile(path)
			break
		}
	}
	return out
}

func contextListForRequest(req Request, query string) []Suggestion {
	switch requestCommandName(req) {
	case "apt", "apt-get", "aptitude":
		return installedPackages(req.Cwd)
	}
	return nil
}

func aptAvailablePackagesForRequest(req Request, query string) []Suggestion {
	switch requestCommandName(req) {
	case "apt", "apt-get", "aptitude":
		return aptAvailablePackages(req.Cwd)
	}
	return nil
}

func aptAvailablePackages(cwd string) []Suggestion {
	return linesToSuggestions(runCommand(cwd, "apt-cache", "pkgnames"), "available package")
}

func aptUpgradablePackages(cwd string) []Suggestion {
	out := runCommand(cwd, "apt", "list", "--upgradable")
	var res []Suggestion
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "Listing...") {
			continue
		}
		name, _, _ := strings.Cut(line, "/")
		if name != "" {
			res = append(res, Suggestion{Value: name, Display: line, Description: "upgradable package", Type: TypeArgument})
		}
	}
	return res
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

func debFilesInCwd(cwd string) []Suggestion {
	return filesWithSuffix(cwd, "Debian package", ".deb")
}

func pkgTarFilesInCwd(cwd string) []Suggestion {
	return filesWithSuffix(cwd, "package archive", ".pkg.tar", ".pkg.tar.zst", ".pkg.tar.xz", ".pkg.tar.gz")
}

func terraformWorkspacesForRequest(req Request, query string) []Suggestion {
	binary := "terraform"
	if requestCommandName(req) == "terragrunt" {
		binary = "terragrunt"
	}
	out := runCommand(req.Cwd, binary, "workspace", "list")
	var res []Suggestion
	for _, line := range strings.Split(out, "\n") {
		name := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "*"))
		if name != "" {
			res = append(res, Suggestion{Value: name, Display: name, Description: "workspace", Type: TypeArgument})
		}
	}
	return res
}

func terraformOutputs(cwd string) []Suggestion {
	out := runCommand(cwd, "terraform", "output", "-json")
	var values map[string]any
	if json.Unmarshal([]byte(out), &values) != nil {
		return nil
	}
	var res []Suggestion
	for name := range values {
		res = append(res, Suggestion{Value: name, Display: name, Description: "output", Type: TypeArgument})
	}
	return res
}

func terraformStates(cwd string) []Suggestion {
	return terraformAddresses(cwd)
}

func nxProjects(cwd string) []Suggestion {
	return linesToSuggestions(runCommand(cwd, "nx", "show", "projects"), "workspace project")
}

func systemdUnitTypes(cwd string) []Suggestion {
	var out []Suggestion
	for _, value := range []string{"service", "socket", "target", "device", "mount", "automount", "timer", "swap", "path", "slice", "scope"} {
		out = append(out, Suggestion{Value: value, Display: value, Description: "unit type", Type: TypeArgument})
	}
	return out
}

func systemdUnitStates(cwd string) []Suggestion {
	var out []Suggestion
	for _, value := range []string{"active", "inactive", "failed", "activating", "deactivating", "reloading"} {
		out = append(out, Suggestion{Value: value, Display: value, Description: "unit state", Type: TypeArgument})
	}
	return out
}

func systemdUserUnits(cwd string) []Suggestion {
	out := runCommand(cwd, "systemctl", "--user", "list-units", "--all", "--no-legend", "--no-pager")
	var res []Suggestion
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) > 0 && strings.Contains(fields[0], ".") {
			res = append(res, Suggestion{Value: fields[0], Display: fields[0], Description: "user unit", Type: TypeArgument})
		}
	}
	return res
}

func timezones(cwd string) []Suggestion {
	return linesToSuggestions(runCommand(cwd, "timedatectl", "list-timezones"), "time zone")
}

func goTools(cwd string) []Suggestion {
	out := runCommand(cwd, "go", "tool")
	var res []Suggestion
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) > 0 {
			name := filepath.Base(fields[0])
			res = append(res, Suggestion{Value: name, Display: name, Description: "go tool", Type: TypeArgument})
		}
	}
	return res
}

func azSubscriptions(cwd string) []Suggestion {
	out := runCommand(cwd, "az", "account", "list", "--query", "[].name", "-o", "tsv")
	return linesToSuggestions(out, "subscription")
}

func azWebApps(cwd string) []Suggestion {
	out := runCommand(cwd, "az", "webapp", "list", "--query", "[].name", "-o", "tsv")
	return linesToSuggestions(out, "web app")
}

func azVMs(cwd string) []Suggestion {
	out := runCommand(cwd, "az", "vm", "list", "--query", "[].name", "-o", "tsv")
	return linesToSuggestions(out, "virtual machine")
}

func azStorageAccounts(cwd string) []Suggestion {
	out := runCommand(cwd, "az", "storage", "account", "list", "--query", "[].name", "-o", "tsv")
	return linesToSuggestions(out, "storage account")
}

func gcloudProjects(cwd string) []Suggestion {
	out := runCommand(cwd, "gcloud", "projects", "list", "--format=value(projectId)")
	return linesToSuggestions(out, "project")
}

func cleanWSLLine(line string) string {
	line = strings.ReplaceAll(line, "\x00", "")
	return strings.TrimSpace(line)
}

func wslDistributions(cwd string) []Suggestion {
	out := runCommand(cwd, "wsl", "--list", "--quiet")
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
	out := runCommand(cwd, "wsl", "--list", "--online")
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
	for _, line := range strings.Split(runCommand(cwd, "pipx", "list", "--short"), "\n") {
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
	for _, line := range strings.Split(runCommand(cwd, "choco", "list", "--local-only", "--limit-output"), "\n") {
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

func projectsForRequest(req Request, query string) []Suggestion {
	switch requestCommandName(req) {
	case "oc":
		out := kubeNames(req.Cwd, "oc", "projects")
		for i := range out {
			out[i].Value = strings.TrimPrefix(out[i].Value, "project.project.openshift.io/")
			out[i].Display = out[i].Value
		}
		return out
	case "tmuxinator":
		out := runCommand(req.Cwd, "tmuxinator", "list")
		var res []Suggestion
		for _, line := range strings.Split(out, "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(strings.ToLower(line), "tmuxinator") {
				continue
			}
			for _, name := range strings.Fields(line) {
				res = append(res, Suggestion{Value: name, Display: name, Description: "tmuxinator project", Type: TypeArgument})
			}
		}
		return res
	case "watson":
		return linesToSuggestions(runCommand(req.Cwd, "watson", "projects"), "project")
	}
	return nil
}

func logValuesForRequest(req Request, query string) []Suggestion {
	switch requestCommandName(req) {
	case "hub":
		return gitCommits(req.Cwd)
	case "watson":
		out := runCommand(req.Cwd, "watson", "frames")
		var res []Suggestion
		for _, line := range strings.Split(out, "\n") {
			fields := strings.Fields(line)
			if len(fields) > 0 {
				res = append(res, Suggestion{Value: fields[0], Display: line, Description: "frame", Type: TypeArgument})
			}
		}
		return res
	}
	return nil
}

func statusValuesForRequest(req Request, query string) []Suggestion {
	switch requestCommandName(req) {
	case "hub":
		return gitModifiedFiles(req.Cwd)
	case "tailscale":
		out := runCommand(req.Cwd, "tailscale", "status")
		var res []Suggestion
		for _, line := range strings.Split(out, "\n") {
			fields := strings.Fields(line)
			if len(fields) >= 2 && net.ParseIP(fields[0]) != nil {
				res = append(res, Suggestion{Value: fields[1], Display: line, Description: "tailscale peer", Type: TypeArgument})
			}
		}
		return res
	}
	return nil
}

func completionsForRequest(req Request, query string) []Suggestion {
	switch requestCommandName(req) {
	case "ansible-doc":
		return ansiblePlugins(req.Cwd)
	case "bat":
		return batThemes(req.Cwd)
	case "ffmpeg":
		return ffmpegCodecs(req.Cwd)
	case "gpg":
		return gpgAlgorithms(req)
	case "pandoc":
		if strings.Contains(req.Line, "--from") || strings.Contains(req.Line, "--read") {
			return pandocFormats(req.Cwd, true)
		}
		return pandocFormats(req.Cwd, false)
	case "softwareupdate":
		return softwareUpdateLabels(req.Cwd)
	case "sysctl":
		return linesToSuggestions(runCommand(req.Cwd, "sysctl", "-aN"), "sysctl variable")
	}
	return nil
}

func ansiblePlugins(cwd string) []Suggestion {
	out := runCommand(cwd, "ansible-doc", "-l")
	var res []Suggestion
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) > 0 {
			res = append(res, Suggestion{Value: fields[0], Display: line, Description: "Ansible plugin", Type: TypeArgument})
		}
	}
	return res
}

func batThemes(cwd string) []Suggestion {
	return linesToSuggestions(runCommand(cwd, "bat", "--list-themes"), "bat theme")
}

func batLanguages(cwd string) []Suggestion {
	out := runCommand(cwd, "bat", "--list-languages")
	var res []Suggestion
	for _, line := range strings.Split(out, "\n") {
		name, _, _ := strings.Cut(strings.TrimSpace(line), ":")
		if name != "" {
			res = append(res, Suggestion{Value: name, Display: strings.TrimSpace(line), Description: "language", Type: TypeArgument})
		}
	}
	return res
}

var ffmpegCodecFlagsRE = regexp.MustCompile(`^[.A-Z]{6,7}$`)

func ffmpegCodecs(cwd string) []Suggestion {
	out := runCommand(cwd, "ffmpeg", "-hide_banner", "-codecs")
	var res []Suggestion
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[1] != "=" && ffmpegCodecFlagsRE.MatchString(fields[0]) {
			res = append(res, Suggestion{Value: fields[1], Display: line, Description: "codec", Type: TypeArgument})
		}
	}
	return res
}

func ffmpegDevices(cwd string) []Suggestion {
	out := runCommand(cwd, "ffmpeg", "-hide_banner", "-devices")
	var res []Suggestion
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[1] != "=" && len(fields[0]) <= 2 && strings.Trim(fields[0], "DE.") == "" && strings.ContainsAny(fields[0], "DE") {
			res = append(res, Suggestion{Value: fields[1], Display: line, Description: "device", Type: TypeArgument})
		}
	}
	return res
}

func gpgAlgorithms(req Request) []Suggestion {
	out := runCommand(req.Cwd, "gpg", "--version")
	section := "Hash"
	if strings.Contains(req.Line, "--cipher-algo") {
		section = "Cipher"
	} else if strings.Contains(req.Line, "--compress-algo") || strings.Contains(req.Line, "--compression-algo") {
		section = "Compression"
	} else if strings.Contains(req.Line, "--digest-algo") || strings.Contains(req.Line, "--cert-digest-algo") || strings.Contains(req.Line, "--s2k-digest-algo") {
		section = "Hash"
	}
	var res []Suggestion
	for _, line := range strings.Split(out, "\n") {
		name, values, ok := strings.Cut(strings.TrimSpace(line), ":")
		if !ok || !strings.EqualFold(strings.TrimSpace(name), section) {
			continue
		}
		for _, value := range strings.Split(values, ",") {
			value = strings.TrimSpace(value)
			if value != "" {
				res = append(res, Suggestion{Value: value, Display: value, Description: strings.ToLower(section) + " algorithm", Type: TypeArgument})
			}
		}
	}
	return res
}

func pandocFormats(cwd string, input bool) []Suggestion {
	flag := "--list-output-formats"
	desc := "output format"
	if input {
		flag = "--list-input-formats"
		desc = "input format"
	}
	out := runCommand(cwd, "pandoc", flag)
	var res []Suggestion
	for _, line := range strings.Split(out, "\n") {
		for _, value := range strings.FieldsFunc(line, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' }) {
			if value != "" {
				res = append(res, Suggestion{Value: value, Display: value, Description: desc, Type: TypeArgument})
			}
		}
	}
	return res
}

func softwareUpdateLabels(cwd string) []Suggestion {
	out := runCommand(cwd, "softwareupdate", "--list")
	var res []Suggestion
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if label, ok := strings.CutPrefix(line, "* Label:"); ok {
			label = strings.TrimSpace(label)
			res = append(res, Suggestion{Value: label, Display: label, Description: "software update", Type: TypeArgument})
		}
	}
	return res
}

func usersOrGroups(cwd string) []Suggestion {
	out := systemUsers(cwd)
	if data, err := readFileLimit("/etc/group", maxCompletionFileSize); err == nil {
		for _, line := range strings.Split(string(data), "\n") {
			name, _, _ := strings.Cut(line, ":")
			if name != "" && !strings.HasPrefix(name, "#") {
				out = append(out, Suggestion{Value: name, Display: name, Description: "group", Type: TypeArgument})
			}
		}
	}
	return dedupeSuggestions(out)
}

func brewCasks(cwd string) []Suggestion {
	return linesToSuggestions(runCommand(cwd, "brew", "list", "--cask", "-1"), "installed cask")
}

func packageJSONContextForRequest(req Request, query string) []Suggestion {
	line := " " + strings.ToLower(req.Line) + " "
	if strings.Contains(line, " remove ") || strings.Contains(line, " uninstall ") || strings.Contains(line, " update ") || strings.Contains(line, " upgrade ") {
		return append(npmDependencies(req.Cwd), npmWorkspaces(req.Cwd)...)
	}
	return npmScripts(req.Cwd)
}

func nodeModuleBinsForRequest(req Request, query string) []Suggestion {
	seen := map[string]bool{}
	var out []Suggestion
	for _, dir := range parentDirList(req.Cwd) {
		entries, err := os.ReadDir(filepath.Join(dir, "node_modules", ".bin"))
		if err != nil {
			continue
		}
		for _, ent := range entries {
			name := ent.Name()
			for _, suffix := range []string{".cmd", ".ps1", ".exe"} {
				name = strings.TrimSuffix(name, suffix)
			}
			if name != "" && !seen[name] {
				seen[name] = true
				out = append(out, Suggestion{Value: name, Display: name, Description: "node_modules binary", Type: TypeArgument})
			}
		}
		if len(out) > 0 {
			break
		}
	}
	return out
}

func turboTasksForRequest(req Request, query string) []Suggestion {
	seen := map[string]bool{}
	var out []Suggestion
	add := func(name, desc string) {
		if name != "" && !seen[name] {
			seen[name] = true
			out = append(out, Suggestion{Value: name, Display: name, Description: desc, Type: TypeArgument})
		}
	}
	for _, dir := range parentDirList(req.Cwd) {
		data, err := readFileLimit(filepath.Join(dir, "turbo.json"), maxCompletionFileSize)
		if err != nil {
			continue
		}
		var turbo struct {
			Tasks    map[string]any `json:"tasks"`
			Pipeline map[string]any `json:"pipeline"`
		}
		if json.Unmarshal(data, &turbo) == nil {
			for name := range turbo.Tasks {
				add(name, "turbo task")
			}
			for name := range turbo.Pipeline {
				add(name, "turbo task")
			}
		}
		break
	}
	for _, s := range npmScripts(req.Cwd) {
		add(s.Value, "package script")
	}
	return out
}

func gitConfigSettings(cwd string) []Suggestion {
	// `git help --config` is git's machine-readable list of recognized keys.
	return linesToSuggestions(runCommand(cwd, "git", "help", "--config"), "git config key")
}

func cargoInstalledPackages(cwd string) []Suggestion {
	out := runCommand(cwd, "cargo", "install", "--list")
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

func screenSessions(cwd string) []Suggestion {
	out := runCommand(cwd, "screen", "-ls")
	var res []Suggestion
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) > 0 && strings.Contains(fields[0], ".") {
			res = append(res, Suggestion{Value: fields[0], Display: strings.TrimSpace(line), Description: "screen session", Type: TypeArgument})
		}
	}
	return res
}

func justRecipes(cwd string) []Suggestion {
	out := runCommand(cwd, "just", "--summary")
	if out != "" {
		var res []Suggestion
		for _, name := range strings.Fields(out) {
			res = append(res, Suggestion{Value: name, Display: name, Description: "just recipe", Type: TypeArgument})
		}
		return res
	}
	// Fallback for the common layout when just is not installed in PATH.
	for _, name := range []string{"justfile", "Justfile"} {
		data, err := readFileLimit(filepath.Join(cwd, name), maxCompletionFileSize)
		if err != nil {
			continue
		}
		var res []Suggestion
		for _, line := range strings.Split(string(data), "\n") {
			if strings.HasPrefix(line, "#") || strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") {
				continue
			}
			if recipe, _, ok := strings.Cut(line, ":"); ok && recipe != "" && !strings.ContainsAny(recipe, " =") {
				res = append(res, Suggestion{Value: recipe, Display: recipe, Description: "just recipe", Type: TypeArgument})
			}
		}
		return dedupeSuggestions(res)
	}
	return nil
}

func uvProjectDependencies(cwd string) []Suggestion {
	data, err := readFileLimit(filepath.Join(cwd, "pyproject.toml"), maxCompletionFileSize)
	if err != nil {
		return nil
	}
	quotedRE := regexp.MustCompile(`^[\s,]*["']([A-Za-z0-9_.-]+)`) // package name at the start of a dependency string
	var res []Suggestion
	inDeps := false
	for _, line := range strings.Split(string(data), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "dependencies") && strings.Contains(trimmed, "[") {
			inDeps = true
			continue
		}
		if inDeps && strings.HasPrefix(trimmed, "]") {
			inDeps = false
			continue
		}
		if !inDeps {
			continue
		}
		if m := quotedRE.FindStringSubmatch(line); len(m) == 2 {
			res = append(res, Suggestion{Value: m[1], Display: m[1], Description: "project dependency", Type: TypeArgument})
		}
	}
	return dedupeSuggestions(res)
}

func firebaseProjectAliases(cwd string) []Suggestion {
	for _, dir := range parentDirList(cwd) {
		data, err := readFileLimit(filepath.Join(dir, ".firebaserc"), maxCompletionFileSize)
		if err != nil {
			continue
		}
		var cfg struct {
			Projects map[string]string `json:"projects"`
		}
		if json.Unmarshal(data, &cfg) != nil {
			return nil
		}
		var res []Suggestion
		for alias, project := range cfg.Projects {
			res = append(res, Suggestion{Value: alias, Display: alias, Description: project, Type: TypeArgument})
		}
		return res
	}
	return nil
}

func cpuCounts(cwd string) []Suggestion {
	var res []Suggestion
	for i := 1; i <= runtime.NumCPU(); i++ {
		value := strconv.Itoa(i)
		res = append(res, Suggestion{Value: value, Display: value, Description: "worker count", Type: TypeArgument})
	}
	return res
}

func vagrantMachines(cwd string) []Suggestion {
	out := runCommand(cwd, "vagrant", "status", "--machine-readable")
	seen := map[string]bool{}
	var res []Suggestion
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Split(line, ",")
		if len(fields) >= 4 && fields[2] == "state" && !seen[fields[1]] {
			seen[fields[1]] = true
			res = append(res, Suggestion{Value: fields[1], Display: fields[1], Description: "vagrant machine", Type: TypeArgument})
		}
	}
	return res
}

func vagrantBoxes(cwd string) []Suggestion {
	out := runCommand(cwd, "vagrant", "box", "list")
	var res []Suggestion
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) > 0 {
			res = append(res, Suggestion{Value: fields[0], Display: line, Description: "vagrant box", Type: TypeArgument})
		}
	}
	return res
}

func awsProfiles(cwd string) []Suggestion {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	seen := map[string]bool{}
	var res []Suggestion
	add := func(name string) {
		if name != "" && !seen[name] {
			seen[name] = true
			res = append(res, Suggestion{Value: name, Display: name, Description: "AWS profile", Type: TypeArgument})
		}
	}
	for _, file := range []string{"config", "credentials"} {
		data, err := readFileLimit(filepath.Join(home, ".aws", file), maxCompletionFileSize)
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(data), "\n") {
			line = strings.TrimSpace(line)
			if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
				name := strings.TrimSuffix(strings.TrimPrefix(line, "["), "]")
				name = strings.TrimPrefix(name, "profile ")
				add(name)
			}
		}
	}
	return res
}

func awsS3Buckets(cwd string) []Suggestion {
	out := runCommand(cwd, "aws", "s3", "ls")
	var res []Suggestion
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 3 {
			res = append(res, Suggestion{Value: fields[len(fields)-1], Display: line, Description: "S3 bucket", Type: TypeArgument})
		}
	}
	return res
}

func ghCurrentRepo(cwd string) []Suggestion {
	out := runCommand(cwd, "gh", "repo", "view", "--json", "nameWithOwner", "--jq", ".nameWithOwner")
	return linesToSuggestions(out, "current repository")
}

func ghRepos(cwd string) []Suggestion {
	out := runCommand(cwd, "gh", "repo", "list", "--limit", "100", "--json", "nameWithOwner,description", "--jq", ".[] | .nameWithOwner + \"\t\" + (.description // \"\")")
	var res []Suggestion
	for _, line := range strings.Split(out, "\n") {
		name, desc, _ := strings.Cut(line, "\t")
		if name != "" {
			res = append(res, Suggestion{Value: name, Display: name, Description: desc, Type: TypeArgument})
		}
	}
	return res
}

func staticValues(desc string, values ...string) []Suggestion {
	res := make([]Suggestion, 0, len(values))
	for _, value := range values {
		res = append(res, Suggestion{Value: value, Display: value, Description: desc, Type: TypeArgument})
	}
	return res
}

func batWhenValues(cwd string) []Suggestion { return staticValues("when", "auto", "never", "always") }
func batWrapValues(cwd string) []Suggestion {
	return staticValues("wrap mode", "auto", "never", "character")
}
func trivySeverities(cwd string) []Suggestion {
	return staticValues("severity", "UNKNOWN", "LOW", "MEDIUM", "HIGH", "CRITICAL")
}
func trivyScanners(cwd string) []Suggestion {
	return staticValues("scanner", "vuln", "secret", "misconfig", "license")
}
func manSections(cwd string) []Suggestion {
	return staticValues("manual section", "1", "2", "3", "4", "5", "6", "7", "8", "9")
}

var justVariableRE = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_-]*)\s*(?::=|=)`)

func variablesForRequest(req Request, query string) []Suggestion {
	if requestCommandName(req) != "just" {
		return nil
	}
	for _, name := range []string{"justfile", "Justfile"} {
		data, err := readFileLimit(filepath.Join(req.Cwd, name), maxCompletionFileSize)
		if err != nil {
			continue
		}
		var res []Suggestion
		for _, line := range strings.Split(string(data), "\n") {
			if m := justVariableRE.FindStringSubmatch(strings.TrimSpace(line)); len(m) == 2 {
				res = append(res, Suggestion{Value: m[1], Display: m[1], Description: "just variable", Type: TypeArgument})
			}
		}
		return dedupeSuggestions(res)
	}
	return nil
}

func lsGeneratorForRequest(req Request, query string) []Suggestion {
	switch requestCommandName(req) {
	case "fnm":
		out := runCommand(req.Cwd, "fnm", "list")
		var res []Suggestion
		for _, line := range strings.Split(out, "\n") {
			fields := strings.Fields(strings.TrimPrefix(strings.TrimSpace(line), "*"))
			if len(fields) > 0 {
				res = append(res, Suggestion{Value: fields[0], Display: strings.TrimSpace(line), Description: "installed Node version", Type: TypeArgument})
			}
		}
		return res
	case "lerna":
		return npmWorkspaces(req.Cwd)
	case "vite":
		return staticValues("mode", "development", "production", "test")
	}
	return nil
}

func pluginListForRequest(req Request, query string) []Suggestion {
	if requestCommandName(req) != "cordova" {
		return nil
	}
	out := runCommand(req.Cwd, "cordova", "plugin", "ls")
	var res []Suggestion
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) > 0 && strings.Contains(fields[0], ".") {
			res = append(res, Suggestion{Value: fields[0], Display: line, Description: "Cordova plugin", Type: TypeArgument})
		}
	}
	return res
}

func nodesForRequest(req Request, query string) []Suggestion {
	if requestCommandName(req) != "ros2" {
		return nil
	}
	return linesToSuggestions(runCommand(req.Cwd, "ros2", "node", "list"), "ROS node")
}

func ros2Topics(req Request, query string) []Suggestion {
	return linesToSuggestions(runCommand(req.Cwd, "ros2", "topic", "list"), "ROS topic")
}

func wingetSources(cwd string) []Suggestion {
	out := runCommand(cwd, "winget", "source", "list")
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
	out := runCommand(cwd, "nuget", "sources", "list")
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

var npmSearchClient = &http.Client{Timeout: 900 * time.Millisecond}

func npmSearchForRequest(req Request, query string) []Suggestion {
	query = strings.TrimSpace(query)
	if len(query) < 2 || strings.ContainsAny(query, " \t") {
		return nil
	}
	endpoint := "https://registry.npmjs.org/-/v1/search?size=20&text=" + url.QueryEscape(query)
	resp, err := npmSearchClient.Get(endpoint)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil
	}
	var result struct {
		Objects []struct {
			Package struct {
				Name        string `json:"name"`
				Description string `json:"description"`
			} `json:"package"`
		} `json:"objects"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxCompletionFileSize)).Decode(&result); err != nil {
		return nil
	}
	var res []Suggestion
	for _, object := range result.Objects {
		pkg := object.Package
		if pkg.Name != "" {
			res = append(res, Suggestion{Value: pkg.Name, Display: pkg.Name, Description: pkg.Description, Type: TypeArgument})
		}
	}
	return res
}

var rushPackageNameRE = regexp.MustCompile(`"packageName"\s*:\s*"([^"]+)"`)

func rushProjects(req Request, query string) []Suggestion {
	for _, dir := range parentDirList(req.Cwd) {
		data, err := readFileLimit(filepath.Join(dir, "rush.json"), maxCompletionFileSize)
		if err != nil {
			continue
		}
		var res []Suggestion
		for _, m := range rushPackageNameRE.FindAllStringSubmatch(string(data), -1) {
			res = append(res, Suggestion{Value: m[1], Display: m[1], Description: "Rush project", Type: TypeArgument})
		}
		return dedupeSuggestions(res)
	}
	return nil
}
