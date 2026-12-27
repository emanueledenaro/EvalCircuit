package telemetry

import (
	"encoding/json"
	"evalcircuit/internal/eval"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBuildAndWriteOTLPPayload_RedactsRawOutput(t *testing.T) {
	cost := 0.002
	rep := eval.Report{
		Version:     1,
		Suite:       "orders",
		Split:       "holdout",
		DatasetHash: "abc123",
		PolicyHash:  "pol456",
		Timestamp:   time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC),
		DurationMS:  420,
		GatePassed:  false,
		FailureKind: eval.ErrorKindQuality,
		Stats: []eval.Stats{{
			Variant: "cand", Provider: "openai", Accuracy: 50,
			CriticalFailures: 1, P95MS: 320, CostPerCorrect: &cost,
		}},
		Trials: []eval.Trial{{
			Variant: "cand", Case: "c1", Category: "edge", Repeat: 1,
			Passed: false, Critical: true, Output: "SUPER_SECRET_PII_OUTPUT",
			LatencyMS: 320, Cost: &cost, ModelResolved: "gpt-4o-mini-2026",
		}},
	}
	outPath := filepath.Join(t.TempDir(), "otel.json")
	if err := WriteOTLPJSON(outPath, rep); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "SUPER_SECRET_PII_OUTPUT") {
		t.Fatal("raw trial output leaked into OTLP export")
	}
	if !strings.Contains(string(raw), `"intValue": "1"`) {
		t.Fatalf("expected OTLP/JSON proto3 string encoding for intValue, got:\n%s", string(raw))
	}
	var parsed OTLPPayload
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatal(err)
	}
	spans := parsed.ResourceSpans[0].ScopeSpans[0].Spans
	if len(spans) != 2 || spans[0].EndTimeUnixNano == spans[0].StartTimeUnixNano {
		t.Fatalf("expected root span with non-zero duration + 1 trial span, got %+v", spans)
	}
	if len(parsed.ResourceMetrics[0].ScopeMetrics[0].Metrics) != 4 {
		t.Fatalf("expected 4 metrics, got %d", len(parsed.ResourceMetrics[0].ScopeMetrics[0].Metrics))
	}
}
