package complete

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCompoundCommandCompletion(t *testing.T) {
	eng := NewEngine(GlobalRegistry())
	cwd := t.TempDir()

	// After &&
	sugs := eng.Complete(Request{Line: "echo hi && git che", Cwd: cwd, Shell: "zsh"})
	if !hasValue(sugs, "checkout") {
		t.Fatalf("expected 'checkout' after &&, got %+v", sugs)
	}

	// After pipeline |
	sugs = eng.Complete(Request{Line: "cat foo.json | git sta", Cwd: cwd, Shell: "bash"})
	if !hasValue(sugs, "status") {
		t.Fatalf("expected 'status' after |, got %+v", sugs)
	}

	// After leading POSIX env assignment
	sugs = eng.Complete(Request{Line: "RUST_LOG=debug GIT_TRACE=1 git che", Cwd: cwd, Shell: "zsh"})
	if !hasValue(sugs, "checkout") {
		t.Fatalf("expected 'checkout' after leading env assignment, got %+v", sugs)
	}

	// PowerShell pipeline
	sugs = eng.Complete(Request{Line: "Get-ChildItem | git che", Cwd: cwd, Shell: "powershell"})
	if !hasValue(sugs, "checkout") {
		t.Fatalf("expected 'checkout' after PowerShell |, got %+v", sugs)
	}
}

func TestAliasExpansionAndCycleSafety(t *testing.T) {
	eng := NewEngine(GlobalRegistry())
	eng.Aliases = map[string]string{
		"g":   "git",
		"gco": "g checkout",
		"a":   "b",
		"b":   "a",
	}

	// First token offers alias name with description.
	sugs := eng.Complete(Request{Line: "gc", Cwd: t.TempDir(), Shell: "zsh"})
	if !hasValue(sugs, "gco") {
		t.Fatalf("expected alias 'gco' in command suggestions, got %+v", sugs)
	}

	// Recursive alias expansion: g -> git -> checkout.
	sugs = eng.Complete(Request{Line: "g che", Cwd: t.TempDir(), Shell: "zsh"})
	if !hasValue(sugs, "checkout") {
		t.Fatalf("expected alias 'g' to expand to git subcommands, got %+v", sugs)
	}

	// Two-level alias: gco -> g checkout -> git checkout options.
	sugs = eng.Complete(Request{Line: "gco --", Cwd: t.TempDir(), Shell: "zsh"})
	if !hasValue(sugs, "--orphan") && !hasValue(sugs, "--track") && !hasValue(sugs, "--detach") {
		t.Fatalf("expected git checkout options via recursive alias gco, got %+v", sugs)
	}

	// Cycle safety: must terminate cleanly without hanging.
	_ = eng.Complete(Request{Line: "a foo", Cwd: t.TempDir(), Shell: "zsh"})
}

func TestEnvironmentVariableCompletion(t *testing.T) {
	eng := NewEngine(GlobalRegistry())
	eng.EnvProvider = func() []string {
		return []string{
			"PATH=/usr/bin:/bin",
			"HOME=/home/alice",
			"OPENAI_API_KEY=sk-secret-value-123",
			"CUSTOM_PROVIDER=sk-1234567890abcdef",
		}
	}

	// POSIX $VAR
	sugs := eng.Complete(Request{Line: "echo $PA", Cwd: t.TempDir(), Shell: "zsh"})
	if !hasValue(sugs, "$PATH") {
		t.Fatalf("expected $PATH, got %+v", sugs)
	}

	// POSIX ${VAR -> ${VAR}
	sugs = eng.Complete(Request{Line: "echo ${HO", Cwd: t.TempDir(), Shell: "bash"})
	if !hasValue(sugs, "${HOME}") {
		t.Fatalf("expected ${HOME}, got %+v", sugs)
	}

	// Secret env value must be redacted in description (both by name and by value prefix).
	sugs = eng.Complete(Request{Line: "echo $OPENAI", Cwd: t.TempDir(), Shell: "zsh"})
	if len(sugs) == 0 || strings.Contains(sugs[0].Description, "sk-secret") {
		t.Fatalf("expected secret value redacted, got %+v", sugs)
	}
	sugs = eng.Complete(Request{Line: "echo $CUSTOM_P", Cwd: t.TempDir(), Shell: "zsh"})
	if len(sugs) == 0 || strings.Contains(sugs[0].Description, "sk-1234") {
		t.Fatalf("expected sk- value prefix redacted, got %+v", sugs)
	}

	// PowerShell $env:VAR
	sugs = eng.Complete(Request{Line: "Write-Output $env:PA", Cwd: t.TempDir(), Shell: "powershell"})
	if !hasValue(sugs, "$env:PATH") {
		t.Fatalf("expected $env:PATH, got %+v", sugs)
	}
}

func TestShortFlagClusterSuggestions(t *testing.T) {
	eng := NewEngine(GlobalRegistry())
	// rm has -r, -f, -i, -v as boolean short flags.
	sugs := eng.Complete(Request{Line: "rm -r", Cwd: t.TempDir(), Shell: "zsh"})
	if !hasValue(sugs, "-rf") {
		t.Fatalf("expected clustered short flag '-rf', got %+v", sugs)
	}
	if hasValue(sugs, "-rr") {
		t.Fatalf("must not repeat already-present short flag '-r'")
	}
}

func TestValidateCommand(t *testing.T) {
	eng := NewEngine(GlobalRegistry())
	dir := t.TempDir()
	existingSub := filepath.Join(dir, "existing_dir")
	if err := os.Mkdir(existingSub, 0o755); err != nil {
		t.Fatal(err)
	}
	existingFile := filepath.Join(dir, "hello.txt")
	if err := os.WriteFile(existingFile, []byte("hi"), 0o644); err != nil {
		t.Fatal(err)
	}

	if !eng.ValidateCommand("cd existing_dir", dir, "zsh") {
		t.Fatal("expected cd to existing dir to be valid")
	}
	if eng.ValidateCommand("cd deleted_dir", dir, "zsh") {
		t.Fatal("expected cd to missing dir to be invalid")
	}
	if !eng.ValidateCommand("cd -", dir, "zsh") {
		t.Fatal("expected cd - to be valid")
	}
	if !eng.ValidateCommand("cat hello.txt", dir, "zsh") {
		t.Fatal("expected cat on existing file to be valid")
	}
	if eng.ValidateCommand("cat gone.txt", dir, "zsh") {
		t.Fatal("expected cat on missing file to be invalid")
	}
	// Creating commands should never be rejected when target does not yet exist.
	if !eng.ValidateCommand("mkdir brand_new_dir", dir, "zsh") {
		t.Fatal("expected mkdir for new dir to be valid")
	}
	if !eng.ValidateCommand("touch brand_new.txt", dir, "zsh") {
		t.Fatal("expected touch for new file to be valid")
	}
	// Globs / variables must be allowed.
	if !eng.ValidateCommand("cat *.txt", dir, "zsh") {
		t.Fatal("expected glob argument to be valid")
	}
}

func TestFirstLineSuggestion(t *testing.T) {
	eng := NewEngine(GlobalRegistry())
	got := eng.FirstLineSuggestion("git che", t.TempDir(), "zsh")
	if got != "git checkout" {
		t.Fatalf("FirstLineSuggestion('git che') = %q, want 'git checkout'", got)
	}
}

func hasValue(sugs []Suggestion, want string) bool {
	for _, s := range sugs {
		if s.Value == want {
			return true
		}
	}
	return false
}
