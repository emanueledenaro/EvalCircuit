package store

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"evalcircuit/internal/eval"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// VariantSummary stores lightweight per-variant metrics in the run ledger.
type VariantSummary struct {
	Variant          string   `json:"variant"`
	Provider         string   `json:"provider"`
	Accuracy         float64  `json:"accuracy"`
	Total            int      `json:"total"`
	CriticalFailures int      `json:"critical_failures"`
	P95MS            float64  `json:"p95_ms"`
	CostPerCorrect   *float64 `json:"cost_per_correct_usd,omitempty"`
	Passed           bool     `json:"passed"`
}

// RunEntry is one immutable append-only record in index.jsonl.
type RunEntry struct {
	ID          string           `json:"id"`
	Timestamp   time.Time        `json:"timestamp"`
	Suite       string           `json:"suite"`
	Split       string           `json:"split"`
	DatasetHash string           `json:"dataset_hash"`
	GradingHash string           `json:"grading_hash"`
	PolicyHash  string           `json:"policy_hash,omitempty"`
	GatePassed  bool             `json:"gate_passed"`
	FailureKind eval.ErrorKind   `json:"failure_kind,omitempty"`
	ReportFile  string           `json:"report_file"`
	DatasetFile string           `json:"dataset_file,omitempty"`
	Variants    []VariantSummary `json:"variants"`
}

// LocalStore provides content-addressed dataset versioning and an append-only
// local run history using private permissions (0700 dirs / 0600 files).
type LocalStore struct {
	Root string
}

// Open ensures the store directory hierarchy exists with restricted permissions.
func Open(root string) (*LocalStore, error) {
	clean := filepath.Clean(strings.TrimSpace(root))
	if clean == "" || clean == "." {
		return nil, fmt.Errorf("store directory must not be empty")
	}
	for _, sub := range []string{"", "runs", "datasets"} {
		dir := filepath.Join(clean, sub)
		if err := os.MkdirAll(dir, 0700); err != nil {
			return nil, fmt.Errorf("create store dir %s: %w", dir, err)
		}
	}
	return &LocalStore{Root: clean}, nil
}

// SaveDatasetVersion persists a content-addressed snapshot of suite's cases (without replay
// payloads) and graders. Re-saving an identical dataset is a no-op returning the same path.
func (s *LocalStore) SaveDatasetVersion(suite eval.Suite) (string, string, error) {
	cleanCases := make([]eval.Case, len(suite.Cases))
	copy(cleanCases, suite.Cases)
	for i := range cleanCases {
		cleanCases[i].Replay = nil
	}
	snapshot := struct {
		Name    string        `json:"name"`
		Graders []eval.Grader `json:"graders"`
		Cases   []eval.Case   `json:"cases"`
	}{
		Name:    suite.Name,
		Graders: suite.Graders,
		Cases:   cleanCases,
	}
	raw, err := json.MarshalIndent(snapshot, "", "  ")
	if err != nil {
		return "", "", err
	}
	raw = append(raw, '\n')
	sum := sha256.Sum256(raw)
	digest := hex.EncodeToString(sum[:])
	rel := filepath.Join("datasets", digest[:16]+".json")
	full := filepath.Join(s.Root, rel)
	if _, err := os.Stat(full); os.IsNotExist(err) {
		if err := writeFileAtomic(full, raw); err != nil {
			return "", "", err
		}
	}
	return digest, rel, nil
}

// SaveRun persists rep to runs/ and appends a summary entry to index.jsonl.
func (s *LocalStore) SaveRun(suite eval.Suite, rep eval.Report) (RunEntry, error) {
	_, datasetRel, err := s.SaveDatasetVersion(suite)
	if err != nil {
		return RunEntry{}, err
	}
	raw, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		return RunEntry{}, err
	}
	raw = append(raw, '\n')
	sum := sha256.Sum256(raw)
	short := hex.EncodeToString(sum[:6])
	ts := rep.Timestamp.UTC()
	if ts.IsZero() {
		ts = time.Now().UTC()
	}
	id := fmt.Sprintf("%s-%s", ts.Format("20060102T150405.000000000Z"), short)
	rel := filepath.Join("runs", id+".json")
	full := filepath.Join(s.Root, rel)
	if err := writeFileAtomic(full, raw); err != nil {
		return RunEntry{}, err
	}

	variants := make([]VariantSummary, 0, len(rep.Stats))
	for _, st := range rep.Stats {
		variants = append(variants, VariantSummary{
			Variant:          st.Variant,
			Provider:         st.Provider,
			Accuracy:         st.Accuracy,
			Total:            st.Total,
			CriticalFailures: st.CriticalFailures,
			P95MS:            st.P95MS,
			CostPerCorrect:   st.CostPerCorrect,
			Passed:           st.Passed,
		})
	}
	entry := RunEntry{
		ID:          id,
		Timestamp:   ts,
		Suite:       rep.Suite,
		Split:       rep.Split,
		DatasetHash: rep.DatasetHash,
		GradingHash: rep.GradingHash,
		PolicyHash:  rep.PolicyHash,
		GatePassed:  rep.GatePassed,
		FailureKind: rep.FailureKind,
		ReportFile:  rel,
		DatasetFile: datasetRel,
		Variants:    variants,
	}
	line, err := json.Marshal(entry)
	if err != nil {
		return RunEntry{}, err
	}
	line = append(line, '\n')
	indexPath := filepath.Join(s.Root, "index.jsonl")
	f, err := os.OpenFile(indexPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return RunEntry{}, err
	}
	defer f.Close()
	if _, err := f.Write(line); err != nil {
		return RunEntry{}, err
	}
	if err := f.Sync(); err != nil {
		return RunEntry{}, err
	}
	return entry, nil
}

// ListRuns returns recorded run entries filtered by optional suite and split,
// ordered oldest to newest (or capped to the most recent limit entries if limit > 0).
func (s *LocalStore) ListRuns(suiteName, split string, limit int) ([]RunEntry, error) {
	indexPath := filepath.Join(s.Root, "index.jsonl")
	f, err := os.Open(indexPath)
	if os.IsNotExist(err) {
		return []RunEntry{}, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()

	var entries []RunEntry
	scan := bufio.NewScanner(f)
	scan.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for scan.Scan() {
		line := scan.Bytes()
		if len(line) == 0 {
			continue
		}
		var e RunEntry
		if err := json.Unmarshal(line, &e); err != nil {
			return nil, fmt.Errorf("corrupt store index line: %w", err)
		}
		if suiteName != "" && e.Suite != suiteName {
			continue
		}
		if split != "" && e.Split != split {
			continue
		}
		entries = append(entries, e)
	}
	if err := scan.Err(); err != nil {
		return nil, err
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].Timestamp.Equal(entries[j].Timestamp) {
			return entries[i].ID < entries[j].ID
		}
		return entries[i].Timestamp.Before(entries[j].Timestamp)
	})
	if limit > 0 && len(entries) > limit {
		entries = entries[len(entries)-limit:]
	}
	return entries, nil
}

func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if err := tmp.Chmod(0600); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return os.Rename(tmpName, path)
}
