package telemetry

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"evalcircuit/internal/eval"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

// OTLPPayload is a zero-dependency OpenTelemetry OTLP/JSON-compatible document
// containing redacted evaluation spans and metrics (never raw outputs or prompts).
type OTLPPayload struct {
	ResourceSpans   []resourceSpan   `json:"resourceSpans"`
	ResourceMetrics []resourceMetric `json:"resourceMetrics"`
}

type otelAttr struct {
	Key   string    `json:"key"`
	Value attrValue `json:"value"`
}

// Per OTLP/JSON proto3 mapping, int64 fields (intValue) MUST be JSON strings.
type attrValue struct {
	StringValue *string  `json:"stringValue,omitempty"`
	IntValue    *string  `json:"intValue,omitempty"`
	DoubleValue *float64 `json:"doubleValue,omitempty"`
	BoolValue   *bool    `json:"boolValue,omitempty"`
}

type resourceSpan struct {
	Resource   otelResource `json:"resource"`
	ScopeSpans []scopeSpan  `json:"scopeSpans"`
}

type scopeSpan struct {
	Scope otelScope  `json:"scope"`
	Spans []otelSpan `json:"spans"`
}

type otelSpan struct {
	TraceID           string     `json:"traceId"`
	SpanID            string     `json:"spanId"`
	ParentSpanID      string     `json:"parentSpanId,omitempty"`
	Name              string     `json:"name"`
	StartTimeUnixNano string     `json:"startTimeUnixNano"`
	EndTimeUnixNano   string     `json:"endTimeUnixNano"`
	Attributes        []otelAttr `json:"attributes"`
	Status            otelStatus `json:"status"`
}

type otelStatus struct {
	Code    int    `json:"code"` // 1 = OK, 2 = ERROR
	Message string `json:"message,omitempty"`
}

type resourceMetric struct {
	Resource     otelResource  `json:"resource"`
	ScopeMetrics []scopeMetric `json:"scopeMetrics"`
}

type scopeMetric struct {
	Scope   otelScope    `json:"scope"`
	Metrics []otelMetric `json:"metrics"`
}

type otelMetric struct {
	Name  string    `json:"name"`
	Unit  string    `json:"unit,omitempty"`
	Gauge otelGauge `json:"gauge"`
}

type otelGauge struct {
	DataPoints []otelDataPoint `json:"dataPoints"`
}

type otelDataPoint struct {
	TimeUnixNano string     `json:"timeUnixNano"`
	AsDouble     float64    `json:"asDouble"`
	Attributes   []otelAttr `json:"attributes"`
}

type otelResource struct {
	Attributes []otelAttr `json:"attributes"`
}

type otelScope struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

func strAttr(k, v string) otelAttr { return otelAttr{Key: k, Value: attrValue{StringValue: &v}} }
func intAttr(k string, v int64) otelAttr {
	s := strconv.FormatInt(v, 10)
	return otelAttr{Key: k, Value: attrValue{IntValue: &s}}
}
func dblAttr(k string, v float64) otelAttr {
	return otelAttr{Key: k, Value: attrValue{DoubleValue: &v}}
}
func boolAttr(k string, v bool) otelAttr { return otelAttr{Key: k, Value: attrValue{BoolValue: &v}} }

func deterministicID(seed string, bytesLen int) string {
	sum := sha256.Sum256([]byte(seed))
	return hex.EncodeToString(sum[:bytesLen])
}

// BuildOTLPPayload converts an eval.Report into an OTLP/JSON document without
// exporting raw prompt/input/output payloads.
func BuildOTLPPayload(rep eval.Report) OTLPPayload {
	ts := rep.Timestamp.UTC()
	if ts.IsZero() {
		ts = time.Now().UTC()
	}
	baseNano := ts.UnixNano()
	rootDurNano := int64(rep.DurationMS * 1e6)
	if rootDurNano < 0 {
		rootDurNano = 0
	}
	traceID := deterministicID(fmt.Sprintf("%s/%s/%d", rep.Suite, rep.DatasetHash, baseNano), 16)
	rootSpanID := deterministicID("root/"+traceID, 8)
	version := eval.Version
	if rep.Provenance != nil && rep.Provenance.EvalCircuitVersion != "" {
		version = rep.Provenance.EvalCircuitVersion
	}
	resource := otelResource{
		Attributes: []otelAttr{
			strAttr("service.name", "evalcircuit"),
			strAttr("service.version", version),
			strAttr("evalcircuit.suite", rep.Suite),
			strAttr("evalcircuit.split", rep.Split),
		},
	}
	scope := otelScope{Name: "evalcircuit/eval", Version: version}

	rootStatus := otelStatus{Code: 1}
	if !rep.GatePassed {
		rootStatus = otelStatus{Code: 2, Message: string(rep.FailureKind)}
	}
	spans := make([]otelSpan, 0, len(rep.Trials)+1)
	spans = append(spans, otelSpan{
		TraceID:           traceID,
		SpanID:            rootSpanID,
		Name:              "evalcircuit.run",
		StartTimeUnixNano: fmt.Sprintf("%d", baseNano),
		EndTimeUnixNano:   fmt.Sprintf("%d", baseNano+rootDurNano),
		Attributes: []otelAttr{
			boolAttr("evalcircuit.gate_passed", rep.GatePassed),
			strAttr("evalcircuit.dataset_hash", rep.DatasetHash),
			strAttr("evalcircuit.policy_hash", rep.PolicyHash),
			intAttr("evalcircuit.trial_count", int64(len(rep.Trials))),
		},
		Status: rootStatus,
	})
	for i, tr := range rep.Trials {
		durNano := int64(tr.LatencyMS * 1e6)
		attrs := []otelAttr{
			strAttr("evalcircuit.variant", tr.Variant),
			strAttr("evalcircuit.case", tr.Case),
			strAttr("evalcircuit.category", tr.Category),
			intAttr("evalcircuit.repeat", int64(tr.Repeat)),
			boolAttr("evalcircuit.passed", tr.Passed),
			boolAttr("evalcircuit.critical", tr.Critical),
			dblAttr("evalcircuit.latency_ms", tr.LatencyMS),
		}
		if tr.ErrorKind != eval.ErrorKindNone {
			attrs = append(attrs, strAttr("evalcircuit.error_kind", string(tr.ErrorKind)))
		}
		if tr.Cost != nil {
			attrs = append(attrs, dblAttr("evalcircuit.cost_usd", *tr.Cost))
		}
		if tr.ModelResolved != "" {
			attrs = append(attrs, strAttr("gen_ai.response.model", tr.ModelResolved))
		}
		status := otelStatus{Code: 1}
		if !tr.Passed {
			status = otelStatus{Code: 2, Message: string(tr.ErrorKind)}
		}
		spans = append(spans, otelSpan{
			TraceID:           traceID,
			SpanID:            deterministicID(fmt.Sprintf("%s/trial/%d", traceID, i), 8),
			ParentSpanID:      rootSpanID,
			Name:              "evalcircuit.trial",
			StartTimeUnixNano: fmt.Sprintf("%d", baseNano),
			EndTimeUnixNano:   fmt.Sprintf("%d", baseNano+durNano),
			Attributes:        attrs,
			Status:            status,
		})
	}

	tsStr := fmt.Sprintf("%d", baseNano)
	metrics := make([]otelMetric, 0, 4)
	accPoints := make([]otelDataPoint, 0, len(rep.Stats))
	critPoints := make([]otelDataPoint, 0, len(rep.Stats))
	p95Points := make([]otelDataPoint, 0, len(rep.Stats))
	costPoints := make([]otelDataPoint, 0, len(rep.Stats))
	for _, st := range rep.Stats {
		attrs := []otelAttr{
			strAttr("evalcircuit.variant", st.Variant),
			strAttr("evalcircuit.provider", st.Provider),
		}
		accPoints = append(accPoints, otelDataPoint{TimeUnixNano: tsStr, AsDouble: st.Accuracy, Attributes: attrs})
		critPoints = append(critPoints, otelDataPoint{TimeUnixNano: tsStr, AsDouble: float64(st.CriticalFailures), Attributes: attrs})
		p95Points = append(p95Points, otelDataPoint{TimeUnixNano: tsStr, AsDouble: st.P95MS, Attributes: attrs})
		if st.CostPerCorrect != nil {
			costPoints = append(costPoints, otelDataPoint{TimeUnixNano: tsStr, AsDouble: *st.CostPerCorrect, Attributes: attrs})
		}
	}
	metrics = append(metrics,
		otelMetric{Name: "evalcircuit.accuracy", Unit: "%", Gauge: otelGauge{DataPoints: accPoints}},
		otelMetric{Name: "evalcircuit.critical_failures", Unit: "1", Gauge: otelGauge{DataPoints: critPoints}},
		otelMetric{Name: "evalcircuit.p95_latency_ms", Unit: "ms", Gauge: otelGauge{DataPoints: p95Points}},
	)
	if len(costPoints) > 0 {
		metrics = append(metrics, otelMetric{Name: "evalcircuit.cost_per_correct_usd", Unit: "USD", Gauge: otelGauge{DataPoints: costPoints}})
	}

	return OTLPPayload{
		ResourceSpans: []resourceSpan{{
			Resource:   resource,
			ScopeSpans: []scopeSpan{{Scope: scope, Spans: spans}},
		}},
		ResourceMetrics: []resourceMetric{{
			Resource:     resource,
			ScopeMetrics: []scopeMetric{{Scope: scope, Metrics: metrics}},
		}},
	}
}

// WriteOTLPJSON atomically writes the redacted OTLP/JSON export to path with 0600 permissions.
func WriteOTLPJSON(path string, rep eval.Report) error {
	payload := BuildOTLPPayload(rep)
	raw, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	tmp, err := os.CreateTemp(filepath.Dir(path), ".otel-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if err := tmp.Chmod(0600); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if _, err := tmp.Write(raw); err != nil {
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
