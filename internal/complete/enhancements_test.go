package complete

import (
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestOptionDedupRepeatableExclusiveAndPriority(t *testing.T) {
	specJSON := `{
		"name": "demo",
		"description": "Demo CLI",
		"subcommands": [
			{"name": "low", "description": "low prio", "priority": 20},
			{"name": "high", "description": "high prio", "priority": 90}
		],
		"options": [
			{"name": ["-v", "--verbose"], "description": "verbose", "isRepeatable": true, "priority": 40},
			{"name": ["-q", "--quiet"], "description": "quiet", "exclusiveOn": ["-v", "--verbose"]},
			{"name": ["--json"], "description": "json output", "exclusiveOn": ["--yaml"], "priority": 85},
			{"name": ["--yaml"], "description": "yaml output", "exclusiveOn": ["--json"], "priority": 60},
			{"name": ["-a", "--all"], "description": "all items", "priority": 75}
		]
	}`
	spec, err := parseSpec([]byte(specJSON))
	if err != nil {
		t.Fatalf("parseSpec: %v", err)
	}
	reg := &Registry{}
	reg.Register(spec)
	eng := NewEngine(reg)
	eng.DisableCache = true

	// 1. Priority ordering on empty query: high (90) before low (20)
	got := eng.Complete(Request{Line: "demo ", Shell: "zsh"})
	if len(got) < 2 || got[0].Value != "high" {
		t.Fatalf("expected 'high' (priority 90) first, got %+v", got)
	}

	// 2. Non-repeatable option `-a` suppresses both `-a` and its alias `--all`
	got = eng.Complete(Request{Line: "demo -a -", Shell: "zsh"})
	for _, s := range got {
		if s.Value == "-a" || s.Value == "--all" {
			t.Fatalf("expected used non-repeatable option %q to be suppressed", s.Value)
		}
	}

	// 3. Repeatable option `-v` stays available, while exclusive `-q`/`--quiet` is suppressed
	got = eng.Complete(Request{Line: "demo -v -", Shell: "zsh"})
	hasVerbose, hasQuiet := false, false
	for _, s := range got {
		if s.Value == "-v" || s.Value == "--verbose" {
			hasVerbose = true
		}
		if s.Value == "-q" || s.Value == "--quiet" {
			hasQuiet = true
		}
	}
	if !hasVerbose {
		t.Fatalf("expected repeatable -v/--verbose to remain available")
	}
	if hasQuiet {
		t.Fatalf("expected mutually exclusive -q/--quiet to be suppressed after -v")
	}

	// 4. `--json` suppresses exclusive `--yaml` and itself
	got = eng.Complete(Request{Line: "demo --json --", Shell: "zsh"})
	for _, s := range got {
		if s.Value == "--json" || s.Value == "--yaml" {
			t.Fatalf("expected %q to be suppressed after --json", s.Value)
		}
	}

	// 5. Option priority: `--json` (85) ranks ahead of `--yaml` (60)
	got = eng.Complete(Request{Line: "demo --", Shell: "zsh"})
	jsonIdx, yamlIdx := -1, -1
	for i, s := range got {
		if s.Value == "--json" {
			jsonIdx = i
		}
		if s.Value == "--yaml" {
			yamlIdx = i
		}
	}
	if jsonIdx < 0 || yamlIdx < 0 || jsonIdx >= yamlIdx {
		t.Fatalf("expected --json (85) before --yaml (60), got jsonIdx=%d yamlIdx=%d", jsonIdx, yamlIdx)
	}
}

func TestGeneratorCacheAndInflightCoalescing(t *testing.T) {
	c := newCompletionCache()
	var calls atomic.Int32
	compute := func() []Suggestion {
		calls.Add(1)
		time.Sleep(30 * time.Millisecond)
		return []Suggestion{{Value: "main", Type: TypeArgument}}
	}

	// Concurrent callers share one single in-flight computation.
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res := c.getOrComputeGenerator("git:branches:/repo", time.Second, compute)
			if len(res) != 1 || res[0].Value != "main" {
				t.Errorf("unexpected cached result: %+v", res)
			}
		}()
	}
	wg.Wait()
	if got := calls.Load(); got != 1 {
		t.Fatalf("expected 1 coalesced computation, got %d", got)
	}

	// Subsequent call within TTL hits cache without recomputing.
	_ = c.getOrComputeGenerator("git:branches:/repo", time.Second, compute)
	if got := calls.Load(); got != 1 {
		t.Fatalf("expected cache hit with 1 total call, got %d", got)
	}
}

func TestGeneratorCachePreservesNoFileDirective(t *testing.T) {
	c := newCompletionCache()
	calls := 0
	compute := func() ([]Suggestion, bool) {
		calls++
		return []Suggestion{{Value: "item", Type: TypeArgument}}, true
	}
	first, firstNoFile := c.getOrComputeGeneratorFlag("cobra:test", time.Second, compute)
	second, secondNoFile := c.getOrComputeGeneratorFlag("cobra:test", time.Second, compute)
	if calls != 1 || !firstNoFile || !secondNoFile || len(first) != 1 || len(second) != 1 {
		t.Fatalf("cached no-file directive lost: calls=%d first=%v second=%v", calls, firstNoFile, secondNoFile)
	}
}

func TestDirCacheSymlinkDirectoryDetection(t *testing.T) {
	if runtime.GOOS == "windows" {
		// Symlink creation on Windows may require Developer Mode or admin rights;
		// attempt it and skip cleanly if disallowed.
	}
	root := t.TempDir()
	realDir := filepath.Join(root, "real-dir")
	if err := os.Mkdir(realDir, 0o755); err != nil {
		t.Fatal(err)
	}
	linkPath := filepath.Join(root, "link-dir")
	if err := os.Symlink(realDir, linkPath); err != nil {
		t.Skipf("symlink creation unavailable on this host: %v", err)
	}
	c := newCompletionCache()
	entries, err := c.readDir(root)
	if err != nil {
		t.Fatalf("readDir: %v", err)
	}
	foundLinkDir := false
	for _, ent := range entries {
		if ent.Name == "link-dir" && ent.IsDir {
			foundLinkDir = true
		}
	}
	if !foundLinkDir {
		t.Fatalf("expected symlinked directory 'link-dir' to be marked IsDir=true, got %+v", entries)
	}
}

func TestDescribeCommandSubcommandAndOption(t *testing.T) {
	eng := NewEngine(GlobalRegistry())

	d := eng.Describe(Request{Line: "git rebase -i", Shell: "zsh"})
	if d == nil {
		t.Fatalf("expected description for 'git rebase -i'")
	}
	if d.Kind != TypeOption || d.CommandPath != "git rebase" {
		t.Fatalf("unexpected describe result: %+v", d)
	}
	if d.Text == "" {
		t.Fatalf("expected non-empty option description for -i")
	}

	d2 := eng.Describe(Request{Line: "git checkout", Shell: "zsh"})
	if d2 == nil || d2.Kind != TypeSubcommand || d2.CommandPath != "git checkout" {
		t.Fatalf("unexpected subcommand describe: %+v", d2)
	}

	// Works with aliases and compound commands too.
	d3 := eng.Describe(Request{
		Line:    "echo hi && g rebase -i",
		Shell:   "zsh",
		Aliases: map[string]string{"g": "git"},
	})
	if d3 == nil || d3.Kind != TypeOption || d3.CommandPath != "git rebase" {
		t.Fatalf("expected alias + compound command describe to work, got %+v", d3)
	}
}

func TestValidateSpecBytes(t *testing.T) {
	valid := `{"name":"mycli","description":"My CLI","options":[{"name":["-v","--verbose"],"priority":70}],"args":{"template":"filepaths"}}`
	if issues := ValidateSpecBytes([]byte(valid)); len(issues) != 0 {
		t.Fatalf("expected 0 issues for valid spec, got %+v", issues)
	}

	invalid := `{"name":"","options":[{"name":["-a","-a"],"priority":150}],"args":{"template":"bogus","generators":["no_such_gen"]}}`
	issues := ValidateSpecBytes([]byte(invalid))
	if len(issues) < 4 {
		t.Fatalf("expected multiple validation issues, got %+v", issues)
	}
}

func TestParseShellAliasOutput(t *testing.T) {
	bashOut := "alias g='git'\nalias kgp='kubectl get pod'\nalias secret='API_KEY=demo123 curl https://example.com'\nalias broken\n"
	m := ParseShellAliasOutput("bash", bashOut)
	if m["g"] != "git" || m["kgp"] != "kubectl get pod" || len(m) != 2 {
		t.Fatalf("unexpected bash aliases (sensitive alias must be excluded): %+v", m)
	}

	zshOut := "g=git\ngco='git checkout'\n"
	mz := ParseShellAliasOutput("zsh", zshOut)
	if mz["g"] != "git" || mz["gco"] != "git checkout" {
		t.Fatalf("unexpected zsh aliases: %+v", mz)
	}

	fishOut := "alias ll 'ls -la'\nalias g='git'\n"
	mf := ParseShellAliasOutput("fish", fishOut)
	if mf["ll"] != "ls -la" || mf["g"] != "git" {
		t.Fatalf("unexpected fish aliases: %+v", mf)
	}

	pwshOut := "g\tgit\nll\tGet-ChildItem\n"
	mp := ParseShellAliasOutput("pwsh", pwshOut)
	if mp["g"] != "git" || mp["ll"] != "Get-ChildItem" {
		t.Fatalf("unexpected pwsh aliases: %+v", mp)
	}
}

func TestCobraCompleteParsingAndFallback(t *testing.T) {
	sugs, noFile, ok := parseCobraCompleteOutput("prod-api\tProduction API app\nstaging-api\tStaging API app\n:4\n")
	if !ok || !noFile || len(sugs) != 2 {
		t.Fatalf("unexpected parse result: sugs=%+v noFile=%v ok=%v", sugs, noFile, ok)
	}
	if sugs[0].Value != "prod-api" || sugs[0].Description != "Production API app" {
		t.Fatalf("unexpected first suggestion: %+v", sugs[0])
	}

	// Directive 1 (Error) must be rejected.
	if _, _, ok := parseCobraCompleteOutput("bad\n:1\n"); ok {
		t.Fatalf("expected error directive :1 to be rejected")
	}

	// End-to-end Engine fallback for a Cobra CLI with no static arg suggestions.
	eng := NewEngine(GlobalRegistry())
	eng.DisableCache = true
	called := false
	eng.CobraRunner = func(cmd string, args []string, cwd string) (string, bool) {
		called = true
		if cmd != "argocd" || len(args) < 3 || args[0] != "__complete" {
			t.Errorf("unexpected cobra args: cmd=%q args=%v", cmd, args)
		}
		return "payments-svc\tPayments microservice\nauth-svc\tAuth microservice\n:4\n", true
	}

	got := eng.Complete(Request{Line: "argocd app sync pay", Shell: "zsh"})
	if !called {
		t.Fatalf("expected CobraRunner to be invoked for argocd app sync")
	}
	if len(got) != 1 || got[0].Value != "payments-svc" {
		t.Fatalf("expected payments-svc from Cobra fallback, got %+v", got)
	}

	// Unknown-to-spec Cobra CLI (e.g. istioctl) also gets delegated cleanly.
	eng2 := NewEngine(&Registry{})
	eng2.DisableCache = true
	eng2.CobraRunner = func(cmd string, args []string, cwd string) (string, bool) {
		return "analyze\tAnalyze Istio configuration\nproxy-status\tShow proxy sync status\n:4\n", true
	}
	got2 := eng2.Complete(Request{Line: "istioctl pro", Shell: "zsh"})
	if len(got2) != 1 || got2[0].Value != "proxy-status" {
		t.Fatalf("expected proxy-status from istioctl Cobra delegation, got %+v", got2)
	}
}
