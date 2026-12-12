package complete

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func setupTestDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "subdir", "nested"), 0o755)
	os.WriteFile(filepath.Join(dir, "subdir", "alpha.txt"), []byte("a"), 0o644)
	os.WriteFile(filepath.Join(dir, "subdir", "beta.md"), []byte("b"), 0o644)
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("a"), 0o644)
	os.WriteFile(filepath.Join(dir, "b.txt"), []byte("b"), 0o644)
	return dir
}

func values(ss []Suggestion) []string {
	out := make([]string, len(ss))
	for i, s := range ss {
		out[i] = s.Value
	}
	return out
}

func containsValue(ss []Suggestion, v string) bool {
	for _, s := range ss {
		if s.Value == v {
			return true
		}
	}
	return false
}

func engine() *Engine { return NewEngine(GlobalRegistry()) }

func TestCompleteGitSubcommands(t *testing.T) {
	res := engine().Complete(Request{Line: "git che", Cwd: t.TempDir()})
	if len(res) == 0 || res[0].Value != "checkout" {
		t.Fatalf("expected checkout first, got %v", values(res))
	}
}

func TestCompleteGitOptions(t *testing.T) {
	res := engine().Complete(Request{Line: "git commit --a", Cwd: t.TempDir()})
	if !containsValue(res, "--amend") && !containsValue(res, "--all") {
		t.Fatalf("expected --amend/--all, got %v", values(res))
	}
	for _, s := range res {
		if len(s.Value) < 2 || s.Value[:1] != "-" {
			t.Fatalf("expected only option results for '--a', got %q", s.Value)
		}
	}
}

func TestFileCompletion(t *testing.T) {
	dir := setupTestDir(t)
	res := engine().Complete(Request{Line: "cat ", Cwd: dir})
	if !containsValue(res, "a.txt") || !containsValue(res, "subdir/") {
		t.Fatalf("expected cwd files, got %v", values(res))
	}
}

func TestPathCompletionSubdir(t *testing.T) {
	dir := setupTestDir(t)
	res := engine().Complete(Request{Line: "cat subdir/a", Cwd: dir})
	if len(res) == 0 || res[0].Value != "subdir/alpha.txt" {
		t.Fatalf("expected subdir/alpha.txt, got %v", values(res))
	}
}

func TestPathCompletionTrailingSlash(t *testing.T) {
	dir := setupTestDir(t)
	res := engine().Complete(Request{Line: "cat subdir/", Cwd: dir})
	if !containsValue(res, "subdir/alpha.txt") {
		t.Fatalf("expected subdir contents, got %v", values(res))
	}
	if containsValue(res, "subdir/") {
		t.Fatalf("should not suggest the typed directory itself, got %v", values(res))
	}
}

func TestWindowsBackslashPathCompletion(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("windows path separator behavior")
	}
	dir := setupTestDir(t)
	res := engine().Complete(Request{Line: `cat subdir\`, Cwd: dir, Shell: "powershell"})
	if !containsValue(res, `subdir\alpha.txt`) {
		t.Fatalf("expected backslash subdir contents, got %v", values(res))
	}
	res = engine().Complete(Request{Line: `cat subdir\a`, Cwd: dir, Shell: "powershell"})
	if len(res) == 0 || res[0].Value != `subdir\alpha.txt` {
		t.Fatalf("expected backslash partial path match, got %v", values(res))
	}
}

func TestFolderCompletion(t *testing.T) {
	dir := setupTestDir(t)
	res := engine().Complete(Request{Line: "cd ", Cwd: dir})
	if !containsValue(res, "subdir/") {
		t.Fatalf("expected subdir/, got %v", values(res))
	}
	if containsValue(res, "a.txt") {
		t.Fatalf("cd should not suggest files, got %v", values(res))
	}
}

func TestUnknownCommandFallsBackToFiles(t *testing.T) {
	dir := setupTestDir(t)
	res := engine().Complete(Request{Line: "someunknowncmd ", Cwd: dir})
	if !containsValue(res, "a.txt") {
		t.Fatalf("expected file fallback, got %v", values(res))
	}
}

func TestQuotedSpaceRemainsInCurrentToken(t *testing.T) {
	dir := setupTestDir(t)
	os.WriteFile(filepath.Join(dir, "foo bar.txt"), []byte("x"), 0o644)
	os.WriteFile(filepath.Join(dir, "zzz"), []byte("x"), 0o644)
	res := engine().Complete(Request{Line: "cat \"foo ", Cwd: dir})
	if !containsValue(res, "foo bar.txt") {
		t.Fatalf("expected quoted path candidate, got %v", values(res))
	}
	if containsValue(res, "zzz") {
		t.Fatalf("quoted whitespace should not start a new argument, got %v", values(res))
	}
}

func TestUnquotedTrailingSpaceStartsNewArgument(t *testing.T) {
	dir := setupTestDir(t)
	os.WriteFile(filepath.Join(dir, "foo bar.txt"), []byte("x"), 0o644)
	os.WriteFile(filepath.Join(dir, "zzz"), []byte("x"), 0o644)
	res := engine().Complete(Request{Line: "cat foo ", Cwd: dir})
	if !containsValue(res, "zzz") {
		t.Fatalf("expected unquoted trailing space to start a new argument, got %v", values(res))
	}
}

func TestPowerShellBackslashDoesNotEscapeTrailingSpace(t *testing.T) {
	dir := setupTestDir(t)
	os.WriteFile(filepath.Join(dir, "zzz"), []byte("x"), 0o644)
	line := "cat C:\\ "
	res := engine().Complete(Request{Line: line, Cwd: dir, Shell: "powershell"})
	if !containsValue(res, "zzz") {
		t.Fatalf("PowerShell backslash should not escape trailing space, got %v", values(res))
	}
	res = engine().Complete(Request{Line: line, Cwd: dir})
	if containsValue(res, "zzz") {
		t.Fatalf("POSIX backslash should escape trailing space, got %v", values(res))
	}
}

func TestPowerShellBacktickEscapesTrailingSpace(t *testing.T) {
	dir := setupTestDir(t)
	os.WriteFile(filepath.Join(dir, "foo bar.txt"), []byte("x"), 0o644)
	os.WriteFile(filepath.Join(dir, "zzz"), []byte("x"), 0o644)
	res := engine().Complete(Request{Line: "cat foo` ", Cwd: dir, Shell: "powershell"})
	if containsValue(res, "zzz") {
		t.Fatalf("PowerShell backtick should keep trailing whitespace in the current token, got %v", values(res))
	}
}

func TestFuzzyMatch(t *testing.T) {
	if matchScore("gco", "git-checkout") < 0 {
		t.Fatal("expected fuzzy match")
	}
	if matchScore("xyz", "git") >= 0 {
		t.Fatal("expected no match")
	}
}
