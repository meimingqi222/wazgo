// wazgo — Warp-style command prediction and spec-driven completion for any terminal.
package main

import (
	"bufio"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/meimingqi222/wazgo/internal/complete"
	"github.com/meimingqi222/wazgo/internal/history"
	"github.com/meimingqi222/wazgo/internal/llm"
	"github.com/meimingqi222/wazgo/internal/predict"
)

//go:embed shell/wazgo.zsh
var zshInit string

//go:embed shell/wazgo.bash
var bashInit string

//go:embed shell/wazgo.fish
var fishInit string

//go:embed shell/wazgo.ps1
var powershellInit string

//go:embed shell/wazgo-predictor.cs
var powershellPredictorSource string

//go:embed shell/wazgo-popup.ps1
var powershellPopupSource string

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(1)
	}
	cmd := os.Args[1]
	args := os.Args[2:]
	var err error
	switch cmd {
	case "init":
		err = cmdInit(args)
	case "session-id":
		fmt.Printf("%d-%d\n", os.Getpid(), time.Now().Unix())
	case "record":
		err = cmdRecord(args)
	case "predict":
		err = cmdPredict(args)
	case "complete":
		err = cmdComplete(args)
	case "complete-server":
		err = cmdCompleteServer(args)
	case "import":
		err = cmdImport(args)
	case "stats":
		err = cmdStats()
	case "help", "--help", "-h":
		usage()
	default:
		fmt.Fprintf(os.Stderr, "unknown command: %s\n", cmd)
		usage()
		os.Exit(1)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "wazgo: %v\n", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Println(`wazgo — Warp-style prediction and completion for any terminal

Usage:
  wazgo init <zsh|bash|fish|powershell> [--extract-dir D]   print shell integration script
  wazgo session-id                        print a new session id
  wazgo record --cwd D --session S --exit-code N -- <command>
  wazgo predict --cwd D --session S [--prefix P] [--fast]
  wazgo complete --cwd D [--format simple|tsv] [--shell S] -- <line>
  wazgo import [--shell zsh|bash]
  wazgo stats`)
}

func cmdInit(args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("init requires a shell name")
	}
	extractDir := ""
	for i := 1; i < len(args); i++ {
		if args[i] == "--extract-dir" && i+1 < len(args) {
			extractDir = args[i+1]
			i++
		}
	}
	switch args[0] {
	case "zsh":
		fmt.Print(strings.Replace(zshInit, "__WAZGO_SPEC_COMMANDS__", strings.Join(complete.GlobalRegistry().SpecNames(), "\n"), 1))
	case "bash":
		fmt.Print(strings.Replace(bashInit, "__WAZGO_SPEC_COMMANDS__", strings.Join(complete.GlobalRegistry().SpecNames(), "\n"), 1))
	case "fish":
		fmt.Print(strings.Replace(fishInit, "__WAZGO_SPEC_COMMANDS__", strings.Join(complete.GlobalRegistry().SpecNames(), " "), 1))
	case "powershell", "pwsh", "ps1":
		init := strings.Replace(powershellInit, "__WAZGO_SPEC_COMMANDS__", powershellSpecCommandList(), 1)
		popupLoader := "[System.Text.Encoding]::UTF8.GetString([System.Convert]::FromBase64String('" + base64.StdEncoding.EncodeToString([]byte(powershellPopupSource)) + "'))"
		predictorBytesLoader := "[System.Convert]::FromBase64String('" + base64.StdEncoding.EncodeToString([]byte(powershellPredictorSource)) + "')"
		if extractDir != "" {
			if err := os.MkdirAll(extractDir, 0o755); err != nil {
				return err
			}
			popupPath := filepath.Join(extractDir, "wazgo-popup.ps1")
			predictorPath := filepath.Join(extractDir, "wazgo-predictor.cs")
			if err := os.WriteFile(popupPath, []byte(powershellPopupSource), 0o644); err != nil {
				return err
			}
			if err := os.WriteFile(predictorPath, []byte(powershellPredictorSource), 0o644); err != nil {
				return err
			}
			popupLoader = "[System.IO.File]::ReadAllText('" + powershellSingleQuote(popupPath) + "', [System.Text.Encoding]::UTF8)"
			predictorBytesLoader = "[System.IO.File]::ReadAllBytes('" + powershellSingleQuote(predictorPath) + "')"
		}
		init = strings.Replace(init, "__WAZGO_POPUP_SOURCE_LOADER__", popupLoader, 1)
		init = strings.Replace(init, "__WAZGO_PREDICTOR_BYTES_LOADER__", predictorBytesLoader, 1)
		predictorHash := fmt.Sprintf("%X", sha256.Sum256([]byte(powershellPredictorSource)))[:16]
		init = strings.Replace(init, "__WAZGO_PREDICTOR_HASH__", predictorHash, 1)
		fmt.Print(init)
	default:
		return fmt.Errorf("unsupported shell: %s", args[0])
	}
	return nil
}

func powershellSingleQuote(value string) string {
	return strings.ReplaceAll(value, "'", "''")
}

func powershellSpecCommandList() string {
	names := complete.GlobalRegistry().SpecNames()
	quoted := make([]string, 0, len(names))
	for _, name := range names {
		quoted = append(quoted, "'"+strings.ReplaceAll(name, "'", "''")+"'")
	}
	return strings.Join(quoted, ",")
}

func openDB() (*history.DB, error) {
	return history.Open(history.DefaultPath())
}

func cmdRecord(args []string) error {
	fs := flag.NewFlagSet("record", flag.ContinueOnError)
	cwd := fs.String("cwd", "", "working directory")
	session := fs.String("session", "", "session id")
	exitCode := fs.Int("exit-code", 0, "exit code")
	if err := fs.Parse(args); err != nil {
		return err
	}
	rest := fs.Args()
	if len(rest) > 0 && rest[0] == "--" {
		rest = rest[1:]
	}
	command := strings.Join(rest, " ")
	if command == "" {
		if st, err := os.Stdin.Stat(); err == nil && st.Mode()&os.ModeCharDevice == 0 {
			data, err := io.ReadAll(io.LimitReader(os.Stdin, 1<<20))
			if err != nil {
				return err
			}
			command = strings.TrimRight(string(data), "\r\n")
		}
	}
	if command == "" {
		return nil
	}
	if strings.HasPrefix(command, "wazgo") {
		return nil // don't record self-invocations
	}
	db, err := openDB()
	if err != nil {
		return err
	}
	defer db.Close()
	return db.Insert(command, *cwd, *session, *exitCode)
}

func cmdPredict(args []string) error {
	fs := flag.NewFlagSet("predict", flag.ContinueOnError)
	cwd := fs.String("cwd", "", "working directory")
	session := fs.String("session", "", "session id")
	prefix := fs.String("prefix", "", "typed prefix")
	fast := fs.Bool("fast", false, "skip LLM tier")
	showTier := fs.Bool("tier", false, "print tier after a tab")
	if err := fs.Parse(args); err != nil {
		return err
	}
	db, err := openDB()
	if err != nil {
		return err
	}
	defer db.Close()

	engine := predict.NewEngine(db)
	p := engine.Predict(*session, *cwd, *prefix)
	if p == nil && !*fast {
		p = predictLLM(db, *session, *cwd, *prefix)
	}
	if p == nil {
		return nil
	}
	if *showTier {
		fmt.Printf("%s\t%s\n", p.Command, p.Tier)
	} else {
		fmt.Println(p.Command)
	}
	return nil
}

func predictLLM(db *history.DB, session, cwd, prefix string) *predict.Prediction {
	provider := llm.ConfigFromEnv()
	if provider == nil {
		return nil
	}
	recent := db.SessionCommands(session, 10)
	for _, c := range db.RecentByCwd(cwd, "", 10) {
		if !contains(recent, c) {
			recent = append(recent, c)
		}
	}
	if len(recent) > 15 {
		recent = recent[len(recent)-15:]
	}
	prompt := llm.BuildPrompt(recent, cwd, prefix)
	out, err := provider.Complete(prompt)
	if err != nil || out == "" || out == prefix {
		return nil
	}
	if prefix != "" && !strings.HasPrefix(out, prefix) {
		return nil
	}
	if !isPlausibleCommand(out) {
		return nil
	}
	return &predict.Prediction{Command: out, Confidence: 0.1, Tier: predict.TierLLM}
}

// isPlausibleCommand mirrors Warp's validation step: the LLM tier is dropped
// unless the first token is a shell builtin, an executable on PATH, a known
// completion spec, or an environment assignment prefix.
func isPlausibleCommand(command string) bool {
	fields := strings.Fields(command)
	if len(fields) == 0 {
		return false
	}
	first := fields[0]
	if strings.Contains(first, "=") && !strings.HasPrefix(first, "=") {
		return true // VAR=value prefix
	}
	switch first {
	case "cd", "echo", "export", "alias", "unalias", "source", ".", "set", "unset",
		"exit", "eval", "exec", "pwd", "pushd", "popd", "dirs", "jobs", "fg", "bg",
		"wait", "kill", "trap", "umask", "type", "which", "hash", "test", "[",
		"true", "false", "return", "break", "continue", "shift", "readonly", "local",
		"declare", "typeset", "let", "printf", "read", "builtin", "command", "time",
		"sudo", "xargs", "env", "nohup":
		return true
	}
	if strings.Contains(first, "/") {
		if st, err := os.Stat(first); err == nil && !st.IsDir() {
			return true
		}
	}
	if _, err := exec.LookPath(first); err == nil {
		return true
	}
	for _, name := range complete.GlobalRegistry().SpecNames() {
		if name == first {
			return true
		}
	}
	return false
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func newCompletionEngine() *complete.Engine {
	engine := complete.NewEngine(complete.GlobalRegistry())
	var extraCommands []string
	var scanPATHOnce sync.Once
	engine.ExtraCommandProvider = func() []string {
		scanPATHOnce.Do(func() { extraCommands = pathExecutables() })
		return extraCommands
	}
	return engine
}

type completionServerRequest struct {
	Line string
	Cwd  string
}

// cmdCompleteServer is a line-oriented persistent completion protocol used by
// the PowerShell predictor. Base64 frames avoid stdin/stdout quoting and let
// arbitrary command text pass through unchanged. One request line is
// base64(cwd)+TAB+base64(line); one response line is base64(TSV rows).
func cmdCompleteServer(args []string) error {
	fs := flag.NewFlagSet("complete-server", flag.ContinueOnError)
	shell := fs.String("shell", "powershell", "shell syntax mode")
	if err := fs.Parse(args); err != nil {
		return err
	}

	engine := newCompletionEngine()
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 64*1024), 2*1024*1024)
	writer := bufio.NewWriter(os.Stdout)
	for scanner.Scan() {
		parts := strings.SplitN(scanner.Text(), "\t", 2)
		var req completionServerRequest
		if len(parts) == 2 {
			if cwd, err := base64.StdEncoding.DecodeString(parts[0]); err == nil {
				req.Cwd = string(cwd)
			}
			if line, err := base64.StdEncoding.DecodeString(parts[1]); err == nil {
				req.Line = string(line)
			}
		}
		if req.Cwd == "" {
			req.Cwd, _ = os.Getwd()
		}

		var body strings.Builder
		for _, r := range engine.Complete(complete.Request{Line: req.Line, Cwd: req.Cwd, Shell: *shell}) {
			desc := strings.ReplaceAll(r.Description, "\t", " ")
			desc = strings.ReplaceAll(desc, "\r", " ")
			desc = strings.ReplaceAll(desc, "\n", " ")
			value := strings.ReplaceAll(r.Value, "\t", " ")
			value = strings.ReplaceAll(value, "\r", " ")
			value = strings.ReplaceAll(value, "\n", " ")
			fmt.Fprintf(&body, "%s\t%s\t%s\n", value, r.Type, desc)
		}
		if _, err := writer.WriteString(base64.StdEncoding.EncodeToString([]byte(body.String())) + "\n"); err != nil {
			return err
		}
		if err := writer.Flush(); err != nil {
			return err
		}
	}
	return scanner.Err()
}

func cmdComplete(args []string) error {
	fs := flag.NewFlagSet("complete", flag.ContinueOnError)
	cwd := fs.String("cwd", "", "working directory")
	format := fs.String("format", "tsv", "output format")
	shell := fs.String("shell", "", "shell syntax mode")
	if err := fs.Parse(args); err != nil {
		return err
	}
	rest := fs.Args()
	if len(rest) > 0 && rest[0] == "--" {
		rest = rest[1:]
	}
	line := strings.Join(rest, " ")
	// Preserve a trailing-space signal: flag parsing strips nothing, but shell
	// callers pass the raw line as one argument in practice. If multiple args
	// were used, joining with spaces loses the exact trailing whitespace, so
	// callers should prefer a single quoted argument.
	if len(rest) == 1 {
		line = rest[0]
	}
	dir := *cwd
	if dir == "" {
		dir, _ = os.Getwd()
	}

	engine := newCompletionEngine()
	results := engine.Complete(complete.Request{Line: line, Cwd: dir, Shell: *shell})
	for _, r := range results {
		if *format == "simple" {
			fmt.Println(r.Value)
		} else {
			fmt.Printf("%s\t%s\t%s\n", r.Value, r.Type, strings.ReplaceAll(r.Description, "\t", " "))
		}
	}
	return nil
}

func windowsExecutableExtension(name string) string {
	exts := os.Getenv("PATHEXT")
	if exts == "" {
		exts = ".COM;.EXE;.BAT;.CMD"
	}
	ext := strings.ToUpper(filepath.Ext(name))
	for _, candidate := range strings.Split(exts, ";") {
		if ext != "" && ext == strings.ToUpper(candidate) {
			return ext
		}
	}
	return ""
}

func executableCompletionName(name string) string {
	if runtime.GOOS == "windows" && windowsExecutableExtension(name) != "" {
		return strings.TrimSuffix(name, filepath.Ext(name))
	}
	return name
}

func isExecutableFile(name string, info os.FileInfo) bool {
	if info.IsDir() {
		return false
	}
	if runtime.GOOS != "windows" {
		return info.Mode()&0o111 != 0
	}
	return windowsExecutableExtension(name) != ""
}

// pathExecutables scans PATH for executable names (cached per process run —
// wazgo is short-lived so this is per-invocation, bounded to keep latency low).
func pathExecutables() []string {
	if os.Getenv("WAZGO_PATH_SCAN") == "0" {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if len(out) > 4000 {
				return out
			}
			fileName := e.Name()
			if strings.HasPrefix(fileName, ".") {
				continue
			}
			info, err := e.Info()
			if err != nil || !isExecutableFile(fileName, info) {
				continue
			}
			name := executableCompletionName(fileName)
			key := name
			if runtime.GOOS == "windows" {
				key = strings.ToLower(name)
			}
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, name)
		}
	}
	return out
}

func cmdImport(args []string) error {
	fs := flag.NewFlagSet("import", flag.ContinueOnError)
	shell := fs.String("shell", "zsh", "shell history format")
	if err := fs.Parse(args); err != nil {
		return err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	var path string
	switch *shell {
	case "zsh":
		path = home + "/.zsh_history"
	case "bash":
		path = home + "/.bash_history"
	default:
		return fmt.Errorf("unsupported shell: %s", *shell)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	db, err := openDB()
	if err != nil {
		return err
	}
	defer db.Close()
	cwd, _ := os.Getwd()
	count := 0
	ts := time.Now().Unix() - 86400
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		// zsh extended format: ": 1699999999:0;command"
		if strings.HasPrefix(line, ": ") {
			if idx := strings.IndexByte(line, ';'); idx >= 0 {
				line = line[idx+1:]
			}
		}
		if line == "" || strings.HasPrefix(line, "wazgo") {
			continue
		}
		if db.InsertAt(line, cwd, "imported", 0, ts) == nil {
			count++
			ts++
		}
	}
	fmt.Printf("imported %d commands\n", count)
	return nil
}

func cmdStats() error {
	db, err := openDB()
	if err != nil {
		return err
	}
	defer db.Close()
	fmt.Printf("commands: %d\n", db.Count())
	fmt.Printf("specs:    %d\n", len(complete.GlobalRegistry().SpecNames()))
	if llm.ConfigFromEnv() != nil {
		fmt.Println("llm:      configured")
	} else {
		fmt.Println("llm:      not configured (set OPENAI_API_KEY, ANTHROPIC_API_KEY, GEMINI_API_KEY, or WAZGO_OLLAMA=1)")
	}
	return nil
}
