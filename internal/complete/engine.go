// Package complete implements a spec-driven shell completion engine inspired
// by Warp's completer: it parses the command line into command/flag/argument
// positions, resolves command signatures recursively through subcommands, and
// merges static, dynamic (generator), and filesystem suggestions.
package complete

import (
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"

	"github.com/meimingqi222/wazgo/internal/shellutil"
)

// SuggestionType identifies what a suggestion represents.
type SuggestionType string

const (
	TypeCommand    SuggestionType = "command"
	TypeSubcommand SuggestionType = "subcommand"
	TypeOption     SuggestionType = "option"
	TypeArgument   SuggestionType = "argument"
	TypeFile       SuggestionType = "file"
	TypeDirectory  SuggestionType = "directory"
	TypeHistory    SuggestionType = "history"
)

// Suggestion is one completion candidate.
type Suggestion struct {
	Value       string
	Display     string
	Description string
	Type        SuggestionType
	Priority    int // 0 means default (50); Fig priority scale is 0..100
}

// Request describes a completion invocation.
type Request struct {
	Line    string // full input line up to the cursor
	Cwd     string
	Shell   string            // optional syntax mode: powershell/pwsh/ps1, or POSIX shell syntax when empty
	Aliases map[string]string // optional shell alias overrides for this request

	// Resolved by the option walker; begins with the actual task subcommand.
	denoTaskTokens []string
}

// Engine produces completions.
type Engine struct {
	registry *Registry
	// ExtraCommands are additional executable names (e.g. from PATH) offered
	// when completing the first token. ExtraCommandProvider is a lazy form used
	// by the CLI so PATH scanning does not slow argument-only completions.
	ExtraCommands        []string
	ExtraCommandProvider func() []string
	// ExtraGenerators and ExtraRequestGenerators allow callers or tests to
	// register or override dynamic generators on a specific Engine instance.
	ExtraGenerators        map[string]Generator
	ExtraRequestGenerators map[string]RequestGenerator
	// Aliases maps shell alias names to expansions. When nil, the engine falls
	// back to WAZGO_ALIASES and the cached aliases.json file.
	Aliases map[string]string
	// EnvProvider overrides os.Environ() when completing variable references.
	EnvProvider func() []string
	// CobraRunner optionally overrides process execution for Cobra `__complete`
	// delegation (primarily for deterministic tests).
	CobraRunner func(cmd string, args []string, cwd string) (string, bool)
	// DisableCache turns off in-memory generator/directory TTL caching (useful in tests).
	DisableCache bool
}

func NewEngine(reg *Registry) *Engine {
	return &Engine{registry: reg}
}

// tokenizeForCompletion splits the input and reports whether the cursor is
// after whitespace (starting a new empty token).
func tokenizeForCompletion(line, shell string) (tokens []string, trailingSpace bool) {
	switch strings.ToLower(shell) {
	case "powershell", "pwsh", "ps1":
		return shellutil.TokenizePowerShell(line), shellutil.EndsWithUnquotedWhitespacePowerShell(line)
	default:
		return shellutil.Tokenize(line), shellutil.EndsWithUnquotedWhitespace(line)
	}
}

// Complete returns filtered, ranked suggestions for the input.
func (e *Engine) Complete(req Request) []Suggestion {
	activeLine := shellutil.ExtractActiveSegment(req.Line, req.Shell)
	activeReq := req
	activeReq.Line = activeLine

	tokens, trailingSpace := tokenizeForCompletion(activeLine, req.Shell)
	var query string
	completed := tokens
	if len(tokens) > 0 && !trailingSpace {
		query = tokens[len(tokens)-1]
		completed = tokens[:len(tokens)-1]
	}

	if !trailingSpace {
		if vars, ok := e.variableSuggestions(query, req.Shell); ok {
			return rankFilter(vars, query)
		}
	}

	aliases := e.resolveAliases(req)
	var raw []Suggestion
	switch {
	case len(completed) == 0:
		// Completing the command name itself.
		raw = e.commandSuggestions(query, aliases, req.Shell)
	default:
		completed = expandAliasTokens(completed, req.Shell, aliases)
		raw = e.argumentSuggestions(completed, trailingSpace, query, activeReq)
	}
	rankQuery := query
	if strings.EqualFold(req.Shell, "bash") && strings.HasPrefix(query, "-") {
		if idx := strings.IndexByte(query, '='); idx >= 0 {
			rankQuery = query[idx+1:]
		}
	}
	return rankFilter(raw, rankQuery)
}

// FirstLineSuggestion returns a single full-line completion when the top
// strict-prefix suggestion extends the current token (used as the final local
// autosuggestion fallback, mirroring Warp's completer fallback).
func (e *Engine) FirstLineSuggestion(line, cwd, shell string) string {
	if strings.TrimSpace(line) == "" {
		return ""
	}
	activeLine := shellutil.ExtractActiveSegment(line, shell)
	tokens, trailingSpace := tokenizeForCompletion(activeLine, shell)
	var query string
	if len(tokens) > 0 && !trailingSpace {
		query = tokens[len(tokens)-1]
	}
	suggestions := e.Complete(Request{Line: line, Cwd: cwd, Shell: shell})
	for _, s := range suggestions {
		val := s.Value
		if val == "" || val == query {
			continue
		}
		if query != "" && !strings.HasPrefix(strings.ToLower(val), strings.ToLower(query)) {
			continue
		}
		if trailingSpace {
			return line + val
		}
		if len(line) >= len(query) && strings.EqualFold(line[len(line)-len(query):], query) {
			return line[:len(line)-len(query)] + val
		}
	}
	return ""
}

// shellBuiltins are commands POSIX shells run without a PATH executable, so
// their specs stay offered even though no file backs them.
var shellBuiltins = map[string]bool{
	"cd": true, "export": true, "source": true, "exec": true, "alias": true, "unset": true,
	"set": true, "eval": true, "pushd": true, "popd": true, "builtin": true, "type": true,
}

func (e *Engine) commandSuggestions(query string, aliases map[string]string, shell string) []Suggestion {
	seen := map[string]bool{}
	var out []Suggestion
	extra := e.ExtraCommands
	if e.ExtraCommandProvider != nil {
		extra = e.ExtraCommandProvider()
	}
	// Outside PowerShell, only offer spec'd commands that can actually run
	// here; otherwise Windows-only tools and PowerShell cmdlets flood zsh/bash.
	// PowerShell keeps every spec because cmdlets are not PATH executables.
	var runnable map[string]bool
	if len(extra) > 0 && !shellutil.IsPowerShell(shell) {
		runnable = make(map[string]bool, len(extra))
		for _, c := range extra {
			runnable[c] = true
		}
	}
	for name, exp := range aliases {
		if seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, Suggestion{Value: name, Display: name, Description: "alias: " + exp, Type: TypeCommand})
	}
	for _, name := range e.registry.SpecNames() {
		if seen[name] || (runnable != nil && !runnable[name] && !shellBuiltins[name]) {
			continue
		}
		seen[name] = true
		desc := ""
		// Parsing every embedded spec just to fill command descriptions costs
		// hundreds of milliseconds in a fresh completion process. Parse only
		// commands that can survive filtering; the empty query stays cheap.
		if query != "" && matchScore(query, name) >= 0 {
			if s := e.registry.Lookup(name); s != nil {
				desc = s.Description
			}
		}
		out = append(out, Suggestion{Value: name, Display: name, Description: desc, Type: TypeCommand})
	}
	for _, c := range extra {
		if seen[c] {
			continue
		}
		seen[c] = true
		out = append(out, Suggestion{Value: c, Display: c, Type: TypeCommand})
	}
	return out
}

// walkState tracks signature resolution while scanning completed tokens.
type walkState struct {
	spec                   *Spec
	positionals            int
	optionsDone            bool
	caseInsensitiveOptions bool
	persistent             []*Opt
	usedOpts               map[*Opt]bool
	usedOptNames           map[string]bool
	// option awaiting its argument value, set when the previous completed
	// token was a flag like `--branch` that takes a value.
	pendingOpt      *Opt
	pendingOptional bool
	pendingArgIndex int
}

func (st *walkState) markOptionUsed(opt *Opt, rawToken string) {
	if st.usedOpts == nil {
		st.usedOpts = make(map[*Opt]bool)
		st.usedOptNames = make(map[string]bool)
	}
	if opt != nil {
		st.usedOpts[opt] = true
		for _, n := range opt.Names {
			st.usedOptNames[n] = true
			if st.caseInsensitiveOptions {
				st.usedOptNames[strings.ToLower(n)] = true
			}
		}
		return
	}
	// Clustered short flags such as `-rf`: mark each individual short flag used.
	if len(rawToken) > 2 && rawToken[0] == '-' && rawToken[1] != '-' && !strings.ContainsRune(rawToken, '=') {
		for i := 1; i < len(rawToken); i++ {
			short := "-" + string(rawToken[i])
			if subOpt := st.findOption(short); subOpt != nil {
				st.markOptionUsed(subOpt, short)
			}
		}
	}
}

func (st *walkState) isOptionSuppressed(opt *Opt) bool {
	if opt == nil {
		return true
	}
	if st.usedOpts != nil && st.usedOpts[opt] && !opt.IsRepeatable {
		return true
	}
	if st.usedOptNames != nil && len(opt.ExclusiveOn) > 0 {
		for _, ex := range opt.ExclusiveOn {
			if st.usedOptNames[ex] || (st.caseInsensitiveOptions && st.usedOptNames[strings.ToLower(ex)]) {
				return true
			}
		}
	}
	return false
}

func (st *walkState) inheritPersistentOptions() {
	for i := range st.spec.Options {
		if st.spec.Options[i].IsPersistent {
			st.persistent = append(st.persistent, &st.spec.Options[i])
		}
	}
}

func (st *walkState) findOption(token string) *Opt {
	if opt := findOption(st.spec, token, st.caseInsensitiveOptions); opt != nil {
		return opt
	}
	name := token
	if idx := strings.IndexByte(name, '='); idx >= 0 {
		name = name[:idx]
	}
	for _, opt := range st.persistent {
		for _, n := range opt.Names {
			if n == name || (st.caseInsensitiveOptions && strings.EqualFold(n, name)) {
				return opt
			}
		}
	}
	return nil
}

func (st *walkState) options() []*Opt {
	out := make([]*Opt, 0, len(st.spec.Options)+len(st.persistent))
	for i := range st.spec.Options {
		out = append(out, &st.spec.Options[i])
	}
	out = append(out, st.persistent...)
	return out
}

// argumentSuggestions produces candidates after the command token.
func (e *Engine) argumentSuggestions(completed []string, trailingSpace bool, query string, req Request) []Suggestion {
	return e.argumentSuggestionsDepth(completed, trailingSpace, query, req, 0)
}

func normalizeCommandName(raw string) string {
	name := strings.ReplaceAll(raw, "\\", "/")
	if idx := strings.LastIndexByte(name, '/'); idx >= 0 {
		name = name[idx+1:]
	}
	return strings.TrimSuffix(strings.ToLower(name), ".exe")
}

func (e *Engine) argumentSuggestionsDepth(completed []string, trailingSpace bool, query string, req Request, depth int) []Suggestion {
	if len(completed) == 0 || depth > 8 {
		return nil
	}
	cmd := completed[0]
	cmdKey := normalizeCommandName(cmd)
	spec := e.registry.Lookup(cmd)
	if spec == nil && cmdKey != cmd {
		// An explicit executable path can still use the basename's spec.
		// Keep the original tokens for offsets and command execution.
		spec = e.registry.Lookup(cmdKey)
	}
	args := completed[1:]

	if spec == nil {
		// Unknown command: try Cobra `__complete` delegation for known Cobra CLIs,
		// otherwise fall back to file completion.
		if cobraSugs, noFile := e.cobraCompleteSuggestions(cmd, args, query, req.Cwd); len(cobraSugs) > 0 || noFile {
			return cobraSugs
		}
		return e.pathSuggestionsCached(req.Cwd, query, false)
	}

	st := &walkState{spec: spec, caseInsensitiveOptions: spec.AlwaysCaseInsensitive}
	for i, tok := range args {
		if st.pendingOpt != nil {
			opt := st.pendingOpt
			optional := st.pendingOptional
			argIndex := st.pendingArgIndex
			st.pendingOpt = nil
			st.pendingOptional = false
			st.pendingArgIndex = 0
			if !optional || completedValueMatches(opt, tok) {
				if argIndex+1 < len(opt.Args) {
					st.pendingOpt = opt
					st.pendingArgIndex = argIndex + 1
					st.pendingOptional = opt.Args[st.pendingArgIndex].IsOptional
				}
				continue
			}
			// Optional values are ambiguous in Fig-style specs. When the word
			// is not one of the declared values, treat it as the positional or
			// option it syntactically is instead of swallowing it.
		}
		if tok == "--" && !st.optionsDone {
			st.optionsDone = true
			continue
		}
		if !st.optionsDone && strings.HasPrefix(tok, "-") && tok != "-" {
			optionToken := tok
			if cmdKey == "deno" && st.spec.matchesName("task") && st.positionals == 0 {
				if normalized, booleans, ok := denoTaskClusterConfig(tok); ok {
					for _, flag := range booleans {
						short := "-" + string(flag)
						if opt := st.findOption(short); opt != nil {
							st.markOptionUsed(opt, short)
						}
					}
					optionToken = normalized
				}
			}
			opt := st.findOption(optionToken)
			st.markOptionUsed(opt, optionToken)
			if opt != nil && opt.TakesSeparateValue() && !strings.Contains(optionToken, "=") {
				st.pendingOpt = opt
				st.pendingOptional = opt.HasOptionalSeparateValue()
				st.pendingArgIndex = 0
			}
			continue
		}
		// Subcommand descent.
		if st.positionals == 0 {
			if sub := findSubcommand(st.spec, tok); sub != nil {
				st.inheritPersistentOptions()
				st.spec = sub
				st.positionals = 0
				if cmdKey == "deno" && !st.optionsDone && sub.matchesName("task") {
					req.denoTaskTokens = args[i:]
				}
				if sub.AlwaysCaseInsensitive {
					st.caseInsensitiveOptions = true
				}
				continue
			}
		}
		// Nested command delegation (e.g. `sudo git ch<Tab>`, `uv run pytest --<Tab>`):
		// once the wrapped command token is reached, hand the remainder to the
		// engine so subcommands, flags, and arguments of the inner command resolve.
		if posArg := positionalArg(st.spec, st.positionals); posArg != nil && posArg.IsCommand {
			nestedReq := req
			nestedReq.Line = strings.Join(args[i:], " ")
			if trailingSpace {
				nestedReq.Line += " "
			} else if query != "" {
				nestedReq.Line += " " + query
			}
			return e.argumentSuggestionsDepth(args[i:], trailingSpace, query, nestedReq, depth+1)
		}
		st.positionals++
	}

	var out []Suggestion

	// If the last completed token was a value-taking option, the cursor is on
	// that option's value. Optional values remain ambiguous, so offer those
	// values alongside the positional completions instead of hiding either.
	if st.pendingOpt != nil && len(st.pendingOpt.Args) > st.pendingArgIndex {
		values := e.argValueSuggestions(cmdKey, &st.pendingOpt.Args[st.pendingArgIndex], query, req)
		if len(values) == 0 {
			if cobraSugs, _ := e.cobraCompleteSuggestions(cmd, args, query, req.Cwd); len(cobraSugs) > 0 {
				values = cobraSugs
			}
		}
		if !st.pendingOptional {
			return values
		}
		out = append(out, values...)
	}

	// `--option=value` keeps the option and its partial value in the token
	// being completed. Expand the value, then re-attach the option prefix so
	// shell replacement of the whole token remains correct.
	if !trailingSpace {
		if idx := strings.IndexByte(query, '='); idx > 0 && strings.HasPrefix(query, "-") {
			if opt := st.findOption(query[:idx]); opt != nil && len(opt.Args) > 0 {
				prefix := query[:idx+1]
				valueQuery := query[idx+1:]
				values := e.argValueSuggestions(cmdKey, &opt.Args[0], valueQuery, req)
				if !strings.EqualFold(req.Shell, "bash") {
					for i := range values {
						values[i].Value = prefix + values[i].Value
					}
				}
				return values
			}
		}
	}

	// Cursor is on a new or partial positional/flag token.
	if !st.optionsDone {
		for _, opt := range st.options() {
			if opt.Hidden || st.isOptionSuppressed(opt) {
				continue
			}
			for _, name := range opt.Names {
				out = append(out, Suggestion{Value: name, Display: name, Description: opt.Description, Type: TypeOption, Priority: opt.Priority})
			}
		}
		if !trailingSpace {
			out = append(out, shortFlagClusterSuggestions(st, query)...)
		}
	}
	for _, sub := range st.spec.Subcommands {
		if sub.Hidden {
			continue
		}
		name := sub.CanonicalName()
		out = append(out, Suggestion{Value: name, Display: name, Description: sub.Description, Type: TypeSubcommand, Priority: sub.Priority})
	}
	positional := positionalArg(st.spec, st.positionals)
	if positional != nil {
		argVals := e.argValueSuggestions(cmdKey, positional, query, req)
		if len(argVals) == 0 && !strings.HasPrefix(query, "-") {
			if cobraSugs, _ := e.cobraCompleteSuggestions(cmd, args, query, req.Cwd); len(cobraSugs) > 0 {
				argVals = cobraSugs
			}
		}
		out = append(out, argVals...)
	} else if len(st.spec.Subcommands) == 0 {
		if !strings.HasPrefix(query, "-") {
			if cobraSugs, noFile := e.cobraCompleteSuggestions(cmd, args, query, req.Cwd); len(cobraSugs) > 0 || noFile {
				out = append(out, cobraSugs...)
				return out
			}
		}
		out = append(out, e.pathSuggestionsCached(req.Cwd, query, false)...)
	}
	return out
}

func completedValueMatches(opt *Opt, token string) bool {
	if len(opt.Args) == 0 {
		return false
	}
	if strings.HasPrefix(token, "-") {
		return false
	}
	suggestions := opt.Args[0].Suggestions
	if len(suggestions) == 0 {
		// Free-form optional values are normally attached (`--flag=value`).
		// Without declared values there is no evidence this separate word was
		// intended as the value, so keep it available for positional parsing.
		return false
	}
	for _, suggestion := range suggestions {
		if suggestion.Name == token {
			return true
		}
	}
	return false
}

// positionalArg finds the spec argument at index, handling variadic repeats.
func positionalArg(spec *Spec, index int) *Arg {
	if len(spec.Args) == 0 {
		return nil
	}
	if index < len(spec.Args) {
		return &spec.Args[index]
	}
	last := &spec.Args[len(spec.Args)-1]
	if last.IsVariadic {
		return last
	}
	return nil
}

func findSubcommand(spec *Spec, token string) *Spec {
	for _, sub := range spec.Subcommands {
		if sub.matchesName(token) {
			return sub
		}
	}
	return nil
}

func findOption(spec *Spec, token string, caseInsensitive bool) *Opt {
	name := token
	if idx := strings.IndexByte(name, '='); idx >= 0 {
		name = name[:idx]
	}
	for i := range spec.Options {
		for _, n := range spec.Options[i].Names {
			if n == name || (caseInsensitive && strings.EqualFold(n, name)) {
				return &spec.Options[i]
			}
		}
	}
	return nil
}

// shortFlagClusterSuggestions expands grouped short flags such as `tar -xv`
// into `-xvf`, `-xvz`, etc., omitting flags already present in the cluster.
// It only triggers when every letter already typed matches a known single-char
// flag that does not require an immediate argument, so multi-character single
// dash flags (e.g. `find -name`, `go -race`) remain untouched.
func shortFlagClusterSuggestions(st *walkState, query string) []Suggestion {
	if len(query) < 2 || query[0] != '-' || query[1] == '-' || strings.ContainsRune(query, '=') {
		return nil
	}
	typed := query[1:]

	// Index single-character short options on the active command.
	type shortInfo struct {
		opt *Opt
	}
	shorts := make(map[byte]shortInfo)
	order := make([]byte, 0, 16)
	for _, opt := range st.options() {
		if opt.Hidden {
			continue
		}
		for _, n := range opt.Names {
			if len(n) == 2 && n[0] == '-' && n[1] != '-' {
				ch := n[1]
				if _, exists := shorts[ch]; !exists {
					shorts[ch] = shortInfo{opt: opt}
					order = append(order, ch)
				}
			}
		}
	}
	if len(shorts) == 0 {
		return nil
	}

	used := make(map[byte]bool, len(typed))
	for i := 0; i < len(typed); i++ {
		ch := typed[i]
		info, ok := shorts[ch]
		if !ok {
			return nil
		}
		// Only non-value-taking flags can be followed by additional clustered flags.
		if info.opt.TakesSeparateValue() && !info.opt.HasOptionalSeparateValue() {
			return nil
		}
		used[ch] = true
	}

	out := make([]Suggestion, 0, len(order))
	for _, ch := range order {
		if used[ch] || st.isOptionSuppressed(shorts[ch].opt) {
			continue
		}
		val := query + string(ch)
		out = append(out, Suggestion{
			Value:       val,
			Display:     val,
			Description: shorts[ch].opt.Description,
			Type:        TypeOption,
			Priority:    shorts[ch].opt.Priority,
		})
	}
	return out
}

func (e *Engine) lookupGenerators(cmd, name string) (RequestGenerator, Generator) {
	if fn := e.ExtraRequestGenerators[name]; fn != nil {
		return fn, nil
	}
	if fn := e.ExtraGenerators[name]; fn != nil {
		return nil, fn
	}
	if byName := scopedRequestGenerators[cmd]; byName != nil {
		if fn := byName[name]; fn != nil {
			return fn, nil
		}
	}
	if byName := scopedGenerators[cmd]; byName != nil {
		if fn := byName[name]; fn != nil {
			return nil, fn
		}
	}
	if fn := builtinRequestGenerators[name]; fn != nil {
		return fn, nil
	}
	return nil, builtinGenerators[name]
}

// argValueSuggestions expands an argument's static suggestions, dynamic
// generators, and file/folder templates.
func (e *Engine) argValueSuggestions(cmd string, arg *Arg, query string, req Request) []Suggestion {
	var out []Suggestion
	out = append(out, staticToSuggestions(arg.Suggestions)...)
	if len(arg.Generators) > 0 {
		// Generator names are not exclusive in Fig-style specs, and some CLIs are
		// slow to start. Run them concurrently so latency is bounded by the
		// slowest generator rather than the sum of all generators.
		results := make([][]Suggestion, len(arg.Generators))
		var wg sync.WaitGroup
		for i, gen := range arg.Generators {
			isCustom := e.ExtraRequestGenerators[gen] != nil || e.ExtraGenerators[gen] != nil
			reqFn, fn := e.lookupGenerators(cmd, gen)
			if reqFn != nil {
				wg.Add(1)
				go func(i int, genName string, isCustom bool, fn RequestGenerator) {
					defer wg.Done()
					if e.DisableCache || isCustom {
						results[i] = fn(req, query)
						return
					}
					cacheKey := "req\x00" + cmd + "\x00" + genName + "\x00" + req.Cwd + "\x00" + req.Line
					results[i] = defaultCache.getOrComputeGenerator(cacheKey, generatorTTL(cmd), func() []Suggestion {
						return fn(req, query)
					})
				}(i, gen, isCustom, reqFn)
				continue
			}
			if fn != nil {
				wg.Add(1)
				go func(i int, genName string, isCustom bool, fn Generator) {
					defer wg.Done()
					if e.DisableCache || isCustom {
						results[i] = fn(req.Cwd)
						return
					}
					cacheKey := "gen\x00" + cmd + "\x00" + genName + "\x00" + req.Cwd
					results[i] = defaultCache.getOrComputeGenerator(cacheKey, generatorTTL(cmd), func() []Suggestion {
						return fn(req.Cwd)
					})
				}(i, gen, isCustom, fn)
			}
		}
		wg.Wait()
		for _, values := range results {
			out = append(out, values...)
		}
	}
	for _, tmpl := range arg.Templates {
		switch tmpl {
		case "filepaths":
			out = append(out, e.pathSuggestionsCached(req.Cwd, query, false)...)
		case "folders":
			out = append(out, e.pathSuggestionsCached(req.Cwd, query, true)...)
		}
	}
	if arg.IsCommand {
		out = append(out, e.commandSuggestions(query, e.resolveAliases(req), req.Shell)...)
	}
	if len(out) == 0 && len(arg.Templates) == 0 && len(arg.Generators) == 0 && len(arg.Suggestions) == 0 {
		// No metadata: files are the safest guess for free-form arguments.
		if !arg.IsCommand {
			return nil
		}
	}
	return out
}

func staticToSuggestions(in []StaticSuggestion) []Suggestion {
	out := make([]Suggestion, 0, len(in))
	for _, s := range in {
		out = append(out, Suggestion{Value: s.Name, Display: s.Name, Description: s.Description, Type: TypeArgument, Priority: s.Priority})
	}
	return out
}

func (e *Engine) pathSuggestionsCached(dir, query string, dirsOnly bool) []Suggestion {
	return pathSuggestionsWithCache(dir, query, dirsOnly, !e.DisableCache)
}

// fileSuggestions lists files and directories matching the query's directory
// prefix (non-recursive). Values include the typed path prefix so the shell can
// replace the current token directly.
func fileSuggestions(dir, query string) []Suggestion {
	return pathSuggestionsWithCache(dir, query, false, true)
}

func folderSuggestions(dir, query string) []Suggestion {
	return pathSuggestionsWithCache(dir, query, true, true)
}

func pathSuggestionsWithCache(dir, query string, dirsOnly, useCache bool) []Suggestion {
	if dir == "" {
		dir, _ = os.Getwd()
	}
	// Split the query into a directory prefix and the partial basename. Keep
	// the user's separator style in returned values, but normalize the lookup
	// path for the host filesystem.
	pathPrefix, partial := "", query
	showHidden := strings.HasPrefix(partialBase(query), ".")
	if idx := lastPathSeparator(query); idx >= 0 {
		pathPrefix = query[:idx+1]
		partial = query[idx+1:]
		showHidden = strings.HasPrefix(partial, ".")
	}
	listDir := dir
	if pathPrefix != "" {
		nativePrefix := filepath.FromSlash(pathPrefix)
		tildePrefix := strings.HasPrefix(pathPrefix, "~/") ||
			(runtime.GOOS == "windows" && strings.HasPrefix(pathPrefix, `~\`))
		windowsRooted := runtime.GOOS == "windows" &&
			strings.HasPrefix(nativePrefix, `\`) && !strings.HasPrefix(nativePrefix, `\\`)
		if windowsRooted {
			listDir = windowsDriveRootedPath(dir, nativePrefix)
		} else if filepath.IsAbs(nativePrefix) || strings.HasPrefix(pathPrefix, "/") {
			listDir = nativePrefix
		} else if tildePrefix {
			if home, err := os.UserHomeDir(); err == nil {
				listDir = joinPathNoClean(home, nativePrefix[2:])
			}
		} else {
			listDir = joinPathNoClean(dir, nativePrefix)
		}
	}
	var entries []dirEntryInfo
	var err error
	if useCache {
		entries, err = defaultCache.readDir(listDir)
	} else {
		var raw []os.DirEntry
		raw, err = os.ReadDir(listDir)
		if err == nil {
			entries = make([]dirEntryInfo, 0, len(raw))
			for _, ent := range raw {
				isDir := ent.IsDir()
				if !isDir && ent.Type()&os.ModeSymlink != 0 {
					if info, statErr := os.Stat(filepath.Join(listDir, ent.Name())); statErr == nil && info.IsDir() {
						isDir = true
					}
				}
				entries = append(entries, dirEntryInfo{Name: ent.Name(), IsDir: isDir})
			}
		}
	}
	if err != nil {
		return nil
	}
	var out []Suggestion
	for _, ent := range entries {
		name := ent.Name
		if strings.HasPrefix(name, ".") && !showHidden {
			continue
		}
		value := pathPrefix + name
		if ent.IsDir {
			out = append(out, Suggestion{Value: value + "/", Display: value + "/", Type: TypeDirectory})
		} else if !dirsOnly {
			out = append(out, Suggestion{Value: value, Display: value, Type: TypeFile})
		}
	}
	return out
}

// joinPathNoClean concatenates paths without filepath.Join's lexical Clean:
// cleaning `..` before filesystem traversal is wrong when a prior component
// is a symlink.
func joinPathNoClean(base, elem string) string {
	if base == "" {
		return elem
	}
	if elem == "" {
		return base
	}
	if strings.HasSuffix(base, "/") || strings.HasSuffix(base, `\`) {
		return base + elem
	}
	return base + string(os.PathSeparator) + elem
}

func windowsDriveRootedPath(dir, path string) string {
	volume := filepath.VolumeName(dir)
	if volume == "" {
		if wd, err := os.Getwd(); err == nil {
			volume = filepath.VolumeName(wd)
		}
	}
	if volume == "" {
		return path
	}
	return volume + `\` + strings.TrimLeft(path, `\`)
}

func lastPathSeparator(path string) int {
	idx := strings.LastIndexByte(path, '/')
	if runtime.GOOS == "windows" {
		if backslash := strings.LastIndexByte(path, '\\'); backslash > idx {
			idx = backslash
		}
	}
	return idx
}

func partialBase(query string) string {
	if idx := lastPathSeparator(query); idx >= 0 {
		return query[idx+1:]
	}
	return query
}

// rankFilter filters candidates by query (prefix first, then fuzzy
// subsequence) and sorts by match quality, type, and name.
func rankFilter(candidates []Suggestion, query string) []Suggestion {
	type scored struct {
		s     Suggestion
		score int
	}
	seen := map[string]bool{}
	var matches []scored
	for _, c := range candidates {
		if c.Value == "" || seen[c.Value] {
			continue
		}
		seen[c.Value] = true
		score := scoreFor(query, c)
		if score < 0 {
			continue
		}
		matches = append(matches, scored{c, score})
	}
	typeRank := func(t SuggestionType) int {
		switch t {
		case TypeSubcommand:
			return 0
		case TypeArgument:
			return 1
		case TypeOption:
			return 2
		case TypeDirectory:
			return 3
		case TypeFile:
			return 4
		}
		return 5
	}
	effectivePriority := func(p int) int {
		if p <= 0 {
			return 50
		}
		return p
	}
	sort.SliceStable(matches, func(i, j int) bool {
		if matches[i].score != matches[j].score {
			return matches[i].score > matches[j].score
		}
		pi, pj := effectivePriority(matches[i].s.Priority), effectivePriority(matches[j].s.Priority)
		if pi != pj {
			return pi > pj
		}
		if typeRank(matches[i].s.Type) != typeRank(matches[j].s.Type) {
			return typeRank(matches[i].s.Type) < typeRank(matches[j].s.Type)
		}
		return strings.ToLower(matches[i].s.Value) < strings.ToLower(matches[j].s.Value)
	})
	const maxResults = 100
	out := make([]Suggestion, 0, min(len(matches), maxResults))
	for i, m := range matches {
		if i >= maxResults {
			break
		}
		out = append(out, m.s)
	}
	return out
}

// scoreFor handles path-aware matching: for file/directory candidates the
// directory portion of the query must match exactly, and only the basename is
// fuzzy-matched. This avoids `beta.md` matching the query `a` across a slash.
func scoreFor(query string, c Suggestion) int {
	if (c.Type == TypeFile || c.Type == TypeDirectory) && lastPathSeparator(query) >= 0 {
		qDir, qBase := splitPath(query)
		cDir, cBase := splitPath(strings.TrimSuffix(c.Value, "/"))
		if cDir != qDir {
			return -1
		}
		return matchScore(qBase, cBase)
	}
	return matchScore(query, c.Value)
}

func splitPath(p string) (dir, base string) {
	if idx := lastPathSeparator(p); idx >= 0 {
		return p[:idx+1], p[idx+1:]
	}
	return "", p
}

// matchScore scores query against candidate: exact > prefix > fuzzy
// subsequence; -1 means no match. Empty query matches everything.
func matchScore(query, candidate string) int {
	if query == "" {
		return 1
	}
	if candidate == query {
		return 1000
	}
	if strings.HasPrefix(candidate, query) {
		return 500 - len(candidate) + len(query)
	}
	// fuzzy subsequence
	q := []rune(strings.ToLower(query))
	c := []rune(strings.ToLower(candidate))
	qi := 0
	score := 0
	streak := 0
	for _, ch := range c {
		if qi < len(q) && ch == q[qi] {
			qi++
			streak++
			score += streak * 2
		} else {
			streak = 0
		}
	}
	if qi == len(q) {
		return score
	}
	return -1
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
