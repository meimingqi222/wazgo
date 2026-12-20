package predict

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/meimingqi222/wazgo/internal/shellutil"
)

// WorkflowFollowup returns a deterministic follow-up command for common
// multi-step workflows, or "" if none applies.
func WorkflowFollowup(lastCmd, cwd string) string {
	return WorkflowFollowupForShell(lastCmd, cwd, "")
}

// WorkflowFollowupForShell returns a deterministic follow-up command using
// tokenization and quoting rules appropriate for shell.
func WorkflowFollowupForShell(lastCmd, cwd, shell string) string {
	tokens := shellutil.TokenizeForShell(lastCmd, shell)
	if len(tokens) == 0 {
		return ""
	}
	switch strings.ToLower(tokens[0]) {
	case "mkdir", "md":
		return mkdirCd(tokens, shell)
	case "git":
		return gitFollowup(tokens, cwd, shell)
	case "cargo":
		return cargoFollowup(tokens, shell)
	case "npm", "pnpm", "yarn", "bun":
		return packageManagerFollowup(tokens, cwd)
	case "uv":
		if len(tokens) >= 2 && tokens[1] == "init" {
			return "uv sync"
		}
	case "go":
		if len(tokens) >= 3 && tokens[1] == "mod" && tokens[2] == "init" {
			return "go mod tidy"
		}
	}
	return ""
}

func mkdirCd(tokens []string, shell string) string {
	dir := ""
	for _, t := range tokens[1:] {
		if t == "--" || strings.HasPrefix(t, "-") {
			continue
		}
		dir = t
	}
	if dir == "" {
		return ""
	}
	return "cd " + shellutil.ShellQuoteForShell(dir, shell)
}

func gitFollowup(tokens []string, cwd, shell string) string {
	if len(tokens) < 2 {
		return ""
	}
	switch tokens[1] {
	case "clone":
		return gitCloneCd(tokens, shell)
	case "commit":
		if gitHasRemote(cwd) {
			return "git push"
		}
	case "init":
		return "git add ."
	}
	return ""
}

func gitHasRemote(cwd string) bool {
	dir := cwd
	for {
		if gitDir := resolveGitDir(dir); gitDir != "" {
			// A linked worktree's gitdir has no config of its own: the
			// shared config and refs live in the common dir named by
			// its commondir file.
			for _, base := range []string{gitDir, commonGitDir(gitDir)} {
				if base == "" {
					continue
				}
				if entries, err := os.ReadDir(filepath.Join(base, "refs", "remotes")); err == nil && len(entries) > 0 {
					return true
				}
				if data, err := os.ReadFile(filepath.Join(base, "config")); err == nil && strings.Contains(string(data), "[remote") {
					return true
				}
			}
			return false
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return false
		}
		dir = parent
	}
}

// resolveGitDir returns the directory holding the git metadata for dir, or "".
// In linked worktrees and submodules .git is a file pointing at the real
// gitdir; in a normal repository it is the directory itself.
func resolveGitDir(dir string) string {
	dotGit := filepath.Join(dir, ".git")
	st, err := os.Stat(dotGit)
	if err != nil {
		return ""
	}
	if st.IsDir() {
		return dotGit
	}
	data, err := os.ReadFile(dotGit)
	if err != nil {
		return ""
	}
	line := strings.TrimSpace(string(data))
	if !strings.HasPrefix(line, "gitdir:") {
		return ""
	}
	target := strings.TrimSpace(line[len("gitdir:"):])
	if target == "" {
		return ""
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(dir, target)
	}
	if st, err := os.Stat(target); err != nil || !st.IsDir() {
		return ""
	}
	return target
}

// commonGitDir resolves a worktree gitdir's commondir pointer (relative to
// the gitdir itself), or "" when the gitdir is a main repository.
func commonGitDir(gitDir string) string {
	data, err := os.ReadFile(filepath.Join(gitDir, "commondir"))
	if err != nil {
		return ""
	}
	target := strings.TrimSpace(string(data))
	if target == "" {
		return ""
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(gitDir, target)
	}
	if st, err := os.Stat(target); err != nil || !st.IsDir() {
		return ""
	}
	return target
}

var gitCloneValueFlags = map[string]bool{
	"-b": true, "--branch": true,
	"-o": true, "--origin": true,
	"--revision": true,
	"-u":         true, "--upload-pack": true,
	"--depth":         true,
	"--shallow-since": true, "--shallow-exclude": true,
	"--separate-git-dir": true, "--ref-format": true,
	"-c": true, "--config": true, "--config-env": true,
	"--server-option": true, "--filter": true, "--bundle-uri": true,
	"--template": true, "--reference": true, "--reference-if-able": true,
	"-j": true, "--jobs": true,
}

func gitCloneCd(tokens []string, shell string) string {
	var args []string
	skip := false
	for _, t := range tokens[2:] {
		if skip {
			skip = false
			continue
		}
		if strings.HasPrefix(t, "-") {
			skip = gitCloneValueFlags[t]
			continue
		}
		args = append(args, t)
	}
	var dir string
	switch len(args) {
	case 1:
		dir = repoNameFromURL(args[0])
	case 2:
		dir = args[1]
	default:
		return ""
	}
	if dir == "" {
		return ""
	}
	return "cd " + shellutil.ShellQuoteForShell(dir, shell)
}

func repoNameFromURL(repo string) string {
	trimmed := strings.TrimSuffix(strings.TrimRight(repo, "/"), ".git")
	idx := strings.LastIndexAny(trimmed, "/:")
	if idx < 0 || idx+1 >= len(trimmed) {
		return ""
	}
	name := trimmed[idx+1:]
	if name == "" || name == "." {
		return ""
	}
	return name
}

func cargoFollowup(tokens []string, shell string) string {
	if len(tokens) < 3 || tokens[1] != "new" {
		return ""
	}
	for _, t := range tokens[2:] {
		if !strings.HasPrefix(t, "-") {
			return "cd " + shellutil.ShellQuoteForShell(t, shell)
		}
	}
	return ""
}

func packageManagerFollowup(tokens []string, cwd string) string {
	if !isInstallCommand(tokens) {
		return ""
	}
	script := preferredPackageScript(cwd)
	if script == "" {
		return ""
	}
	pm := tokens[0]
	switch {
	case pm == "npm" && script == "start":
		return "npm start"
	case pm == "npm":
		return "npm run " + script
	case pm == "yarn":
		return "yarn " + script
	case pm == "pnpm" && script == "start":
		return "pnpm start"
	case pm == "pnpm":
		return "pnpm " + script
	case pm == "bun":
		return "bun run " + script
	}
	return pm + " run " + script
}

func isInstallCommand(tokens []string) bool {
	if len(tokens) == 0 {
		return false
	}
	sub := ""
	if len(tokens) > 1 {
		sub = tokens[1]
	}
	switch tokens[0] {
	case "yarn":
		return len(tokens) == 1 || sub == "install" || sub == "add"
	case "npm", "pnpm", "bun":
		return sub == "install" || sub == "i" || sub == "ci" || sub == "add"
	}
	return false
}

func preferredPackageScript(cwd string) string {
	data, err := os.ReadFile(filepath.Join(cwd, "package.json"))
	if err != nil {
		return ""
	}
	var pkg struct {
		Scripts map[string]string `json:"scripts"`
	}
	if json.Unmarshal(data, &pkg) != nil {
		return ""
	}
	for _, name := range []string{"dev", "start", "serve"} {
		if _, ok := pkg.Scripts[name]; ok {
			return name
		}
	}
	return ""
}
