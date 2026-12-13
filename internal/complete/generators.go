package complete

// Generator produces dynamic suggestions in the given working directory.
type Generator func(cwd string) []Suggestion

// RequestGenerator produces dynamic suggestions that depend on the command
// line already typed, such as a namespace selected earlier in the input.
type RequestGenerator func(req Request, query string) []Suggestion

var builtinRequestGenerators = map[string]RequestGenerator{}
var builtinGenerators = map[string]Generator{}

// Command-scoped generators prevent generic upstream generator names like
// "list", "projects", "ls", or "status" from forcing a central switch table.
var scopedRequestGenerators = map[string]map[string]RequestGenerator{}
var scopedGenerators = map[string]map[string]Generator{}

func registerGenerator(fn Generator, names ...string) {
	for _, name := range names {
		if _, exists := builtinGenerators[name]; exists {
			panic("duplicate completion generator registration: " + name)
		}
		builtinGenerators[name] = fn
	}
}

func registerRequestGenerator(fn RequestGenerator, names ...string) {
	for _, name := range names {
		if _, exists := builtinRequestGenerators[name]; exists {
			panic("duplicate completion request generator registration: " + name)
		}
		builtinRequestGenerators[name] = fn
	}
}

func registerCommandGenerator(commands []string, fn Generator, names ...string) {
	for _, cmd := range commands {
		if scopedGenerators[cmd] == nil {
			scopedGenerators[cmd] = map[string]Generator{}
		}
		for _, name := range names {
			if _, exists := scopedGenerators[cmd][name]; exists {
				panic("duplicate scoped completion generator registration: " + cmd + ":" + name)
			}
			scopedGenerators[cmd][name] = fn
		}
	}
}

func registerCommandRequestGenerator(commands []string, fn RequestGenerator, names ...string) {
	for _, cmd := range commands {
		if scopedRequestGenerators[cmd] == nil {
			scopedRequestGenerators[cmd] = map[string]RequestGenerator{}
		}
		for _, name := range names {
			if _, exists := scopedRequestGenerators[cmd][name]; exists {
				panic("duplicate scoped completion request generator registration: " + cmd + ":" + name)
			}
			scopedRequestGenerators[cmd][name] = fn
		}
	}
}

func hasRegisteredGenerator(name string) bool {
	if builtinGenerators[name] != nil || builtinRequestGenerators[name] != nil {
		return true
	}
	for _, byName := range scopedGenerators {
		if byName[name] != nil {
			return true
		}
	}
	for _, byName := range scopedRequestGenerators {
		if byName[name] != nil {
			return true
		}
	}
	return false
}
