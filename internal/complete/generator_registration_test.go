package complete

import "testing"

func collectSpecGenerators(spec *Spec, out map[string]bool) {
	for _, arg := range spec.Args {
		for _, name := range arg.Generators {
			out[name] = true
		}
	}
	for _, opt := range spec.Options {
		for _, arg := range opt.Args {
			for _, name := range arg.Generators {
				out[name] = true
			}
		}
	}
	for _, sub := range spec.Subcommands {
		collectSpecGenerators(sub, out)
	}
}

func TestGeneratorRegistrationsAreCompleteAndNonNil(t *testing.T) {
	if len(builtinRequestGenerators) < 16 {
		t.Fatalf("request generator registration count = %d, want at least 16", len(builtinRequestGenerators))
	}
	if len(builtinGenerators) < 161 {
		t.Fatalf("generator registration count = %d, want at least 161", len(builtinGenerators))
	}
	scopedCount := 0
	for cmd, byName := range scopedGenerators {
		for name, fn := range byName {
			if fn == nil {
				t.Fatalf("scoped generator %s:%q is nil", cmd, name)
			}
			scopedCount++
		}
	}
	for cmd, byName := range scopedRequestGenerators {
		for name, fn := range byName {
			if fn == nil {
				t.Fatalf("scoped request generator %s:%q is nil", cmd, name)
			}
			scopedCount++
		}
	}
	if scopedCount < 20 {
		t.Fatalf("scoped generator registration count = %d, want at least 20", scopedCount)
	}
	for name, fn := range builtinRequestGenerators {
		if fn == nil {
			t.Fatalf("request generator %q is nil", name)
		}
	}
	for name, fn := range builtinGenerators {
		if fn == nil {
			t.Fatalf("generator %q is nil", name)
		}
	}
}

func TestImplementedGeneratorCoverageDoesNotRegress(t *testing.T) {
	referenced := map[string]bool{}
	for _, name := range GlobalRegistry().SpecNames() {
		if spec := GlobalRegistry().Lookup(name); spec != nil {
			collectSpecGenerators(spec, referenced)
		}
	}
	implemented := 0
	for name := range referenced {
		if hasRegisteredGenerator(name) {
			implemented++
		}
	}
	if implemented < 175 {
		t.Fatalf("implemented referenced generators = %d, want at least 175", implemented)
	}
}
