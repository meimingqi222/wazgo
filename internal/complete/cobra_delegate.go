package complete

import (
	"context"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

const (
	cobraCompleteTimeout = 350 * time.Millisecond
	cobraCompleteTTL     = 2500 * time.Millisecond

	// Cobra ShellCompDirective bitmask flags.
	cobraDirectiveError      = 1
	cobraDirectiveNoFileComp = 4
)

// cobraCompleteCommands lists well-known Cobra-based CLIs that implement the
// standard `<cmd> __complete <args...> <toComplete>` dynamic completion protocol.
var cobraCompleteCommands = map[string]bool{
	"argocd":     true,
	"buf":        true,
	"cobra-cli":  true,
	"colima":     true,
	"cosign":     true,
	"dapr":       true,
	"flux":       true,
	"gh":         true,
	"glab":       true,
	"goreleaser": true,
	"helm":       true,
	"hugo":       true,
	"istioctl":   true,
	"k3d":        true,
	"k6":         true,
	"kind":       true,
	"kubectl":    true,
	"limactl":    true,
	"minikube":   true,
	"nerdctl":    true,
	"ollama":     true,
	"podman":     true,
	"skaffold":   true,
	"stern":      true,
	"tilt":       true,
	"trivy":      true,
	"velero":     true,
}

func isCobraCompleteEnabled(cmdKey string) bool {
	if os.Getenv("WAZGO_COBRA_COMPLETE") == "0" {
		return false
	}
	return cobraCompleteCommands[cmdKey]
}

// cobraCompleteSuggestions delegates dynamic completion to `<cmd> __complete`
// for known Cobra CLIs when static specs and builtin Go generators produce no
// argument values. Results are cached briefly and bounded by a strict timeout.
func (e *Engine) cobraCompleteSuggestions(cmd string, completedArgs []string, query, cwd string) ([]Suggestion, bool) {
	cmdKey := normalizeCommandName(cmd)
	if !isCobraCompleteEnabled(cmdKey) {
		return nil, false
	}

	args := make([]string, 0, len(completedArgs)+2)
	args = append(args, "__complete")
	args = append(args, completedArgs...)
	args = append(args, query)

	run := func() ([]Suggestion, bool) {
		var raw string
		var ok bool
		if e.CobraRunner != nil {
			raw, ok = e.CobraRunner(cmd, args, cwd)
		} else {
			raw, ok = runCobraCompleteProcess(cmd, args, cwd)
		}
		if !ok {
			return nil, false
		}
		sugs, noFileComp, valid := parseCobraCompleteOutput(raw)
		if !valid {
			return nil, false
		}
		return sugs, noFileComp
	}

	if e.DisableCache || e.CobraRunner != nil {
		return run()
	}

	cacheKey := "cobra\x00" + cmdKey + "\x00" + cwd + "\x00" + strings.Join(args, "\x1f")
	var noFile bool
	vals := defaultCache.getOrComputeGenerator(cacheKey, cobraCompleteTTL, func() []Suggestion {
		s, nf := run()
		noFile = nf
		return s
	})
	return vals, noFile
}

func runCobraCompleteProcess(cmd string, args []string, cwd string) (string, bool) {
	if _, err := exec.LookPath(cmd); err != nil {
		return "", false
	}
	ctx, cancel := context.WithTimeout(context.Background(), cobraCompleteTimeout)
	defer cancel()
	c := exec.CommandContext(ctx, cmd, args...)
	if cwd != "" {
		c.Dir = cwd
	}
	out, err := c.Output()
	if err != nil && len(out) == 0 {
		return "", false
	}
	return string(out), true
}

// parseCobraCompleteOutput parses Cobra's `__complete` stdout format:
// lines of `value[\tdescription]` terminated by a `:directive` integer line.
func parseCobraCompleteOutput(raw string) (suggestions []Suggestion, noFileComp bool, ok bool) {
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	// Trim trailing empty lines so we can locate the final `:N` directive.
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	if len(lines) == 0 {
		return nil, false, false
	}

	last := strings.TrimSpace(lines[len(lines)-1])
	if !strings.HasPrefix(last, ":") {
		return nil, false, false
	}
	directive, err := strconv.Atoi(last[1:])
	if err != nil || directive&cobraDirectiveError != 0 {
		return nil, false, false
	}
	noFileComp = directive&cobraDirectiveNoFileComp != 0

	body := lines[:len(lines)-1]
	out := make([]Suggestion, 0, len(body))
	for _, line := range body {
		if strings.TrimSpace(line) == "" {
			continue
		}
		val, desc, _ := strings.Cut(line, "\t")
		val = strings.TrimSpace(val)
		if val == "" {
			continue
		}
		typ := TypeArgument
		if strings.HasPrefix(val, "-") {
			typ = TypeOption
		} else if strings.HasSuffix(val, "/") {
			typ = TypeDirectory
		}
		out = append(out, Suggestion{
			Value:       val,
			Display:     val,
			Description: strings.TrimSpace(desc),
			Type:        typ,
		})
	}
	return out, noFileComp, true
}
