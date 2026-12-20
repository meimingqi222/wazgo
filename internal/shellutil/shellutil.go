// Package shellutil provides shell-like tokenizing and quoting helpers.
package shellutil

import "strings"

// Tokenize splits a POSIX-style shell command line respecting single/double
// quotes and backslash escapes. It does not expand variables or globs.
func Tokenize(line string) []string {
	return tokenizeWithEscape(line, '\\')
}

// TokenizePowerShell splits a PowerShell command line. PowerShell uses a
// backtick rather than a backslash as its escape character.
func TokenizePowerShell(line string) []string {
	return tokenizeWithEscape(line, '`')
}

// IsPowerShell reports whether shell names a PowerShell dialect.
func IsPowerShell(shell string) bool {
	switch strings.ToLower(shell) {
	case "powershell", "pwsh", "ps1":
		return true
	default:
		return false
	}
}

// TokenizeForShell tokenizes a command line using the syntax rules for shell.
func TokenizeForShell(line, shell string) []string {
	if IsPowerShell(shell) {
		return TokenizePowerShell(line)
	}
	return Tokenize(line)
}

func tokenizeWithEscape(line string, escape rune) []string {
	var tokens []string
	var cur strings.Builder
	var quote rune
	escaped := false
	has := false

	flush := func() {
		if has {
			tokens = append(tokens, cur.String())
			cur.Reset()
			has = false
		}
	}

	runes := []rune(line)
	for i := 0; i < len(runes); i++ {
		c := runes[i]
		switch {
		case escaped:
			cur.WriteRune(c)
			escaped = false
		case c == escape && quote != '\'':
			escaped = true
			has = true
		case quote != 0:
			if c == quote {
				quote = 0
			} else {
				cur.WriteRune(c)
			}
		case c == '\'' || c == '"':
			quote = c
			has = true
		case c == ' ' || c == '\t' || c == '\n':
			flush()
		case c == '|' || c == ';':
			// Treat shell operators as token boundaries and drop everything
			// before them: completion applies to the last command in a chain.
			// zsh's |& pipes both stdout and stderr, so consume the & too.
			if c == '|' && i+1 < len(runes) && runes[i+1] == '&' {
				i++
			}
			flush()
			tokens = tokens[:0]
		case c == '&':
			// Do not split redirections such as 2>&1, >&2, or &>file.
			prev := rune(0)
			if i > 0 {
				prev = runes[i-1]
			}
			next := rune(0)
			if i+1 < len(runes) {
				next = runes[i+1]
			}
			if prev == '>' || prev == '<' || next == '>' {
				cur.WriteRune(c)
				has = true
			} else {
				flush()
				tokens = tokens[:0]
			}
		default:
			cur.WriteRune(c)
			has = true
		}
	}
	flush()
	return tokens
}

// EndsWithUnquotedWhitespace reports whether the final whitespace character
// separates arguments in POSIX-style shell syntax. Whitespace inside an open
// quote or escaped with a backslash is part of the current token instead.
func EndsWithUnquotedWhitespace(line string) bool {
	return endsWithUnquotedWhitespace(line, '\\')
}

// EndsWithUnquotedWhitespacePowerShell is EndsWithUnquotedWhitespace using
// PowerShell's backtick escape character.
func EndsWithUnquotedWhitespacePowerShell(line string) bool {
	return endsWithUnquotedWhitespace(line, '`')
}

func endsWithUnquotedWhitespace(line string, escape rune) bool {
	runes := []rune(line)
	if len(runes) == 0 {
		return false
	}
	last := runes[len(runes)-1]
	if last != ' ' && last != '\t' && last != '\n' {
		return false
	}
	var quote rune
	escaped := false
	for i, c := range runes {
		if i == len(runes)-1 {
			return !escaped && quote == 0
		}
		switch {
		case escaped:
			escaped = false
		case c == escape && quote != '\'':
			escaped = true
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '\'' || c == '"':
			quote = c
		}
	}
	return false
}

// ShellQuote quotes an argument for safe reuse in a POSIX shell command.
func ShellQuote(arg string) string {
	if arg == "" {
		return "''"
	}
	safe := true
	for _, c := range arg {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' ||
			strings.ContainsRune("-_./:@+=", c)) {
			safe = false
			break
		}
	}
	if safe {
		return arg
	}
	return "'" + strings.ReplaceAll(arg, "'", `'\''`) + "'"
}

// ShellQuoteForShell quotes an argument according to the target shell's syntax.
func ShellQuoteForShell(arg, shell string) string {
	switch strings.ToLower(shell) {
	case "powershell", "pwsh", "ps1":
		if arg == "" {
			return "''"
		}
		safe := true
		for _, c := range arg {
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' ||
				strings.ContainsRune(`-_./\:@+=`, c)) {
				safe = false
				break
			}
		}
		if safe && !strings.HasPrefix(arg, "#") && !strings.HasPrefix(arg, "@") {
			return arg
		}
		return "'" + strings.ReplaceAll(arg, "'", "''") + "'"
	default:
		return ShellQuote(arg)
	}
}

// IsSensitiveCommand reports whether a command should be excluded from local
// history recording by default: leading whitespace (shell ignorespace
// convention) or obvious inline credential assignments/flags.
func IsSensitiveCommand(command string) bool {
	if command == "" {
		return false
	}
	if command[0] == ' ' || command[0] == '\t' {
		return true
	}
	tokens := Tokenize(command)
	for i, tok := range tokens {
		upper := strings.ToUpper(tok)
		if eq := strings.IndexByte(upper, '='); eq > 0 {
			key := strings.TrimLeft(upper[:eq], "-")
			val := tok[eq+1:]
			if val != "" && !strings.HasPrefix(val, "$") && isSecretKey(key) {
				return true
			}
			continue
		}
		if strings.HasPrefix(tok, "-") && i+1 < len(tokens) {
			flagKey := strings.TrimLeft(upper, "-")
			nextVal := tokens[i+1]
			if nextVal != "" && !strings.HasPrefix(nextVal, "-") && !strings.HasPrefix(nextVal, "$") && isSecretFlag(flagKey) {
				return true
			}
		}
	}
	return false
}

func isSecretKey(key string) bool {
	for _, marker := range []string{"API_KEY", "APIKEY", "SECRET", "TOKEN", "PASSWORD", "PASSWD", "PRIVATE_KEY", "ACCESS_KEY"} {
		if strings.Contains(key, marker) {
			return true
		}
	}
	return false
}

func isSecretFlag(flagKey string) bool {
	switch flagKey {
	case "PASSWORD", "PASSWD", "TOKEN", "API-KEY", "API_KEY", "SECRET", "CLIENT-SECRET", "ACCESS-TOKEN":
		return true
	}
	return false
}

// SequenceKey reduces a command to its binary+subcommand identity so that
// e.g. `git commit -m "a"` and `git commit -m "b"` share the key `git commit`.
func SequenceKey(command string) string {
	tokens := Tokenize(command)
	if len(tokens) == 0 {
		return strings.TrimSpace(command)
	}
	bin := tokens[0]
	if isHubBin(bin) || !hasSubcommands(bin) {
		return strings.Join(tokens, " ")
	}
	max := maxKeyTokens(bin)
	key := []string{bin}
	count := 1
	for _, tok := range tokens[1:] {
		if strings.HasPrefix(tok, "+") {
			key = append(key, tok)
			continue
		}
		if strings.HasPrefix(tok, "-") || looksLikeValue(tok) {
			break
		}
		key = append(key, tok)
		count++
		if count >= max {
			break
		}
	}
	return strings.Join(key, " ")
}

// IsHubCommand reports whether the command is a high-frequency "hub" command
// like ls/cd that needs stronger evidence before sequence prediction.
func IsHubCommand(command string) bool {
	tokens := Tokenize(command)
	return len(tokens) > 0 && isHubBin(tokens[0])
}

func isHubBin(bin string) bool {
	switch bin {
	case "ls", "ll", "la", "pwd", "cd", "cat", "echo", "clear", "exit", "which", "vim", "nvim", "nano":
		return true
	}
	return false
}

func hasSubcommands(bin string) bool {
	switch bin {
	case "git", "cargo", "npm", "pnpm", "yarn", "bun", "docker", "kubectl", "go", "gh",
		"brew", "pip", "pip3", "python", "python3", "make", "cmake", "az", "aws", "gcloud",
		"helm", "terraform", "systemctl", "apt", "apt-get", "dnf", "pacman":
		return true
	}
	return false
}

func maxKeyTokens(bin string) int {
	switch bin {
	case "git", "docker", "kubectl", "go", "gh", "cargo", "aws", "gcloud", "az", "helm",
		"npm", "pnpm", "yarn", "bun", "pip", "pip3", "make", "cmake", "terraform", "systemctl",
		"apt", "apt-get", "dnf", "pacman", "brew", "python", "python3":
		return 2
	}
	return 1
}

func looksLikeValue(tok string) bool {
	if strings.ContainsAny(tok, "=./~$") {
		return true
	}
	if len(tok) > 24 {
		return true
	}
	return false
}

// LikeEscape escapes %, _ and \ for use in a SQL LIKE pattern.
func LikeEscape(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}

// ExtractActiveSegment slices line down to the active command segment after
// the last unquoted command separator (;, |, &&, ||, &) and, for POSIX shells,
// strips leading temporary environment variable assignments (`FOO=bar cmd ...`)
// once a command token follows them.
func ExtractActiveSegment(line, shell string) string {
	isPS := IsPowerShell(shell)
	var quote byte
	escaped := false
	segStart := 0

	for i := 0; i < len(line); i++ {
		c := line[i]
		if escaped {
			escaped = false
			continue
		}
		if quote != 0 {
			if quote == '"' {
				if isPS && c == '`' {
					escaped = true
					continue
				}
				if !isPS && c == '\\' {
					escaped = true
					continue
				}
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		if isPS && c == '`' {
			escaped = true
			continue
		}
		if !isPS && c == '\\' {
			escaped = true
			continue
		}
		if c == '\'' || c == '"' {
			quote = c
			continue
		}
		switch c {
		case ';':
			segStart = i + 1
		case '|':
			if i+1 < len(line) && line[i+1] == '|' {
				i++
			} else if i+1 < len(line) && line[i+1] == '&' {
				// `|&` is one operator (POSIX: pipe stderr too,
				// PowerShell: invoke-operator pipe): consume the `&`
				// so the next segment does not start with it.
				i++
			}
			segStart = i + 1
		case '&':
			if i+1 < len(line) && line[i+1] == '&' {
				i++
				segStart = i + 1
			} else if !isPS {
				// Avoid splitting redirections like 2>&1 or &>file.
				prevIsRedir := i > 0 && (line[i-1] == '>' || line[i-1] == '<')
				nextIsRedir := i+1 < len(line) && line[i+1] == '>'
				if !prevIsRedir && !nextIsRedir {
					segStart = i + 1
				}
			}
		}
	}

	seg := strings.TrimLeft(line[segStart:], " \t")
	if isPS || seg == "" {
		return seg
	}
	return stripLeadingEnvAssignments(seg)
}

func stripLeadingEnvAssignments(seg string) string {
	cur := seg
	for {
		end, hasSpace := nextWordEndPOSIX(cur)
		if !hasSpace || end == 0 {
			return cur
		}
		word := cur[:end]
		if !isPOSIXEnvAssignment(word) {
			return cur
		}
		rest := strings.TrimLeft(cur[end:], " \t")
		if rest == "" {
			return cur
		}
		cur = rest
	}
}

func nextWordEndPOSIX(s string) (end int, hasTrailingSpace bool) {
	var quote byte
	escaped := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if escaped {
			escaped = false
			continue
		}
		if quote != 0 {
			if quote == '"' && c == '\\' {
				escaped = true
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '\\' {
			escaped = true
			continue
		}
		if c == '\'' || c == '"' {
			quote = c
			continue
		}
		if c == ' ' || c == '\t' {
			return i, true
		}
	}
	return len(s), false
}

func isPOSIXEnvAssignment(word string) bool {
	eq := strings.IndexByte(word, '=')
	if eq <= 0 {
		return false
	}
	name := word[:eq]
	for i := 0; i < len(name); i++ {
		c := name[i]
		if i == 0 {
			if !((c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || c == '_') {
				return false
			}
		} else {
			if !((c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_') {
				return false
			}
		}
	}
	return true
}
