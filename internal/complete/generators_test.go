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
