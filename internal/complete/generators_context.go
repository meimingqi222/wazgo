package complete

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

func init() {
	registerCommandGenerator([]string{"claude"}, claudeMCPServers, "mcp_servers")
	registerCommandGenerator([]string{"codex"}, codexMCPServers, "mcp_servers")

	registerCommandGenerator([]string{"apt", "apt-get", "aptitude"}, installedPackages, "list")

	registerCommandGenerator([]string{"oc"}, ocProjects, "projects")
	registerCommandGenerator([]string{"tmuxinator"}, tmuxinatorProjects, "projects")
	registerCommandGenerator([]string{"watson"}, watsonProjects, "projects")

	registerCommandGenerator([]string{"hub"}, gitCommits, "log")
	registerCommandGenerator([]string{"watson"}, watsonFrames, "log")

	registerCommandGenerator([]string{"hub"}, gitModifiedFiles, "status")
	registerCommandGenerator([]string{"tailscale"}, tailscalePeers, "status")
	registerCommandGenerator([]string{"tailscale"}, tailscalePeersColon, "peers_colon")

	registerCommandGenerator([]string{"ansible-doc"}, ansiblePlugins, "completions")
	registerCommandGenerator([]string{"bat"}, batThemes, "completions")
	registerCommandGenerator([]string{"ffmpeg"}, ffmpegCodecs, "completions")
	registerCommandRequestGenerator([]string{"gpg"}, gpgAlgorithmsForRequest, "completions")
	registerCommandRequestGenerator([]string{"pandoc"}, pandocFormatsForRequest, "completions")
	registerCommandGenerator([]string{"softwareupdate"}, softwareUpdateLabels, "completions")
	registerCommandGenerator([]string{"sysctl"}, sysctlVariables, "completions")

	registerCommandGenerator([]string{"fnm"}, fnmVersions, "ls")
	registerCommandGenerator([]string{"lerna"}, npmWorkspaces, "ls")
	registerCommandGenerator([]string{"vite"}, viteModes, "ls")

	registerCommandGenerator([]string{"cordova"}, cordovaPlugins, "plugin_list")
	registerCommandGenerator([]string{"ros2"}, ros2Nodes, "nodes")
	registerCommandGenerator([]string{"ros2"}, ros2TopicList, "topics")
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

func ocProjects(cwd string) []Suggestion {
	out := kubeNames(cwd, "oc", "projects")
	for i := range out {
		out[i].Value = strings.TrimPrefix(out[i].Value, "project.project.openshift.io/")
		out[i].Display = out[i].Value
	}
	return out
}

func tmuxinatorProjects(cwd string) []Suggestion {
	out := runCommand(cwd, "tmuxinator", "list")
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
}

func watsonProjects(cwd string) []Suggestion {
	return linesToSuggestions(runCommand(cwd, "watson", "projects"), "project")
}

func watsonFrames(cwd string) []Suggestion {
	out := runCommand(cwd, "watson", "frames")
	var res []Suggestion
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) > 0 {
			res = append(res, Suggestion{Value: fields[0], Display: line, Description: "frame", Type: TypeArgument})
		}
	}
	return res
}

func tailscalePeers(cwd string) []Suggestion {
	out := runCommand(cwd, "tailscale", "status")
	var res []Suggestion
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && net.ParseIP(fields[0]) != nil {
			res = append(res, Suggestion{Value: fields[1], Display: line, Description: "tailscale peer", Type: TypeArgument})
		}
	}
	return res
}

func tailscalePeersColon(cwd string) []Suggestion {
	peers := tailscalePeers(cwd)
	for i := range peers {
		peers[i].Value = peers[i].Value + ":"
	}
	return peers
}

func gpgAlgorithmsForRequest(req Request, query string) []Suggestion {
	return gpgAlgorithms(req)
}

func pandocFormatsForRequest(req Request, query string) []Suggestion {
	if strings.Contains(req.Line, "--from") || strings.Contains(req.Line, "--read") {
		return pandocFormats(req.Cwd, true)
	}
	return pandocFormats(req.Cwd, false)
}

func sysctlVariables(cwd string) []Suggestion {
	return linesToSuggestions(runCommand(cwd, "sysctl", "-aN"), "sysctl variable")
}

func fnmVersions(cwd string) []Suggestion {
	out := runCommand(cwd, "fnm", "list")
	var res []Suggestion
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(strings.TrimPrefix(strings.TrimSpace(line), "*"))
		if len(fields) > 0 {
			res = append(res, Suggestion{Value: fields[0], Display: strings.TrimSpace(line), Description: "installed Node version", Type: TypeArgument})
		}
	}
	return res
}

func viteModes(cwd string) []Suggestion {
	return staticValues("mode", "development", "production", "test")
}

func cordovaPlugins(cwd string) []Suggestion {
	out := runCommand(cwd, "cordova", "plugin", "ls")
	var res []Suggestion
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) > 0 && strings.Contains(fields[0], ".") {
			res = append(res, Suggestion{Value: fields[0], Display: line, Description: "Cordova plugin", Type: TypeArgument})
		}
	}
	return res
}

func ros2Nodes(cwd string) []Suggestion {
	return linesToSuggestions(runCommand(cwd, "ros2", "node", "list"), "ROS node")
}

func ros2TopicList(cwd string) []Suggestion {
	return linesToSuggestions(runCommand(cwd, "ros2", "topic", "list"), "ROS topic")
}
