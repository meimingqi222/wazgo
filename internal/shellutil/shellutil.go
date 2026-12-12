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

	for _, c := range line {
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
		case c == '|' || c == ';' || c == '&':
			// Treat shell operators as token boundaries and drop everything
			// before them: completion applies to the last command in a chain.
			flush()
			tokens = tokens[:0]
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

// ShellQuote quotes an argument for safe reuse in a shell command.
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
	case "git", "docker", "kubectl", "go", "gh", "cargo", "aws", "gcloud", "az", "helm":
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
