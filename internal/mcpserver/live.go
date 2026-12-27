package mcpserver

import (
	"context"
	"evalcircuit/internal/eval"
	"evalcircuit/internal/netsec"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// ModelPrice is what the operator pays for a model, in USD per million tokens.
type ModelPrice struct{ Input, Output float64 }

// ParseModelPrices reads <model>=<input>/<output> entries, in USD per million tokens.
func ParseModelPrices(entries []string) (map[string]ModelPrice, error) {
	prices := map[string]ModelPrice{}
	for _, entry := range entries {
		at := strings.LastIndex(entry, "=")
		if at < 1 {
			return nil, fmt.Errorf("invalid --model %q: use <model>=<input>/<output> in USD per million tokens", entry)
		}
		in, out, ok := strings.Cut(entry[at+1:], "/")
		input, errIn := strconv.ParseFloat(in, 64)
		output, errOut := strconv.ParseFloat(out, 64)
		if !ok || errIn != nil || errOut != nil || !validPrice(input) || !validPrice(output) {
			return nil, fmt.Errorf("invalid price in --model %q: use <input>/<output> in USD per million tokens", entry)
		}
		prices[strings.TrimSpace(entry[:at])] = ModelPrice{Input: input, Output: output}
	}
	return prices, nil
}

func validPrice(x float64) bool { return x >= 0 && x <= 1e6 && !math.IsNaN(x) }

// LiveConfig lets the server call models. Every field comes from the person who
// starts the server. The assistant can choose none of them.
type LiveConfig struct {
	Policy      netsec.NetworkPolicy
	Credentials netsec.CredentialResolver
	HTTPClient  *http.Client
	Models      map[string]ModelPrice
	BudgetUSD   float64
}

func (c *LiveConfig) check() error {
	switch {
	case c.Policy == nil:
		return fmt.Errorf("live runs need a network policy")
	case len(c.Models) == 0:
		return fmt.Errorf("live runs need at least one --model <model>=<input>/<output>")
	case !(c.BudgetUSD > 0) || math.IsInf(c.BudgetUSD, 0):
		return fmt.Errorf("live runs need --max-budget-usd greater than 0")
	}
	return nil
}

// liveRunner spends at most one budget for as long as the server runs.
type liveRunner struct {
	cfg   LiveConfig
	mu    sync.Mutex
	spent float64
}

func (l *liveRunner) modelNames() string {
	names := make([]string, 0, len(l.cfg.Models))
	for name := range l.cfg.Models {
		names = append(names, name)
	}
	sort.Strings(names)
	return strings.Join(names, ", ")
}

// price replaces the prices written in the suite, which the assistant can edit,
// with those of the operator. Without this a suite could declare a price of
// zero and get past the budget.
func (l *liveRunner) price(v eval.Variant) (eval.Variant, error) {
	if v.Provider == "replay" {
		return v, nil
	}
	if v.Provider == "http" {
		return v, fmt.Errorf("%q calls a program of yours, whose cost cannot be known in advance; run it from the terminal with the commands of production_handoff", v.ID)
	}
	p, ok := l.cfg.Models[v.Model]
	if !ok {
		return v, fmt.Errorf("%q uses model %q, which the user has not allowed; allowed: %s", v.ID, v.Model, l.modelNames())
	}
	if v.MaxTokens <= 0 {
		return v, fmt.Errorf("%q needs max_tokens, to know the highest cost in advance", v.ID)
	}
	v.InputUSD, v.OutputUSD = &p.Input, &p.Output
	return v, nil
}

// prepare returns the suite with the operator's prices and the most the run can cost.
func (l *liveRunner) prepare(s eval.Suite, split, variant string) (eval.Suite, float64, int, error) {
	variants := []eval.Variant{}
	for _, v := range s.Variants {
		if variant != "" && v.ID != variant {
			continue
		}
		priced, err := l.price(v)
		if err != nil {
			return s, 0, 0, err
		}
		variants = append(variants, priced)
	}
	if len(variants) == 0 {
		return s, 0, 0, fmt.Errorf("variant %q not found", variant)
	}
	s.Variants = variants
	if s.Judge != nil && usesJudge(s, split) {
		judge, err := l.price(*s.Judge)
		if err != nil {
			return s, 0, 0, fmt.Errorf("judge: %w", err)
		}
		s.Judge = &judge
	}
	most, trials := 0.0, 0
	for _, v := range s.Variants {
		for _, c := range s.Cases {
			if !inSplit(c, split) {
				continue
			}
			cost, ok := eval.EstimateMaxTrialCost(v, c, s)
			if !ok {
				return s, 0, 0, fmt.Errorf("the highest cost of %q on case %q cannot be known", v.ID, c.ID)
			}
			most += cost * float64(s.Repeats)
			trials += s.Repeats
		}
	}
	return s, most, trials, nil
}

func inSplit(c eval.Case, split string) bool {
	return split == "all" && c.Split != "live" || c.Split == split
}

func usesJudge(s eval.Suite, split string) bool {
	for _, g := range s.Graders {
		if g.Type == "judge" {
			return true
		}
	}
	for _, c := range s.Cases {
		if !inSplit(c, split) {
			continue
		}
		for _, g := range c.Graders {
			if g.Type == "judge" {
				return true
			}
		}
	}
	return false
}

type liveEstimate struct {
	Started      bool    `json:"started"`
	MaxCostUSD   float64 `json:"max_cost_usd"`
	RemainingUSD float64 `json:"remaining_budget_usd"`
	Trials       int     `json:"trials"`
	NextAction   string  `json:"next_action"`
}

// run returns an estimate, without spending, unless approved covers the highest cost.
func (l *liveRunner) run(ctx context.Context, s eval.Suite, opt eval.Options, approved float64) (*eval.Report, *liveEstimate, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	s, most, trials, err := l.prepare(s, opt.Split, opt.Variant)
	if err != nil {
		return nil, nil, err
	}
	remaining := math.Max(0, l.cfg.BudgetUSD-l.spent)
	if most > remaining {
		return nil, nil, fmt.Errorf("this run could cost up to $%.4f and $%.4f of the budget is left; use fewer cases, one variant or a lower max_tokens", most, remaining)
	}
	if approved < most {
		return nil, &liveEstimate{
			MaxCostUSD: roundUp(most), RemainingUSD: remaining, Trials: trials,
			NextAction: "Nothing was spent. Tell the user the highest cost and ask if they agree. Only after a yes, call run_live again with approved_cost_usd set to max_cost_usd.",
		}, nil
	}

	opt.AllowNetwork = true
	opt.NetworkPolicy = l.cfg.Policy
	opt.Credentials = l.cfg.Credentials
	opt.HTTPClient = l.cfg.HTTPClient
	opt.MaxRetries = 0 // A retry can be billed and is not part of the estimate.
	opt.MaxBudgetUSD = &remaining
	report, err := eval.Run(ctx, s, opt)
	if err != nil {
		if kind := eval.ErrorKindOf(err); kind != eval.ErrorKindConfig && kind != eval.ErrorKindIntegrity {
			l.spent += most // Calls may have been made. Count the highest cost.
		}
		return nil, nil, err
	}
	l.spent += knownCost(report, most)
	return &report, nil, nil
}

// knownCost is the cost of the run, or the highest possible one when any part
// is unknown. A failed call leaves the cost of its variant unknown.
func knownCost(r eval.Report, most float64) float64 {
	total := 0.0
	for _, s := range r.Stats {
		if s.Provider == "replay" && s.Cost == nil {
			continue
		}
		if s.Cost == nil {
			return most
		}
		total += *s.Cost
	}
	return math.Max(0, total)
}

// roundUp keeps the number short without going below the real one.
func roundUp(x float64) float64 { return math.Ceil(x*1e6) / 1e6 }

func (l *liveRunner) remaining() float64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return math.Max(0, l.cfg.BudgetUSD-l.spent)
}
