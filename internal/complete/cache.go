package complete

import (
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	maxGenCacheEntries = 256
	maxDirCacheEntries = 64
	dirCacheTTL        = 250 * time.Millisecond
)

type genCacheEntry struct {
	expiresAt time.Time
	lastUsed  time.Time
	values    []Suggestion
	noFile    bool
}

type genFlight struct {
	done   chan struct{}
	values []Suggestion
	noFile bool
}

type dirEntryInfo struct {
	Name  string
	IsDir bool
}

type dirCacheEntry struct {
	expiresAt time.Time
	lastUsed  time.Time
	entries   []dirEntryInfo
}

type completionCache struct {
	genMu     sync.Mutex
	genItems  map[string]*genCacheEntry
	genFlight map[string]*genFlight

	dirMu    sync.Mutex
	dirItems map[string]*dirCacheEntry
}

func newCompletionCache() *completionCache {
	return &completionCache{
		genItems:  make(map[string]*genCacheEntry),
		genFlight: make(map[string]*genFlight),
		dirItems:  make(map[string]*dirCacheEntry),
	}
}

var defaultCache = newCompletionCache()

func generatorTTL(cmd string) time.Duration {
	switch cmd {
	case "docker", "podman", "kubectl", "helm", "k9s",
		"aws", "az", "gcloud", "gh", "glab",
		"brew", "apt", "apt-get", "winget", "scoop", "choco",
		"terraform", "tofu", "nix", "supabase":
		return 5 * time.Second
	case "git", "jj", "npm", "pnpm", "yarn", "bun", "make", "cargo", "go", "uv", "pip", "pip3", "pytest":
		return 1500 * time.Millisecond
	default:
		return 2 * time.Second
	}
}

func (c *completionCache) getOrComputeGenerator(key string, ttl time.Duration, compute func() []Suggestion) []Suggestion {
	vals, _ := c.getOrComputeGeneratorFlag(key, ttl, func() ([]Suggestion, bool) {
		return compute(), false
	})
	return vals
}

func (c *completionCache) getOrComputeGeneratorFlag(key string, ttl time.Duration, compute func() ([]Suggestion, bool)) ([]Suggestion, bool) {
	now := time.Now()
	c.genMu.Lock()
	if entry, ok := c.genItems[key]; ok && now.Before(entry.expiresAt) {
		entry.lastUsed = now
		out := entry.values
		noFile := entry.noFile
		c.genMu.Unlock()
		return out, noFile
	}
	if fl, ok := c.genFlight[key]; ok {
		c.genMu.Unlock()
		<-fl.done
		return fl.values, fl.noFile
	}
	fl := &genFlight{done: make(chan struct{})}
	c.genFlight[key] = fl
	c.genMu.Unlock()

	vals, noFile := compute()

	c.genMu.Lock()
	fl.values = vals
	fl.noFile = noFile
	close(fl.done)
	delete(c.genFlight, key)
	finished := time.Now()
	if len(c.genItems) >= maxGenCacheEntries {
		evictOldestGen(c.genItems)
	}
	c.genItems[key] = &genCacheEntry{
		expiresAt: finished.Add(ttl),
		lastUsed:  finished,
		values:    vals,
		noFile:    noFile,
	}
	c.genMu.Unlock()
	return vals, noFile
}

func evictOldestGen(m map[string]*genCacheEntry) {
	var oldestKey string
	var oldestTime time.Time
	for k, v := range m {
		if oldestKey == "" || v.lastUsed.Before(oldestTime) {
			oldestKey = k
			oldestTime = v.lastUsed
		}
	}
	if oldestKey != "" {
		delete(m, oldestKey)
	}
}

func (c *completionCache) readDir(dir string) ([]dirEntryInfo, error) {
	now := time.Now()
	c.dirMu.Lock()
	if entry, ok := c.dirItems[dir]; ok && now.Before(entry.expiresAt) {
		entry.lastUsed = now
		out := entry.entries
		c.dirMu.Unlock()
		return out, nil
	}
	c.dirMu.Unlock()

	raw, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	entries := make([]dirEntryInfo, 0, len(raw))
	for _, ent := range raw {
		isDir := ent.IsDir()
		// Follow symlinks so symlinked directories complete with a trailing slash.
		if !isDir && ent.Type()&os.ModeSymlink != 0 {
			if info, statErr := os.Stat(filepath.Join(dir, ent.Name())); statErr == nil && info.IsDir() {
				isDir = true
			}
		}
		entries = append(entries, dirEntryInfo{Name: ent.Name(), IsDir: isDir})
	}

	c.dirMu.Lock()
	if len(c.dirItems) >= maxDirCacheEntries {
		var oldestKey string
		var oldestTime time.Time
		for k, v := range c.dirItems {
			if oldestKey == "" || v.lastUsed.Before(oldestTime) {
				oldestKey = k
				oldestTime = v.lastUsed
			}
		}
		if oldestKey != "" {
			delete(c.dirItems, oldestKey)
		}
	}
	finished := time.Now()
	c.dirItems[dir] = &dirCacheEntry{
		expiresAt: finished.Add(dirCacheTTL),
		lastUsed:  finished,
		entries:   entries,
	}
	c.dirMu.Unlock()
	return entries, nil
}
