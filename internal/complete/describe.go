package complete

import (
	"strings"

	"github.com/meimingqi222/wazgo/internal/shellutil"
)

// Description explains the token currently under the cursor.
type Description struct {
	Token       string
	Kind        SuggestionType
	CommandPath string
	Text        string
	Usage       string
}

// Describe inspects the active command segment in req.Line and explains the
// last token (command, subcommand, option, or positional argument).
func (e *Engine) Describe(req Request) *Description {
	activeLine := shellutil.ExtractActiveSegment(req.Line, req.Shell)
	if activeLine == "" {
		return nil
	}
	tokens, trailingSpace := tokenizeForCompletion(activeLine, req.Shell)
	if len(tokens) == 0 {
		return nil
	}
	tokens = expandAliasTokens(tokens, req.Shell, e.resolveAliases(req))
	if len(tokens) == 0 {
		return nil
	}

	cmd := tokens[0]
	spec := e.registry.Lookup(cmd)
	if spec == nil {
		return nil
	}
	if len(tokens) == 1 && !trailingSpace {
		return &Description{
			Token:       cmd,
			Kind:        TypeCommand,
			CommandPath: spec.CanonicalName(),
			Text:        spec.Description,
		}
	}

	st := &walkState{spec: spec, caseInsensitiveOptions: spec.AlwaysCaseInsensitive}
	pathParts := []string{spec.CanonicalName()}

	// Walk all tokens except the target token (unless trailingSpace is true,
	// in which case describe the expected next argument or current command).
	targetIdx := len(tokens) - 1
	if trailingSpace {
		targetIdx = len(tokens)
	}

	for i := 1; i < targetIdx; i++ {
		tok := tokens[i]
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
		}
		if tok == "--" && !st.optionsDone {
			st.optionsDone = true
			continue
		}
		if !st.optionsDone && strings.HasPrefix(tok, "-") && tok != "-" {
			opt := st.findOption(tok)
			st.markOptionUsed(opt, tok)
			if opt != nil && opt.TakesSeparateValue() && !strings.Contains(tok, "=") {
				st.pendingOpt = opt
				st.pendingOptional = opt.HasOptionalSeparateValue()
				st.pendingArgIndex = 0
			}
			continue
		}
		if st.positionals == 0 {
			if sub := findSubcommand(st.spec, tok); sub != nil {
				st.inheritPersistentOptions()
				st.spec = sub
				pathParts = append(pathParts, sub.CanonicalName())
				continue
			}
		}
		st.positionals++
	}

	cmdPath := strings.Join(pathParts, " ")

	if trailingSpace {
		if st.pendingOpt != nil && len(st.pendingOpt.Args) > st.pendingArgIndex {
			arg := st.pendingOpt.Args[st.pendingArgIndex]
			return &Description{
				Token:       arg.Name,
				Kind:        TypeArgument,
				CommandPath: cmdPath,
				Text:        firstNonEmpty(arg.Description, st.pendingOpt.Description),
				Usage:       formatArgUsage(arg),
			}
		}
		if arg := positionalArg(st.spec, st.positionals); arg != nil {
			return &Description{
				Token:       arg.Name,
				Kind:        TypeArgument,
				CommandPath: cmdPath,
				Text:        firstNonEmpty(arg.Description, st.spec.Description),
				Usage:       formatArgUsage(*arg),
			}
		}
		return &Description{
			Token:       st.spec.CanonicalName(),
			Kind:        TypeSubcommand,
			CommandPath: cmdPath,
			Text:        st.spec.Description,
		}
	}

	tok := tokens[targetIdx]
	// Option under cursor (exact or `--flag=value` or short flag cluster).
	if !st.optionsDone && strings.HasPrefix(tok, "-") && tok != "-" {
		optName := tok
		if idx := strings.IndexByte(optName, '='); idx > 0 {
			optName = optName[:idx]
		}
		if opt := st.findOption(optName); opt != nil {
			return &Description{
				Token:       strings.Join(opt.Names, ", "),
				Kind:        TypeOption,
				CommandPath: cmdPath,
				Text:        opt.Description,
				Usage:       formatOptUsage(opt),
			}
		}
		// Clustered short flags: describe the last flag in the cluster.
		if len(tok) > 2 && tok[1] != '-' {
			lastShort := "-" + string(tok[len(tok)-1])
			if opt := st.findOption(lastShort); opt != nil {
				return &Description{
					Token:       strings.Join(opt.Names, ", "),
					Kind:        TypeOption,
					CommandPath: cmdPath,
					Text:        opt.Description,
					Usage:       formatOptUsage(opt),
				}
			}
		}
	}

	// Pending option value under cursor.
	if st.pendingOpt != nil && len(st.pendingOpt.Args) > st.pendingArgIndex {
		arg := st.pendingOpt.Args[st.pendingArgIndex]
		for _, s := range arg.Suggestions {
			if strings.EqualFold(s.Name, tok) {
				return &Description{
					Token:       s.Name,
					Kind:        TypeArgument,
					CommandPath: cmdPath,
					Text:        firstNonEmpty(s.Description, arg.Description, st.pendingOpt.Description),
				}
			}
		}
		return &Description{
			Token:       firstNonEmpty(arg.Name, tok),
			Kind:        TypeArgument,
			CommandPath: cmdPath,
			Text:        firstNonEmpty(arg.Description, st.pendingOpt.Description),
			Usage:       formatArgUsage(arg),
		}
	}

	// Subcommand under cursor.
	if st.positionals == 0 {
		if sub := findSubcommand(st.spec, tok); sub != nil {
			return &Description{
				Token:       sub.CanonicalName(),
				Kind:        TypeSubcommand,
				CommandPath: cmdPath + " " + sub.CanonicalName(),
				Text:        sub.Description,
			}
		}
	}

	// Positional argument under cursor.
	if arg := positionalArg(st.spec, st.positionals); arg != nil {
		for _, s := range arg.Suggestions {
			if strings.EqualFold(s.Name, tok) {
				return &Description{
					Token:       s.Name,
					Kind:        TypeArgument,
					CommandPath: cmdPath,
					Text:        firstNonEmpty(s.Description, arg.Description),
				}
			}
		}
		return &Description{
			Token:       firstNonEmpty(arg.Name, tok),
			Kind:        TypeArgument,
			CommandPath: cmdPath,
			Text:        firstNonEmpty(arg.Description, st.spec.Description),
			Usage:       formatArgUsage(*arg),
		}
	}

	return &Description{
		Token:       st.spec.CanonicalName(),
		Kind:        TypeCommand,
		CommandPath: cmdPath,
		Text:        st.spec.Description,
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func formatArgUsage(arg Arg) string {
	name := arg.Name
	if name == "" {
		name = "arg"
	}
	if arg.IsVariadic {
		name += "..."
	}
	if arg.IsOptional {
		return "[" + name + "]"
	}
	return "<" + name + ">"
}

func formatOptUsage(opt *Opt) string {
	if len(opt.Args) == 0 {
		return ""
	}
	parts := make([]string, 0, len(opt.Args))
	for _, a := range opt.Args {
		parts = append(parts, formatArgUsage(a))
	}
	return strings.Join(parts, " ")
}
