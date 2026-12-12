package complete

// Generator produces dynamic suggestions in the given working directory.
type Generator func(cwd string) []Suggestion

// RequestGenerator produces dynamic suggestions that depend on the command
// line already typed, such as a namespace selected earlier in the input.
type RequestGenerator func(req Request, query string) []Suggestion

var builtinRequestGenerators = map[string]RequestGenerator{}
var builtinGenerators = map[string]Generator{}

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
