package eval

import (
	"context"
	"encoding/json"
	"io"
	"net/url"
	"strings"
	"sync"
	"time"
)

const defaultOpenAIURL = "https://api.openai.com/v1/chat/completions"

// Provider defines an extensible model/target execution adapter.
type Provider interface {
	Name() string
	Call(ctx context.Context, r Runner, v Variant, c Case) (Result, error)
}

var (
	providersMu      sync.RWMutex
	defaultProviders = map[string]Provider{}
)

func init() {
	RegisterProvider(replayProvider{})
	RegisterProvider(httpProvider{})
	RegisterProvider(anthropicProvider{})
	RegisterProvider(openAIProvider{})
}

// RegisterProvider registers or overrides a provider adapter by name (thread-safe).
func RegisterProvider(p Provider) {
	if p == nil || p.Name() == "" {
		return
	}
	providersMu.Lock()
	defer providersMu.Unlock()
	defaultProviders[p.Name()] = p
}

// HasProvider reports whether a provider adapter is registered for name.
func HasProvider(name string) bool {
	providersMu.RLock()
	defer providersMu.RUnlock()
	_, ok := defaultProviders[name]
	return ok
}

func getProvider(name string) (Provider, bool) {
	providersMu.RLock()
	defer providersMu.RUnlock()
	p, ok := defaultProviders[name]
	return p, ok
}

type replayProvider struct{}

func (replayProvider) Name() string { return "replay" }
func (replayProvider) Call(_ context.Context, _ Runner, v Variant, c Case) (Result, error) {
	a, ok := c.Replay[v.ID]
	if !ok {
		return Result{}, NewErrorf(ErrorKindConfig, "missing replay record for variant %q case %q", v.ID, c.ID)
	}
	return a, nil
}

type httpProvider struct{}

func (httpProvider) Name() string { return "http" }
func (httpProvider) Call(ctx context.Context, r Runner, v Variant, c Case) (Result, error) {
	start := time.Now()
	targetURL, err := url.Parse(v.Endpoint)
	if err != nil {
		return Result{}, NewError(ErrorKindSecurityBlocked, "invalid endpoint URL")
	}
	if r.Policy == nil {
		return Result{}, NewError(ErrorKindSecurityBlocked, "network policy is not configured")
	}
	if err := r.Policy.AuthorizeURL(targetURL); err != nil {
		return Result{}, WrapError(ErrorKindSecurityBlocked, err.Error(), err)
	}
	headers := map[string]string{}
	if v.KeyEnv != "" {
		if r.Credentials == nil {
			return Result{}, NewError(ErrorKindSecurityBlocked, "credential resolver is not configured")
		}
		key, err := r.Credentials.Resolve(ctx, v.ID, v.Provider, v.KeyEnv, targetURL)
		if err != nil {
			return Result{}, classifyCredentialError(err)
		}
		if key != "" {
			headers["Authorization"] = "Bearer " + key
		}
	}
	payload := map[string]any{
		"input":   c.Input,
		"prompt":  v.Prompt,
		"model":   v.Model,
		"case_id": c.ID,
	}
	if v.Temperature != nil {
		payload["temperature"] = *v.Temperature
	}
	if v.TopP != nil {
		payload["top_p"] = *v.TopP
	}
	b, err := r.request(ctx, v.Endpoint, payload, headers)
	if err != nil {
		return Result{}, err
	}
	a, err := decodeHTTPTargetResult(b)
	if err != nil {
		return Result{}, err
	}
	a.LatencyMS = float64(time.Since(start).Microseconds()) / 1000
	return a, nil
}

type anthropicProvider struct{}

func (anthropicProvider) Name() string { return "anthropic" }
func (anthropicProvider) Call(ctx context.Context, r Runner, v Variant, c Case) (Result, error) {
	start := time.Now()
	endpoint := defaultAnthropicURL
	if v.Endpoint != "" {
		endpoint = v.Endpoint
	}
	targetURL, err := url.Parse(endpoint)
	if err != nil {
		return Result{}, NewError(ErrorKindSecurityBlocked, "invalid Anthropic endpoint URL")
	}
	if r.Policy == nil {
		return Result{}, NewError(ErrorKindSecurityBlocked, "network policy is not configured")
	}
	if err := r.Policy.AuthorizeURL(targetURL); err != nil {
		return Result{}, WrapError(ErrorKindSecurityBlocked, err.Error(), err)
	}
	if r.Credentials == nil {
		return Result{}, NewError(ErrorKindSecurityBlocked, "credential resolver is not configured")
	}
	key, err := r.Credentials.Resolve(ctx, v.ID, v.Provider, v.KeyEnv, targetURL)
	if err != nil {
		return Result{}, classifyCredentialError(err)
	}
	headers := map[string]string{
		"x-api-key":         key,
		"anthropic-version": "2023-06-01",
	}
	input, err := FormatValue(c.Input)
	if err != nil {
		return Result{}, err
	}
	payload := map[string]any{
		"model":      v.Model,
		"max_tokens": v.MaxTokens,
		"messages":   []map[string]string{{"role": "user", "content": input}},
	}
	if v.Prompt != "" {
		payload["system"] = v.Prompt
	}
	if v.Temperature != nil {
		payload["temperature"] = *v.Temperature
	}
	if v.TopP != nil {
		payload["top_p"] = *v.TopP
	}
	b, err := r.request(ctx, endpoint, payload, headers)
	if err != nil {
		return Result{}, err
	}
	a, err := parseAnthropicWithFormat(b, v.ResponseFormat)
	a.LatencyMS = float64(time.Since(start).Microseconds()) / 1000
	return a, err
}

// openAIProvider supports OpenAI and OpenAI-compatible Chat Completions endpoints.
type openAIProvider struct{}

func (openAIProvider) Name() string { return "openai" }
func (openAIProvider) Call(ctx context.Context, r Runner, v Variant, c Case) (Result, error) {
	start := time.Now()
	endpoint := defaultOpenAIURL
	if v.Endpoint != "" {
		endpoint = v.Endpoint
	}
	targetURL, err := url.Parse(endpoint)
	if err != nil {
		return Result{}, NewError(ErrorKindSecurityBlocked, "invalid OpenAI endpoint URL")
	}
	if r.Policy == nil {
		return Result{}, NewError(ErrorKindSecurityBlocked, "network policy is not configured")
	}
	if err := r.Policy.AuthorizeURL(targetURL); err != nil {
		return Result{}, WrapError(ErrorKindSecurityBlocked, err.Error(), err)
	}
	headers := map[string]string{}
	if v.KeyEnv != "" || strings.EqualFold(targetURL.Hostname(), "api.openai.com") {
		if r.Credentials == nil {
			return Result{}, NewError(ErrorKindSecurityBlocked, "credential resolver is not configured")
		}
		key, err := r.Credentials.Resolve(ctx, v.ID, v.Provider, v.KeyEnv, targetURL)
		if err != nil {
			return Result{}, classifyCredentialError(err)
		}
		if key != "" {
			headers["Authorization"] = "Bearer " + key
		}
	}
	input, err := FormatValue(c.Input)
	if err != nil {
		return Result{}, err
	}
	msgs := make([]map[string]string, 0, 2)
	if v.Prompt != "" {
		msgs = append(msgs, map[string]string{"role": "system", "content": v.Prompt})
	}
	msgs = append(msgs, map[string]string{"role": "user", "content": input})
	payload := map[string]any{
		"model":    v.Model,
		"messages": msgs,
	}
	if v.MaxTokens > 0 {
		payload["max_tokens"] = v.MaxTokens
	}
	if v.Temperature != nil {
		payload["temperature"] = *v.Temperature
	}
	if v.TopP != nil {
		payload["top_p"] = *v.TopP
	}
	if v.ResponseFormat == "json" {
		payload["response_format"] = map[string]string{"type": "json_object"}
	}
	b, err := r.request(ctx, endpoint, payload, headers)
	if err != nil {
		return Result{}, err
	}
	a, err := ParseOpenAI(b, v.ResponseFormat)
	a.LatencyMS = float64(time.Since(start).Microseconds()) / 1000
	return a, err
}

// ParseOpenAI parses an OpenAI Chat Completions JSON response with strict finish_reason
// checks, cached token awareness, and provenance extraction.
func ParseOpenAI(b []byte, responseFormat string) (Result, error) {
	var resp struct {
		Model   string `json:"model"`
		Choices []struct {
			FinishReason string `json:"finish_reason"`
			Message      struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
		Usage struct {
			PromptTokens        *int `json:"prompt_tokens"`
			CompletionTokens    *int `json:"completion_tokens"`
			PromptTokensDetails struct {
				CachedTokens int `json:"cached_tokens"`
			} `json:"prompt_tokens_details"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(b, &resp); err != nil {
		return Result{}, NewError(ErrorKindProvider, "invalid OpenAI response JSON")
	}
	if len(resp.Choices) == 0 {
		return Result{}, NewError(ErrorKindProvider, "OpenAI response contained no choices")
	}
	ch := resp.Choices[0]
	if ch.FinishReason != "stop" {
		return Result{}, NewErrorf(ErrorKindProvider, "incomplete OpenAI response: %q", ch.FinishReason)
	}
	if ch.Message.Content == "" {
		return Result{}, NewError(ErrorKindProvider, "OpenAI response contained empty content")
	}
	out, err := parseModelOutput(ch.Message.Content, responseFormat)
	if err != nil {
		return Result{}, err
	}
	// Cached prompt tokens have separate rates; avoid misreporting uncached pricing as exact.
	if resp.Usage.PromptTokensDetails.CachedTokens > 0 {
		resp.Usage.PromptTokens = nil
	}
	return Result{
		Output:        out,
		InputTokens:   resp.Usage.PromptTokens,
		OutputTokens:  resp.Usage.CompletionTokens,
		ModelResolved: resp.Model,
		StopReason:    ch.FinishReason,
	}, nil
}

func parseModelOutput(text, responseFormat string) (any, error) {
	if responseFormat == "text" {
		return text, nil
	}
	d := json.NewDecoder(strings.NewReader(text))
	d.UseNumber()
	var parsed any
	if d.Decode(&parsed) == nil {
		var extra any
		if d.Decode(&extra) == io.EOF {
			if responseFormat == "json" {
				return parsed, nil
			}
			// In default auto mode, decode JSON objects/arrays while avoiding silent
			// coercion of plain scalar text like "123", "true", or "null".
			switch parsed.(type) {
			case map[string]any, []any:
				return parsed, nil
			}
		}
	}
	if responseFormat == "json" {
		return nil, NewError(ErrorKindProvider, "model response is not valid JSON as required by response_format=json")
	}
	return text, nil
}
