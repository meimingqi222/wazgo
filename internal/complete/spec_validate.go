package complete

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// SpecIssue describes a validation error or warning for a Fig-style spec file.
type SpecIssue struct {
	Path     string
	Severity string // "error" or "warning"
	Message  string
}

func (i SpecIssue) String() string {
	return fmt.Sprintf("[%s] %s: %s", i.Severity, i.Path, i.Message)
}

var knownTemplates = map[string]bool{
	"filepaths": true,
	"folders":   true,
	"history":   true,
	"help":      true,
}

// ValidateSpecBytes checks raw JSON spec bytes and returns validation issues.
func ValidateSpecBytes(data []byte) []SpecIssue {
	spec, err := parseSpec(data)
	if err != nil {
		return []SpecIssue{{Path: "$", Severity: "error", Message: "invalid JSON: " + err.Error()}}
	}
	var issues []SpecIssue
	cmdName := normalizeCommandName(spec.CanonicalName())
	validateSpecNode(spec, cmdName, "$", &issues)
	return issues
}

// ValidateSpecPath validates a single JSON spec file or all *.json files in a directory.
func ValidateSpecPath(path string) (map[string][]SpecIssue, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	results := make(map[string][]SpecIssue)
	if !info.IsDir() {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		results[path] = ValidateSpecBytes(data)
		return results, nil
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return nil, err
	}
	for _, ent := range entries {
		if ent.IsDir() || !strings.HasSuffix(strings.ToLower(ent.Name()), ".json") {
			continue
		}
		full := filepath.Join(path, ent.Name())
		data, err := os.ReadFile(full)
		if err != nil {
			results[full] = []SpecIssue{{Path: "$", Severity: "error", Message: err.Error()}}
			continue
		}
		results[full] = ValidateSpecBytes(data)
	}
	return results, nil
}

func validateSpecNode(s *Spec, rootCmd, path string, issues *[]SpecIssue) {
	if len(s.Names) == 0 || strings.TrimSpace(s.Names[0]) == "" {
		*issues = append(*issues, SpecIssue{Path: path + ".name", Severity: "error", Message: "spec must define at least one non-empty name"})
	}
	if s.Priority < 0 || s.Priority > 100 {
		*issues = append(*issues, SpecIssue{Path: path + ".priority", Severity: "warning", Message: fmt.Sprintf("priority %d outside standard 0..100 range", s.Priority)})
	}

	seenOpts := make(map[string]bool)
	for i, opt := range s.Options {
		optPath := fmt.Sprintf("%s.options[%d]", path, i)
		if len(opt.Names) == 0 {
			*issues = append(*issues, SpecIssue{Path: optPath + ".name", Severity: "error", Message: "option must define at least one name"})
		}
		for _, n := range opt.Names {
			if strings.TrimSpace(n) == "" {
				*issues = append(*issues, SpecIssue{Path: optPath + ".name", Severity: "error", Message: "option name must not be empty"})
				continue
			}
			if seenOpts[n] {
				*issues = append(*issues, SpecIssue{Path: optPath + ".name", Severity: "warning", Message: fmt.Sprintf("duplicate option name %q", n)})
			}
			seenOpts[n] = true
		}
		if opt.Priority < 0 || opt.Priority > 100 {
			*issues = append(*issues, SpecIssue{Path: optPath + ".priority", Severity: "warning", Message: fmt.Sprintf("priority %d outside standard 0..100 range", opt.Priority)})
		}
		validateArgs(opt.Args, rootCmd, optPath+".args", issues)
	}

	validateArgs(s.Args, rootCmd, path+".args", issues)

	seenSubs := make(map[string]bool)
	for i, sub := range s.Subcommands {
		subPath := fmt.Sprintf("%s.subcommands[%d]", path, i)
		if name := sub.CanonicalName(); name != "" {
			subPath = fmt.Sprintf("%s.subcommands[%s]", path, name)
		}
		for _, n := range sub.Names {
			lower := strings.ToLower(n)
			if seenSubs[lower] {
				*issues = append(*issues, SpecIssue{Path: subPath + ".name", Severity: "warning", Message: fmt.Sprintf("duplicate subcommand name %q", n)})
			}
			seenSubs[lower] = true
		}
		validateSpecNode(sub, rootCmd, subPath, issues)
	}
}

func validateArgs(args []Arg, rootCmd, path string, issues *[]SpecIssue) {
	for i, arg := range args {
		argPath := fmt.Sprintf("%s[%d]", path, i)
		for _, tmpl := range arg.Templates {
			if !knownTemplates[tmpl] {
				*issues = append(*issues, SpecIssue{
					Path:     argPath + ".template",
					Severity: "warning",
					Message:  fmt.Sprintf("unknown template %q (expected filepaths or folders)", tmpl),
				})
			}
		}
		for _, gen := range arg.Generators {
			if !hasBuiltinGenerator(rootCmd, gen) {
				*issues = append(*issues, SpecIssue{
					Path:     argPath + ".generators",
					Severity: "warning",
					Message:  fmt.Sprintf("generator %q is not registered in builtin generators", gen),
				})
			}
		}
	}
}

func hasBuiltinGenerator(cmd, name string) bool {
	if cmd != "" {
		if _, ok := scopedRequestGenerators[cmd+":"+name]; ok {
			return true
		}
		if _, ok := scopedGenerators[cmd+":"+name]; ok {
			return true
		}
	}
	if _, ok := builtinRequestGenerators[name]; ok {
		return true
	}
	_, ok := builtinGenerators[name]
	return ok
}
