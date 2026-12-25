package eval

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

const anthropicURL = "https://api.anthropic.com/v1/messages"

type Runner struct {
	Client       *http.Client
	AllowNetwork bool
}

func NewRunner(s Suite, allow bool) Runner {
	return Runner{&http.Client{Timeout: time.Duration(s.TimeoutSeconds) * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, allow}
}
func (r Runner) request(ctx context.Context, endpoint string, payload any, headers map[string]string) ([]byte, error) {
	if !r.AllowNetwork {
		return nil, fmt.Errorf("network disabilitato: usa --allow-network")
	}
	u, e := url.Parse(endpoint)
	if e != nil || u.User != nil || u.Host == "" || (u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1" || u.Hostname() == "::1"))) {
		return nil, fmt.Errorf("endpoint deve essere HTTPS o HTTP loopback")
	}
	b, e := json.Marshal(payload)
	if e != nil {
		return nil, e
	}
	req, e := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(b))
	if e != nil {
		return nil, e
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	res, e := r.Client.Do(req)
	if e != nil {
		return nil, fmt.Errorf("request non riuscita")
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %d", res.StatusCode)
	}
	body, e := io.ReadAll(io.LimitReader(res.Body, 8*1024*1024+1))
	if e != nil {
		return nil, e
	}
	if len(body) > 8*1024*1024 {
		return nil, fmt.Errorf("risposta troppo grande")
	}
	return body, nil
}
func (r Runner) Call(ctx context.Context, v Variant, c Case) (Result, error) {
	start := time.Now()
	if v.Provider == "replay" {
		a, ok := c.Replay[v.ID]
		if !ok {
			return Result{}, fmt.Errorf("replay mancante")
		}
		return a, nil
	}
	headers := map[string]string{}
	if v.Provider == "http" {
		if v.KeyEnv != "" {
			key := os.Getenv(v.KeyEnv)
			if key == "" {
				return Result{}, fmt.Errorf("variabile %s mancante", v.KeyEnv)
			}
			headers["Authorization"] = "Bearer " + key
		}
		b, e := r.request(ctx, v.Endpoint, map[string]any{"input": c.Input, "prompt": v.Prompt, "model": v.Model, "case_id": c.ID}, headers)
		if e != nil {
			return Result{}, e
		}
		var fields map[string]json.RawMessage
		if e = json.Unmarshal(b, &fields); e != nil || fields["output"] == nil {
			return Result{}, fmt.Errorf("campo output mancante")
		}
		var a Result
		if e = Decode(bytes.NewReader(b), &a); e != nil {
			return Result{}, fmt.Errorf("risposta HTTP non conforme al contratto")
		}
		a.LatencyMS = float64(time.Since(start).Microseconds()) / 1000
		return a, nil
	}
	if v.Provider != "anthropic" {
		return Result{}, fmt.Errorf("provider sconosciuto")
	}
	env := v.KeyEnv
	if env == "" {
		env = "ANTHROPIC_API_KEY"
	}
	key := os.Getenv(env)
	if key == "" {
		return Result{}, fmt.Errorf("variabile %s mancante", env)
	}
	headers["x-api-key"] = key
	headers["anthropic-version"] = "2023-06-01"
	input, ok := c.Input.(string)
	if !ok {
		b, _ := json.Marshal(c.Input)
		input = string(b)
	}
	payload := map[string]any{"model": v.Model, "max_tokens": v.MaxTokens, "messages": []map[string]string{{"role": "user", "content": input}}}
	if v.Prompt != "" {
		payload["system"] = v.Prompt
	}
	b, e := r.request(ctx, anthropicURL, payload, headers)
	if e != nil {
		return Result{}, e
	}
	a, e := ParseAnthropic(b)
	a.LatencyMS = float64(time.Since(start).Microseconds()) / 1000
	return a, e
}
func ParseAnthropic(b []byte) (Result, error) {
	var a struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		Stop  string `json:"stop_reason"`
		Usage struct {
			Input      *int `json:"input_tokens"`
			Output     *int `json:"output_tokens"`
			CacheRead  int  `json:"cache_read_input_tokens"`
			CacheWrite int  `json:"cache_creation_input_tokens"`
		} `json:"usage"`
	}
	if e := json.Unmarshal(b, &a); e != nil {
		return Result{}, fmt.Errorf("risposta Anthropic non valida")
	}
	if a.Stop != "end_turn" && a.Stop != "stop_sequence" {
		return Result{}, fmt.Errorf("risposta non completa: %s", a.Stop)
	}
	var text strings.Builder
	for _, p := range a.Content {
		if p.Type == "text" {
			text.WriteString(p.Text)
		}
	}
	if text.Len() == 0 {
		return Result{}, fmt.Errorf("output testuale assente")
	}
	var out any = text.String()
	d := json.NewDecoder(strings.NewReader(text.String()))
	d.UseNumber()
	var parsed any
	if d.Decode(&parsed) == nil {
		var extra any
		if d.Decode(&extra) == io.EOF {
			out = parsed
		}
	}
	// Cache rates are separate; do not pretend uncached-token pricing covers cached requests.
	if a.Usage.CacheRead > 0 || a.Usage.CacheWrite > 0 {
		a.Usage.Input = nil
	}
	return Result{Output: out, InputTokens: a.Usage.Input, OutputTokens: a.Usage.Output}, nil
}
