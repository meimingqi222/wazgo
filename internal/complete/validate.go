package complete

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/meimingqi222/wazgo/internal/shellutil"
)

// ValidateCommand performs a fast, purely local (<0.1ms, zero subprocesses)
// validity check on a candidate autosuggested command in cwd.
//
// Inspired by Warp's `is_command_valid`, it validates that file/folder path
// arguments referenced by history or sequence suggestions still exist in cwd,
// filtering out stale commands (e.g. `cd deleted-dir` or `cat removed.txt`).
// Commands without specs, commands that create paths (mkdir/touch/cp/mv/clone),
// globs, URLs, and variables are conservatively treated as valid.
func (e *Engine) ValidateCommand(line, cwd, shell string) bool {
	if strings.TrimSpace(line) == "" || cwd == "" {
		return true
	}
	if info, err := os.Stat(cwd); err != nil || !info.IsDir() {
		return true
	}

	seg := shellutil.ExtractActiveSegment(line, shell)
	tokens := shellutil.TokenizeForShell(seg, shell)
	if len(tokens) == 0 {
		return true
	}
	if aliases := e.resolveAliases(Request{Shell: shell}); len(aliases) > 0 {
		tokens = expandAliasTokens(tokens, shell, aliases)
	}
	if len(tokens) == 0 {
		return true
	}

	cmdKey := normalizeCommandName(tokens[0])
	args := tokens[1:]

	// Fast path for directory navigation (highest-impact stale history source).
	if cmdKey == "cd" || cmdKey == "pushd" || cmdKey == "set-location" || cmdKey == "sl" {
		for _, tok := range args {
			if tok == "-" || tok == "--" || strings.HasPrefix(tok, "-") {
				continue
			}
			return validatePathToken(tok, cwd, true)
		}
		return true
	}

	// Never reject commands whose primary purpose is creating or renaming paths.
	if isPathCreatingCommand(cmdKey) {
		return true
	}

	// Fast exit: commands with zero non-flag arguments (e.g. `git status`,
	// `docker ps -a`, `ls -la`) cannot reference a stale local path, so skip
	// loading the spec archive on short-lived predict calls.
	hasCandidateArg := false
	for _, tok := range args {
		if tok != "" && tok != "--" && (!strings.HasPrefix(tok, "-") || strings.Contains(tok, "=")) {
			hasCandidateArg = true
			break
		}
	}
	if !hasCandidateArg {
		return true
	}

	spec := e.registry.Lookup(tokens[0])
	if spec == nil {
		return true
	}

	st := &walkState{spec: spec, caseInsensitiveOptions: spec.AlwaysCaseInsensitive}
	for _, tok := range args {
		if st.pendingOpt != nil {
			opt := st.pendingOpt
			optional := st.pendingOptional
			argIndex := st.pendingArgIndex
			st.pendingOpt = nil
			st.pendingOptional = false
			st.pendingArgIndex = 0
			if !optional || completedValueMatches(opt, tok) {
				if argIndex < len(opt.Args) && !validateArgToken(&opt.Args[argIndex], tok, cwd) {
					return false
				}
				if argIndex+1 < len(opt.Args) {
					st.pendingOpt = opt
					st.pendingArgIndex = argIndex + 1
					st.pendingOptional = opt.Args[st.pendingArgIndex].IsOptional
				}
				continue
			}
		}
		if tok == "--" && !st.optionsDone {
			st.optionsDone = true
			continue
		}
		if !st.optionsDone && strings.HasPrefix(tok, "-") && tok != "-" {
			if idx := strings.IndexByte(tok, '='); idx > 0 {
				if opt := st.findOption(tok[:idx]); opt != nil && len(opt.Args) > 0 {
					if !validateArgToken(&opt.Args[0], tok[idx+1:], cwd) {
						return false
					}
				}
				continue
			}
			if opt := st.findOption(tok); opt != nil && opt.TakesSeparateValue() {
				st.pendingOpt = opt
				st.pendingOptional = opt.HasOptionalSeparateValue()
				st.pendingArgIndex = 0
			}
			continue
		}
		if st.positionals == 0 {
			if sub := findSubcommand(st.spec, tok); sub != nil {
				if isPathCreatingSubcommand(cmdKey, sub.CanonicalName()) {
					return true
				}
				st.inheritPersistentOptions()
				st.spec = sub
				st.positionals = 0
				if sub.AlwaysCaseInsensitive {
					st.caseInsensitiveOptions = true
				}
				continue
			}
		}
		if arg := positionalArg(st.spec, st.positionals); arg != nil {
			if arg.IsCommand {
				return true
			}
			if !validateArgToken(arg, tok, cwd) {
				return false
			}
		}
		st.positionals++
	}
	return true
}

func validateArgToken(arg *Arg, tok, cwd string) bool {
	if arg == nil || len(arg.Templates) == 0 {
		return true
	}
	// If the arg also accepts static suggestions or dynamic generators (e.g.
	// `git checkout <branch-or-file>`), do not reject non-file values.
	if len(arg.Suggestions) > 0 || len(arg.Generators) > 0 {
		return true
	}
	hasFile, hasFolder := false, false
	for _, tmpl := range arg.Templates {
		switch tmpl {
		case "filepaths":
			hasFile = true
		case "folders":
			hasFolder = true
		}
	}
	if !hasFile && !hasFolder {
		return true
	}
	return validatePathToken(tok, cwd, hasFolder && !hasFile)
}

func validatePathToken(tok, cwd string, requireDir bool) bool {
	if tok == "" || tok == "-" {
		return true
	}
	// Skip variables, globs, URLs, and git refspecs / host:path syntax.
	if strings.ContainsAny(tok, "$*?[]") || strings.Contains(tok, "://") {
		return true
	}
	expanded := tok
	if strings.HasPrefix(expanded, "~/") || strings.HasPrefix(expanded, `~\`) || expanded == "~" {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			if expanded == "~" {
				expanded = home
			} else {
				expanded = filepath.Join(home, expanded[2:])
			}
		}
	}
	p := expanded
	if !filepath.IsAbs(p) {
		p = filepath.Join(cwd, p)
	}
	info, err := os.Stat(p)
	if err != nil {
		return false
	}
	if requireDir && !info.IsDir() {
		return false
	}
	return true
}

func isPathCreatingCommand(cmd string) bool {
	switch cmd {
	case "mkdir", "md", "touch", "mktemp", "cp", "copy", "mv", "move", "ln",
		"new-item", "ni", "copy-item", "move-item", "tee", "install",
		"vim", "nvim", "vi", "nano", "code", "cursor", "subl", "emacs",
		"tar", "zip", "7z", "curl", "wget", "scp", "rsync":
		return true
	}
	return false
}

func isPathCreatingSubcommand(cmd, sub string) bool {
	switch sub {
	case "new", "init", "create", "clone", "add", "generate", "gen", "scaffold", "mkdir":
		return true
	}
	return cmd == "git" && (sub == "clone" || sub == "init" || sub == "worktree")
}
