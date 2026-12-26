package eval

import (
	"fmt"
	"sync"
)

// BudgetTracker enforces an optional maximum spend in USD across concurrent trials.
// When pricing or token usage is missing, SpentKnown becomes false so callers do not
// claim a guaranteed hard cap without reliable cost data.
type BudgetTracker struct {
	mu           sync.Mutex
	maxUSD       *float64
	spentUSD     float64
	spentKnown   bool
	exceeded     bool
	exceedReason string
}

// NewBudgetTracker creates a thread-safe BudgetTracker. Passing nil disables the hard cap.
func NewBudgetTracker(maxUSD *float64) (*BudgetTracker, error) {
	if maxUSD != nil && !bounded(*maxUSD, 0, 1e9) {
		return nil, NewError(ErrorKindConfig, "max_budget_usd must be finite and >= 0")
	}
	var limit *float64
	if maxUSD != nil {
		x := *maxUSD
		limit = &x
	}
	return &BudgetTracker{
		maxUSD:     limit,
		spentKnown: true,
	}, nil
}

// Check returns a typed ErrorKindBudgetExceeded error if the cap has already been exceeded.
func (b *BudgetTracker) Check() error {
	if b == nil || b.maxUSD == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.exceeded {
		return NewError(ErrorKindBudgetExceeded, b.exceedReason)
	}
	return nil
}

// Record adds a trial or judge cost and reports whether the spending cap was breached.
func (b *BudgetTracker) Record(cost *float64) error {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if cost == nil {
		b.spentKnown = false
		return nil
	}
	if !nonNegativeFinite(*cost) {
		b.spentKnown = false
		return nil
	}
	b.spentUSD += *cost
	if b.maxUSD != nil && b.spentUSD > *b.maxUSD+1e-12 {
		b.exceeded = true
		b.exceedReason = fmt.Sprintf("budget exceeded: spent $%.6f > max $%.6f", b.spentUSD, *b.maxUSD)
		return NewError(ErrorKindBudgetExceeded, b.exceedReason)
	}
	return nil
}

// Snapshot returns total recorded USD and whether all costs were known.
func (b *BudgetTracker) Snapshot() (float64, bool) {
	if b == nil {
		return 0, true
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.spentUSD, b.spentKnown
}

// CanGuaranteeBudget reports whether all active network variants and judge have
// both input and output token pricing configured so cost tracking is possible.
func CanGuaranteeBudget(variants []Variant, judge *Variant, hasJudgeGrader bool) (bool, string) {
	for _, v := range variants {
		if v.Provider == "replay" {
			continue
		}
		if v.InputUSD == nil || v.OutputUSD == nil {
			return false, fmt.Sprintf("variant %q lacks token pricing (input_usd_per_million / output_usd_per_million)", v.ID)
		}
		if v.Provider == "http" {
			return false, fmt.Sprintf("variant %q uses custom http adapter; server-side token usage cannot be guaranteed before call", v.ID)
		}
	}
	if hasJudgeGrader && judge != nil {
		if judge.InputUSD == nil || judge.OutputUSD == nil {
			return false, fmt.Sprintf("judge %q lacks token pricing", judge.ID)
		}
		if judge.Provider == "http" {
			return false, fmt.Sprintf("judge %q uses custom http adapter; token usage cannot be guaranteed before call", judge.ID)
		}
	}
	return true, ""
}
