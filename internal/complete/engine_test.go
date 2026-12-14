package complete

import (
	"archive/zip"
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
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

func TestCompleteGitOptionValueAfterEquals(t *testing.T) {
	res := engine().Complete(Request{Line: "git log --pretty=fu", Cwd: t.TempDir()})
	if len(res) == 0 || res[0].Value != "--pretty=full" {
		t.Fatalf("expected --pretty=full, got %v", values(res))
	}
}

func TestBashOptionValueAfterEqualsReplacesOnlyValue(t *testing.T) {
	res := engine().Complete(Request{Line: "git log --pretty=fu", Cwd: t.TempDir(), Shell: "bash"})
	if len(res) == 0 || res[0].Value != "full" {
		t.Fatalf("expected bash to replace only the value fragment, got %v", values(res))
	}
}

func TestBooleanStyleOptionDoesNotConsumePositional(t *testing.T) {
	res := engine().Complete(Request{Line: "kubectl get --warnings-as-errors ", Cwd: t.TempDir()})
	if !containsValue(res, "pods") {
		t.Fatalf("expected resource completion after bare boolean flag, got %v", values(res))
	}
	if !containsValue(res, "true") || !containsValue(res, "false") {
		t.Fatalf("expected boolean values to remain available after the flag, got %v", values(res))
	}
}

func TestOptionalOptionValueOffersValuesAndPositionals(t *testing.T) {
	reg := &Registry{specs: map[string]*Spec{}, names: []string{"testcmd"}}
	reg.specs["testcmd"] = &Spec{
		Names: []string{"testcmd"},
		Options: []Opt{{Names: []string{"--empty"}, Args: []Arg{{
			Name:       "mode",
			IsOptional: true,
			Suggestions: []StaticSuggestion{
				{Name: "drop"}, {Name: "keep"}, {Name: "ask"},
			},
		}}}},
		Args: []Arg{{Name: "branch", Suggestions: []StaticSuggestion{{Name: "branch1"}}}},
	}
	res := NewEngine(reg).Complete(Request{Line: "testcmd --empty ", Cwd: t.TempDir()})
	for _, want := range []string{"drop", "keep", "ask", "branch1"} {
		if !containsValue(res, want) {
			t.Fatalf("expected %q after optional-valued flag, got %v", want, values(res))
		}
	}
	res = engine().Complete(Request{Line: "git grep --color=a", Cwd: t.TempDir()})
	if !containsValue(res, "--color=always") {
		t.Fatalf("expected attached optional value completion, got %v", values(res))
	}
}

func TestAllEmbeddedSpecsParse(t *testing.T) {
	zr, err := zip.NewReader(bytes.NewReader(specsZip), int64(len(specsZip)))
	if err != nil {
		t.Fatal(err)
	}
	jsonCount := 0
	for _, f := range zr.File {
		if !strings.HasSuffix(f.Name, ".json") {
			continue
		}
		jsonCount++
		data, err := readZipFile(f)
		if err != nil {
			t.Fatalf("read %s: %v", f.Name, err)
		}
		spec, err := parseSpec(data)
		if err != nil {
			t.Fatalf("parse %s: %v", f.Name, err)
		}
		if spec == nil || len(spec.Names) == 0 {
			t.Fatalf("parse %s: missing command name", f.Name)
		}
	}
	if jsonCount < 1000 {
		t.Fatalf("expected full imported spec set, got %d specs", jsonCount)
	}
}

func TestSpecsZipMatchesSourceDir(t *testing.T) {
	entries, err := os.ReadDir("specs")
	if err != nil {
		t.Fatal(err)
	}
	src := map[string][]byte{}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join("specs", entry.Name()))
		if err != nil {
			t.Fatalf("read specs/%s: %v", entry.Name(), err)
		}
		// Compare the ZIP bytes exactly against Git's canonical LF form.
		src[entry.Name()] = bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
	}
	zr, err := zip.NewReader(bytes.NewReader(specsZip), int64(len(specsZip)))
	if err != nil {
		t.Fatal(err)
	}
	if len(zr.File) != len(src) {
		t.Fatalf("specs.zip has %d entries, specs/ has %d json files; run `go generate ./internal/complete`", len(zr.File), len(src))
	}
	for _, f := range zr.File {
		want, ok := src[f.Name]
		if !ok {
			t.Fatalf("unexpected entry %s in specs.zip; run `go generate ./internal/complete`", f.Name)
		}
		got, err := readZipFile(f)
		if err != nil {
			t.Fatalf("read zip entry %s: %v", f.Name, err)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("specs.zip entry %s differs from specs/%s; run `go generate ./internal/complete`", f.Name, f.Name)
		}
	}
}

func TestExternalSpecDirOverridesAndAddsSpecs(t *testing.T) {
	dir := t.TempDir()
	customSpec := `{"name":"myinternalcli","description":"Internal tool","subcommands":[{"name":"deploy","description":"Deploy service"}]}`
	if err := os.WriteFile(filepath.Join(dir, "myinternalcli.json"), []byte(customSpec), 0o644); err != nil {
		t.Fatal(err)
	}
	overrideGit := `{"name":"git","description":"Overridden git","subcommands":[{"name":"custom-sub","description":"Custom"}]}`
	if err := os.WriteFile(filepath.Join(dir, "git.json"), []byte(overrideGit), 0o644); err != nil {
		t.Fatal(err)
	}

	reg := NewRegistryWithDirs(dir)
	eng := NewEngine(reg)

	res := eng.Complete(Request{Line: "myinternalcli de", Cwd: dir})
	if !containsValue(res, "deploy") {
		t.Fatalf("expected external spec subcommand deploy, got %v", values(res))
	}
	res = eng.Complete(Request{Line: "git cust", Cwd: dir})
	if !containsValue(res, "custom-sub") {
		t.Fatalf("expected overridden git subcommand custom-sub, got %v", values(res))
	}
}

func TestNestedIsCommandCompletionDelegatesRecursivelyAndKeepsExtraCommands(t *testing.T) {
	eng := engine()
	eng.ExtraCommandProvider = func() []string { return []string{"mycustombin"} }

	res := eng.Complete(Request{Line: "sudo mycustom", Cwd: t.TempDir()})
	if !containsValue(res, "mycustombin") {
		t.Fatalf("expected ExtraCommandProvider command after sudo, got %v", values(res))
	}

	res = eng.Complete(Request{Line: "sudo git che", Cwd: t.TempDir()})
	if len(res) == 0 || res[0].Value != "checkout" {
		t.Fatalf("expected recursive nested git subcommand completion after sudo, got %v", values(res))
	}

	res = eng.Complete(Request{Line: "uv run git che", Cwd: t.TempDir()})
	if len(res) == 0 || res[0].Value != "checkout" {
		t.Fatalf("expected recursive nested completion after uv run, got %v", values(res))
	}
}

func TestEngineExtraGeneratorsOverrideBuiltin(t *testing.T) {
	reg := &Registry{specs: map[string]*Spec{}, names: []string{"demo"}}
	reg.specs["demo"] = &Spec{
		Names: []string{"demo"},
		Args:  []Arg{{Name: "target", Generators: []string{"custom_gen"}}},
	}
	eng := NewEngine(reg)
	eng.ExtraGenerators = map[string]Generator{
		"custom_gen": func(cwd string) []Suggestion {
			return []Suggestion{{Value: "alpha", Display: "alpha", Type: TypeArgument}}
		},
	}
	res := eng.Complete(Request{Line: "demo al", Cwd: t.TempDir()})
	if !containsValue(res, "alpha") {
		t.Fatalf("expected custom engine generator output, got %v", values(res))
	}
}

func TestPowerShellCmdletLookupIsCaseInsensitive(t *testing.T) {
	if GlobalRegistry().Lookup("Add-AppxPackage") == nil {
		t.Fatal("expected capitalized PowerShell cmdlet spec lookup to succeed")
	}
	res := engine().Complete(Request{Line: "Add-AppxPackage -Pa", Cwd: t.TempDir()})
	if !containsValue(res, "-Path") {
		t.Fatalf("expected PowerShell cmdlet parameter completion, got %v", values(res))
	}
}

func TestWindowsNativeCommandSpecs(t *testing.T) {
	for _, tc := range []struct {
		line string
		want string
	}{
		{"pwsh -No", "-NoProfile"},
		{"powershell -No", "-NoProfile"},
		{"wsl --ter", "--terminate"},
		{"winget upg", "upgrade"},
		{"pipx uninst", "uninstall"},
		{"choco upg", "upgrade"},
		{"scoop uninst", "uninstall"},
		{"nuget rest", "restore"},
		{"msbuild -rest", "-restore"},
	} {
		res := engine().Complete(Request{Line: tc.line, Cwd: t.TempDir(), Shell: "powershell"})
		if !containsValue(res, tc.want) {
			t.Fatalf("%q: expected %q, got %v", tc.line, tc.want, values(res))
		}
	}
}

func TestExtraCommandsLoadOnlyForCommandCompletion(t *testing.T) {
	eng := engine()
	called := false
	eng.ExtraCommandProvider = func() []string {
		called = true
		return nil
	}
	eng.Complete(Request{Line: "git che", Cwd: t.TempDir()})
	if called {
		t.Fatal("PATH command provider was loaded for argument completion")
	}
	eng.Complete(Request{Line: "gi", Cwd: t.TempDir()})
	if !called {
		t.Fatal("PATH command provider was not loaded for command completion")
	}
}

func TestMultiValueOptionTracksFollowingArguments(t *testing.T) {
	cwd := t.TempDir()
	if err := os.WriteFile(filepath.Join(cwd, "disk.vhdx"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	res := engine().Complete(Request{Line: "wsl --import-in-place UbuntuX ", Cwd: cwd, Shell: "powershell"})
	if !containsValue(res, "disk.vhdx") {
		t.Fatalf("expected second --import-in-place argument to complete files, got %v", values(res))
	}
}

func TestPowerShellOptionLookupIsCaseInsensitive(t *testing.T) {
	res := engine().Complete(Request{Line: "pwsh -executionpolicy ", Cwd: t.TempDir(), Shell: "powershell"})
	if !containsValue(res, "Bypass") || containsValue(res, "-NoProfile") {
		t.Fatalf("expected execution policy values only, got %v", values(res))
	}
}

func TestFFmpegDynamicCodecCompletionWhenAvailable(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	res := engine().Complete(Request{Line: "ffmpeg -c ", Cwd: t.TempDir()})
	if !containsValue(res, "libx264") && !containsValue(res, "aac") {
		t.Fatalf("expected ffmpeg codec completions, got first values %v", values(res))
	}
}

func TestGitConfigDefaultConsumesRequiredValue(t *testing.T) {
	res := engine().Complete(Request{Line: "git config --default fallback --get ", Cwd: t.TempDir()})
	if !containsValue(res, "advice.detachedHead") {
		t.Fatalf("expected git config key completion after --default value, got %v", values(res))
	}
}

func TestFreeformOptionalFlagDoesNotSwallowPositional(t *testing.T) {
	reg := &Registry{specs: map[string]*Spec{}, names: []string{"testcmd"}}
	reg.specs["testcmd"] = &Spec{
		Names:   []string{"testcmd"},
		Options: []Opt{{Names: []string{"--lease"}, Args: []Arg{{Name: "lease", IsOptional: true}}}},
		Args: []Arg{
			{Name: "remote", Suggestions: []StaticSuggestion{{Name: "origin"}}},
			{Name: "refspec", Suggestions: []StaticSuggestion{{Name: "main"}}},
		},
	}
	res := NewEngine(reg).Complete(Request{Line: "testcmd --lease origin ", Cwd: t.TempDir()})
	if !containsValue(res, "main") {
		t.Fatalf("expected refspec completion after remote positional, got %v", values(res))
	}
	if containsValue(res, "origin") {
		t.Fatalf("free-form optional value should not consume origin, got %v", values(res))
	}
}

func TestBareOptionalFlagDoesNotSwallowFollowingFlag(t *testing.T) {
	reg := &Registry{specs: map[string]*Spec{}, names: []string{"testcmd"}}
	reg.specs["testcmd"] = &Spec{
		Names: []string{"testcmd"},
		Options: []Opt{
			{Names: []string{"-S"}, Args: []Arg{{Name: "keyid", IsOptional: true}}},
			{Names: []string{"--onto"}, Args: []Arg{{Name: "commit", Suggestions: []StaticSuggestion{{Name: "commit1"}}}}},
		},
		Args: []Arg{{Name: "branch", Suggestions: []StaticSuggestion{{Name: "branch1"}}}},
	}
	res := NewEngine(reg).Complete(Request{Line: "testcmd -S --onto ", Cwd: t.TempDir()})
	if !containsValue(res, "commit1") {
		t.Fatalf("expected --onto value completion, got %v", values(res))
	}
	if containsValue(res, "branch1") {
		t.Fatalf("optional -S should not consume --onto as a signing key, got %v", values(res))
	}
}

func TestPersistentOptionInheritedBySubcommand(t *testing.T) {
	res := engine().Complete(Request{Line: "kubectl get --name", Cwd: t.TempDir()})
	if !containsValue(res, "--namespace") {
		t.Fatalf("expected inherited --namespace option, got %v", values(res))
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

func TestJoinPathNoCleanPreservesDotDot(t *testing.T) {
	base := filepath.Join("root", "base")
	got := joinPathNoClean(base, "link/../")
	if filepath.Clean(got) == got {
		t.Fatalf("expected dot-dot segments to remain for filesystem traversal, got %q", got)
	}
}

func TestSymlinkDotDotCompletion(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation does not require a privileged test fixture here")
	}
	dir := t.TempDir()
	target := filepath.Join(dir, "realparent", "target")
	os.MkdirAll(target, 0o755)
	if err := os.Symlink(target, filepath.Join(dir, "link")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	res := engine().Complete(Request{Line: "cat link/../", Cwd: dir})
	if !containsValue(res, "link/../target/") {
		t.Fatalf("expected symlink parent traversal target, got %v", values(res))
	}
}

func TestWindowsDriveRootedPathUsesCurrentVolume(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("windows rooted path behavior")
	}
	got := windowsDriveRootedPath(`C:\Users\tester`, `\Windows\`)
	if got != `C:\Windows\` {
		t.Fatalf("expected rooted path on the current drive, got %q", got)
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

func TestCommandNamesOutsidePowerShellRequireRunnableCommand(t *testing.T) {
	reg := &Registry{}
	for _, js := range []string{`{"name":"zzinstalled"}`, `{"name":"zzcmdlet-only"}`, `{"name":"cd"}`} {
		spec, err := parseSpec([]byte(js))
		if err != nil {
			t.Fatal(err)
		}
		reg.Register(spec)
	}
	eng := NewEngine(reg)
	eng.DisableCache = true
	eng.ExtraCommands = []string{"zzinstalled", "zzpathonly"}

	zsh := eng.Complete(Request{Line: "zz", Shell: "zsh"})
	if !containsValue(zsh, "zzinstalled") || !containsValue(zsh, "zzpathonly") || containsValue(zsh, "zzcmdlet-only") {
		t.Fatalf("zsh command names = %v, want installed spec and PATH entry but not the uninstalled spec", values(zsh))
	}
	if got := eng.Complete(Request{Line: "c", Shell: "zsh"}); !containsValue(got, "cd") {
		t.Fatalf("builtin cd missing from zsh command names: %v", values(got))
	}
	if got := eng.Complete(Request{Line: "zz", Shell: "pwsh"}); !containsValue(got, "zzcmdlet-only") {
		t.Fatalf("pwsh command names = %v, want every spec", values(got))
	}
}

func TestScriptArgCompletesPaths(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "cmd"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "main.go"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	spec, err := parseSpec([]byte(`{"name":"gox","subcommands":[{"name":"run","args":{"name":"package","isScript":true}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	reg := &Registry{}
	reg.Register(spec)
	eng := NewEngine(reg)
	eng.DisableCache = true
	got := eng.Complete(Request{Line: "gox run ./", Cwd: dir, Shell: "zsh"})
	if !containsValue(got, "./cmd/") || !containsValue(got, "./main.go") {
		t.Fatalf("isScript arg should complete paths, got %v", values(got))
	}
}
