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
