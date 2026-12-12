package complete

import (
	"strings"
	"testing"
	"time"
)

func TestCacheRememberPersistsWithinTTL(t *testing.T) {
	t.Setenv("WAZGO_CACHE_DIR", t.TempDir())
	t.Setenv("WAZGO_COMPLETION_CACHE", "")
	calls := 0
	produced := "first"
	produce := func() string {
		calls++
		return produced
	}
	if got := cacheRemember("test-key", time.Minute, produce); got != "first" {
		t.Fatalf("first cacheRemember = %q", got)
	}
	produced = "second"
	if got := cacheRemember("test-key", time.Minute, produce); got != "first" {
		t.Fatalf("cached cacheRemember = %q, want first", got)
	}
	if calls != 1 {
		t.Fatalf("producer called %d times, want 1", calls)
	}
}

func TestCacheRememberPreservesNonUTF8Output(t *testing.T) {
	t.Setenv("WAZGO_CACHE_DIR", t.TempDir())
	t.Setenv("WAZGO_COMPLETION_CACHE", "")
	want := "a\x00\xffb"
	calls := 0
	produce := func() string {
		calls++
		return want
	}
	if got := cacheRemember("binary-key", time.Minute, produce); got != want {
		t.Fatalf("first cacheRemember = %q", got)
	}
	produce = func() string {
		calls++
		return "different"
	}
	if got := cacheRemember("binary-key", time.Minute, produce); got != want {
		t.Fatalf("cached cacheRemember = %q, want %q", got, want)
	}
	if calls != 1 {
		t.Fatalf("producer called %d times, want 1", calls)
	}
}

func TestCacheRememberCanBeDisabled(t *testing.T) {
	t.Setenv("WAZGO_CACHE_DIR", t.TempDir())
	t.Setenv("WAZGO_COMPLETION_CACHE", "0")
	calls := 0
	produce := func() string {
		calls++
		return "value"
	}
	cacheRemember("disabled-key", time.Minute, produce)
	cacheRemember("disabled-key", time.Minute, produce)
	if calls != 2 {
		t.Fatalf("producer called %d times with cache disabled, want 2", calls)
	}
}

func TestCommandOutputGenerator(t *testing.T) {
	gen := commandOutputGenerator(commandOutputSpec{
		description: "go version",
		command:     "go",
		args:        []string{"version"},
	})
	res := gen(t.TempDir())
	if len(res) == 0 || !strings.HasPrefix(res[0].Value, "go version") {
		t.Fatalf("expected go version output, got %v", values(res))
	}
}
