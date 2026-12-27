package eval

import (
	"context"
	"fmt"
	"strings"
	"sync"
)

// BudgetTracker enforces an optional maximum spend in USD across concurrent trials
// using atomic pre-call reservations. When in-flight reservations temporarily fill
// the remaining budget, workers wait for Settle() (or context cancellation) instead
// of prematurely aborting a run whose actual spend is well below the cap.
type BudgetTracker struct {
	mu           sync.Mutex
	cond         *sync.Cond
	maxUSD       *float64
	spentUSD     float64
	reservedUSD  float64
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
	b := &BudgetTracker{
		maxUSD:     limit,
		spentKnown: true,
	}
	b.cond = sync.NewCond(&b.mu)
	return b, nil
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

// Reserve atomically reserves estimatedMaxUSD before launching a trial so concurrent
// workers cannot exceed maxUSD in flight. If spentUSD + estimatedMaxUSD alone exceeds
// maxUSD, it fails immediately; if only in-flight reservations block it, Reserve waits
// for Settle() or ctx cancellation.
func (b *BudgetTracker) Reserve(ctx context.Context, estimatedMaxUSD *float64) (float64, error) {
	if b == nil || b.maxUSD == nil {
		return 0, nil
	}
	var est float64
	if estimatedMaxUSD != nil && nonNegativeFinite(*estimatedMaxUSD) {
		est = *estimatedMaxUSD
	}

	var stopWake func() bool
	if ctx != nil {
		stopWake = context.AfterFunc(ctx, func() {
			b.mu.Lock()
			b.cond.Broadcast()
			b.mu.Unlock()
		})
		defer stopWake()
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	for {
		if b.exceeded {
			return 0, NewError(ErrorKindBudgetExceeded, b.exceedReason)
		}
		if ctx != nil && ctx.Err() != nil {
			return 0, WrapError(ErrorKindCancelled, fmt.Sprintf("budget wait cancelled: %v", ctx.Err()), ctx.Err())
		}
		if b.spentUSD+b.reservedUSD+est <= *b.maxUSD+1e-12 {
			b.reservedUSD += est
			return est, nil
		}
		// If even without any in-flight reservations this trial cannot fit, abort immediately.
		if b.reservedUSD <= 1e-12 || b.spentUSD+est > *b.maxUSD+1e-12 {
			b.exceeded = true
			b.exceedReason = fmt.Sprintf(
				"budget exceeded before launch: spent $%.6f + reserved $%.6f + next_max $%.6f > max $%.6f",
				b.spentUSD, b.reservedUSD, est, *b.maxUSD,
			)
			b.cond.Broadcast()
			return 0, NewError(ErrorKindBudgetExceeded, b.exceedReason)
		}
		// Wait for an in-flight call to settle and free unused worst-case reservation.
		b.cond.Wait()
	}
}

// Settle releases reservedUSD, adds actual recorded cost, and wakes waiting workers.
func (b *BudgetTracker) Settle(reservedUSD float64, actualCost *float64, complete bool) error {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.reservedUSD -= reservedUSD
	if b.reservedUSD < 0 {
		b.reservedUSD = 0
	}
	if !complete || actualCost == nil || !nonNegativeFinite(*actualCost) {
		b.spentKnown = false
	}
	if actualCost != nil && nonNegativeFinite(*actualCost) {
		b.spentUSD += *actualCost
	}
	if b.maxUSD != nil && b.spentUSD > *b.maxUSD+1e-12 {
		b.exceeded = true
		b.exceedReason = fmt.Sprintf("budget exceeded: spent $%.6f > max $%.6f", b.spentUSD, *b.maxUSD)
		b.cond.Broadcast()
		return NewError(ErrorKindBudgetExceeded, b.exceedReason)
	}
	b.cond.Broadcast()
	return nil
}

// Record adds a trial or judge cost directly (without prior reservation).
func (b *BudgetTracker) Record(cost *float64) error {
	return b.Settle(0, cost, cost != nil)
}

// Snapshot returns total recorded USD and whether all costs were completely known.
func (b *BudgetTracker) Snapshot() (float64, bool) {
	if b == nil {
		return 0, true
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.spentUSD, b.spentKnown
}

// EstimateMaxTrialCost returns a conservative upper bound in USD for one trial
// when pricing and output token limits are known. Returns (0, false) otherwise.
func EstimateMaxTrialCost(v Variant, c Case, s Suite) (float64, bool) {
	var total float64
	var maxOutputBytes int
	if v.Provider == "replay" {
		rec, ok := c.Replay[v.ID]
		if !ok {
			return 0, false
		}
		if outStr, err := FormatValue(rec.Output); err == nil {
			maxOutputBytes = len(outStr)
		}
		if cUSD := Cost(v, rec); cUSD != nil {
			total += *cUSD
		} else if v.InputUSD != nil || v.OutputUSD != nil {
			return 0, false
		}
	} else {
		if v.Provider == "http" || v.InputUSD == nil || v.OutputUSD == nil || v.MaxTokens <= 0 {
			return 0, false
		}
		inStr, err := FormatValue(c.Input)
		if err != nil {
			return 0, false
		}
		// UTF-8 byte length + protocol overhead is a conservative upper bound on BPE input tokens.
		inBytes := len(v.Prompt) + len(inStr) + 256
		for _, m := range c.Messages {
			inBytes += len(m.Role) + len(m.Content) + 16
		}
		for _, ctxPassage := range c.Context {
			inBytes += len(ctxPassage) + 8
		}
		inTok := inBytes
		outTok := v.MaxTokens
		maxOutputBytes = v.MaxTokens * 4
		total += (*v.InputUSD*float64(inTok) + *v.OutputUSD*float64(outTok)) / 1e6
	}

	var judgeGraders []Grader
	for _, g := range s.Graders {
		if g.Type == "judge" {
			judgeGraders = append(judgeGraders, g)
		}
	}
	for _, g := range c.Graders {
		if g.Type == "judge" {
			judgeGraders = append(judgeGraders, g)
		}
	}
	if len(judgeGraders) > 0 {
		if s.Judge == nil || s.Judge.Provider == "http" || s.Judge.InputUSD == nil || s.Judge.OutputUSD == nil || s.Judge.MaxTokens <= 0 {
			return 0, false
		}
		inStr, _ := FormatValue(c.Input)
		expStr, _ := FormatValue(c.Expected)
		for _, g := range judgeGraders {
			rubricBytes := len(g.Rubric) + len(strings.Join(g.Criteria, "\n"))
			judgeIn := len(s.Judge.Prompt) + rubricBytes + len(inStr) + len(expStr) + maxOutputBytes + 1024
			judgeOut := s.Judge.MaxTokens
			total += (*s.Judge.InputUSD*float64(judgeIn) + *s.Judge.OutputUSD*float64(judgeOut)) / 1e6
		}
	}
	return total, true
}

// CanGuaranteeBudget reports whether every active variant and every judge grader
// (including per-case graders) has pricing and bounded max_tokens so pre-call
// reservations can prevent overshooting the budget.
func CanGuaranteeBudget(variants []Variant, cases []Case, graders []Grader, judge *Variant) (bool, string) {
	hasJudge := false
	for _, g := range graders {
		if g.Type == "judge" {
			hasJudge = true
			break
		}
	}
	if !hasJudge {
		for _, c := range cases {
			for _, g := range c.Graders {
				if g.Type == "judge" {
					hasJudge = true
					break
				}
			}
			if hasJudge {
				break
			}
		}
	}

	for _, v := range variants {
		if v.Provider == "replay" {
			continue
		}
		if v.Provider == "http" {
			return false, fmt.Sprintf("variant %q uses custom http adapter; server-side token usage cannot be bounded before call", v.ID)
		}
		if v.InputUSD == nil || v.OutputUSD == nil {
			return false, fmt.Sprintf("variant %q lacks token pricing (input_usd_per_million / output_usd_per_million)", v.ID)
		}
		if v.MaxTokens <= 0 {
			return false, fmt.Sprintf("variant %q has unbounded max_tokens (must be > 0 to bound worst-case spend)", v.ID)
		}
	}
	if hasJudge {
		if judge == nil {
			return false, "judge grader configured without judge variant"
		}
		if judge.Provider == "http" {
			return false, fmt.Sprintf("judge %q uses custom http adapter; token usage cannot be bounded before call", judge.ID)
		}
		if judge.InputUSD == nil || judge.OutputUSD == nil {
			return false, fmt.Sprintf("judge %q lacks token pricing", judge.ID)
		}
		if judge.MaxTokens <= 0 {
			return false, fmt.Sprintf("judge %q has unbounded max_tokens (must be > 0 to bound worst-case spend)", judge.ID)
		}
	}
	return true, ""
}
