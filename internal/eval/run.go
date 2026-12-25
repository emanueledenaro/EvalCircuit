package eval

import (
	"context"
	"fmt"
	"math"
	"sort"
	"sync"
	"time"
)

type Trial struct {
	Variant    string    `json:"variant"`
	Case       string    `json:"case"`
	Category   string    `json:"category"`
	Repeat     int       `json:"repeat"`
	Passed     bool      `json:"passed"`
	Critical   bool      `json:"critical"`
	Error      string    `json:"error,omitempty"`
	Grades     []Verdict `json:"grades"`
	OutputHash string    `json:"output_hash,omitempty"`
	Output     any       `json:"output,omitempty"`
	Cost       *float64  `json:"cost_usd,omitempty"`
	LatencyMS  float64   `json:"latency_ms"`
}
type Stats struct {
	Variant          string   `json:"variant"`
	Provider         string   `json:"provider"`
	ConfigHash       string   `json:"config_hash"`
	Total            int      `json:"total"`
	Correct          int      `json:"correct"`
	Accuracy         float64  `json:"accuracy"`
	CriticalFailures int      `json:"critical_failures"`
	P95MS            float64  `json:"p95_ms"`
	Cost             *float64 `json:"total_cost_usd"`
	CostPerCorrect   *float64 `json:"cost_per_correct_usd"`
	Passed           bool     `json:"passed"`
	Reasons          []string `json:"reasons"`
}
type Report struct {
	Version     int       `json:"version"`
	Suite       string    `json:"suite"`
	Split       string    `json:"split"`
	DatasetHash string    `json:"dataset_hash"`
	GradingHash string    `json:"grading_hash"`
	Timestamp   time.Time `json:"timestamp"`
	Floor       float64   `json:"floor"`
	GatePassed  bool      `json:"gate_passed"`
	Recommended string    `json:"recommended,omitempty"`
	Stats       []Stats   `json:"stats"`
	Trials      []Trial   `json:"trials"`
}
type Options struct {
	BatchResults map[string]Result
	Split        string
	Variant      string
	AllowNetwork bool
	IncludeData  bool
	Reviews      map[string]Review
	Baseline     *Report
	Sample       int
	Seed         string
}
type job struct {
	v Variant
	c Case
	n int
}

func Run(ctx context.Context, s Suite, o Options) (Report, error) {
	if e := Valid(s); e != nil {
		return Report{}, e
	}
	if o.Split != "all" && o.Split != "dev" && o.Split != "holdout" && o.Split != "live" {
		return Report{}, fmt.Errorf("split non valido")
	}
	cases := []Case{}
	for _, c := range s.Cases {
		if o.Split == "all" && c.Split != "live" || c.Split == o.Split {
			cases = append(cases, c)
		}
	}
	if len(cases) == 0 {
		return Report{}, fmt.Errorf("nessun caso nello split")
	}
	if o.Sample > 0 && o.Sample < len(cases) {
		sort.Slice(cases, func(i, j int) bool { return Hash(o.Seed+cases[i].ID) < Hash(o.Seed+cases[j].ID) })
		cases = cases[:o.Sample]
	}
	if o.Split == "live" {
		for _, g := range s.Graders {
			if g.Type == "exact" || g.Type == "field" || g.Type == "contains" && g.Value == nil {
				return Report{}, fmt.Errorf("live richiede rubriche/criteri senza golden answer")
			}
		}
		for _, v := range s.Variants {
			if v.Provider != "replay" {
				return Report{}, fmt.Errorf("live valuta output già registrati, non reinvia richieste")
			}
		}
	}
	signature := make([]Case, len(cases))
	copy(signature, cases)
	for i := range signature {
		signature[i].Replay = nil
	}
	sort.Slice(signature, func(i, j int) bool { return signature[i].ID < signature[j].ID })
	rep := Report{Version: 1, Suite: s.Name, Split: o.Split, DatasetHash: Hash(signature), GradingHash: Hash([]any{s.Graders, s.Judge, s.Repeats}), Timestamp: time.Now().UTC(), Floor: s.Floor, GatePassed: true}
	if o.Baseline != nil && (rep.DatasetHash != o.Baseline.DatasetHash || rep.GradingHash != o.Baseline.GradingHash || rep.Split != o.Baseline.Split) {
		return rep, fmt.Errorf("baseline non confrontabile: dataset, grader, ripetizioni o split cambiati")
	}
	jobs := []job{}
	variants := []Variant{}
	for _, v := range s.Variants {
		if o.Variant != "" && v.ID != o.Variant {
			continue
		}
		variants = append(variants, v)
		for _, c := range cases {
			for n := 1; n <= s.Repeats; n++ {
				jobs = append(jobs, job{v, c, n})
			}
		}
	}
	if len(jobs) == 0 {
		return rep, fmt.Errorf("variante non trovata")
	}
	r := NewRunner(s, o.AllowNetwork)
	rep.Trials = make([]Trial, len(jobs))
	queue := make(chan int)
	var wg sync.WaitGroup
	for w := 0; w < s.Workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range queue {
				j := jobs[i]
				rep.Trials[i] = trial(ctx, r, s, o, j)
			}
		}()
	}
	for i := range jobs {
		queue <- i
	}
	close(queue)
	wg.Wait()
	for _, v := range variants {
		st := Stats{Variant: v.ID, Provider: v.Provider, ConfigHash: Hash(v), Passed: true, Reasons: []string{}}
		if o.BatchResults != nil {
			st.Provider = "anthropic-batch-import"
		}
		cost := 0.0
		known := true
		latencies := []float64{}
		allComplete := true
		for _, t := range rep.Trials {
			if t.Variant != v.ID {
				continue
			}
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
		st.Accuracy = float64(st.Correct) * 100 / float64(st.Total)
		sort.Float64s(latencies)
		st.P95MS = latencies[int(math.Ceil(float64(len(latencies))*.95))-1]
		if known {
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
					if b.Provider != v.Provider || b.Total != st.Total {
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
	best := math.Inf(1)
	for _, st := range rep.Stats {
		if st.Passed && st.CostPerCorrect != nil && *st.CostPerCorrect < best {
			best = *st.CostPerCorrect
			rep.Recommended = st.Variant
		}
	}
	return rep, nil
}
func trial(ctx context.Context, r Runner, s Suite, o Options, j job) Trial {
	t := Trial{Variant: j.v.ID, Case: j.c.ID, Category: j.c.Category, Repeat: j.n, Critical: j.c.Critical, Grades: []Verdict{}}
	var a Result
	var e error
	if o.BatchResults != nil {
		var ok bool
		a, ok = o.BatchResults[Key(j.v.ID, j.c.ID, j.n)]
		if !ok {
			e = fmt.Errorf("batch result missing or failed")
		}
	} else {
		a, e = r.Call(ctx, j.v, j.c)
	}
	if e != nil {
		t.Error = e.Error()
		return t
	}
	t.LatencyMS = a.LatencyMS
	t.OutputHash = Hash(a.Output)
	if o.IncludeData {
		t.Output = a.Output
	}
	t.Cost = Cost(j.v, a)
	t.Passed = true
	for _, g := range s.Graders {
		v := Grade(ctx, r, s, g, j.c, a, o.Reviews, Key(j.v.ID, j.c.ID, j.n))
		if g.Type == "judge" {
			if t.Cost != nil && v.Cost != nil {
				x := *t.Cost + *v.Cost
				t.Cost = &x
			} else {
				t.Cost = nil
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
	return t
}
