//go:build ignore

// importcarapace adds a spec to specs/ for every carapace-bin completer that
// wazgo has no spec for, converted from `carapace <name> export`.
//
// Run from internal/complete with carapace installed, then repack:
//
//	go run importcarapace.go && go generate .
//
// It never overwrites an existing spec file, so hand-written and Warp specs
// keep precedence. Bridge completers are skipped: they delegate to the
// program's own completion at runtime and export no structure.
//
// The export holds the command tree and flags but not carapace's dynamic
// value completers. Leaf commands without declared args already complete
// paths in the engine; flag values are left free-form except where the flag
// name or usage says it takes a file or directory.
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

type cpCommand struct {
	Name            string
	Short           string
	Aliases         []string
	Commands        []cpCommand
	LocalFlags      []cpFlag
	PersistentFlags []cpFlag
}

type cpFlag struct {
	Longhand    string
	Shorthand   string
	Usage       string
	Type        string
	NoOptDefVal string
}

type spec struct {
	Name        any    `json:"name"`
	Description string `json:"description,omitempty"`
	Subcommands []spec `json:"subcommands,omitempty"`
	Options     []opt  `json:"options,omitempty"`
}

type opt struct {
	Name         any    `json:"name"`
	Description  string `json:"description,omitempty"`
	Args         *arg   `json:"args,omitempty"`
	IsPersistent bool   `json:"isPersistent,omitempty"`
	IsRepeatable bool   `json:"isRepeatable,omitempty"`
}

type arg struct {
	Name       string `json:"name"`
	IsOptional bool   `json:"isOptional,omitempty"`
	Template   string `json:"template,omitempty"`
}

var (
	dirWords  = regexp.MustCompile(`(?i)\b(dir|directory|folder)\b`)
	fileWords = regexp.MustCompile(`(?i)\b(file|files|filename|path)\b`)
)

func main() {
	existing := existingNames()

	out, err := exec.Command("carapace", "--list").Output()
	check(err, "carapace --list")
	var list map[string][]struct{ Group string }
	check(json.Unmarshal(out, &list), "parse carapace --list")

	var names []string
	for name, entries := range list {
		if existing[name] {
			continue
		}
		bridge := false
		for _, e := range entries {
			bridge = bridge || e.Group == "bridge"
		}
		if !bridge {
			names = append(names, name)
		}
	}
	sort.Strings(names)

	for _, name := range names {
		raw, err := exec.Command("carapace", name, "export").Output()
		check(err, "carapace "+name+" export")
		var root cpCommand
		check(json.Unmarshal(raw, &root), "parse export of "+name)
		s := convert(root)
		s.Name = name // registry looks specs up by file name
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "    ")
		check(enc.Encode(s), "encode "+name)
		check(os.WriteFile(filepath.Join("specs", name+".json"), buf.Bytes(), 0o644), "write "+name)
	}
	fmt.Printf("imported %d carapace specs\n", len(names))
}

// existingNames returns every top-level name and alias already in specs/.
func existingNames() map[string]bool {
	files, err := filepath.Glob(filepath.Join("specs", "*.json"))
	check(err, "glob specs")
	names := map[string]bool{}
	for _, f := range files {
		names[strings.TrimSuffix(filepath.Base(f), ".json")] = true
		data, err := os.ReadFile(f)
		check(err, "read "+f)
		var s struct{ Name json.RawMessage }
		check(json.Unmarshal(data, &s), "parse "+f)
		var one string
		var many []string
		if json.Unmarshal(s.Name, &one) == nil {
			names[one] = true
		} else if json.Unmarshal(s.Name, &many) == nil {
			for _, n := range many {
				names[n] = true
			}
		}
	}
	return names
}

func convert(c cpCommand) spec {
	s := spec{Name: nameValue(append([]string{c.Name}, c.Aliases...)), Description: c.Short}
	for _, sub := range c.Commands {
		s.Subcommands = append(s.Subcommands, convert(sub))
	}
	// The export repeats persistent flags among the local ones; keep one copy.
	seen := map[string]bool{}
	add := func(f cpFlag, persistent bool) {
		key := f.Shorthand + "\x00" + f.Longhand
		if !seen[key] {
			seen[key] = true
			s.Options = append(s.Options, convertFlag(f, persistent))
		}
	}
	for _, f := range c.PersistentFlags {
		add(f, true)
	}
	for _, f := range c.LocalFlags {
		add(f, false)
	}
	return s
}

func convertFlag(f cpFlag, persistent bool) opt {
	var names []string
	// A multi-letter shorthand is a non-POSIX single-dash flag such as -name.
	if f.Shorthand != "" {
		names = append(names, "-"+f.Shorthand)
	}
	if f.Longhand != "" {
		names = append(names, "--"+f.Longhand)
	}
	o := opt{Name: nameValue(names), Description: f.Usage, IsPersistent: persistent}
	switch f.Type {
	case "bool":
		return o
	case "count":
		o.IsRepeatable = true
		return o
	}
	o.IsRepeatable = strings.HasSuffix(f.Type, "Slice") || strings.HasSuffix(f.Type, "Array")
	label := f.Longhand
	if label == "" {
		label = f.Shorthand
	}
	a := &arg{Name: label, IsOptional: f.NoOptDefVal != ""}
	hint := strings.NewReplacer("-", " ", "_", " ").Replace(label) + " " + f.Usage
	switch {
	case dirWords.MatchString(hint):
		a.Template = "folders"
	case fileWords.MatchString(hint):
		a.Template = "filepaths"
	}
	o.Args = a
	return o
}

func nameValue(names []string) any {
	if len(names) == 1 {
		return names[0]
	}
	return names
}

func check(err error, what string) {
	if err != nil {
		fmt.Fprintf(os.Stderr, "importcarapace: %s: %v\n", what, err)
		os.Exit(1)
	}
}
