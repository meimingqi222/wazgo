// Package predict implements multi-tier next-command prediction.
//
// Tiers, highest priority first:
//   - Sequence: learned command bigrams (git commit -> git push), stemmed
//   - Workflow: deterministic follow-ups (mkdir X -> cd X, git clone -> cd dir)
//   - Retry: re-run the last failed command on an empty prompt
//   - CwdHistory: recent successful commands in the current directory
//   - LLM: model-based prediction from session context (only when enabled)
package predict

import (
	"github.com/meimingqi222/wazgo/internal/history"
	"github.com/meimingqi222/wazgo/internal/shellutil"
)

// Tier identifies the prediction source.
type Tier string

const (
	TierSequence      Tier = "sequence"
	TierWorkflow      Tier = "workflow"
	TierRetry         Tier = "retry"
	TierCwdHistory    Tier = "cwd_history"
	TierGlobalHistory Tier = "global_history"
	TierCompleter     Tier = "completer"
	TierLLM           Tier = "llm"
)

// Prediction is a predicted command with confidence and source tier.
type Prediction struct {
	Command    string
	Confidence float64
	Tier       Tier
}

// Store is the minimal history read contract required by Engine.
type Store interface {
	LastCommand(sessionID string) (string, int, bool)
	NextBySequence(prevCommand, prevKey, cwd string, limit int) []history.SequenceCandidate
	RecentByCwd(cwd, prefix string, limit int) []string
}

type globalHistoryStore interface {
	RecentGlobal(prefix string, limit int) []string
}

type ignoreStore interface {
	IsIgnored(command string) bool
}

const (
	sequenceMinConfidence = 0.15
	sequenceMinCount      = 1
	hubSequenceMinCount   = 3
)

// Engine predicts the next command from history.
type Engine struct {
	db Store
	// ValidateCommand optionally validates that a candidate command (e.g. from
	// history or sequence) still references existing local files/folders in cwd.
	ValidateCommand func(command, cwd, shell string) bool
	// CompletionFallback optionally supplies a single full-line completion when
	// the user has typed a non-empty prefix and no history tier matched.
	CompletionFallback func(prefix, cwd, shell string) string
}

func NewEngine(db Store) *Engine { return &Engine{db: db} }

func (e *Engine) isIgnored(cmd string) bool {
	if ig, ok := e.db.(ignoreStore); ok {
		return ig.IsIgnored(cmd)
	}
	return false
}

func (e *Engine) isValid(cmd, cwd, shell string) bool {
	if e.ValidateCommand == nil {
		return true
	}
	return e.ValidateCommand(cmd, cwd, shell)
}

// Predict returns the best next-command prediction, or nil.
// prefix is what the user has typed so far ("" = empty prompt).
// fast skips any slow tier; the LLM tier is handled by the caller.
func (e *Engine) Predict(sessionID, cwd, prefix string) *Prediction {
	return e.PredictForShell(sessionID, cwd, prefix, "")
}

// PredictForShell predicts the next command using shell-specific syntax rules
// (for example PowerShell quoting and backslash paths in workflow follow-ups).
func (e *Engine) PredictForShell(sessionID, cwd, prefix, shell string) *Prediction {
	last, code, hasLast := e.db.LastCommand(sessionID)
	if hasLast && code == 0 {
		if p := e.bySequence(last, cwd, prefix, shell); p != nil {
			return p
		}
		if p := e.byWorkflow(last, cwd, prefix, shell); p != nil {
			return p
		}
	}
	if p := e.byRetry(last, code, hasLast, prefix); p != nil {
		return p
	}
	if p := e.byCwd(last, hasLast, cwd, prefix, shell); p != nil {
		return p
	}
	if p := e.byGlobal(cwd, prefix, shell); p != nil {
		return p
	}
	return e.byCompleter(cwd, prefix, shell)
}

func matchesPrefix(cmd, prefix string) bool {
	return prefix == "" || (len(cmd) > len(prefix) && cmd[:len(prefix)] == prefix)
}

func (e *Engine) bySequence(last, cwd, prefix, shell string) *Prediction {
	key := shellutil.SequenceKey(last)
	if p := e.sequenceFromScope(last, key, cwd, cwd, prefix, shell); p != nil {
		return p
	}
	if p := e.sequenceFromScope(last, key, "", cwd, prefix, shell); p != nil {
		p.Confidence *= 0.7
		return p
	}
	return nil
}

func (e *Engine) sequenceFromScope(last, key, scopeCwd, currentCwd, prefix, shell string) *Prediction {
	candidates := e.db.NextBySequence(last, key, scopeCwd, 20)
	if len(candidates) == 0 {
		return nil
	}
	minCount := sequenceMinCount
	if shellutil.IsHubCommand(last) {
		minCount = hubSequenceMinCount
	}
	for _, c := range candidates {
		if c.Count < minCount || c.Total == 0 {
			continue
		}
		confidence := float64(c.Count) / float64(c.Total)
		if confidence < sequenceMinConfidence {
			continue
		}
		if !matchesPrefix(c.Command, prefix) || c.Command == prefix {
			continue
		}
		if e.isIgnored(c.Command) || !e.isValid(c.Command, currentCwd, shell) {
			continue
		}
		return &Prediction{Command: c.Command, Confidence: confidence, Tier: TierSequence}
	}
	return nil
}

func (e *Engine) byWorkflow(last, cwd, prefix, shell string) *Prediction {
	cmd := WorkflowFollowupForShell(last, cwd, shell)
	if cmd == "" || cmd == last || !matchesPrefix(cmd, prefix) || cmd == prefix || e.isIgnored(cmd) {
		return nil
	}
	return &Prediction{Command: cmd, Confidence: 0.8, Tier: TierWorkflow}
}

func (e *Engine) byRetry(last string, code int, hasLast bool, prefix string) *Prediction {
	if prefix != "" || !hasLast || code == 0 || last == "" || e.isIgnored(last) {
		return nil
	}
	return &Prediction{Command: last, Confidence: 0.55, Tier: TierRetry}
}

func (e *Engine) byCwd(last string, hasLast bool, cwd, prefix, shell string) *Prediction {
	results := e.db.RecentByCwd(cwd, prefix, 12)
	for _, candidate := range results {
		if !matchesPrefix(candidate, prefix) {
			continue
		}
		if candidate == prefix {
			continue
		}
		if prefix == "" && hasLast && candidate == last {
			continue
		}
		if e.isIgnored(candidate) || !e.isValid(candidate, cwd, shell) {
			continue
		}
		return &Prediction{Command: candidate, Confidence: 0.2, Tier: TierCwdHistory}
	}
	return nil
}

func (e *Engine) byGlobal(cwd, prefix, shell string) *Prediction {
	if prefix == "" {
		return nil
	}
	gs, ok := e.db.(globalHistoryStore)
	if !ok {
		return nil
	}
	for _, candidate := range gs.RecentGlobal(prefix, 12) {
		if !matchesPrefix(candidate, prefix) || candidate == prefix || e.isIgnored(candidate) || !e.isValid(candidate, cwd, shell) {
			continue
		}
		return &Prediction{Command: candidate, Confidence: 0.15, Tier: TierGlobalHistory}
	}
	return nil
}

func (e *Engine) byCompleter(cwd, prefix, shell string) *Prediction {
	if prefix == "" || e.CompletionFallback == nil {
		return nil
	}
	candidate := e.CompletionFallback(prefix, cwd, shell)
	if candidate == "" || candidate == prefix || e.isIgnored(candidate) {
		return nil
	}
	return &Prediction{Command: candidate, Confidence: 0.1, Tier: TierCompleter}
}
