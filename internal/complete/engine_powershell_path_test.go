package complete

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPowerShellExecutablePathCompletion(t *testing.T) {
	dir := t.TempDir()
	for name, contents := range map[string]string{
		"CMakePresets.json": `{"configurePresets":[{"name":"dev-config"}],"buildPresets":[{"name":"dev-build"}]}`,
		"fallback.txt":      "",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(contents), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	eng := engine()
	for _, tc := range []struct {
		name, line, want string
	}{
		{"double-quoted build", `& "C:\Program Files\CMake\bin\cmake.exe" --build --preset `, "dev-build"},
		{"single-quoted configure", `& 'C:\Program Files\CMake\bin\cmake.EXE' --preset `, "dev-config"},
		{"invalid build", `& "C:\Program Files\CMake\bin\cmake.exe" --build=. --preset `, ""},
		{"unknown executable", `& "C:\Program Files\CMake\bin\cmake-extra.exe" --preset `, "fallback.txt"},
		{"different extension", `& "C:\Program Files\CMake\bin\cmake.cmd" --preset `, "fallback.txt"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := eng.Complete(Request{Line: tc.line, Cwd: dir, Shell: "powershell"})
			if tc.want != "" && !containsValue(got, tc.want) {
				t.Errorf("expected %q, got %v", tc.want, values(got))
			}
			for _, preset := range []string{"dev-config", "dev-build"} {
				if preset != tc.want && containsValue(got, preset) {
					t.Errorf("unexpected %q, got %v", preset, values(got))
				}
			}
		})
	}
}
