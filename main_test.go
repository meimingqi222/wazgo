package main

import (
	"bytes"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/meimingqi222/wazgo/internal/complete"
	"github.com/meimingqi222/wazgo/internal/history"
	"github.com/meimingqi222/wazgo/internal/predict"
)

func captureStdout(t *testing.T, fn func() error) string {
	t.Helper()
	orig := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	defer func() { os.Stdout = orig }()

	type readResult struct {
		data []byte
		err  error
	}
	ch := make(chan readResult, 1)
	go func() {
		data, readErr := io.ReadAll(r)
		ch <- readResult{data: data, err: readErr}
	}()

	runErr := fn()
	w.Close()
	res := <-ch
	r.Close()
	if runErr != nil {
		t.Fatalf("command failed: %v", runErr)
	}
	if res.err != nil {
		t.Fatalf("read stdout failed: %v", res.err)
	}
	return string(res.data)
}

func TestCmdInitAllShells(t *testing.T) {
	shells := []struct {
		name      string
		mustMatch string
	}{
		{"zsh", "wazgo predict --cwd \"$PWD\" --session \"$WAZGO_SESSION_ID\" --shell zsh"},
		{"bash", "wazgo predict --cwd \"$PWD\" --session \"$WAZGO_SESSION_ID\" --shell bash"},
		{"fish", "wazgo complete --cwd \"$PWD\" --shell fish"},
		{"powershell", "wazgo predict --cwd $cwd --session $env:WAZGO_SESSION_ID --shell powershell"},
	}

	for _, tc := range shells {
		t.Run(tc.name, func(t *testing.T) {
			out := captureStdout(t, func() error {
				return cmdInit([]string{tc.name})
			})
			if strings.Contains(out, "__WAZGO_SPEC_COMMANDS__") {
				t.Fatalf("unreplaced __WAZGO_SPEC_COMMANDS__ placeholder in %s init", tc.name)
			}
			if !strings.Contains(out, tc.mustMatch) {
				t.Fatalf("expected %q in %s init output", tc.mustMatch, tc.name)
			}
			if !strings.Contains(out, "podman") || !strings.Contains(out, "jj") {
				t.Fatalf("expected newly added specs (podman, jj) in %s init output", tc.name)
			}
		})
	}
}

func TestCmdInitZshServerIntegrationGuards(t *testing.T) {
	out := captureStdout(t, func() error {
		return cmdInit([]string{"zsh"})
	})
	for _, want := range []string{
		"command mkfifo \"$dir/in\" \"$dir/out\"",
		"_wazgo_disown_pid \"$server_pid\"",
		"timeout=1.0",
		"${(@ps:$_WAZGO_RS:)_WAZGO_SRV_REPLY}",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("expected zsh server guard %q in init output", want)
		}
	}
	if strings.Contains(out, "coproc command wazgo complete-server") {
		t.Fatal("zsh server must not occupy zsh's single coproc slot")
	}
	if strings.Contains(out, "\n_wazgo_server_start 2>/dev/null || true\n") {
		t.Fatal("zsh server must start lazily so it inherits startup exports from later shell files")
	}
}

func TestCmdInitPowerShellExtractDir(t *testing.T) {
	dir := t.TempDir()
	out := captureStdout(t, func() error {
		return cmdInit([]string{"powershell", "--extract-dir", dir})
	})
	if strings.Contains(out, "__WAZGO_POPUP_SOURCE_LOADER__") || strings.Contains(out, "__WAZGO_PREDICTOR_BYTES_LOADER__") {
		t.Fatal("unreplaced powershell loader placeholders")
	}
	for _, name := range []string{"wazgo-popup.ps1", "wazgo-predictor.cs"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatalf("expected extracted file %s: %v", name, err)
		}
	}
}

func TestRunCompleteServerRoundTrip(t *testing.T) {
	cwd := t.TempDir()
	dbPath := filepath.Join(cwd, "history.db")
	db, err := history.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Insert("mkdir my-app", cwd, "sess1", 0); err != nil {
		t.Fatal(err)
	}

	completeReq := base64.StdEncoding.EncodeToString([]byte(cwd)) + "\t" +
		base64.StdEncoding.EncodeToString([]byte("git che")) + "\n"
	predictReq := "predict\t" +
		base64.StdEncoding.EncodeToString([]byte(cwd)) + "\t" +
		base64.StdEncoding.EncodeToString([]byte("sess1")) + "\t" +
		base64.StdEncoding.EncodeToString([]byte("cd")) + "\n"

	var out bytes.Buffer
	err = runCompleteServer(
		strings.NewReader(completeReq+predictReq),
		&out,
		complete.NewEngine(complete.GlobalRegistry()),
		func() *predict.Engine { return predict.NewEngine(db) },
		"powershell",
	)
	if err != nil {
		t.Fatalf("runCompleteServer: %v", err)
	}

	lines := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 server responses, got %d: %q", len(lines), out.String())
	}

	compDecoded, err := base64.StdEncoding.DecodeString(lines[0])
	if err != nil {
		t.Fatalf("decode complete response: %v", err)
	}
	if !strings.Contains(string(compDecoded), "checkout\tsubcommand\t") {
		t.Fatalf("expected checkout subcommand in server response, got:\n%s", string(compDecoded))
	}

	predDecoded, err := base64.StdEncoding.DecodeString(lines[1])
	if err != nil {
		t.Fatalf("decode predict response: %v", err)
	}
	if got := strings.TrimSpace(string(predDecoded)); got != "cd my-app\tworkflow" {
		t.Fatalf("expected workflow prediction 'cd my-app\\tworkflow', got %q", got)
	}
}

func TestCmdRecordSkipsSensitiveAndSelfCommands(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "history.db")
	t.Setenv("WAZGO_DB", dbPath)
	t.Setenv("WAZGO_RECORD_SECRETS", "")

	for _, cmd := range []string{
		" secret-cmd",
		"OPENAI_API_KEY=sk-1234567890 go test ./...",
		"curl -H --token=secret123 https://example.com",
		"wazgo stats",
	} {
		if err := cmdRecord([]string{"--cwd", "/repo", "--session", "s1", "--exit-code", "0", "--", cmd}); err != nil {
			t.Fatalf("cmdRecord(%q): %v", cmd, err)
		}
	}
	if err := cmdRecord([]string{"--cwd", "/repo", "--session", "s1", "--exit-code", "0", "--", "git status"}); err != nil {
		t.Fatalf("cmdRecord(git status): %v", err)
	}

	db, err := history.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if got := db.Count(); got != 1 {
		t.Fatalf("expected exactly 1 recorded command, got %d", got)
	}
}

func TestCmdImportFishBatch(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "history.db")
	t.Setenv("WAZGO_DB", dbPath)

	fishHist := filepath.Join(dir, "fish_history")
	content := "- cmd: git status\n  when: 1700000100\n- cmd: OPENAI_API_KEY=sk-abc go test\n  when: 1700000200\n- cmd: pytest -v\n  when: 1700000300\n"
	if err := os.WriteFile(fishHist, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	out := captureStdout(t, func() error {
		return cmdImport([]string{"--shell", "fish", "--file", fishHist})
	})
	if !strings.Contains(out, "imported 2 commands") {
		t.Fatalf("unexpected import output: %q", out)
	}
}

func TestCmdIgnoreLifecycle(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "history.db")
	t.Setenv("WAZGO_DB", dbPath)

	if err := cmdIgnore([]string{"rm -rf /tmp/oops"}); err != nil {
		t.Fatalf("cmdIgnore add: %v", err)
	}
	out := captureStdout(t, func() error {
		return cmdIgnore([]string{"--list"})
	})
	if strings.TrimSpace(out) != "rm -rf /tmp/oops" {
		t.Fatalf("cmdIgnore --list = %q", out)
	}
	if err := cmdIgnore([]string{"--remove", "rm -rf /tmp/oops"}); err != nil {
		t.Fatalf("cmdIgnore remove: %v", err)
	}
	out = captureStdout(t, func() error {
		return cmdIgnore([]string{"--list"})
	})
	if strings.TrimSpace(out) != "" {
		t.Fatalf("expected empty list after remove, got %q", out)
	}
}

func TestCmdPredictValidatesStalePathsAndFallsBackToCompleter(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "history.db")
	t.Setenv("WAZGO_DB", dbPath)

	aliveDir := filepath.Join(dir, "alive")
	if err := os.Mkdir(aliveDir, 0o755); err != nil {
		t.Fatal(err)
	}

	db, err := history.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	_ = db.InsertAt("cd alive", dir, "s1", 0, 100)
	_ = db.InsertAt("cd deleted_dir", dir, "s1", 0, 200)
	_ = db.Close()

	// Stale `cd deleted_dir` must be skipped in favor of `cd alive`.
	out := captureStdout(t, func() error {
		return cmdPredict([]string{"--cwd", dir, "--session", "s1", "--prefix", "cd ", "--shell", "zsh", "--fast", "--tier"})
	})
	if strings.TrimSpace(out) != "cd alive\tcwd_history" {
		t.Fatalf("expected valid 'cd alive\\tcwd_history', got %q", out)
	}

	// Prefix with no history falls back to completer suggestion.
	out = captureStdout(t, func() error {
		return cmdPredict([]string{"--cwd", dir, "--session", "s1", "--prefix", "git che", "--shell", "zsh", "--fast", "--tier"})
	})
	if strings.TrimSpace(out) != "git checkout\tcompleter" {
		t.Fatalf("expected 'git checkout\\tcompleter', got %q", out)
	}
}

func TestRunCompleteServerPlainProtocol(t *testing.T) {
	dir := t.TempDir()
	db, err := history.Open(filepath.Join(dir, "history.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()
	if err := db.InsertAt("mkdir demo-app", dir, "s1", 0, 100); err != nil {
		t.Fatalf("insert: %v", err)
	}

	compEngine := complete.NewEngine(complete.GlobalRegistry())
	getPredictor := func() *predict.Engine {
		pe := predict.NewEngine(db)
		pe.ValidateCommand = compEngine.ValidateCommand
		pe.CompletionFallback = compEngine.FirstLineSuggestion
		return pe
	}

	req1 := "complete-plain" + plainUnitSep + dir + plainUnitSep + "git che\n"
	req2 := "predict-plain" + plainUnitSep + dir + plainUnitSep + "s1" + plainUnitSep + "cd\n"
	req3 := "predict-plain" + plainUnitSep + dir + plainUnitSep + "s1" + plainUnitSep + "git che\n"

	var out bytes.Buffer
	if err := runCompleteServer(strings.NewReader(req1+req2+req3), &out, compEngine, getPredictor, "zsh"); err != nil {
		t.Fatalf("runCompleteServer plain: %v", err)
	}

	lines := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
	if len(lines) != 3 {
		t.Fatalf("expected 3 responses, got %d: %q", len(lines), out.String())
	}
	if !strings.Contains(lines[0], "checkout"+plainUnitSep+"subcommand"+plainUnitSep) {
		t.Fatalf("expected checkout completion in plain response, got %q", lines[0])
	}
	if lines[1] != "cd demo-app"+plainUnitSep+"workflow" {
		t.Fatalf("expected workflow prediction, got %q", lines[1])
	}
	if lines[2] != "git checkout"+plainUnitSep+"completer" {
		t.Fatalf("expected completer fallback prediction, got %q", lines[2])
	}
}

func TestInitIncludesUserAliases(t *testing.T) {
	t.Setenv("WAZGO_ALIASES", "mygitalias=git;kgp=kubectl get pod")
	for _, sh := range []string{"zsh", "bash", "fish", "powershell"} {
		out := captureStdout(t, func() error {
			return cmdInit([]string{sh})
		})
		if !strings.Contains(out, "mygitalias") || !strings.Contains(out, "kgp") {
			t.Fatalf("wazgo init %s missing configured user aliases", sh)
		}
	}
}

func TestCmdCompleteKeepsMultiLineDescriptionsOnOneRecord(t *testing.T) {
	// Several `go run` option descriptions in the embedded spec span lines.
	out := captureStdout(t, func() error {
		return cmdComplete([]string{"--cwd", t.TempDir(), "--shell", "bash", "--", "go run -"})
	})
	if !strings.Contains(out, "-msan\t") {
		t.Fatalf("expected go run options, got:\n%s", out)
	}
	for _, line := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
		if strings.Count(line, "\t") != 2 {
			t.Fatalf("record %q does not have value, type, and description fields", line)
		}
	}
}

func TestCmdLLMSetThenTestAgainstServer(t *testing.T) {
	t.Setenv("WAZGO_LLM_CONFIG", filepath.Join(t.TempDir(), "llm.json"))
	t.Setenv("WAZGO_LLM_BASE_URL", "")
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		w.Write([]byte(`{"choices":[{"message":{"content":"git commit --amend"}}]}`))
	}))
	defer srv.Close()

	// The key arrives on piped stdin, as from `echo $KEY | wazgo llm set ...`.
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	w.WriteString("sk-piped\n")
	w.Close()
	origStdin := os.Stdin
	os.Stdin = r
	defer func() { os.Stdin = origStdin }()

	captureStdout(t, func() error {
		return cmdLLM([]string{"set", "openai-compatible", "--base-url", srv.URL, "--model", "m1"})
	})
	show := captureStdout(t, func() error { return cmdLLM([]string{"show"}) })
	if !strings.Contains(show, "model:    m1") || strings.Contains(show, "sk-piped") {
		t.Fatalf("show output wrong or leaks the key:\n%s", show)
	}
	out := captureStdout(t, func() error { return cmdLLM([]string{"test"}) })
	if !strings.Contains(out, `OK in`) || !strings.Contains(out, "git commit --amend") || gotAuth != "Bearer sk-piped" {
		t.Fatalf("test output %q, auth %q", out, gotAuth)
	}

	captureStdout(t, func() error { return cmdLLM([]string{"off"}) })
	if err := cmdLLM([]string{"test"}); err == nil || !strings.Contains(err.Error(), "off") {
		t.Fatalf("after off, test should fail with an off message, got %v", err)
	}
}
