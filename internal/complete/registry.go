package complete

import (
	"archive/zip"
	"bytes"
	_ "embed"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

//go:generate go run packspecs.go

//go:embed specs.zip
var specsZip []byte

// Registry lazily loads embedded and optional user-supplied command specs.
type Registry struct {
	mu       sync.Mutex
	specs    map[string]*Spec
	names    []string // all top-level spec names (sorted, unique)
	zipFiles map[string]*zip.File
	extFiles map[string]string // lower/canonical name -> file path on disk
}

var (
	globalOnce sync.Once
	global     *Registry
)

// DefaultExternalSpecsDir returns the primary user-customizable specs directory.
func DefaultExternalSpecsDir() string {
	dirs := defaultUserSpecDirs()
	if len(dirs) > 0 {
		return dirs[0]
	}
	return ""
}

// Register injects a parsed spec directly into the registry (primarily for tests/plugins).
func (r *Registry) Register(spec *Spec) {
	if spec == nil || len(spec.Names) == 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.specs == nil {
		r.specs = map[string]*Spec{}
	}
	for _, n := range spec.Names {
		r.specs[n] = spec
		r.specs[strings.ToLower(n)] = spec
	}
	canonical := spec.CanonicalName()
	for _, existing := range r.names {
		if existing == canonical {
			return
		}
	}
	r.names = append(r.names, canonical)
	sort.Strings(r.names)
}

func defaultUserSpecDirs() []string {
	if env := os.Getenv("WAZGO_SPECS_DIR"); env != "" {
		var dirs []string
		for _, p := range filepath.SplitList(env) {
			if p = strings.TrimSpace(p); p != "" {
				dirs = append(dirs, p)
			}
		}
		return dirs
	}
	if dir, err := os.UserConfigDir(); err == nil && dir != "" {
		return []string{filepath.Join(dir, "wazgo", "specs")}
	}
	return nil
}

// NewRegistryWithDirs builds a Registry backed by the embedded spec archive
// plus optional external directories whose *.json files override or extend the
// built-in specs (earlier directories take precedence).
func NewRegistryWithDirs(extraDirs ...string) *Registry {
	r := &Registry{
		specs:    map[string]*Spec{},
		zipFiles: map[string]*zip.File{},
		extFiles: map[string]string{},
	}
	seen := map[string]bool{}
	addName := func(name string) {
		if name == "" || seen[name] {
			return
		}
		seen[name] = true
		r.names = append(r.names, name)
	}

	if zr, err := zip.NewReader(bytes.NewReader(specsZip), int64(len(specsZip))); err == nil {
		for _, f := range zr.File {
			if !strings.HasSuffix(f.Name, ".json") {
				continue
			}
			name := strings.TrimSuffix(f.Name, ".json")
			r.zipFiles[name] = f
			addName(name)
		}
	}

	for _, dir := range extraDirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
				continue
			}
			name := strings.TrimSuffix(e.Name(), ".json")
			if _, exists := r.extFiles[name]; !exists {
				r.extFiles[name] = filepath.Join(dir, e.Name())
			}
			lower := strings.ToLower(name)
			if _, exists := r.extFiles[lower]; !exists {
				r.extFiles[lower] = filepath.Join(dir, e.Name())
			}
			addName(name)
		}
	}

	sort.Strings(r.names)
	return r
}

// GlobalRegistry returns the shared spec registry, initialized lazily on first use.
func GlobalRegistry() *Registry {
	globalOnce.Do(func() {
		global = NewRegistryWithDirs(defaultUserSpecDirs()...)
	})
	return global
}

// SpecNames lists all embedded and user-supplied top-level command names.
func (r *Registry) SpecNames() []string { return r.names }

func (r *Registry) readRawSpec(command string) (string, []byte, bool) {
	if path, ok := r.extFiles[command]; ok {
		if data, err := readFileLimit(path, maxCompletionFileSize*4); err == nil {
			return command, data, true
		}
	}
	lower := strings.ToLower(command)
	if lower != command {
		if path, ok := r.extFiles[lower]; ok {
			if data, err := readFileLimit(path, maxCompletionFileSize*4); err == nil {
				return lower, data, true
			}
		}
	}
	if f, ok := r.zipFiles[command]; ok {
		if data, err := readZipFile(f); err == nil {
			return command, data, true
		}
	}
	if lower != command {
		// PowerShell cmdlets are conventionally typed with capitals while the
		// imported signature files use lowercase names.
		if f, ok := r.zipFiles[lower]; ok {
			if data, err := readZipFile(f); err == nil {
				return lower, data, true
			}
		}
	}
	return "", nil, false
}

func readZipFile(f *zip.File) ([]byte, error) {
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	return io.ReadAll(rc)
}

// Lookup returns the spec for a command name, lazily parsing it.
func (r *Registry) Lookup(command string) *Spec {
	command = strings.TrimSuffix(command, ".exe")
	r.mu.Lock()
	defer r.mu.Unlock()
	if s, ok := r.specs[command]; ok {
		return s
	}
	lower := strings.ToLower(command)
	if s, ok := r.specs[lower]; ok {
		return s
	}
	key, data, ok := r.readRawSpec(command)
	if !ok {
		return nil
	}
	s, err := parseSpec(data)
	if err != nil {
		return nil
	}
	r.specs[key] = s
	return s
}
