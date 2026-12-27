package eval

import (
	"context"
	"evalcircuit/internal/netsec"
	"fmt"
	"math"
	"net/http"
	"runtime"
	"runtime/debug"
	"sort"
	"sync"
	"time"
)

// Provenance records reproducibility metadata for an evaluation report.
type Provenance struct {
	EvalCircuitVersion string            `json:"evalcircuit_version"`
	VCSRevision        string            `json:"vcs_revision,omitempty"`
	GoVersion          string            `json:"go_version"`
	ExecutionMode      string            `json:"execution_mode"` // replay | realtime | batch-import | mixed
	ModelsResolved     map[string]string `json:"models_resolved,omitempty"`
}

type Trial struct {
	Variant       string     `json:"variant"`
	Case          string     `json:"case"`
	Category      string     `json:"category"`
	Repeat        int        `json:"repeat"`
	Passed        bool       `json:"passed"`
	Critical      bool       `json:"critical"`
	Error         string     `json:"error,omitempty"`
	ErrorKind     ErrorKind  `json:"error_kind,omitempty"`
	Grades        []Verdict  `json:"grades"`
	OutputHash    string     `json:"output_hash,omitempty"`
	Output        any        `json:"output,omitempty"`
	ToolCallCount int        `json:"tool_call_count,omitempty"`
	ToolCalls     []ToolCall `json:"tool_calls,omitempty"`
	Cost          *float64   `json:"cost_usd,omitempty"`
	LatencyMS     float64    `json:"latency_ms"`
	ModelResolved string     `json:"model_resolved,omitempty"`
	StopReason    string     `json:"stop_reason,omitempty"`
}
type Stats struct {
	Variant          string              `json:"variant"`
	Provider         string              `json:"provider"`
	ConfigHash       string              `json:"config_hash"`
	Total            int                 `json:"total"`
	EffectiveSamples int                 `json:"effective_samples"`
	ReplayInflation  bool                `json:"replay_inflation,omitempty"`
	Correct          int                 `json:"correct"`
	Accuracy         float64             `json:"accuracy"`
	CI95             *ConfidenceInterval `json:"ci95,omitempty"`
	CriticalFailures int                 `json:"critical_failures"`
	P95MS            float64             `json:"p95_ms"`
	Cost             *float64            `json:"total_cost_usd"`
	CostPerCorrect   *float64            `json:"cost_per_correct_usd"`
	Passed           bool                `json:"passed"`
	Reasons          []string            `json:"reasons"`
}
type Report struct {
	Version             int           `json:"version"`
	Suite               string        `json:"suite"`
	Split               string        `json:"split"`
	DatasetHash         string        `json:"dataset_hash"`
	GradingHash         string        `json:"grading_hash"`
	PolicyHash          string        `json:"policy_hash,omitempty"`
	Timestamp           time.Time     `json:"timestamp"`
	DurationMS          float64       `json:"duration_ms,omitempty"`
	Floor               float64       `json:"floor"`
	GatePassed          bool          `json:"gate_passed"`
	FailureKind         ErrorKind     `json:"failure_kind,omitempty"`
	BudgetLimitUSD      *float64      `json:"budget_limit_usd,omitempty"`
	BudgetGuaranteed    bool          `json:"budget_guaranteed,omitempty"`
	BudgetGuaranteeNote string        `json:"budget_guarantee_note,omitempty"`
	Recommended         string        `json:"recommended,omitempty"`
	Provenance          *Provenance   `json:"provenance,omitempty"`
	Diff                []VariantDiff `json:"diff,omitempty"`
	Signature           string        `json:"signature,omitempty"`
	Stats               []Stats       `json:"stats"`
	Trials              []Trial       `json:"trials"`
}
type Options struct {
	BatchResults          map[string]Result
	Split                 string
	Variant               string
	AllowNetwork          bool
	IncludeData           bool
	Reviews               map[string]Review
	Baseline              *Report
	Sample                int
	Seed                  string
	NetworkPolicy         netsec.NetworkPolicy
	Credentials           netsec.CredentialResolver
	HTTPClient            *http.Client
	MaxBudgetUSD          *float64
	MaxRetries            int
	BackoffBase           time.Duration
	BaselineHMACKey       []byte
	RequireSignedBaseline bool
	// FailOnRegression blocks a variant when any case that passed in the baseline now fails,
	// even if another case got better and the score is the same.
	FailOnRegression bool
}

// ReasonCaseGotWorse is the reason written by FailOnRegression.
const ReasonCaseGotWorse = "casi peggiorati rispetto alla baseline"

type job struct {
	v Variant
	c Case
	n int
}

func isForbiddenLiveGrader(g Grader) bool {
	return g.Type == "exact" || g.Type == "field" || g.Type == "rag_context_recall" || (g.Type == "contains" && g.Value == nil)
}

func Run(ctx context.Context, s Suite, o Options) (Report, error) {
	runStart := time.Now()
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return Report{}, WrapError(ErrorKindCancelled, fmt.Sprintf("evaluation cancelled before start: %v", err), err)
	}
	if e := Valid(s); e != nil {
		return Report{}, e
	}
	if o.Split != "all" && o.Split != "dev" && o.Split != "holdout" && o.Split != "live" {
		return Report{}, NewErrorf(ErrorKindConfig, "invalid split: %s", o.Split)
	}
	cases := []Case{}
	for _, c := range s.Cases {
		if o.Split == "all" && c.Split != "live" || c.Split == o.Split {
			cases = append(cases, c)
		}
	}
	if len(cases) == 0 {
		return Report{}, NewError(ErrorKindConfig, "no cases in split")
	}
	if o.Sample > 0 && o.Sample < len(cases) {
		sort.Slice(cases, func(i, j int) bool { return Hash(o.Seed+cases[i].ID) < Hash(o.Seed+cases[j].ID) })
		cases = cases[:o.Sample]
	}

	variants := []Variant{}
	for _, v := range s.Variants {
		if o.Variant != "" && v.ID != o.Variant {
			continue
		}
		variants = append(variants, v)
	}
	if len(variants) == 0 {
		return Report{}, NewErrorf(ErrorKindConfig, "variant not found: %s", o.Variant)
	}

	if o.Split == "live" {
		for _, g := range s.Graders {
			if isForbiddenLiveGrader(g) {
				return Report{}, NewError(ErrorKindConfig, "live split requires rubric/criteria without golden answers")
			}
		}
		for _, c := range cases {
			for _, g := range c.Graders {
				if isForbiddenLiveGrader(g) {
					return Report{}, NewErrorf(ErrorKindConfig, "live split case %q contains golden-answer grader %q", c.ID, g.ID)
				}
			}
		}
		// Check only the selected variants so a suite containing both replay and live
		// variants can still evaluate the replay variant on the live split.
		for _, v := range variants {
			if v.Provider != "replay" {
				return Report{}, NewError(ErrorKindConfig, "live split evaluates recorded replay outputs only")
			}
		}
	}

	signature := make([]Case, len(cases))
	copy(signature, cases)
	for i := range signature {
		signature[i].Replay = nil
	}
	sort.Slice(signature, func(i, j int) bool { return signature[i].ID < signature[j].ID })

	datasetHash, err := HashJSON(signature)
	if err != nil {
		return Report{}, err
	}
	gradingHash, err := HashJSON([]any{s.Graders, s.Judge, s.Repeats})
	if err != nil {
		return Report{}, err
	}
	policyHash := PolicyDigest(s)

	rep := Report{
		Version:     1,
		Suite:       s.Name,
		Split:       o.Split,
		DatasetHash: datasetHash,
		GradingHash: gradingHash,
		PolicyHash:  policyHash,
		Timestamp:   runStart.UTC(),
		Floor:       s.Floor,
		GatePassed:  true,
	}

	if o.Baseline != nil {
		if err := VerifyBaselineIntegrity(*o.Baseline, o.BaselineHMACKey, o.RequireSignedBaseline); err != nil {
			return rep, err
		}
		if rep.DatasetHash != o.Baseline.DatasetHash || rep.GradingHash != o.Baseline.GradingHash || rep.Split != o.Baseline.Split {
			return rep, NewError(ErrorKindIntegrity, "baseline incompatible: dataset, graders, repeats, or split changed")
		}
		if o.Baseline.PolicyHash != rep.PolicyHash {
			return rep, NewError(ErrorKindIntegrity, "baseline incompatible: gate policy thresholds changed")
		}
	}

	budget, err := NewBudgetTracker(o.MaxBudgetUSD)
	if err != nil {
		return rep, err
	}
	if o.MaxBudgetUSD != nil {
		limit := *o.MaxBudgetUSD
		rep.BudgetLimitUSD = &limit
		ok, note := CanGuaranteeBudget(variants, cases, s.Graders, s.Judge)
		rep.BudgetGuaranteed = ok
		rep.BudgetGuaranteeNote = note
	}

	jobs := []job{}
	for _, v := range variants {
		for _, c := range cases {
			for n := 1; n <= s.Repeats; n++ {
				jobs = append(jobs, job{v, c, n})
			}
		}
	}

	var r Runner
	if o.NetworkPolicy != nil || o.Credentials != nil || o.HTTPClient != nil || o.MaxRetries > 0 || o.BackoffBase > 0 {
		r = NewRunnerWithOptions(s, RunnerOptions{
			AllowNetwork: o.AllowNetwork,
			Policy:       o.NetworkPolicy,
			Credentials:  o.Credentials,
			Client:       o.HTTPClient,
			MaxRetries:   o.MaxRetries,
			BackoffBase:  o.BackoffBase,
		})
	} else {
		r = NewRunner(s, o.AllowNetwork)
	}

	runCtx, cancelRun := context.WithCancel(ctx)
	defer cancelRun()

	var budgetErrMu sync.Mutex
	var budgetErr error
	recordBudgetErr := func(err error) {
		if err == nil {
			return
		}
		budgetErrMu.Lock()
		if budgetErr == nil {
			budgetErr = err
		}
		budgetErrMu.Unlock()
		cancelRun()
	}

	rep.Trials = make([]Trial, len(jobs))
	queue := make(chan int)
	var wg sync.WaitGroup
	for w := 0; w < s.Workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range queue {
				if runCtx.Err() != nil {
					continue
				}
				j := jobs[i]
				var estPtr *float64
				if o.MaxBudgetUSD != nil {
					if est, ok := EstimateMaxTrialCost(j.v, j.c, s); ok {
						estPtr = &est
					}
				}
				reserved, err := budget.Reserve(runCtx, estPtr)
				if err != nil {
					recordBudgetErr(err)
					continue
				}
				tr, spentUSD, costComplete := trial(runCtx, r, s, o, j)
				if err := budget.Settle(reserved, spentUSD, costComplete); err != nil {
					recordBudgetErr(err)
				}
				rep.Trials[i] = tr
			}
		}()
	}

dispatch:
	for i := range jobs {
		select {
		case <-runCtx.Done():
			break dispatch
		case queue <- i:
		}
	}
	close(queue)
	wg.Wait()

	if budgetErr != nil {
		return Report{}, budgetErr
	}
	if err := ctx.Err(); err != nil {
		return Report{}, WrapError(ErrorKindCancelled, fmt.Sprintf("evaluation cancelled: %v", err), err)
	}
	rep.DurationMS = float64(time.Since(runStart).Microseconds()) / 1000

	for _, v := range variants {
		st := Stats{
			Variant:    v.ID,
			Provider:   v.Provider,
			ConfigHash: Hash(v),
			Passed:     true,
			Reasons:    []string{},
		}
		if o.BatchResults != nil {
			st.Provider = "anthropic-batch-import"
		}
		cost := 0.0
		known := true
		latencies := []float64{}
		allComplete := true
		variantTrials := make([]Trial, 0, len(cases)*s.Repeats)
		for _, t := range rep.Trials {
			if t.Variant != v.ID {
				continue
			}
			variantTrials = append(variantTrials, t)
			st.Total++
			if t.Passed {
				st.Correct++
			} else if t.Critical {
				st.CriticalFailures++
			}
			if t.Error != "" {
				allComplete = false
			}
			for _, g := range t.Grades {
				if g.Verdict == "unknown" {
					allComplete = false
				}
			}
			latencies = append(latencies, t.LatencyMS)
			if t.Cost == nil {
				known = false
			} else {
				cost += *t.Cost
			}
		}
		if st.Total > 0 {
			st.Accuracy = float64(st.Correct) * 100 / float64(st.Total)
			st.EffectiveSamples, st.ReplayInflation = EffectiveSampleCount(st.Provider, variantTrials)
			if st.ReplayInflation {
				// Scale Wilson CI to effective independent samples rather than inflated repeat count.
				effCorrect := int(math.Round(float64(st.Correct) * float64(st.EffectiveSamples) / float64(st.Total)))
				st.CI95 = WilsonCI95(effCorrect, st.EffectiveSamples)
			} else {
				st.CI95 = WilsonCI95(st.Correct, st.Total)
			}
			sort.Float64s(latencies)
			st.P95MS = latencies[int(math.Ceil(float64(len(latencies))*.95))-1]
		}
		if known && st.Total > 0 {
			st.Cost = &cost
			if st.Correct > 0 {
				x := cost / float64(st.Correct)
				st.CostPerCorrect = &x
			}
		}
		fail := func(reason string) { st.Passed = false; st.Reasons = append(st.Reasons, reason) }
		if !allComplete {
			fail("errori o verdetti sconosciuti")
		}
		if st.Accuracy+1e-9 < s.Floor {
			fail("accuratezza sotto soglia")
		}
		if st.CriticalFailures > 0 {
			fail("casi critici falliti")
		}
		if s.MaxP95MS > 0 && (o.BatchResults != nil || st.P95MS > s.MaxP95MS) {
			fail("latenza sopra soglia")
		}
		if s.MaxCostPerCorrect != nil && (st.CostPerCorrect == nil || *st.CostPerCorrect > *s.MaxCostPerCorrect) {
			fail("costo per corretto ignoto o sopra soglia")
		}
		if o.Baseline != nil {
			found := false
			for _, b := range o.Baseline.Stats {
				if b.Variant == v.ID {
					found = true
					// Compare against st.Provider so batch-vs-batch runs stay comparable
					// while still rejecting batch-vs-realtime mismatches.
					if b.Provider != st.Provider || b.Total != st.Total {
						fail("baseline provider o campione differente")
					} else if b.Accuracy-st.Accuracy > s.MaxRegression+1e-9 {
						fail("regressione rispetto alla baseline")
					}
				}
			}
			if !found {
				fail("variante assente nella baseline")
			}
		}
		if !st.Passed {
			rep.GatePassed = false
		}
		rep.Stats = append(rep.Stats, st)
	}

	if o.Baseline != nil {
		rep.Diff = ComputeVariantDiffs(*o.Baseline, rep)
		if o.FailOnRegression {
			for _, d := range rep.Diff {
				for i := range rep.Stats {
					if rep.Stats[i].Variant == d.Variant && len(d.Regressions) > 0 {
						rep.Stats[i].Passed = false
						rep.Stats[i].Reasons = append(rep.Stats[i].Reasons, ReasonCaseGotWorse)
						rep.GatePassed = false
					}
				}
			}
		}
	}
	rep.Provenance = buildProvenance(variants, rep.Trials, o.BatchResults != nil)

	if !rep.GatePassed {
		rep.FailureKind = classifyReportFailure(rep)
	}

	best := math.Inf(1)
	for _, st := range rep.Stats {
		if st.Passed && st.CostPerCorrect != nil && *st.CostPerCorrect < best {
			best = *st.CostPerCorrect
			rep.Recommended = st.Variant
		}
	}
	return rep, nil
}

func buildProvenance(variants []Variant, trials []Trial, isBatch bool) *Provenance {
	mode := "replay"
	if isBatch {
		mode = "batch-import"
	} else {
		hasReplay, hasLive := false, false
		for _, v := range variants {
			if v.Provider == "replay" {
				hasReplay = true
			} else {
				hasLive = true
			}
		}
		switch {
		case hasLive && hasReplay:
			mode = "mixed"
		case hasLive:
			mode = "realtime"
		}
	}
	models := map[string]string{}
	for _, t := range trials {
		if t.ModelResolved != "" {
			models[t.Variant] = t.ModelResolved
		}
	}
	var rev string
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, setting := range info.Settings {
			if setting.Key == "vcs.revision" {
				rev = setting.Value
				break
			}
		}
	}
	p := &Provenance{
		EvalCircuitVersion: Version,
		VCSRevision:        rev,
		GoVersion:          runtime.Version(),
		ExecutionMode:      mode,
	}
	if len(models) > 0 {
		p.ModelsResolved = models
	}
	return p
}

func classifyReportFailure(rep Report) ErrorKind {
	priority := func(k ErrorKind) int {
		switch k {
		case ErrorKindSecurityBlocked:
			return 6
		case ErrorKindIntegrity:
			return 5
		case ErrorKindBudgetExceeded:
			return 4
		case ErrorKindCancelled:
			return 3
		case ErrorKindConfig:
			return 2
		case ErrorKindProvider, ErrorKindExecution:
			return 1
		default:
			return 0
		}
	}
	best := ErrorKindQuality
	for _, t := range rep.Trials {
		if priority(t.ErrorKind) > priority(best) {
			best = t.ErrorKind
		}
		for _, g := range t.Grades {
			if priority(g.ErrorKind) > priority(best) {
				best = g.ErrorKind
			}
		}
	}
	return best
}

func trial(ctx context.Context, r Runner, s Suite, o Options, j job) (Trial, *float64, bool) {
	t := Trial{
		Variant:  j.v.ID,
		Case:     j.c.ID,
		Category: j.c.Category,
		Repeat:   j.n,
		Critical: j.c.Critical,
		Grades:   []Verdict{},
	}
	var a Result
	var e error
	if o.BatchResults != nil {
		var ok bool
		a, ok = o.BatchResults[Key(j.v.ID, j.c.ID, j.n)]
		if !ok {
			e = NewError(ErrorKindProvider, "batch result missing or failed")
		}
	} else {
		a, e = r.Call(ctx, j.v, j.c)
	}
	if e != nil {
		t.Error = e.Error()
		t.ErrorKind = ErrorKindOf(e)
		return t, nil, false
	}
	t.LatencyMS = a.LatencyMS
	t.ModelResolved = a.ModelResolved
	t.StopReason = a.StopReason
	outHash, err := HashJSON(a.Output)
	if err != nil {
		t.Error = err.Error()
		t.ErrorKind = ErrorKindOf(err)
		return t, nil, false
	}
	t.OutputHash = outHash
	t.ToolCallCount = len(a.ToolCalls)
	if o.IncludeData {
		t.Output = a.Output
		if len(a.ToolCalls) > 0 {
			t.ToolCalls = a.ToolCalls
		}
	}
	t.Cost = Cost(j.v, a)
	var spent float64
	hasPartialSpend := false
	costComplete := t.Cost != nil
	if t.Cost != nil {
		spent += *t.Cost
		hasPartialSpend = true
	}

	t.Passed = true
	allGraders := make([]Grader, 0, len(s.Graders)+len(j.c.Graders))
	allGraders = append(allGraders, s.Graders...)
	allGraders = append(allGraders, j.c.Graders...)
	for _, g := range allGraders {
		v := Grade(ctx, r, s, g, j.c, a, o.Reviews, Key(j.v.ID, j.c.ID, j.n))
		if g.Type == "judge" {
			if v.Cost != nil {
				spent += *v.Cost
				hasPartialSpend = true
				if t.Cost != nil {
					x := *t.Cost + *v.Cost
					t.Cost = &x
				}
			} else {
				// Target cost remains tracked in spent for budget enforcement,
				// while t.Cost becomes nil so CostPerCorrect fails closed.
				t.Cost = nil
				costComplete = false
			}
		}
		if v.Verdict != "correct" {
			t.Passed = false
		}
		if !o.IncludeData && g.Type == "judge" {
			v.Reason = ""
		}
		t.Grades = append(t.Grades, v)
	}
	var spentPtr *float64
	if hasPartialSpend {
		x := spent
		spentPtr = &x
	}
	return t, spentPtr, costComplete
}
