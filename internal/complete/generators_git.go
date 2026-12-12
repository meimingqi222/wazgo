package complete

import (
	"strings"
	"time"
)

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

var gitBranches = commandOutputGenerator(commandOutputSpec{
	description: "branch",
	command:     "git",
	args:        []string{"branch", "--format=%(refname:short)"},
})

var gitRemotes = commandOutputGenerator(commandOutputSpec{
	description: "remote",
	command:     "git",
	args:        []string{"remote"},
})

var gitTags = commandOutputGenerator(commandOutputSpec{
	description: "tag",
	command:     "git",
	args:        []string{"tag", "--list"},
})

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

var gitStagedFiles = commandOutputGenerator(commandOutputSpec{
	description:  "staged",
	command:      "git",
	args:         []string{"diff", "--cached", "--name-only", "-z"},
	nulSeparated: true,
})

var gitModifiedFiles = commandOutputGenerator(commandOutputSpec{
	description:  "modified",
	command:      "git",
	args:         []string{"diff", "--name-only", "-z"},
	nulSeparated: true,
})

var gitFilesForStaging = commandOutputGenerator(commandOutputSpec{
	description:  "file",
	command:      "git",
	args:         []string{"ls-files", "-z", "--modified", "--others", "--exclude-standard"},
	nulSeparated: true,
})

var gitTrackedFiles = commandOutputGenerator(commandOutputSpec{
	description:  "tracked file",
	command:      "git",
	args:         []string{"ls-files", "-z"},
	nulSeparated: true,
})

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

// `git help --config` is git's machine-readable list of recognized keys.
var gitConfigSettings = commandOutputGenerator(commandOutputSpec{
	description: "git config key",
	command:     "git",
	args:        []string{"help", "--config"},
	cacheTTL:    time.Hour,
	globalCache: true,
})
