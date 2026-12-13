package complete

import (
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

func init() {
	registerRequestGenerator(userNamesForRequest, "user")
}

func init() {
	registerGenerator(sshHosts, "ssh_hosts", "hosts", "known_hosts", "cat_ssh_known_hosts", "cat_ssh_config")
	registerGenerator(networkInterfaces, "network_interfaces", "tunnel_interfaces", "interfaces")
	registerGenerator(netnsList, "netns")
	registerGenerator(systemdUnits, "units")
	registerGenerator(pythonVersions, "python_versions", "version_list")
	registerGenerator(passEntries, "entries")
	registerGenerator(androidEmulators, "emulators")
	registerGenerator(asdfPlugins, "installed_plugins")
	registerGenerator(asdfVersions, "installed_versions")
	registerGenerator(asdfShims, "shims")
	registerGenerator(processIDs, "process", "processes", "pids")
	registerGenerator(processNames, "process_name", "get_process_names", "process_names")
	registerGenerator(screenSessions, "sessions")
	registerGenerator(systemUsers, "user_name", "users")
	registerGenerator(usersOrGroups, "users_or_groups")
	registerGenerator(signalNames, "signal_name")
	registerGenerator(cpuCounts, "sysctl_hw_ncpu")
	registerGenerator(systemdUnitTypes, "unit_types")
	registerGenerator(systemdUnitStates, "unit_states")
	registerGenerator(systemdUserUnits, "user_units")
	registerGenerator(timezones, "timezones")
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

func cpuCounts(cwd string) []Suggestion {
	var res []Suggestion
	for i := 1; i <= runtime.NumCPU(); i++ {
		value := strconv.Itoa(i)
		res = append(res, Suggestion{Value: value, Display: value, Description: "worker count", Type: TypeArgument})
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
