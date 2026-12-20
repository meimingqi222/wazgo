package shellutil

import (
	"reflect"
	"testing"
)

func TestTokenizeAndPowerShell(t *testing.T) {
	got := Tokenize(`git commit -m "hello world" foo\ bar`)
	want := []string{"git", "commit", "-m", "hello world", "foo bar"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Tokenize = %#v, want %#v", got, want)
	}

	got = Tokenize(`echo a | grep foo`)
	want = []string{"grep", "foo"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Tokenize chain = %#v, want %#v", got, want)
	}

	got = Tokenize(`git log 2>&1`)
	want = []string{"git", "log", "2>&1"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Tokenize stderr redirection = %#v, want %#v", got, want)
	}

	got = Tokenize(`git log &>all.log`)
	want = []string{"git", "log", "&>all.log"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Tokenize stdout+stderr redirection = %#v, want %#v", got, want)
	}

	got = Tokenize(`git log |& tee log`)
	want = []string{"tee", "log"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Tokenize pipe redirection = %#v, want %#v", got, want)
	}

	got = TokenizePowerShell(`git log 2>&1`)
	want = []string{"git", "log", "2>&1"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("TokenizePowerShell stderr redirection = %#v, want %#v", got, want)
	}

	got = TokenizePowerShell(`mkdir C:\Temp\my` + "` " + `dir`)
	want = []string{"mkdir", `C:\Temp\my dir`}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("TokenizePowerShell = %#v, want %#v", got, want)
	}

	if !reflect.DeepEqual(TokenizeForShell(`cd C:\proj`, "pwsh"), []string{"cd", `C:\proj`}) {
		t.Fatalf("TokenizeForShell pwsh broke backslash path")
	}
}

func TestEndsWithUnquotedWhitespace(t *testing.T) {
	if !EndsWithUnquotedWhitespace("git ") {
		t.Fatal("expected trailing space to be detected")
	}
	if EndsWithUnquotedWhitespace(`git "foo `) {
		t.Fatal("space inside open quote must not count as separator")
	}
	if EndsWithUnquotedWhitespace(`cat foo\ `) {
		t.Fatal("escaped space in POSIX must not count as separator")
	}
	if !EndsWithUnquotedWhitespacePowerShell(`cat C:\ `) {
		t.Fatal("backslash in PowerShell must not escape trailing space")
	}
	if EndsWithUnquotedWhitespacePowerShell("cat foo` ") {
		t.Fatal("backtick in PowerShell must escape trailing space")
	}
}

func TestShellQuoteForShell(t *testing.T) {
	if got := ShellQuote("it's here"); got != `'it'\''s here'` {
		t.Fatalf("ShellQuote = %q", got)
	}
	if got := ShellQuoteForShell("it's here", "powershell"); got != `'it''s here'` {
		t.Fatalf("ShellQuoteForShell powershell = %q", got)
	}
	if got := ShellQuoteForShell(`D:\demo`, "pwsh"); got != `D:\demo` {
		t.Fatalf("ShellQuoteForShell powershell path = %q", got)
	}
}

func TestSequenceKeyAndHub(t *testing.T) {
	if got := SequenceKey(`git commit -m "fix bug"`); got != "git commit" {
		t.Fatalf("SequenceKey = %q, want git commit", got)
	}
	if got := SequenceKey("cargo +nightly test --all"); got != "cargo +nightly test" {
		t.Fatalf("SequenceKey toolchain = %q", got)
	}
	if !IsHubCommand("ls -la") || IsHubCommand("git status") {
		t.Fatal("IsHubCommand mismatch")
	}
}

func TestLikeEscape(t *testing.T) {
	if got := LikeEscape(`a%b_c\d`); got != `a\%b\_c\\d` {
		t.Fatalf("LikeEscape = %q", got)
	}
}

func TestIsSensitiveCommand(t *testing.T) {
	cases := []struct {
		cmd  string
		want bool
	}{
		{" git status", true},
		{"\tsecret-cmd", true},
		{"OPENAI_API_KEY=sk-123456 wazgo stats", true},
		{"export GITHUB_TOKEN=ghp_abc123", true},
		{"curl --token mysecret https://example.com", true},
		{"mysql --password=hunter2 db", true},
		{"OPENAI_API_KEY=$MY_KEY wazgo stats", false},
		{"git commit -m 'update token parser'", false},
		{"git status", false},
	}
	for _, tc := range cases {
		if got := IsSensitiveCommand(tc.cmd); got != tc.want {
			t.Fatalf("IsSensitiveCommand(%q) = %v, want %v", tc.cmd, got, tc.want)
		}
	}
}

func TestExtractActiveSegmentPipeAnd(t *testing.T) {
	if got := ExtractActiveSegment("make |& tee build.log", "bash"); got != "tee build.log" {
		t.Fatalf("POSIX |& must consume the &; got %q", got)
	}
	if got := ExtractActiveSegment("make |& tee build.log", "powershell"); got != "tee build.log" {
		t.Fatalf("PowerShell |& must also consume the &; got %q", got)
	}
	if got := ExtractActiveSegment("npm install && npm test", "bash"); got != "npm test" {
		t.Fatalf("&& segment handling changed; got %q", got)
	}
}

func TestSequenceKeyPackageManagers(t *testing.T) {
	if got := SequenceKey("npm install"); got != "npm install" {
		t.Fatalf("expected npm install key, got %q", got)
	}
	if got := SequenceKey("npm publish"); got != "npm publish" {
		t.Fatalf("expected npm publish key, got %q", got)
	}
	if got := SequenceKey("pip install requests"); got != "pip install" {
		t.Fatalf("expected pip install key, got %q", got)
	}
}

func TestExtractActiveSegment(t *testing.T) {
	cases := []struct {
		line  string
		shell string
		want  string
	}{
		{"git status && docker ps -a", "zsh", "docker ps -a"},
		{"cat a.json | jq .foo", "bash", "jq .foo"},
		{"echo 'a | b && c' && git che", "zsh", "git che"},
		{`git commit -m "a;b"`, "zsh", `git commit -m "a;b"`},
		{"FOO=1 BAR='a b' cargo te", "zsh", "cargo te"},
		{"FOO=1 BAR=", "zsh", "BAR="},
		{"cmd 2>&1 | grep err", "bash", "grep err"},
		{"git status && ", "zsh", ""},
		{"Get-ChildItem | Select-Object -First ", "powershell", "Select-Object -First "},
		{`echo "a;b"; git che`, "powershell", "git che"},
	}
	for _, tc := range cases {
		if got := ExtractActiveSegment(tc.line, tc.shell); got != tc.want {
			t.Errorf("ExtractActiveSegment(%q, %q) = %q, want %q", tc.line, tc.shell, got, tc.want)
		}
	}
}
