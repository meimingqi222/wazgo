package predict

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// IsPlausibleCommand mirrors Warp's validation step: the LLM tier is dropped
// unless the first token is a shell builtin/alias, an executable on PATH, a
// known completion spec (matched case-insensitively for PowerShell cmdlets),
// a path to an existing file, or an environment assignment prefix. Relative
// paths are resolved against cwd when non-empty, not the process working
// directory.
func IsPlausibleCommand(command string, hasSpec func(string) bool) bool {
	return IsPlausibleCommandInCwd(command, hasSpec, "")
}

// IsPlausibleCommandInCwd is IsPlausibleCommand with an explicit base
// directory for relative paths.
func IsPlausibleCommandInCwd(command string, hasSpec func(string) bool, cwd string) bool {
	fields := strings.Fields(command)
	if len(fields) == 0 {
		return false
	}
	first := fields[0]
	if first == "&" && len(fields) > 1 {
		// PowerShell call operator `& cmd ...`
		first = strings.Trim(fields[1], `"'`)
	}
	if strings.Contains(first, "=") && !strings.HasPrefix(first, "=") {
		return true // VAR=value prefix
	}
	switch strings.ToLower(first) {
	case "cd", "echo", "export", "alias", "unalias", "source", ".", "set", "unset",
		"exit", "eval", "exec", "pwd", "pushd", "popd", "dirs", "jobs", "fg", "bg",
		"wait", "kill", "trap", "umask", "type", "which", "hash", "test", "[",
		"true", "false", "return", "break", "continue", "shift", "readonly", "local",
		"declare", "typeset", "let", "printf", "read", "builtin", "command", "time",
		"sudo", "xargs", "env", "nohup",
		// Common PowerShell builtins/aliases
		"dir", "ls", "cls", "clear", "gci", "sls", "irm", "iwr", "iex", "gcm", "gc", "sc", "ri", "ni", "cp", "mv", "rm", "md", "cat":
		return true
	}
	if strings.ContainsAny(first, `/\`) {
		target := first
		if cwd != "" && !filepath.IsAbs(first) {
			target = filepath.Join(cwd, first)
		}
		if st, err := os.Stat(target); err == nil && !st.IsDir() {
			return true
		}
	}
	if _, err := exec.LookPath(first); err == nil {
		return true
	}
	if hasSpec != nil && hasSpec(first) {
		return true
	}
	return false
}
