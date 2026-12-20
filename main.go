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
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/meimingqi222/wazgo/internal/complete"
	"github.com/meimingqi222/wazgo/internal/history"
	"github.com/meimingqi222/wazgo/internal/llm"
	"github.com/meimingqi222/wazgo/internal/predict"
	"github.com/meimingqi222/wazgo/internal/shellutil"
)

//go:embed shell/wazgo.zsh
var zshInit string

//go:embed shell/wazgo.bash
var bashInit string

//go:embed shell/wazgo.fish
var fishInit string

//go:embed shell/wazgo.ps1
var powershellInit string

//go:embed shell/wazgo.nu
var nushellInit string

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
	case "describe":
		err = cmdDescribe(args)
	case "doctor":
		err = cmdDoctor()
	case "specs":
		err = cmdSpecs(args)
	case "aliases":
		err = cmdAliases(args)
	case "import":
		err = cmdImport(args)
	case "ignore":
		err = cmdIgnore(args)
	case "stats":
		err = cmdStats()
	case "llm":
		err = cmdLLM(args)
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
  wazgo init <zsh|bash|fish|powershell|nushell> [--extract-dir D]
  wazgo session-id                        print a new session id
  wazgo record --cwd D --session S --exit-code N -- <command>
  wazgo predict --cwd D --session S [--prefix P] [--shell S] [--fast]
  wazgo complete --cwd D [--format simple|tsv] [--shell S] -- <line>
  wazgo describe [--shell S] -- <line>    explain command/option/arg under cursor
  wazgo doctor                            check installation and shell health
  wazgo specs <validate [path] | list>    validate or list completion specs
  wazgo aliases <list | sync [--shell S]> manage or import shell aliases
  wazgo ignore [--list | --remove] [<command>]
  wazgo import [--shell zsh|bash|fish|powershell] [--file path]
  wazgo stats
  wazgo llm <set PROVIDER [--model M] [--base-url U] | show | test | off>`)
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
	cmdNames := initCommandNames()
	switch args[0] {
	case "zsh":
		fmt.Print(strings.Replace(zshInit, "__WAZGO_SPEC_COMMANDS__", strings.Join(cmdNames, "\n"), 1))
	case "bash":
		fmt.Print(strings.Replace(bashInit, "__WAZGO_SPEC_COMMANDS__", strings.Join(cmdNames, "\n"), 1))
	case "fish":
		fmt.Print(strings.Replace(fishInit, "__WAZGO_SPEC_COMMANDS__", strings.Join(cmdNames, " "), 1))
	case "nushell", "nu":
		fmt.Print(nushellInit)
	case "powershell", "pwsh", "ps1":
		init := strings.Replace(powershellInit, "__WAZGO_SPEC_COMMANDS__", powershellSpecCommandList(cmdNames), 1)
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

func initCommandNames() []string {
	specNames := complete.GlobalRegistry().SpecNames()
	aliasNames := complete.UserAliasNames()
	if len(aliasNames) == 0 {
		return specNames
	}
	seen := make(map[string]bool, len(specNames)+len(aliasNames))
	merged := make([]string, 0, len(specNames)+len(aliasNames))
	for _, name := range specNames {
		if !seen[name] {
			seen[name] = true
			merged = append(merged, name)
		}
	}
	for _, name := range aliasNames {
		if !seen[name] {
			seen[name] = true
			merged = append(merged, name)
		}
	}
	sort.Strings(merged)
	return merged
}

func powershellSingleQuote(value string) string {
	return strings.ReplaceAll(value, "'", "''")
}

func powershellSpecCommandList(names []string) string {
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
	if len(rest) == 1 {
		command = rest[0]
	}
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
	if os.Getenv("WAZGO_RECORD_SECRETS") != "1" && shellutil.IsSensitiveCommand(command) {
		return nil
	}
	trimmed := strings.TrimSpace(command)
	if trimmed == "" || isSelfInvocation(trimmed) {
		return nil // don't record self-invocations
	}
	db, err := openDB()
	if err != nil {
		return err
	}
	defer db.Close()
	return db.Insert(trimmed, *cwd, *session, *exitCode)
}

func isSelfInvocation(command string) bool {
	if strings.HasPrefix(command, "&") {
		command = strings.TrimLeft(command[1:], " \t")
	}
	end := strings.IndexAny(command, " \t\r\n;&|")
	if end >= 0 {
		command = command[:end]
	}
	command = strings.Trim(command, "'\"")
	command = filepath.Base(command)
	return strings.EqualFold(command, "wazgo") || strings.EqualFold(command, "wazgo.exe")
}

func cmdPredict(args []string) error {
	fs := flag.NewFlagSet("predict", flag.ContinueOnError)
	cwd := fs.String("cwd", "", "working directory")
	session := fs.String("session", "", "session id")
	prefix := fs.String("prefix", "", "typed prefix")
	shell := fs.String("shell", "", "shell syntax mode")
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
	var compOnce sync.Once
	var compEng *complete.Engine
	lazyComp := func() *complete.Engine {
		compOnce.Do(func() {
			compEng = newCompletionEngine()
		})
		return compEng
	}
	engine.ValidateCommand = func(cmd, dir, sh string) bool {
		return lazyComp().ValidateCommand(cmd, dir, sh)
	}
	if *prefix != "" {
		engine.CompletionFallback = func(pfx, dir, sh string) string {
			return lazyComp().FirstLineSuggestion(pfx, dir, sh)
		}
	}
	p := engine.PredictForShell(*session, *cwd, *prefix, *shell)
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
	provider := llm.Load()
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
	if err != nil || out == "" || out == prefix || db.IsIgnored(out) {
		return nil
	}
	if prefix != "" && !strings.HasPrefix(out, prefix) {
		return nil
	}
	if !predict.IsPlausibleCommandInCwd(out, func(name string) bool {
		return complete.GlobalRegistry().Lookup(name) != nil
	}, cwd) {
		return nil
	}
	return &predict.Prediction{Command: out, Confidence: 0.1, Tier: predict.TierLLM}
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

const pathCacheTTL = 60 * time.Second

func newCompletionEngine() *complete.Engine {
	engine := complete.NewEngine(complete.GlobalRegistry())
	var mu sync.Mutex
	var extraCommands []string
	var expiresAt time.Time
	engine.ExtraCommandProvider = func() []string {
		mu.Lock()
		defer mu.Unlock()
		if time.Now().After(expiresAt) {
			extraCommands = pathExecutables()
			expiresAt = time.Now().Add(pathCacheTTL)
		}
		return extraCommands
	}
	return engine
}

type completionServerRequest struct {
	Line string
	Cwd  string
}

// cmdCompleteServer is a line-oriented persistent completion & local-prediction
// protocol used by the PowerShell predictor and Tab completer. Base64 frames
// avoid stdin/stdout quoting and let arbitrary command text pass through
// unchanged:
//   - Completion request: base64(cwd) + TAB + base64(line)
//     Response: base64(value\ttype\tdescription\n...)
//   - Fast local prediction request: predict + TAB + base64(cwd) + TAB + base64(session) + TAB + base64(prefix)
//     Response: base64(command\ttier\n) or empty line when no prediction matches
func cmdCompleteServer(args []string) error {
	// zsh asks for a dedicated process group so it can terminate generator
	// children together with a hung server instead of only the server itself.
	if os.Getenv("WAZGO_SERVER_PROCESS_GROUP") == "1" {
		adoptProcessGroup()
	}
	fs := flag.NewFlagSet("complete-server", flag.ContinueOnError)
	shell := fs.String("shell", "powershell", "shell syntax mode")
	if err := fs.Parse(args); err != nil {
		return err
	}
	var db *history.DB
	defer func() {
		if db != nil {
			db.Close()
		}
	}()
	compEngine := newCompletionEngine()
	isPS := shellutil.IsPowerShell(*shell)
	getPredictor := func() *predict.Engine {
		if db == nil {
			opened, err := openDB()
			if err != nil {
				return nil
			}
			db = opened
		}
		pe := predict.NewEngine(db)
		pe.ValidateCommand = compEngine.ValidateCommand
		if !isPS {
			pe.CompletionFallback = compEngine.FirstLineSuggestion
		}
		return pe
	}
	return runCompleteServer(os.Stdin, os.Stdout, compEngine, getPredictor, *shell)
}

func cmdIgnore(args []string) error {
	fs := flag.NewFlagSet("ignore", flag.ContinueOnError)
	list := fs.Bool("list", false, "list ignored suggestions")
	remove := fs.Bool("remove", false, "remove command from ignored suggestions")
	if err := fs.Parse(args); err != nil {
		return err
	}
	db, err := openDB()
	if err != nil {
		return err
	}
	defer db.Close()

	if *list {
		for _, c := range db.ListIgnored() {
			fmt.Println(c)
		}
		return nil
	}
	rest := fs.Args()
	if len(rest) > 0 && rest[0] == "--" {
		rest = rest[1:]
	}
	cmd := strings.TrimSpace(strings.Join(rest, " "))
	if cmd == "" {
		return fmt.Errorf("ignore requires a command (or --list)")
	}
	if *remove {
		return db.UnignoreCommand(cmd)
	}
	return db.IgnoreCommand(cmd)
}

func sanitizeTSVField(s string) string {
	s = strings.ReplaceAll(s, "\t", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	return s
}

const (
	plainUnitSep   = "\x1f"
	plainRecordSep = "\x1e"
)

func sanitizePlainField(s string) string {
	r := strings.NewReplacer(
		"\t", " ",
		"\r", " ",
		"\n", " ",
		plainUnitSep, " ",
		plainRecordSep, " ",
	)
	return r.Replace(s)
}

func runCompleteServer(in io.Reader, out io.Writer, engine *complete.Engine, getPredictor func() *predict.Engine, shell string) error {
	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 64*1024), 2*1024*1024)
	writer := bufio.NewWriter(out)
	var predEngine *predict.Engine
	for scanner.Scan() {
		rawLine := scanner.Text()

		// Zero-fork plain protocol for pure-shell clients (zsh/bash/fish):
		//   - predict-plain\x1f<cwd>\x1f<session>\x1f<prefix>
		//     Response: <command>\x1f<tier>\n (or empty line)
		//   - complete-plain\x1f<cwd>\x1f<line>
		//     Response: <val>\x1f<type>\x1f<desc>\x1e...\n (or empty line)
		if strings.HasPrefix(rawLine, "predict-plain"+plainUnitSep) {
			parts := strings.SplitN(rawLine, plainUnitSep, 4)
			var resp string
			if len(parts) == 4 && getPredictor != nil {
				cwd, session, prefix := parts[1], parts[2], parts[3]
				if cwd == "" {
					cwd, _ = os.Getwd()
				}
				if predEngine == nil {
					predEngine = getPredictor()
				}
				if predEngine != nil {
					if p := predEngine.PredictForShell(session, cwd, prefix, shell); p != nil && p.Command != "" {
						resp = sanitizePlainField(p.Command) + plainUnitSep + sanitizePlainField(string(p.Tier))
					}
				}
			}
			if _, err := writer.WriteString(resp + "\n"); err != nil {
				return err
			}
			if err := writer.Flush(); err != nil {
				return err
			}
			continue
		}
		if strings.HasPrefix(rawLine, "complete-plain"+plainUnitSep) {
			parts := strings.SplitN(rawLine, plainUnitSep, 3)
			var body strings.Builder
			if len(parts) == 3 {
				cwd, line := parts[1], parts[2]
				if cwd == "" {
					cwd, _ = os.Getwd()
				}
				for i, r := range engine.Complete(complete.Request{Line: line, Cwd: cwd, Shell: shell}) {
					if i > 0 {
						body.WriteString(plainRecordSep)
					}
					body.WriteString(sanitizePlainField(r.Value))
					body.WriteString(plainUnitSep)
					body.WriteString(sanitizePlainField(string(r.Type)))
					body.WriteString(plainUnitSep)
					body.WriteString(sanitizePlainField(r.Description))
				}
			}
			if _, err := writer.WriteString(body.String() + "\n"); err != nil {
				return err
			}
			if err := writer.Flush(); err != nil {
				return err
			}
			continue
		}

		var body strings.Builder

		if strings.HasPrefix(rawLine, "predict\t") {
			parts := strings.SplitN(rawLine, "\t", 4)
			if len(parts) == 4 && getPredictor != nil {
				var cwd, session, prefix string
				if b, err := base64.StdEncoding.DecodeString(parts[1]); err == nil {
					cwd = string(b)
				}
				if b, err := base64.StdEncoding.DecodeString(parts[2]); err == nil {
					session = string(b)
				}
				if b, err := base64.StdEncoding.DecodeString(parts[3]); err == nil {
					prefix = string(b)
				}
				if cwd == "" {
					cwd, _ = os.Getwd()
				}
				if predEngine == nil {
					predEngine = getPredictor()
				}
				if predEngine != nil {
					if p := predEngine.PredictForShell(session, cwd, prefix, shell); p != nil && p.Command != "" {
						fmt.Fprintf(&body, "%s\t%s\n", sanitizeTSVField(p.Command), sanitizeTSVField(string(p.Tier)))
					}
				}
			}
		} else {
			parts := strings.SplitN(rawLine, "\t", 2)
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

			for _, r := range engine.Complete(complete.Request{Line: req.Line, Cwd: req.Cwd, Shell: shell}) {
				fmt.Fprintf(&body, "%s\t%s\t%s\n", sanitizeTSVField(r.Value), r.Type, sanitizeTSVField(r.Description))
			}
		}

		encoded := ""
		if body.Len() > 0 {
			encoded = base64.StdEncoding.EncodeToString([]byte(body.String()))
		}
		if _, err := writer.WriteString(encoded + "\n"); err != nil {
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
			// One record per line: a newline in a multi-line spec description
			// would otherwise become a bogus candidate in bash/fish/nushell.
			fmt.Printf("%s\t%s\t%s\n", sanitizeTSVField(r.Value), r.Type, sanitizeTSVField(r.Description))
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

// pathExecutables scans PATH for executable names (bounded to keep latency low).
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
	shell := fs.String("shell", "zsh", "shell history format (zsh, bash, fish, powershell)")
	filePath := fs.String("file", "", "explicit history file path")
	if err := fs.Parse(args); err != nil {
		return err
	}
	path := *filePath
	if path == "" {
		var err error
		path, err = history.DefaultShellHistoryPath(*shell)
		if err != nil {
			return err
		}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	cwd, _ := os.Getwd()
	entries, err := history.ParseShellHistory(*shell, data, cwd, time.Now().Unix()-86400)
	if err != nil {
		return err
	}
	db, err := openDB()
	if err != nil {
		return err
	}
	defer db.Close()
	count, err := db.InsertBatch(entries)
	if err != nil {
		return err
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
	if p := llm.Load(); p != nil {
		fmt.Printf("llm:      %s (%s)\n", p.Model, p.BaseURL)
	} else {
		fmt.Println("llm:      off or not configured (see `wazgo llm show`)")
	}
	return nil
}
