package complete

import "strings"

func init() {
	registerGenerator(gitBranches, "local_branches", "branches", "push_refspec_branches", "git_branch", "type_branches", "search_branches")
	registerGenerator(gitRemoteBranches, "remote_branches", "refs_remote_branches")
	registerGenerator(gitRemotes, "remotes", "listremotes", "git_remote")
	registerGenerator(gitTags, "tags", "push_refspec_tags", "tag")
	registerGenerator(gitCommits, "commits")
	registerGenerator(gitRevs, "revs", "treeish")
	registerGenerator(gitStashes, "stashes")
	registerGenerator(gitStagedFiles, "staged_files")
	registerGenerator(gitModifiedFiles, "modified_files")
	registerGenerator(gitFilesForStaging, "files_for_staging", "status_staged_or_unstaged")
	registerGenerator(gitTrackedFiles, "tracked_files")
	registerGenerator(gitWorktrees, "worktrees")
	registerGenerator(gitAliases, "aliases")
	registerGenerator(gitAllBranches, "local_or_remote_branch")
	registerGenerator(gitConfigSettings, "settings_generator")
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

func gitConfigSettings(cwd string) []Suggestion {
	// `git help --config` is git's machine-readable list of recognized keys.
	return linesToSuggestions(runCommand(cwd, "git", "help", "--config"), "git config key")
}
