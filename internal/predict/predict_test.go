package predict

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/meimingqi222/wazgo/internal/history"
)

func testDB(t *testing.T) *history.DB {
	t.Helper()
	db, err := history.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func TestSequencePrediction(t *testing.T) {
	db := testDB(t)
	for i := 0; i < 3; i++ {
		sess := "s" + string(rune('a'+i))
		ts := int64(1000 + i*10)
		db.InsertAt("git commit -m 'msg'", "/proj", sess, 0, ts)
		db.InsertAt("git push", "/proj", sess, 0, ts+1)
	}
	db.InsertAt("git commit -m 'new'", "/proj", "current", 0, 2000)

	p := NewEngine(db).Predict("current", "/proj", "")
	if p == nil || p.Command != "git push" || p.Tier != TierSequence {
		t.Fatalf("expected git push sequence, got %+v", p)
	}
}

func TestSequenceStemsCommitMessages(t *testing.T) {
	db := testDB(t)
	db.InsertAt("git commit -m 'one'", "/proj", "s1", 0, 1)
	db.InsertAt("git push", "/proj", "s1", 0, 2)
	db.InsertAt("git commit -m 'two'", "/proj", "current", 0, 3)

	p := NewEngine(db).Predict("current", "/proj", "")
	if p == nil || p.Command != "git push" {
		t.Fatalf("expected stemmed sequence, got %+v", p)
	}
}

func TestWorkflowMkdirCd(t *testing.T) {
	db := testDB(t)
	db.InsertAt("mkdir myproject", "/tmp", "s", 0, 1)
	p := NewEngine(db).Predict("s", "/tmp", "")
	if p == nil || p.Command != "cd myproject" || p.Tier != TierWorkflow {
		t.Fatalf("expected cd myproject workflow, got %+v", p)
	}
}

func TestRetryFailedCommand(t *testing.T) {
	db := testDB(t)
	db.InsertAt("cargo build", "/proj", "s", 1, 1)
	p := NewEngine(db).Predict("s", "/proj", "")
	if p == nil || p.Command != "cargo build" || p.Tier != TierRetry {
		t.Fatalf("expected retry, got %+v", p)
	}
	// no retry when typing a prefix
	if p := NewEngine(db).Predict("s", "/proj", "ca"); p != nil && p.Tier == TierRetry {
		t.Fatalf("retry must not fire with a prefix")
	}
}

func TestCwdHistoryFallback(t *testing.T) {
	db := testDB(t)
	db.InsertAt("npm test", "/frontend", "s1", 0, 100)
	db.InsertAt("npm run build", "/frontend", "s1", 0, 200)
	p := NewEngine(db).Predict("newsession", "/frontend", "")
	if p == nil || p.Tier != TierCwdHistory {
		t.Fatalf("expected cwd history, got %+v", p)
	}
}

func TestCwdSkipsJustRunCommand(t *testing.T) {
	db := testDB(t)
	db.InsertAt("npm test", "/frontend", "s1", 0, 100)
	db.InsertAt("npm run build", "/frontend", "current", 0, 200)
	p := NewEngine(db).Predict("current", "/frontend", "")
	if p == nil || p.Command == "npm run build" {
		t.Fatalf("must skip just-run command, got %+v", p)
	}
}

func TestPrefixFiltering(t *testing.T) {
	db := testDB(t)
	db.InsertAt("git push origin main", "/proj", "s1", 0, 100)
	db.InsertAt("git pull", "/proj", "s1", 0, 200)
	p := NewEngine(db).Predict("s2", "/proj", "git pu")
	if p == nil || p.Command != "git push origin main" && p.Command != "git pull" {
		t.Fatalf("expected git pu* candidate, got %+v", p)
	}
	if p != nil && p.Command == "git pu" {
		t.Fatal("must not suggest exact prefix")
	}
}

func TestFailedCommandsExcludedFromHistory(t *testing.T) {
	db := testDB(t)
	db.InsertAt("failing-cmd", "/proj", "s1", 1, 100)
	p := NewEngine(db).Predict("s2", "/proj", "fail")
	if p != nil && p.Command == "failing-cmd" {
		t.Fatal("failed commands must not be suggested from cwd history")
	}
}

func TestGitCloneWorkflowValueFlags(t *testing.T) {
	if got := WorkflowFollowup("git clone --jobs 8 https://github.com/foo/bar.git", "/tmp"); got != "cd bar" {
		t.Fatalf("expected cd bar, got %q", got)
	}
	if got := WorkflowFollowup("git clone -j 4 --upload-pack 'git-upload-pack' https://github.com/foo/bar.git", "/tmp"); got != "cd bar" {
		t.Fatalf("expected cd bar, got %q", got)
	}
	if got := WorkflowFollowup("git clone --filter blob:none --shallow-since yesterday https://github.com/foo/bar.git", "/tmp"); got != "cd bar" {
		t.Fatalf("expected cd bar, got %q", got)
	}
}

func TestGitCommitPushWorkflowWorktreeGitFile(t *testing.T) {
	// Linked worktrees and submodules store .git as a file, not a directory.
	// The worktree gitdir holds no config; remotes live in the common dir.
	dir := t.TempDir()
	// Mirror a real `git worktree add`: main .git holds the config,
	// .git/worktrees/<name> holds a commondir pointing back up to it.
	common := filepath.Join(dir, ".git")
	worktreeGitDir := filepath.Join(common, "worktrees", "wt")
	os.MkdirAll(worktreeGitDir, 0o755)
	os.WriteFile(filepath.Join(common, "config"), []byte("[remote \"origin\"]\nurl=x"), 0o644)
	os.WriteFile(filepath.Join(worktreeGitDir, "commondir"), []byte("../..\n"), 0o644)
	worktree := filepath.Join(dir, "worktree")
	os.MkdirAll(worktree, 0o755)
	os.WriteFile(filepath.Join(worktree, ".git"), []byte("gitdir: "+worktreeGitDir+"\n"), 0o644)
	if got := WorkflowFollowup("git commit -m x", worktree); got != "git push" {
		t.Fatalf("expected git push via .git file + commondir, got %q", got)
	}
	// A worktree gitdir without a common dir config and no remotes: no push.
	plain := filepath.Join(dir, "plain")
	plainGitDir := filepath.Join(dir, "plain.git")
	os.MkdirAll(plain, 0o755)
	os.MkdirAll(plainGitDir, 0o755)
	os.WriteFile(filepath.Join(plain, ".git"), []byte("gitdir: "+plainGitDir+"\n"), 0o644)
	if got := WorkflowFollowup("git commit -m x", plain); got != "" {
		t.Fatalf("expected no followup without remote, got %q", got)
	}
}

func TestGitCloneWorkflow(t *testing.T) {
	got := WorkflowFollowup("git clone https://github.com/foo/bar.git", "/tmp")
	if got != "cd bar" {
		t.Fatalf("expected cd bar, got %q", got)
	}
	got = WorkflowFollowup("git clone https://github.com/foo/bar.git mydir", "/tmp")
	if got != "cd mydir" {
		t.Fatalf("expected cd mydir, got %q", got)
	}
}

func TestGitCommitPushWorkflow(t *testing.T) {
	dir := t.TempDir()
	gitDir := filepath.Join(dir, ".git")
	os.MkdirAll(gitDir, 0o755)
	os.WriteFile(filepath.Join(gitDir, "config"), []byte("[remote \"origin\"]\nurl=x"), 0o644)
	got := WorkflowFollowup("git commit -m x", dir)
	if got != "git push" {
		t.Fatalf("expected git push, got %q", got)
	}
	// no remote: no push suggestion
	dir2 := t.TempDir()
	os.MkdirAll(filepath.Join(dir2, ".git"), 0o755)
	if got := WorkflowFollowup("git commit -m x", dir2); got != "" {
		t.Fatalf("expected no followup without remote, got %q", got)
	}
}

func TestPackageManagerWorkflow(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "package.json"), []byte(`{"scripts":{"dev":"vite"}}`), 0o644)
	got := WorkflowFollowup("npm install", dir)
	if got != "npm run dev" {
		t.Fatalf("expected npm run dev, got %q", got)
	}
}

func TestWorkflowPowerShellBackslashAndQuoting(t *testing.T) {
	got := WorkflowFollowupForShell(`mkdir sub\dir`, `C:\proj`, "powershell")
	if got != `cd sub\dir` {
		t.Fatalf("expected backslash path preserved in PowerShell, got %q", got)
	}
	got = WorkflowFollowupForShell(`mkdir "it's dir"`, `C:\proj`, "powershell")
	if got != `cd 'it''s dir'` {
		t.Fatalf("expected PowerShell single-quote escaping, got %q", got)
	}
	if got := WorkflowFollowupForShell("uv init", "/proj", "zsh"); got != "uv sync" {
		t.Fatalf("expected uv sync after uv init, got %q", got)
	}
}

func TestIsPlausibleCommandInCwd(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "deploy.sh"), []byte("#!/bin/sh\n"), 0o644)
	if !IsPlausibleCommandInCwd("./deploy.sh", nil, dir) {
		t.Fatal("expected relative path under cwd to be plausible")
	}
	if IsPlausibleCommandInCwd("./deploy.sh", nil, "") {
		t.Fatal("relative path must not resolve against the process cwd")
	}
}

func TestIsPlausibleCommandCrossShell(t *testing.T) {
	hasSpec := func(name string) bool {
		return name == "Get-ChildItem" || name == "git"
	}
	if !IsPlausibleCommand("Get-ChildItem -Path .", hasSpec) {
		t.Fatal("expected capitalized PowerShell cmdlet spec to be plausible")
	}
	if !IsPlausibleCommand("& git status", hasSpec) {
		t.Fatal("expected PowerShell call operator command to be plausible")
	}
	if !IsPlausibleCommand("gci", nil) {
		t.Fatal("expected common PowerShell alias gci to be plausible")
	}
	if IsPlausibleCommand("definitely_not_a_real_binary_xyz_9876", nil) {
		t.Fatal("expected bogus command to be rejected")
	}
}

type countingStore struct {
	*history.DB
	lastCalls int
}

func (c *countingStore) LastCommand(sessionID string) (string, int, bool) {
	c.lastCalls++
	return c.DB.LastCommand(sessionID)
}

func TestPredictQueriesLastCommandOnlyOnce(t *testing.T) {
	db := testDB(t)
	db.InsertAt("echo hi", "/tmp", "s1", 0, 100)
	cs := &countingStore{DB: db}
	_ = NewEngine(cs).Predict("s1", "/tmp", "")
	if cs.lastCalls != 1 {
		t.Fatalf("Predict called LastCommand %d times, want 1", cs.lastCalls)
	}
}

func TestPredictValidationIgnoreGlobalAndCompleterFallback(t *testing.T) {
	db := testDB(t)
	db.InsertAt("cat deleted.txt", "/proj", "s1", 0, 200)
	db.InsertAt("cat existing.txt", "/proj", "s1", 0, 100)
	db.InsertAt("kubectl get pods -A", "/other", "s2", 0, 300)

	eng := NewEngine(db)
	eng.ValidateCommand = func(cmd, cwd, shell string) bool {
		return cmd != "cat deleted.txt"
	}
	eng.CompletionFallback = func(prefix, cwd, shell string) string {
		if prefix == "git che" {
			return "git checkout"
		}
		return ""
	}

	// Stale history command is skipped in favor of next valid command.
	p := eng.PredictForShell("s1", "/proj", "cat ", "zsh")
	if p == nil || p.Command != "cat existing.txt" || p.Tier != TierCwdHistory {
		t.Fatalf("expected valid fallback 'cat existing.txt', got %+v", p)
	}

	// Ignoring the remaining cwd match falls through.
	if err := db.IgnoreCommand("cat existing.txt"); err != nil {
		t.Fatal(err)
	}
	p = eng.PredictForShell("s1", "/proj", "cat ", "zsh")
	if p != nil {
		t.Fatalf("expected nil after ignoring valid candidate, got %+v", p)
	}

	// Global history prefix fallback when cwd has no match.
	p = eng.PredictForShell("s1", "/proj", "kubectl ", "zsh")
	if p == nil || p.Command != "kubectl get pods -A" || p.Tier != TierGlobalHistory {
		t.Fatalf("expected global history fallback, got %+v", p)
	}

	// Completer fallback when neither cwd nor global history matches.
	p = eng.PredictForShell("s1", "/proj", "git che", "zsh")
	if p == nil || p.Command != "git checkout" || p.Tier != TierCompleter {
		t.Fatalf("expected completer fallback, got %+v", p)
	}
}
