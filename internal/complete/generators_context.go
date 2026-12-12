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
	registerRequestGenerator(mcpServersForRequest, "mcp_servers")
	registerRequestGenerator(contextListForRequest, "list")
	registerRequestGenerator(completionsForRequest, "completions")
	registerRequestGenerator(projectsForRequest, "projects")
	registerRequestGenerator(logValuesForRequest, "log")
	registerRequestGenerator(statusValuesForRequest, "status")
	registerRequestGenerator(lsGeneratorForRequest, "ls")
	registerRequestGenerator(pluginListForRequest, "plugin_list")
	registerRequestGenerator(nodesForRequest, "nodes")
	registerRequestGenerator(ros2Topics, "topics")
}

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
