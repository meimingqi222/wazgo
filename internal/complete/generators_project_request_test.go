package complete

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestProjectGeneratorsHonorCLIPaths(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("deno.json", `{"tasks":{"default-deno":"deno run main.ts"}}`)
	write("other project/custom.jsonc", `{"tasks":{"external-deno":"deno test"}}`)
	write("pyproject.toml", "[project.scripts]\ndefault-uv = \"demo:main\"\n")
	write("other project/pyproject.toml", "[project.scripts]\nexternal-uv = \"other:main\"\n")
	write("other project/nested/pyproject.toml", "[project.scripts]\nnested-uv = \"nested:main\"\n")
	write("composer.json", `{"scripts":{"default-composer":"phpunit"}}`)
	write("other project/composer.json", `{"scripts":{"external-composer":"phpunit"}}`)

	eng := engine()
	eng.DisableCache = true
	for _, test := range []struct{ line, want, reject string }{
		{`deno -qc"other project/custom.jsonc" task `, "default-deno", "external-deno"},
		{`deno -c"other project/custom.jsonc" task `, "default-deno", "external-deno"},
		{`deno --no-config task `, "default-deno", "external-deno"},
		{`deno -q task -qc"other project/custom.jsonc" `, "external-deno", "default-deno"},
		{`deno task --config "other project/custom.jsonc" `, "external-deno", "default-deno"},
		{`deno task -c="other project/custom.jsonc" `, "external-deno", "default-deno"},
		{`deno task -c"other project/custom.jsonc" `, "external-deno", "default-deno"},
		{`deno task -q -c "other project/custom.jsonc" `, "external-deno", "default-deno"},
		{`deno task -qc"other project/custom.jsonc" `, "external-deno", "default-deno"},
		{`deno task -qrc="other project/custom.jsonc" `, "external-deno", "default-deno"},
		{`deno task -qc "other project/custom.jsonc" `, "external-deno", "default-deno"},
		{`deno task -xqc"other project/custom.jsonc" `, "default-deno", "external-deno"},
		{`deno task -qLc"other project/custom.jsonc" `, "default-deno", "external-deno"},
		{`deno task -- -qc"other project/custom.jsonc"`, "", "external-deno"},
		{`deno task -qcmissing.json `, "", "default-deno"},
		{`deno task -cmissing.json `, "", "default-deno"},
		{`deno task --config missing.json `, "", "default-deno"},
		{`deno task --no-config `, "", "default-deno"},
		{`uv --project "other project" run `, "external-uv", "default-uv"},
		{`uv run --project "other project" `, "external-uv", "default-uv"},
		{`uv run --directory="other project" `, "external-uv", "default-uv"},
		{`uv run --directory "other project" --project nested `, "nested-uv", "external-uv"},
		{`uv run --project "other project" --no-project `, "", "external-uv"},
		{`uv run --no-project `, "", "default-uv"},
		{`uv run --project missing `, "", "default-uv"},
		{`uv run --directory missing `, "", "default-uv"},
		{`uv run --no-config `, "default-uv", "external-uv"},
		{`composer --working-dir "other project" run-script `, "external-composer", "default-composer"},
		{`composer run-script -d"other project" `, "external-composer", "default-composer"},
		{`composer run-script -d "other project" `, "external-composer", "default-composer"},
	} {
		t.Run(test.line, func(t *testing.T) {
			got := eng.Complete(Request{Line: test.line, Cwd: dir, Shell: "powershell"})
			if (test.want != "" && !containsValue(got, test.want)) || containsValue(got, test.reject) {
				t.Fatalf("want %q, not %q; got %v", test.want, test.reject, values(got))
			}
		})
	}
}

func TestDenoTaskClusterOptionState(t *testing.T) {
	dir := t.TempDir()
	for name, data := range map[string]string{
		"deno.json":  `{"tasks":{"default-deno":"deno run main.ts"}}`,
		"other.json": `{"tasks":{"external-deno":"deno test"}}`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	eng := engine()
	eng.DisableCache = true
	complete := func(line string) []string {
		return values(eng.Complete(Request{Line: line, Cwd: dir, Shell: "powershell"}))
	}
	for _, tc := range []struct{ line, canonical string }{
		{"deno task -qcother.json ", "deno task -q -c other.json "},
		{"deno task -qc other.json ", "deno task -q -c other.json "},
		{"deno task -q -cother.json ", "deno task -q -c other.json "},
		{"deno task -qrc=other.json ", "deno task -q -r -c other.json "},
		{"deno task -rcother.json ", "deno task -r -c other.json "},
		{"deno task -qc ", "deno task -q -c "},
	} {
		t.Run(tc.line, func(t *testing.T) {
			got, want := complete(tc.line), complete(tc.canonical)
			if !slices.Equal(got, want) {
				t.Fatalf("grouped flags must match %q; got %v, want %v", tc.canonical, got, want)
			}
			if strings.Contains(tc.canonical, "-q ") && (slices.Contains(got, "-q") || slices.Contains(got, "--quiet")) {
				t.Fatalf("already-used quiet option offered: %v", got)
			}
			if tc.line == "deno task -qc " && (slices.Contains(got, "default-deno") || slices.Contains(got, "external-deno")) {
				t.Fatalf("task suggestions while config path is missing: %v", got)
			}
		})
	}
}
