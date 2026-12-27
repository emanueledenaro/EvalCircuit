package eval

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"evalcircuit/internal/netsec"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	defaultAnthropicURL  = netsec.OfficialAnthropicURL
	maxResponseBodyBytes = 8 * 1024 * 1024
	defaultMaxBackoff    = 10 * time.Second
)

// Runner executes variant and judge calls under an explicit network policy,
// credential resolver, bounded retry policy, and fail-closed defaults.
type Runner struct {
	Client       *http.Client
	AllowNetwork bool
	Policy       netsec.NetworkPolicy
	Credentials  netsec.CredentialResolver
	MaxRetries   int
	BackoffBase  time.Duration
}

// RunnerOptions configures optional overrides for NewRunnerWithOptions.
type RunnerOptions struct {
	AllowNetwork bool
	Policy       netsec.NetworkPolicy
	Credentials  netsec.CredentialResolver
	Client       *http.Client
	MaxRetries   int
	BackoffBase  time.Duration
}

// NewRunner creates a Runner with a strictly fail-closed default network policy.
// Network destinations and credentials require explicit allowlisting via NewRunnerWithOptions.
func NewRunner(s Suite, allow bool) Runner {
	var policy netsec.NetworkPolicy
	if allow {
		p, err := netsec.NewPolicy(netsec.PolicyConfig{})
		if err == nil {
			policy = p
		}
	}
	return NewRunnerWithOptions(s, RunnerOptions{
		AllowNetwork: allow,
		Policy:       policy,
	})
}

// NewRunnerWithOptions creates a Runner configured with an explicit NetworkPolicy,
// CredentialResolver, retry count, and HTTP client settings.
func NewRunnerWithOptions(s Suite, opts RunnerOptions) Runner {
	timeout := time.Duration(s.TimeoutSeconds) * time.Second
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	policy := opts.Policy
	if opts.AllowNetwork && policy == nil {
		// Fail closed: caller must opt into destinations explicitly.
		p, err := netsec.NewPolicy(netsec.PolicyConfig{})
		if err == nil {
			policy = p
		}
	}
	creds := opts.Credentials
	if creds == nil && policy != nil {
		creds = netsec.NewEnvCredentialResolver(policy, nil, os.Getenv)
	}
	client := opts.Client
	if client == nil {
		if policy != nil {
			client = netsec.NewHTTPClient(policy, netsec.ClientOptions{
				Timeout: timeout,
			})
		} else {
			client = &http.Client{
				Timeout:       timeout,
				CheckRedirect: netsec.BlockRedirects,
			}
		}
	}
	maxRetries := opts.MaxRetries
	if maxRetries < 0 {
		maxRetries = 0
	}
	backoff := opts.BackoffBase
	if backoff <= 0 {
		backoff = 200 * time.Millisecond
	}
	return Runner{
		Client:       client,
		AllowNetwork: opts.AllowNetwork,
		Policy:       policy,
		Credentials:  creds,
		MaxRetries:   maxRetries,
		BackoffBase:  backoff,
	}
}

func (r Runner) request(ctx context.Context, endpoint string, payload any, headers map[string]string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, WrapError(ErrorKindCancelled, fmt.Sprintf("request cancelled: %v", err), err)
	}
	if !r.AllowNetwork {
		return nil, NewError(ErrorKindSecurityBlocked, "network disabled: pass --allow-network")
	}
	if r.Policy == nil {
		return nil, NewError(ErrorKindSecurityBlocked, "network policy is not configured")
	}
	u, err := url.Parse(endpoint)
	if err != nil {
		return nil, NewError(ErrorKindSecurityBlocked, "invalid endpoint URL")
	}
	if err := r.Policy.AuthorizeURL(u); err != nil {
		return nil, WrapError(ErrorKindSecurityBlocked, err.Error(), err)
	}
	safeTarget := netsec.SanitizeURL(u)

	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, WrapError(ErrorKindExecution, fmt.Sprintf("marshal request payload: %v", err), err)
	}

	attempts := r.MaxRetries + 1
	var lastErr error
	for attempt := 0; attempt < attempts; attempt++ {
		if attempt > 0 {
			if err := waitRetry(ctx, retryDelay(r.BackoffBase, attempt-1, lastErr)); err != nil {
				return nil, WrapError(ErrorKindCancelled, fmt.Sprintf("request cancelled during retry: %v", err), err)
			}
		}
		resBody, retryable, reqErr := r.doOnce(ctx, endpoint, safeTarget, bodyBytes, headers)
		if reqErr == nil {
			return resBody, nil
		}
		lastErr = reqErr
		if !retryable || attempt == attempts-1 {
			return nil, lastErr
		}
	}
	return nil, lastErr
}

type retryableHTTPError struct {
	status     int
	retryAfter time.Duration
	err        error
}

func (e *retryableHTTPError) Error() string { return e.err.Error() }
func (e *retryableHTTPError) Unwrap() error { return e.err }

func (r Runner) doOnce(ctx context.Context, endpoint, safeTarget string, bodyBytes []byte, headers map[string]string) ([]byte, bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, false, WrapError(ErrorKindExecution, fmt.Sprintf("build HTTP request for %s: %v", safeTarget, err), err)
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}

	res, err := r.Client.Do(req)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, false, WrapError(ErrorKindCancelled, fmt.Sprintf("request to %s cancelled: %v", safeTarget, err), err)
		}
		if netsec.IsSecurityBlocked(err) {
			return nil, false, WrapError(ErrorKindSecurityBlocked, err.Error(), err)
		}
		// Preserve sanitized transport diagnostics instead of discarding the underlying error.
		return nil, false, WrapError(ErrorKindProvider, fmt.Sprintf("request to %s failed: %s", safeTarget, sanitizeTransportError(err)), err)
	}
	defer res.Body.Close()

	if res.StatusCode < 200 || res.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4096))
		msg := fmt.Sprintf("HTTP %d from %s", res.StatusCode, safeTarget)
		typed := NewError(ErrorKindProvider, msg)
		if isRetryableStatus(res.StatusCode) {
			return nil, true, &retryableHTTPError{
				status:     res.StatusCode,
				retryAfter: parseRetryAfter(res.Header.Get("Retry-After")),
				err:        typed,
			}
		}
		return nil, false, typed
	}

	body, err := io.ReadAll(io.LimitReader(res.Body, maxResponseBodyBytes+1))
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, false, WrapError(ErrorKindCancelled, fmt.Sprintf("reading response from %s cancelled: %v", safeTarget, err), err)
		}
		return nil, false, WrapError(ErrorKindProvider, fmt.Sprintf("reading response from %s failed: %v", safeTarget, err), err)
	}
	if len(body) > maxResponseBodyBytes {
		return nil, false, NewErrorf(ErrorKindProvider, "response from %s exceeds %d bytes", safeTarget, maxResponseBodyBytes)
	}
	return body, false, nil
}

func isRetryableStatus(code int) bool {
	return code == http.StatusTooManyRequests ||
		code == http.StatusBadGateway ||
		code == http.StatusServiceUnavailable ||
		code == http.StatusGatewayTimeout
}

func parseRetryAfter(header string) time.Duration {
	header = strings.TrimSpace(header)
	if header == "" {
		return 0
	}
	if secs, err := strconv.Atoi(header); err == nil && secs >= 0 {
		d := time.Duration(secs) * time.Second
		if d > defaultMaxBackoff {
			return defaultMaxBackoff
		}
		return d
	}
	if when, err := http.ParseTime(header); err == nil {
		d := time.Until(when)
		if d <= 0 {
			return 0
		}
		if d > defaultMaxBackoff {
			return defaultMaxBackoff
		}
		return d
	}
	return 0
}

func retryDelay(base time.Duration, retryIndex int, err error) time.Duration {
	var re *retryableHTTPError
	if errors.As(err, &re) && re.retryAfter > 0 {
		return re.retryAfter
	}
	if retryIndex > 6 {
		retryIndex = 6
	}
	delay := base * time.Duration(1<<retryIndex)
	if delay > defaultMaxBackoff {
		delay = defaultMaxBackoff
	}
	// Apply 0..25% jitter to reduce thundering herds across concurrent workers.
	jitter := time.Duration(rand.Int64N(int64(delay/4) + 1))
	return delay + jitter
}

func waitRetry(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func sanitizeTransportError(err error) string {
	var ue *url.Error
	if errors.As(err, &ue) {
		parsed, parseErr := url.Parse(ue.URL)
		if parseErr == nil {
			return fmt.Sprintf("%s %s: %v", ue.Op, netsec.SanitizeURL(parsed), ue.Err)
		}
		if ue.Err != nil {
			return ue.Err.Error()
		}
	}
	return err.Error()
}

// Call invokes the configured variant provider via the registered Provider adapter.
func (r Runner) Call(ctx context.Context, v Variant, c Case) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, WrapError(ErrorKindCancelled, fmt.Sprintf("call cancelled: %v", err), err)
	}
	if v.Provider != "replay" && !r.AllowNetwork {
		return Result{}, NewError(ErrorKindSecurityBlocked, "network disabled: pass --allow-network")
	}
	p, ok := getProvider(v.Provider)
	if !ok {
		return Result{}, NewErrorf(ErrorKindConfig, "unknown provider: %s", v.Provider)
	}
	return p.Call(ctx, r, v, c)
}

func classifyCredentialError(err error) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return WrapError(ErrorKindCancelled, err.Error(), err)
	}
	if errors.Is(err, netsec.ErrCredentialMissing) {
		return WrapError(ErrorKindConfig, err.Error(), err)
	}
	if netsec.IsSecurityBlocked(err) {
		return WrapError(ErrorKindSecurityBlocked, err.Error(), err)
	}
	return WrapError(ErrorKindExecution, err.Error(), err)
}

// decodeHTTPTargetResult validates the required output contract while tolerating
// additive metadata fields (such as id or trace_id) returned by real services.
func decodeHTTPTargetResult(b []byte) (Result, error) {
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	var obj map[string]any
	if err := d.Decode(&obj); err != nil || obj == nil {
		return Result{}, NewError(ErrorKindProvider, "HTTP target response must be a JSON object")
	}
	var extra any
	if err := d.Decode(&extra); err != io.EOF {
		return Result{}, NewError(ErrorKindProvider, "HTTP target response contains trailing JSON")
	}
	outVal, ok := obj["output"]
	if !ok || outVal == nil {
		return Result{}, NewError(ErrorKindProvider, "HTTP target response missing output field")
	}
	res := Result{Output: outVal}
	if rawIn, ok := obj["input_tokens"]; ok && rawIn != nil {
		n, err := parseTokenCount(rawIn)
		if err != nil {
			return Result{}, NewError(ErrorKindProvider, "invalid input_tokens in HTTP target response")
		}
		res.InputTokens = &n
	}
	if rawOut, ok := obj["output_tokens"]; ok && rawOut != nil {
		n, err := parseTokenCount(rawOut)
		if err != nil {
			return Result{}, NewError(ErrorKindProvider, "invalid output_tokens in HTTP target response")
		}
		res.OutputTokens = &n
	}
	if rawLat, ok := obj["latency_ms"]; ok && rawLat != nil {
		f, err := parseNonNegFloat(rawLat)
		if err != nil {
			return Result{}, NewError(ErrorKindProvider, "invalid latency_ms in HTTP target response")
		}
		res.LatencyMS = f
	}
	if rawTC, ok := obj["tool_calls"]; ok && rawTC != nil {
		tcBytes, err := json.Marshal(rawTC)
		if err != nil {
			return Result{}, NewError(ErrorKindProvider, "invalid tool_calls in HTTP target response")
		}
		dTC := json.NewDecoder(bytes.NewReader(tcBytes))
		dTC.UseNumber()
		if err := dTC.Decode(&res.ToolCalls); err != nil {
			return Result{}, NewError(ErrorKindProvider, "invalid tool_calls format in HTTP target response")
		}
	}
	return res, nil
}

func parseTokenCount(v any) (int, error) {
	num, ok := v.(json.Number)
	if !ok {
		return 0, fmt.Errorf("expected number")
	}
	n, err := num.Int64()
	if err != nil || n < 0 {
		return 0, fmt.Errorf("expected non-negative integer")
	}
	return int(n), nil
}

func parseNonNegFloat(v any) (float64, error) {
	num, ok := v.(json.Number)
	if !ok {
		return 0, fmt.Errorf("expected number")
	}
	f, err := num.Float64()
	if err != nil || !nonNegativeFinite(f) {
		return 0, fmt.Errorf("expected non-negative finite number")
	}
	return f, nil
}

// ParseAnthropic parses an Anthropic Messages API JSON response with auto format decoding.
func ParseAnthropic(b []byte) (Result, error) {
	return parseAnthropicWithFormat(b, "")
}

func parseAnthropicWithFormat(b []byte, responseFormat string) (Result, error) {
	var a struct {
		Model   string `json:"model"`
		Content []struct {
			Type  string         `json:"type"`
			Text  string         `json:"text"`
			Name  string         `json:"name"`
			Input map[string]any `json:"input"`
		} `json:"content"`
		Stop  string `json:"stop_reason"`
		Usage struct {
			Input      *int `json:"input_tokens"`
			Output     *int `json:"output_tokens"`
			CacheRead  int  `json:"cache_read_input_tokens"`
			CacheWrite int  `json:"cache_creation_input_tokens"`
		} `json:"usage"`
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	if e := d.Decode(&a); e != nil {
		return Result{}, NewError(ErrorKindProvider, "invalid Anthropic response JSON")
	}
	if a.Stop != "end_turn" && a.Stop != "stop_sequence" && a.Stop != "tool_use" {
		return Result{}, NewErrorf(ErrorKindProvider, "incomplete Anthropic response: %s", a.Stop)
	}
	var text strings.Builder
	var toolCalls []ToolCall
	for _, p := range a.Content {
		switch p.Type {
		case "text":
			text.WriteString(p.Text)
		case "tool_use":
			if strings.TrimSpace(p.Name) == "" || p.Input == nil {
				return Result{}, NewError(ErrorKindProvider, "invalid Anthropic tool name or input")
			}
			toolCalls = append(toolCalls, ToolCall{Name: p.Name, Arguments: p.Input})
		}
	}
	if a.Stop == "tool_use" && len(toolCalls) == 0 {
		return Result{}, NewError(ErrorKindProvider, "missing Anthropic tool calls")
	}
	if text.Len() == 0 && len(toolCalls) == 0 {
		return Result{}, NewError(ErrorKindProvider, "Anthropic response contained no text or tool_use output")
	}
	var out any = ""
	if text.Len() > 0 {
		var err error
		out, err = parseModelOutput(text.String(), responseFormat)
		if err != nil {
			return Result{}, err
		}
	}
	// Cache rates are separate; do not pretend uncached-token pricing covers cached requests.
	if a.Usage.CacheRead > 0 || a.Usage.CacheWrite > 0 {
		a.Usage.Input = nil
	}
	return Result{
		Output:        out,
		ToolCalls:     toolCalls,
		InputTokens:   a.Usage.Input,
		OutputTokens:  a.Usage.Output,
		ModelResolved: a.Model,
		StopReason:    a.Stop,
	}, nil
}
