package complete

import (
	"encoding/json"
	"strings"
)

// Spec is a normalized command completion signature.
type Spec struct {
	Names                 []string // first is canonical, rest are aliases
	Description           string
	Args                  []Arg
	Options               []Opt
	Subcommands           []*Spec
	Hidden                bool
	Priority              int
	AlwaysCaseInsensitive bool
}

// Arg is a positional or option argument.
type Arg struct {
	Name        string
	Description string
	IsOptional  bool
	IsVariadic  bool
	IsCommand   bool
	Templates   []string // "filepaths", "folders"
	Generators  []string // dynamic generator names (best-effort builtin set)
	Suggestions []StaticSuggestion
}

// Opt is a flag/option.
type Opt struct {
	Names        []string
	Description  string
	Args         []Arg
	Required     bool
	Hidden       bool
	IsPersistent bool
	IsRepeatable bool
	ExclusiveOn  []string
	Priority     int
}

// IsSwitch reports whether the option takes no argument.
func (o Opt) IsSwitch() bool { return len(o.Args) == 0 }

// TakesSeparateValue reports whether the option can consume the next shell
// word as its value. Fig-style specs do not encode whether optional values
// must be attached, so the engine treats those words as ambiguous rather
// than hiding either interpretation.
func (o Opt) TakesSeparateValue() bool { return len(o.Args) > 0 }

// HasOptionalSeparateValue reports whether a following word may either be the
// option's value or a positional argument. Boolean-style options are ambiguous
// because some parsers accept `--flag value` while others require
// `--flag=value`; offering both completions is safer than hiding either.
func (o Opt) HasOptionalSeparateValue() bool {
	if len(o.Args) != 1 {
		return false
	}
	arg := o.Args[0]
	if arg.IsOptional {
		return true
	}
	if len(arg.Suggestions) != 2 {
		return false
	}
	values := map[string]bool{}
	for _, s := range arg.Suggestions {
		values[strings.ToLower(s.Name)] = true
	}
	return values["true"] && values["false"]
}

// StaticSuggestion is a literal suggestion from the spec.
type StaticSuggestion struct {
	Name        string
	Description string
	Priority    int
}

// --- Fig-style JSON decoding -----------------------------------------------

type rawSpec struct {
	Name         json.RawMessage `json:"name"`
	Description  string          `json:"description"`
	Args         json.RawMessage `json:"args"`
	Options      []rawOpt        `json:"options"`
	Subcommands  []rawSpec       `json:"subcommands"`
	Hidden       bool            `json:"hidden"`
	Priority     int             `json:"priority"`
	Requires     []string        `json:"requires"`
	ParserDirect struct {
		FlagsArePosixNoncompliant bool `json:"flagsArePosixNoncompliant"`
		FlagsMatchUniquePrefix    bool `json:"flagsMatchUniquePrefix"`
		AlwaysCaseInsensitive     bool `json:"alwaysCaseInsensitive"`
	} `json:"parserDirectives"`
}

type rawOpt struct {
	Name         json.RawMessage `json:"name"`
	Description  string          `json:"description"`
	Args         json.RawMessage `json:"args"`
	Required     any             `json:"required"`
	Hidden       bool            `json:"hidden"`
	IsPersistent bool            `json:"isPersistent"`
	IsRepeatable any             `json:"isRepeatable"`
	ExclusiveOn  []string        `json:"exclusiveOn"`
	Priority     int             `json:"priority"`
}

type rawArg struct {
	Name         string          `json:"name"`
	DisplayName  string          `json:"displayName"`
	Description  string          `json:"description"`
	IsOptional   bool            `json:"isOptional"`
	IsVariadic   bool            `json:"isVariadic"`
	IsCommand    bool            `json:"isCommand"`
	IsScript     bool            `json:"isScript"`
	Template     json.RawMessage `json:"template"`
	Generator    json.RawMessage `json:"generators"`
	GeneratorRef json.RawMessage `json:"generatorName"`
	Suggestions  json.RawMessage `json:"suggestions"`
}

func parseNames(raw json.RawMessage) []string {
	if len(raw) == 0 {
		return nil
	}
	var one string
	if json.Unmarshal(raw, &one) == nil {
		return []string{one}
	}
	var many []string
	if json.Unmarshal(raw, &many) == nil {
		return many
	}
	return nil
}

func parseStringList(raw json.RawMessage) []string {
	if len(raw) == 0 {
		return nil
	}
	var one string
	if json.Unmarshal(raw, &one) == nil {
		return []string{one}
	}
	var many []string
	if json.Unmarshal(raw, &many) == nil {
		return many
	}
	return nil
}

func parseGeneratorNames(raw json.RawMessage) []string {
	if len(raw) == 0 {
		return nil
	}
	// forms: "name", {generatorName:"name"}, [{generatorName:...}, ...]
	var one string
	if json.Unmarshal(raw, &one) == nil {
		return []string{one}
	}
	var obj struct {
		GeneratorName string `json:"generatorName"`
	}
	if json.Unmarshal(raw, &obj) == nil && obj.GeneratorName != "" {
		return []string{obj.GeneratorName}
	}
	var arr []json.RawMessage
	if json.Unmarshal(raw, &arr) == nil {
		var out []string
		for _, item := range arr {
			out = append(out, parseGeneratorNames(item)...)
		}
		return out
	}
	return nil
}

func parseSuggestions(raw json.RawMessage) []StaticSuggestion {
	if len(raw) == 0 {
		return nil
	}
	var arr []json.RawMessage
	if json.Unmarshal(raw, &arr) != nil {
		return nil
	}
	var out []StaticSuggestion
	for _, item := range arr {
		var s string
		if json.Unmarshal(item, &s) == nil {
			out = append(out, StaticSuggestion{Name: s})
			continue
		}
		var obj struct {
			Name        json.RawMessage `json:"name"`
			Description string          `json:"description"`
			Priority    int             `json:"priority"`
		}
		if json.Unmarshal(item, &obj) == nil {
			for _, n := range parseNames(obj.Name) {
				out = append(out, StaticSuggestion{Name: n, Description: obj.Description, Priority: obj.Priority})
			}
		}
	}
	return out
}

func parseArgs(raw json.RawMessage) []Arg {
	if len(raw) == 0 {
		return nil
	}
	var items []json.RawMessage
	var arr []json.RawMessage
	if json.Unmarshal(raw, &arr) == nil {
		items = arr
	} else {
		items = []json.RawMessage{raw}
	}
	var out []Arg
	for _, item := range items {
		var ra rawArg
		if json.Unmarshal(item, &ra) != nil {
			continue
		}
		name := ra.Name
		if name == "" {
			name = ra.DisplayName
		}
		arg := Arg{
			Name:        name,
			Description: ra.Description,
			IsOptional:  ra.IsOptional,
			IsVariadic:  ra.IsVariadic,
			IsCommand:   ra.IsCommand,
			Templates:   parseStringList(ra.Template),
			Generators:  append(parseGeneratorNames(ra.Generator), parseStringList(ra.GeneratorRef)...),
			Suggestions: parseSuggestions(ra.Suggestions),
		}
		// Fig's isScript marks a script or source path (`go run ./main.go`,
		// `deno run`); with no other source of values, complete paths.
		if ra.IsScript && len(arg.Templates) == 0 && len(arg.Generators) == 0 && len(arg.Suggestions) == 0 {
			arg.Templates = []string{"filepaths"}
		}
		out = append(out, arg)
	}
	return out
}

func parseSpec(data []byte) (*Spec, error) {
	var rs rawSpec
	if err := json.Unmarshal(data, &rs); err != nil {
		return nil, err
	}
	return convertSpec(&rs), nil
}

func parseRepeatable(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case float64:
		return x > 1
	case int:
		return x > 1
	}
	return false
}

func convertSpec(rs *rawSpec) *Spec {
	s := &Spec{
		Names:                 parseNames(rs.Name),
		Description:           rs.Description,
		Args:                  parseArgs(rs.Args),
		Hidden:                rs.Hidden,
		Priority:              rs.Priority,
		AlwaysCaseInsensitive: rs.ParserDirect.AlwaysCaseInsensitive,
	}
	for _, ro := range rs.Options {
		req := false
		switch v := ro.Required.(type) {
		case bool:
			req = v
		}
		s.Options = append(s.Options, Opt{
			Names:        parseNames(ro.Name),
			Description:  ro.Description,
			Args:         parseArgs(ro.Args),
			Required:     req,
			Hidden:       ro.Hidden,
			IsPersistent: ro.IsPersistent,
			IsRepeatable: parseRepeatable(ro.IsRepeatable),
			ExclusiveOn:  ro.ExclusiveOn,
			Priority:     ro.Priority,
		})
	}
	for i := range rs.Subcommands {
		s.Subcommands = append(s.Subcommands, convertSpec(&rs.Subcommands[i]))
	}
	return s
}

// CanonicalName is the spec's primary name.
func (s *Spec) CanonicalName() string {
	if len(s.Names) == 0 {
		return ""
	}
	return s.Names[0]
}

// matchesName reports whether token is one of the spec's names.
func (s *Spec) matchesName(token string) bool {
	for _, n := range s.Names {
		if strings.EqualFold(n, token) {
			return true
		}
	}
	return false
}
