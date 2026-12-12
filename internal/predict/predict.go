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
	TierSequence   Tier = "sequence"
	TierWorkflow   Tier = "workflow"
	TierRetry      Tier = "retry"
	TierCwdHistory Tier = "cwd_history"
	TierLLM        Tier = "llm"
)

// Prediction is a predicted command with confidence and source tier.
type Prediction struct {
	Command    string
	Confidence float64
	Tier       Tier
}

const (
	sequenceMinConfidence = 0.15
	sequenceMinCount      = 1
	hubSequenceMinCount   = 3
)

// Engine predicts the next command from history.
type Engine struct {
	db *history.DB
}

func NewEngine(db *history.DB) *Engine { return &Engine{db: db} }

// Predict returns the best next-command prediction, or nil.
// prefix is what the user has typed so far ("" = empty prompt).
// fast skips any slow tier; the LLM tier is handled by the caller.
func (e *Engine) Predict(sessionID, cwd, prefix string) *Prediction {
	if p := e.bySequence(sessionID, cwd, prefix); p != nil {
		return p
	}
	if p := e.byWorkflow(sessionID, cwd, prefix); p != nil {
		return p
	}
	if p := e.byRetry(sessionID, prefix); p != nil {
		return p
	}
	return e.byCwd(sessionID, cwd, prefix)
}

func matchesPrefix(cmd, prefix string) bool {
	return prefix == "" || (len(cmd) > len(prefix) && len(cmd) >= len(prefix) && cmd[:len(prefix)] == prefix)
}

func (e *Engine) bySequence(sessionID, cwd, prefix string) *Prediction {
	last, code, ok := e.db.LastCommand(sessionID)
	if !ok || code != 0 {
		return nil
	}
	key := shellutil.SequenceKey(last)
	if p := e.sequenceFromScope(last, key, cwd, prefix); p != nil {
		return p
	}
	if p := e.sequenceFromScope(last, key, "", prefix); p != nil {
		p.Confidence *= 0.7
		return p
	}
	return nil
}

func (e *Engine) sequenceFromScope(last, key, cwd, prefix string) *Prediction {
	candidates := e.db.NextBySequence(last, key, cwd, 20)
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
		return &Prediction{Command: c.Command, Confidence: confidence, Tier: TierSequence}
	}
	return nil
}

func (e *Engine) byWorkflow(sessionID, cwd, prefix string) *Prediction {
	last, code, ok := e.db.LastCommand(sessionID)
	if !ok || code != 0 {
		return nil
	}
	cmd := WorkflowFollowup(last, cwd)
	if cmd == "" || cmd == last || !matchesPrefix(cmd, prefix) || cmd == prefix {
		return nil
	}
	return &Prediction{Command: cmd, Confidence: 0.8, Tier: TierWorkflow}
}

func (e *Engine) byRetry(sessionID, prefix string) *Prediction {
	if prefix != "" {
		return nil
	}
	last, code, ok := e.db.LastCommand(sessionID)
	if !ok || code == 0 || last == "" {
		return nil
	}
	return &Prediction{Command: last, Confidence: 0.55, Tier: TierRetry}
}

func (e *Engine) byCwd(sessionID, cwd, prefix string) *Prediction {
	results := e.db.RecentByCwd(cwd, prefix, 8)
	last, _, hasLast := e.db.LastCommand(sessionID)
	for _, candidate := range results {
		if candidate == prefix {
			continue
		}
		if prefix == "" && hasLast && candidate == last {
			continue
		}
		return &Prediction{Command: candidate, Confidence: 0.2, Tier: TierCwdHistory}
	}
	return nil
}
