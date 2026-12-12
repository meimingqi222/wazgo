package complete

import (
	"embed"
	"io/fs"
	"strings"
	"sync"
)

//go:embed specs/*.json
var specFS embed.FS

// Registry lazily loads embedded command specs.
type Registry struct {
	mu    sync.Mutex
	specs map[string]*Spec
	names []string // all top-level spec names
}

var global = newRegistry()

func newRegistry() *Registry {
	r := &Registry{specs: map[string]*Spec{}}
	entries, err := fs.ReadDir(specFS, "specs")
	if err != nil {
		return r
	}
	for _, e := range entries {
		name := strings.TrimSuffix(e.Name(), ".json")
		r.names = append(r.names, name)
	}
	return r
}

// GlobalRegistry returns the shared spec registry.
func GlobalRegistry() *Registry { return global }

// SpecNames lists all embedded top-level command names.
func (r *Registry) SpecNames() []string { return r.names }

// Lookup returns the spec for a command name, lazily parsing it.
func (r *Registry) Lookup(command string) *Spec {
	command = strings.TrimSuffix(command, ".exe")
	r.mu.Lock()
	defer r.mu.Unlock()
	if s, ok := r.specs[command]; ok {
		return s
	}
	if s, ok := r.specs[strings.ToLower(command)]; ok {
		return s
	}
	data, err := specFS.ReadFile("specs/" + command + ".json")
	if err != nil {
		// PowerShell cmdlets are conventionally typed with capitals while the
		// imported signature files use lowercase names.
		lower := strings.ToLower(command)
		if lower == command {
			return nil
		}
		data, err = specFS.ReadFile("specs/" + lower + ".json")
		if err != nil {
			return nil
		}
		command = lower
	}
	s, err := parseSpec(data)
	if err != nil {
		return nil
	}
	r.specs[command] = s
	return s
}
