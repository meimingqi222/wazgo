package complete

import (
	"os"
	"path/filepath"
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
		{`deno task --config "other project/custom.jsonc" `, "external-deno", "default-deno"},
		{`deno task -c="other project/custom.jsonc" `, "external-deno", "default-deno"},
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
