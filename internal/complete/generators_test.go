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
