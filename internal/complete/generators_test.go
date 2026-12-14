package complete

import (
	"os"
	"path/filepath"
	"testing"
)

func TestHighValueGeneratorsRegistered(t *testing.T) {
	for _, name := range []string{
		"resource_groups",
		"resource",
		"type_or_type_slash_name",
		"list_installed_packages",
		"loader",
		"files_for_staging",
		"worktrees",
		"list_docker_networks",
		"list_packages",
		"list_targets",
		"known_hosts",
		"signal_name",
	} {
		if builtinGenerators[name] == nil {
			t.Fatalf("generator %q is not registered", name)
		}
	}
	for _, name := range []string{"deno_tasks", "pyproject_scripts", "composer_scripts"} {
		if builtinRequestGenerators[name] == nil {
			t.Fatalf("request generator %q is not registered", name)
		}
	}
}

func TestKubectlNamespaceFromRequest(t *testing.T) {
	for line, want := range map[string]string{
		"kubectl -n staging exec pods/":         "staging",
		"kubectl --namespace=staging get pods/": "staging",
		"kubectl -n=staging get pods/":          "staging",
		"kubectl get pods/":                     "",
	} {
		if got := kubectlNamespace(Request{Line: line}); got != want {
			t.Fatalf("kubectlNamespace(%q) = %q, want %q", line, got, want)
		}
	}
}

func TestParseKnownHosts(t *testing.T) {
	hosts := parseKnownHosts(`example.com,192.0.2.1 ssh-ed25519 key
[example.org]:2222 ssh-rsa key
|1|hashed ssh-ed25519 key
*.wildcard ssh-ed25519 key
@cert-authority ca.example ssh-ed25519 key
`)
	for _, want := range []string{"example.com", "192.0.2.1", "example.org", "ca.example"} {
		found := false
		for _, got := range hosts {
			if got == want {
				found = true
			}
		}
		if !found {
			t.Fatalf("expected %q in %v", want, hosts)
		}
	}
	for _, host := range hosts {
		if host[0] == '|' || host == "*.wildcard" {
			t.Fatalf("unexpected host %q in %v", host, hosts)
		}
	}
}

func TestNulSeparatedSuggestionsPreserveUnicodeAndWhitespace(t *testing.T) {
	res := nulSeparatedSuggestions("汉字.txt\x00spaced file.txt\x00", "file")
	if !containsValue(res, "汉字.txt") || !containsValue(res, "spaced file.txt") {
		t.Fatalf("expected exact NUL-separated paths, got %v", values(res))
	}
}

func TestReadFileLimitRejectsOversizedInput(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "Makefile")
	if err := os.WriteFile(path, make([]byte, maxCompletionFileSize+1), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := makeTargets(dir); len(got) != 0 {
		t.Fatalf("expected oversized Makefile to be ignored, got %v", values(got))
	}
}

func TestMakeTargets(t *testing.T) {
	dir := t.TempDir()
	err := os.WriteFile(filepath.Join(dir, "Makefile"), []byte(`# comment
VAR = value
build test: dep
	echo ok
.PHONY: clean
clean:
	rm -rf out
`), 0o644)
	if err != nil {
		t.Fatal(err)
	}
	res := makeTargets(dir)
	if !containsValue(res, "build") || !containsValue(res, "test") || !containsValue(res, "clean") {
		t.Fatalf("expected parsed make targets, got %v", values(res))
	}
	if containsValue(res, "VAR") || containsValue(res, "dep") {
		t.Fatalf("unexpected non-targets in %v", values(res))
	}
}

func TestKubectlKubeconfigTildeExpansionMatchesShellForm(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		t.Skip("home directory unavailable")
	}
	if got := kubectlKubeconfig(Request{Line: "kubectl --kubeconfig ~/.kube/staging.yaml get pods/", Shell: "bash"}); got != filepath.Join(home, ".kube", "staging.yaml") {
		t.Fatalf("separate kubeconfig tilde expanded to %q", got)
	}
	if got := kubectlKubeconfig(Request{Line: "kubectl --kubeconfig=~/.kube/staging.yaml get pods/", Shell: "bash"}); got != "~/.kube/staging.yaml" {
		t.Fatalf("attached kubeconfig tilde should stay literal, got %q", got)
	}
}

func TestExpandTildePath(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		t.Skip("home directory unavailable")
	}
	if got := expandTildePath("~/.kube/staging.yaml"); got != filepath.Join(home, ".kube", "staging.yaml") {
		t.Fatalf("tilde path expanded to %q", got)
	}
	if got := expandTildePath("/literal/path"); got != "/literal/path" {
		t.Fatalf("literal path changed to %q", got)
	}
}

func TestProjectMCPServers(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".mcp.json"), []byte(`{"mcpServers":{"project-server":{"command":"npx"}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	res := claudeMCPServers(dir)
	if !containsValue(res, "project-server") {
		t.Fatalf("expected project MCP server, got %v", values(res))
	}

	if err := os.MkdirAll(filepath.Join(dir, ".codex"), 0o755); err != nil {
		t.Fatal(err)
	}
	config := "[mcp_servers.context7]\ncommand = \"npx\"\n\n[mcp_servers.\"quoted-server\"]\nurl = \"https://example.test/mcp\"\n"
	if err := os.WriteFile(filepath.Join(dir, ".codex", "config.toml"), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}
	res = codexMCPServers(dir)
	if !containsValue(res, "context7") || !containsValue(res, "quoted-server") {
		t.Fatalf("expected Codex MCP servers, got %v", values(res))
	}
}

func TestNodeModuleBinsAndTurboTasks(t *testing.T) {
	dir := t.TempDir()
	binDir := filepath.Join(dir, "node_modules", ".bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"vite", "eslint.cmd", "tsc.ps1"} {
		if err := os.WriteFile(filepath.Join(binDir, name), []byte(""), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	res := nodeModuleBinsForRequest(Request{Line: "npx ", Cwd: filepath.Join(dir)}, "")
	for _, want := range []string{"vite", "eslint", "tsc"} {
		if !containsValue(res, want) {
			t.Fatalf("expected node_modules binary %q, got %v", want, values(res))
		}
	}

	if err := os.WriteFile(filepath.Join(dir, "turbo.json"), []byte(`{"tasks":{"build":{},"test":{}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "package.json"), []byte(`{"scripts":{"dev":"vite"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	res = turboTasksForRequest(Request{Line: "turbo run ", Cwd: dir}, "")
	for _, want := range []string{"build", "test", "dev"} {
		if !containsValue(res, want) {
			t.Fatalf("expected turbo task %q, got %v", want, values(res))
		}
	}
}

func TestProjectFileGenerators(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("deno.jsonc", `{
		// dev server task
		"tasks": {
			"dev": "deno run --watch main.ts",
			"check": { "command": "deno check ." },
		},
	}`)
	if res := denoTasks(dir); !containsValue(res, "dev") || !containsValue(res, "check") {
		t.Fatalf("expected deno tasks dev/check, got %v", values(res))
	}

	write("pyproject.toml", `[project]
name = "demo"
[project.scripts] # entry points
mycli = "demo:main"
serve = "demo.web:app"
[project.optional-dependencies]
dev = ["pytest"]
`)
	res := pyprojectScripts(dir)
	if !containsValue(res, "mycli") || !containsValue(res, "serve") || containsValue(res, "dev") {
		t.Fatalf("expected pyproject scripts mycli/serve only, got %v", values(res))
	}

	write("composer.json", `{
		"scripts": {
			"test": "phpunit",
			"check": ["@test", "phpstan analyse"]
		},
		"scripts-descriptions": {"test": "Run the test suite"}
	}`)
	os.Remove(filepath.Join(dir, "deno.jsonc"))
	res = composerScripts(dir)
	if !containsValue(res, "test") || !containsValue(res, "check") {
		t.Fatalf("expected composer scripts test/check, got %v", values(res))
	}

	write("CMakePresets.json", `{"configurePresets":[{"name":"dev-config","description":"Debug build"},{"name":"hidden-one","hidden":true}],"buildPresets":[{"name":"dev-build"}]}`)
	write("CMakeUserPresets.json", `{"configurePresets":[{"name":"dev-config","description":"User override"}]}`)
	if res := cmakePresets(dir, "configure"); !containsValue(res, "dev-config") || containsValue(res, "hidden-one") {
		t.Fatalf("expected visible configure preset dev-config only, got %v", values(res))
	}
	if res := cmakePresets(dir, "build"); !containsValue(res, "dev-build") {
		t.Fatalf("expected build preset dev-build, got %v", values(res))
	}

	// A hidden user preset removes the same-named shared preset.
	write("CMakeUserPresets.json", `{"configurePresets":[{"name":"dev-config","hidden":true}]}`)
	if res := cmakePresets(dir, "configure"); containsValue(res, "dev-config") {
		t.Fatalf("expected hidden user preset to override shared preset, got %v", values(res))
	}

	// composerScripts only reads composer.json from cwd itself.
	sub := filepath.Join(dir, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if res := composerScripts(sub); len(res) != 0 {
		t.Fatalf("expected no composer scripts from a parent directory, got %v", values(res))
	}
}

func TestProjectFileGeneratorsEngineWiring(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("deno.json", `{"tasks":{"dev":"deno run main.ts"}}`)
	write("pyproject.toml", "[project]\nname=\"demo\"\n[project.scripts]\nmycli=\"demo:main\"\n")
	write("composer.json", `{"scripts":{"test":"phpunit"}}`)
	write("CMakePresets.json", `{"configurePresets":[{"name":"dev-config"}],"buildPresets":[{"name":"dev-build"}]}`)

	eng := engine()
	for _, tc := range []struct{ line, want string }{
		{"deno task ", "dev"},
		{"uv run ", "mycli"},
		{"composer run-script ", "test"},
		{"cmake --preset ", "dev-config"},
		{"cmake --build --preset ", "dev-build"},
	} {
		res := eng.Complete(Request{Line: tc.line, Cwd: dir, Shell: "powershell"})
		if !containsValue(res, tc.want) {
			t.Fatalf("expected %q completion for %q, got %v", tc.want, tc.line, values(res))
		}
	}
	res := eng.Complete(Request{Line: "cmake --build=. --preset ", Cwd: dir, Shell: "powershell"})
	if containsValue(res, "dev-config") || containsValue(res, "dev-build") {
		t.Fatalf("invalid --build=. must not suggest presets, got %v", values(res))
	}
}

func TestWSLUTF16OutputParsing(t *testing.T) {
	line := cleanWSLLine("U\x00b\x00u\x00n\x00t\x00u\x00\r\x00\n\x00")
	if line != "Ubuntu" {
		t.Fatalf("cleanWSLLine = %q", line)
	}
}
