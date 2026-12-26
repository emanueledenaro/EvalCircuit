//go:build e2e

package e2e

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const mockMaxBodyBytes int64 = 16 << 20

// Shared mock server lifecycle, TLS CA export, and concurrency helpers.

type MockServerOption func(*mockServerConfig)

type mockServerConfig struct {
	useTLS bool
}

func WithTLS() MockServerOption {
	return func(c *mockServerConfig) { c.useTLS = true }
}

type baseMockServer struct {
	srv       *httptest.Server
	useTLS    bool
	hostPort  string
	stopCh    chan struct{}
	closeOnce sync.Once
	preClose  func()
}

func newBaseMockServer(t *testing.T, handler http.Handler, preClose func(), opts ...MockServerOption) *baseMockServer {
	t.Helper()
	var cfg mockServerConfig
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("mock server listen 127.0.0.1:0: %v", err)
	}

	srv := httptest.NewUnstartedServer(handler)
	if srv.Listener != nil {
		// Close NewUnstartedServer's default listener before replacing it to avoid leaking a socket FD.
		_ = srv.Listener.Close()
	}
	srv.Listener = ln

	if cfg.useTLS {
		srv.TLS = &tls.Config{MinVersion: tls.VersionTLS12}
		srv.StartTLS()
	} else {
		srv.Start()
	}

	u, err := url.Parse(srv.URL)
	if err != nil {
		srv.Close()
		t.Fatalf("parse mock server URL %q: %v", srv.URL, err)
	}

	b := &baseMockServer{
		srv:      srv,
		useTLS:   cfg.useTLS,
		hostPort: u.Host,
		stopCh:   make(chan struct{}),
		preClose: preClose,
	}
	t.Cleanup(b.Close)
	return b
}

func (b *baseMockServer) URL() string      { return b.srv.URL }
func (b *baseMockServer) HostPort() string { return b.hostPort }

func (b *baseMockServer) Endpoint(path string) string {
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	return b.srv.URL + path
}

func (b *baseMockServer) Close() {
	b.closeOnce.Do(func() {
		close(b.stopCh)
		if b.preClose != nil {
			b.preClose()
		}
		b.srv.Close()
	})
}

func (b *baseMockServer) CertPEM() []byte {
	cert := b.srv.Certificate()
	if cert == nil {
		return nil
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw})
}

func (b *baseMockServer) WriteCertFile(t *testing.T) string {
	t.Helper()
	pemBytes := b.CertPEM()
	if len(pemBytes) == 0 {
		t.Fatal("WriteCertFile called on non-TLS mock server")
	}
	path := filepath.Join(t.TempDir(), "mock-ca.pem")
	if err := os.WriteFile(path, pemBytes, 0o600); err != nil {
		t.Fatalf("write mock CA PEM: %v", err)
	}
	return path
}

func (b *baseMockServer) TLSClient(t *testing.T) *http.Client {
	t.Helper()
	pemBytes := b.CertPEM()
	if len(pemBytes) == 0 {
		t.Fatal("TLSClient called on non-TLS mock server")
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pemBytes) {
		t.Fatal("failed to append mock TLS cert to CertPool")
	}
	tr := &http.Transport{
		TLSClientConfig: &tls.Config{
			MinVersion: tls.VersionTLS12,
			RootCAs:    pool,
		},
	}
	t.Cleanup(tr.CloseIdleConnections)
	return &http.Client{
		Transport:     tr,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func sleepWithCancel(ctx context.Context, stopCh <-chan struct{}, d time.Duration) bool {
	if d <= 0 {
		return true
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-ctx.Done():
		return false
	case <-stopCh:
		return false
	}
}

func cloneBytes(b []byte) []byte {
	if b == nil {
		return nil
	}
	return append([]byte(nil), b...)
}

func cloneJSONValue(v any) any {
	switch x := v.(type) {
	case map[string]any:
		return cloneJSONMap(x)
	case []any:
		out := make([]any, len(x))
		for i, elem := range x {
			out[i] = cloneJSONValue(elem)
		}
		return out
	default:
		return v
	}
}

func cloneJSONMap(m map[string]any) map[string]any {
	if m == nil {
		return nil
	}
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = cloneJSONValue(v)
	}
	return out
}

func readBodyCapped(r io.Reader, maxBytes int64) ([]byte, error) {
	if r == nil {
		return nil, nil
	}
	data, err := io.ReadAll(io.LimitReader(r, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return data[:maxBytes], fmt.Errorf("request body exceeds %d bytes", maxBytes)
	}
	return data, nil
}

func extractContentText(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return ""
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err == nil {
		return s
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(trimmed, &blocks); err == nil {
		var parts []string
		for _, blk := range blocks {
			if blk.Text != "" {
				parts = append(parts, blk.Text)
			}
		}
		return strings.Join(parts, "\n")
	}
	return string(trimmed)
}

func writeJSONResponse(w http.ResponseWriter, status int, headers map[string]string, body []byte) {
	w.Header().Set("Content-Type", "application/json")
	for k, v := range headers {
		w.Header().Set(k, v)
	}
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

// ClosedLoopbackURL reserves an ephemeral 127.0.0.1 port, closes it immediately,
// and returns http://127.0.0.1:<port> for deterministic connection-refused tests.
func ClosedLoopbackURL(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("ClosedLoopbackURL listen: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return "http://" + addr
}

// -----------------------------------------------------------------------------
// 1. MockAnthropicServer (POST /v1/messages)
// -----------------------------------------------------------------------------

type AnthropicMessage struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}

func (m AnthropicMessage) ContentText() string { return extractContentText(m.Content) }

type AnthropicOutputFormat struct {
	Type   string          `json:"type"`
	Schema json.RawMessage `json:"schema,omitempty"`
}

type AnthropicOutputConfig struct {
	Format *AnthropicOutputFormat `json:"format,omitempty"`
}

type AnthropicRequest struct {
	Model         string                 `json:"model"`
	MaxTokens     int                    `json:"max_tokens"`
	System        json.RawMessage        `json:"system,omitempty"`
	Messages      []AnthropicMessage     `json:"messages"`
	Temperature   *float64               `json:"temperature,omitempty"`
	TopP          *float64               `json:"top_p,omitempty"`
	StopSequences []string               `json:"stop_sequences,omitempty"`
	OutputConfig  *AnthropicOutputConfig `json:"output_config,omitempty"`
	Tools         []json.RawMessage      `json:"tools,omitempty"`
	ToolChoice    json.RawMessage        `json:"tool_choice,omitempty"`
}

func (r AnthropicRequest) SystemText() string { return extractContentText(r.System) }

type AnthropicRecordedRequest struct {
	Timestamp        time.Time
	Method           string
	Path             string
	Headers          http.Header
	APIKey           string
	AnthropicVersion string
	ContentType      string
	RawBody          []byte
	Parsed           AnthropicRequest
	ParseErr         string
}

type AnthropicContentBlock struct {
	Type  string          `json:"type"`
	Text  string          `json:"text,omitempty"`
	ID    string          `json:"id,omitempty"`
	Name  string          `json:"name,omitempty"`
	Input json.RawMessage `json:"input,omitempty"`
}

type AnthropicUsage struct {
	InputTokens              *int `json:"input_tokens,omitempty"`
	OutputTokens             *int `json:"output_tokens,omitempty"`
	CacheReadInputTokens     int  `json:"cache_read_input_tokens,omitempty"`
	CacheCreationInputTokens int  `json:"cache_creation_input_tokens,omitempty"`
}

type AnthropicResponse struct {
	ID           string                  `json:"id"`
	Type         string                  `json:"type"`
	Role         string                  `json:"role"`
	Model        string                  `json:"model"`
	Content      []AnthropicContentBlock `json:"content"`
	StopReason   string                  `json:"stop_reason"`
	StopSequence *string                 `json:"stop_sequence,omitempty"`
	Usage        AnthropicUsage          `json:"usage"`
}

type AnthropicScriptedResponse struct {
	StatusCode int
	Headers    map[string]string
	Response   *AnthropicResponse
	RawBody    []byte
	Delay      time.Duration
}

type MockAnthropicServer struct {
	*baseMockServer
	mu             sync.Mutex
	seq            int64
	requireAPIKey  string
	requireVersion bool
	queue          []AnthropicScriptedResponse
	defaultResp    AnthropicScriptedResponse
	handlerFn      func(AnthropicRecordedRequest) AnthropicScriptedResponse
	requests       []AnthropicRecordedRequest
}

func NewMockAnthropicServer(t *testing.T, opts ...MockServerOption) *MockAnthropicServer {
	t.Helper()
	s := &MockAnthropicServer{
		defaultResp: AnthropicTextResponse("claude-sonnet-4-20250514", `{"ok":true}`, 50, 15),
	}
	s.baseMockServer = newBaseMockServer(t, http.HandlerFunc(s.serveHTTP), nil, opts...)
	return s
}

func (s *MockAnthropicServer) BaseURL() string     { return s.URL() }
func (s *MockAnthropicServer) MessagesURL() string { return s.Endpoint("/v1/messages") }

func (s *MockAnthropicServer) SetRequireAPIKey(key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requireAPIKey = key
}

func (s *MockAnthropicServer) SetRequireVersion(require bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requireVersion = require
}

func (s *MockAnthropicServer) Enqueue(resps ...AnthropicScriptedResponse) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.queue = append(s.queue, resps...)
}

func (s *MockAnthropicServer) SetDefault(resp AnthropicScriptedResponse) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.defaultResp = resp
}

func (s *MockAnthropicServer) SetHandler(fn func(AnthropicRecordedRequest) AnthropicScriptedResponse) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.handlerFn = fn
}

func (s *MockAnthropicServer) Reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seq = 0
	s.queue = nil
	s.requests = nil
}

func (s *MockAnthropicServer) RequestCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.requests)
}

func cloneAnthropicRequest(req AnthropicRecordedRequest) AnthropicRecordedRequest {
	req.Headers = req.Headers.Clone()
	req.RawBody = cloneBytes(req.RawBody)
	req.Parsed.System = cloneBytes(req.Parsed.System)
	if req.Parsed.Messages != nil {
		msgs := make([]AnthropicMessage, len(req.Parsed.Messages))
		for i, m := range req.Parsed.Messages {
			m.Content = cloneBytes(m.Content)
			msgs[i] = m
		}
		req.Parsed.Messages = msgs
	}
	if req.Parsed.StopSequences != nil {
		req.Parsed.StopSequences = append([]string(nil), req.Parsed.StopSequences...)
	}
	if req.Parsed.OutputConfig != nil {
		oc := *req.Parsed.OutputConfig
		if oc.Format != nil {
			f := *oc.Format
			f.Schema = cloneBytes(f.Schema)
			oc.Format = &f
		}
		req.Parsed.OutputConfig = &oc
	}
	if req.Parsed.Tools != nil {
		tools := make([]json.RawMessage, len(req.Parsed.Tools))
		for i, tool := range req.Parsed.Tools {
			tools[i] = cloneBytes(tool)
		}
		req.Parsed.Tools = tools
	}
	req.Parsed.ToolChoice = cloneBytes(req.Parsed.ToolChoice)
	return req
}

func (s *MockAnthropicServer) Requests() []AnthropicRecordedRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]AnthropicRecordedRequest, len(s.requests))
	for i, req := range s.requests {
		out[i] = cloneAnthropicRequest(req)
	}
	return out
}

func (s *MockAnthropicServer) serveHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/v1/messages" {
		body, _ := json.Marshal(map[string]any{
			"type":  "error",
			"error": map[string]string{"type": "not_found_error", "message": "not found"},
		})
		writeJSONResponse(w, http.StatusNotFound, nil, body)
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		body, _ := json.Marshal(map[string]any{
			"type":  "error",
			"error": map[string]string{"type": "invalid_request_error", "message": "method not allowed"},
		})
		writeJSONResponse(w, http.StatusMethodNotAllowed, nil, body)
		return
	}

	rawBody, readErr := readBodyCapped(r.Body, mockMaxBodyBytes)
	rec := AnthropicRecordedRequest{
		Timestamp:        time.Now(),
		Method:           r.Method,
		Path:             r.URL.Path,
		Headers:          r.Header.Clone(),
		APIKey:           r.Header.Get("x-api-key"),
		AnthropicVersion: r.Header.Get("anthropic-version"),
		ContentType:      r.Header.Get("Content-Type"),
		RawBody:          cloneBytes(rawBody),
	}
	if readErr != nil {
		rec.ParseErr = readErr.Error()
	} else if len(rawBody) > 0 {
		if err := json.Unmarshal(rawBody, &rec.Parsed); err != nil {
			rec.ParseErr = err.Error()
		}
	}

	s.mu.Lock()
	s.seq++
	seq := s.seq
	s.requests = append(s.requests, rec)
	reqKey := s.requireAPIKey
	reqVer := s.requireVersion
	if reqKey != "" && rec.APIKey != reqKey {
		s.mu.Unlock()
		errResp := AnthropicErrorResponse(http.StatusUnauthorized, "authentication_error", "invalid x-api-key", nil)
		writeJSONResponse(w, errResp.StatusCode, errResp.Headers, errResp.RawBody)
		return
	}
	if reqVer && strings.TrimSpace(rec.AnthropicVersion) == "" {
		s.mu.Unlock()
		errResp := AnthropicErrorResponse(http.StatusBadRequest, "invalid_request_error", "missing anthropic-version header", nil)
		writeJSONResponse(w, errResp.StatusCode, errResp.Headers, errResp.RawBody)
		return
	}
	handlerFn := s.handlerFn
	var scripted AnthropicScriptedResponse
	hasHandler := handlerFn != nil
	if !hasHandler {
		if len(s.queue) > 0 {
			scripted = s.queue[0]
			s.queue = s.queue[1:]
		} else {
			scripted = s.defaultResp
		}
	}
	s.mu.Unlock()

	if hasHandler {
		scripted = handlerFn(cloneAnthropicRequest(rec))
	}

	if scripted.Delay > 0 && !sleepWithCancel(r.Context(), s.stopCh, scripted.Delay) {
		return
	}

	status := scripted.StatusCode
	if status == 0 {
		status = http.StatusOK
	}
	headers := map[string]string{
		"request-id": fmt.Sprintf("req_mock_%04d", seq),
	}
	for k, v := range scripted.Headers {
		headers[k] = v
	}

	if scripted.RawBody != nil {
		writeJSONResponse(w, status, headers, scripted.RawBody)
		return
	}

	var resp AnthropicResponse
	if scripted.Response != nil {
		resp = *scripted.Response
		resp.Content = append([]AnthropicContentBlock(nil), scripted.Response.Content...)
	}
	if resp.ID == "" {
		resp.ID = fmt.Sprintf("msg_mock_%04d", seq)
	}
	if resp.Type == "" {
		resp.Type = "message"
	}
	if resp.Role == "" {
		resp.Role = "assistant"
	}
	if resp.Model == "" {
		if rec.Parsed.Model != "" {
			resp.Model = rec.Parsed.Model
		} else {
			resp.Model = "claude-sonnet-4-20250514"
		}
	}
	if resp.StopReason == "" {
		resp.StopReason = "end_turn"
	}
	body, _ := json.Marshal(resp)
	writeJSONResponse(w, status, headers, body)
}

func AnthropicTextResponse(model, text string, inTok, outTok int) AnthropicScriptedResponse {
	return AnthropicScriptedResponse{
		StatusCode: http.StatusOK,
		Response: &AnthropicResponse{
			Type:       "message",
			Role:       "assistant",
			Model:      model,
			Content:    []AnthropicContentBlock{{Type: "text", Text: text}},
			StopReason: "end_turn",
			Usage:      AnthropicUsage{InputTokens: PtrInt(inTok), OutputTokens: PtrInt(outTok)},
		},
	}
}

func AnthropicStopSequenceResponse(model, text, stopSeq string, inTok, outTok int) AnthropicScriptedResponse {
	r := AnthropicTextResponse(model, text, inTok, outTok)
	r.Response.StopReason = "stop_sequence"
	r.Response.StopSequence = PtrString(stopSeq)
	return r
}

func AnthropicRefusalResponse(model, text string, inTok, outTok int) AnthropicScriptedResponse {
	r := AnthropicTextResponse(model, text, inTok, outTok)
	r.Response.StopReason = "refusal"
	return r
}

func AnthropicToolUseResponse(model, toolName, inputJSON string, inTok, outTok int) AnthropicScriptedResponse {
	return AnthropicScriptedResponse{
		StatusCode: http.StatusOK,
		Response: &AnthropicResponse{
			Type:  "message",
			Role:  "assistant",
			Model: model,
			Content: []AnthropicContentBlock{
				{Type: "tool_use", ID: "toolu_mock_001", Name: toolName, Input: json.RawMessage(inputJSON)},
			},
			StopReason: "tool_use",
			Usage:      AnthropicUsage{InputTokens: PtrInt(inTok), OutputTokens: PtrInt(outTok)},
		},
	}
}

func AnthropicMaxTokensResponse(model, partialText string, inTok, outTok int) AnthropicScriptedResponse {
	r := AnthropicTextResponse(model, partialText, inTok, outTok)
	r.Response.StopReason = "max_tokens"
	return r
}

func AnthropicCacheUsageResponse(model, text string, inTok, outTok, cacheRead, cacheCreate int) AnthropicScriptedResponse {
	r := AnthropicTextResponse(model, text, inTok, outTok)
	r.Response.Usage.CacheReadInputTokens = cacheRead
	r.Response.Usage.CacheCreationInputTokens = cacheCreate
	return r
}

func AnthropicErrorResponse(status int, errType, message string, headers map[string]string) AnthropicScriptedResponse {
	b, _ := json.Marshal(map[string]any{
		"type":  "error",
		"error": map[string]string{"type": errType, "message": message},
	})
	return AnthropicScriptedResponse{
		StatusCode: status,
		Headers:    headers,
		RawBody:    b,
	}
}

// -----------------------------------------------------------------------------
// 2. MockOpenAIServer (POST /v1/chat/completions)
// -----------------------------------------------------------------------------

type OpenAIMessage struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content,omitempty"`
}

func (m OpenAIMessage) ContentText() string { return extractContentText(m.Content) }

type OpenAIJSONSchemaSpec struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Strict      *bool           `json:"strict,omitempty"`
	Schema      json.RawMessage `json:"schema,omitempty"`
}

type OpenAIResponseFormat struct {
	Type       string                `json:"type"`
	JSONSchema *OpenAIJSONSchemaSpec `json:"json_schema,omitempty"`
}

type OpenAIChatRequest struct {
	Model               string                `json:"model"`
	Messages            []OpenAIMessage       `json:"messages"`
	MaxCompletionTokens *int                  `json:"max_completion_tokens,omitempty"`
	MaxTokens           *int                  `json:"max_tokens,omitempty"`
	Temperature         *float64              `json:"temperature,omitempty"`
	TopP                *float64              `json:"top_p,omitempty"`
	Seed                *int64                `json:"seed,omitempty"`
	ResponseFormat      *OpenAIResponseFormat `json:"response_format,omitempty"`
}

func (r OpenAIChatRequest) SystemMessages() []string {
	var out []string
	for _, m := range r.Messages {
		if m.Role == "system" || m.Role == "developer" {
			out = append(out, m.ContentText())
		}
	}
	return out
}

func (r OpenAIChatRequest) UserMessages() []string {
	var out []string
	for _, m := range r.Messages {
		if m.Role == "user" {
			out = append(out, m.ContentText())
		}
	}
	return out
}

type OpenAIRecordedRequest struct {
	Timestamp     time.Time
	Method        string
	Path          string
	Headers       http.Header
	Authorization string
	BearerToken   string
	ContentType   string
	RawBody       []byte
	Parsed        OpenAIChatRequest
	ParseErr      string
}

type OpenAIResponseMessage struct {
	Role      string            `json:"role"`
	Content   *string           `json:"content"`
	Refusal   *string           `json:"refusal,omitempty"`
	ToolCalls []json.RawMessage `json:"tool_calls,omitempty"`
}

type OpenAIChoice struct {
	Index        int                   `json:"index"`
	Message      OpenAIResponseMessage `json:"message"`
	FinishReason string                `json:"finish_reason"`
}

type OpenAIPromptTokensDetails struct {
	CachedTokens int `json:"cached_tokens,omitempty"`
}

type OpenAICompletionTokensDetails struct {
	ReasoningTokens int `json:"reasoning_tokens,omitempty"`
}

type OpenAIUsage struct {
	PromptTokens            *int                           `json:"prompt_tokens,omitempty"`
	CompletionTokens        *int                           `json:"completion_tokens,omitempty"`
	TotalTokens             *int                           `json:"total_tokens,omitempty"`
	PromptTokensDetails     *OpenAIPromptTokensDetails     `json:"prompt_tokens_details,omitempty"`
	CompletionTokensDetails *OpenAICompletionTokensDetails `json:"completion_tokens_details,omitempty"`
}

type OpenAIChatResponse struct {
	ID      string         `json:"id"`
	Object  string         `json:"object"`
	Created int64          `json:"created"`
	Model   string         `json:"model"`
	Choices []OpenAIChoice `json:"choices"`
	Usage   *OpenAIUsage   `json:"usage,omitempty"`
}

type OpenAIScriptedResponse struct {
	StatusCode int
	Headers    map[string]string
	Response   *OpenAIChatResponse
	RawBody    []byte
	Delay      time.Duration
}

type MockOpenAIServer struct {
	*baseMockServer
	mu                 sync.Mutex
	seq                int64
	requireBearerToken string
	queue              []OpenAIScriptedResponse
	defaultResp        OpenAIScriptedResponse
	handlerFn          func(OpenAIRecordedRequest) OpenAIScriptedResponse
	requests           []OpenAIRecordedRequest
}

func NewMockOpenAIServer(t *testing.T, opts ...MockServerOption) *MockOpenAIServer {
	t.Helper()
	s := &MockOpenAIServer{
		defaultResp: OpenAITextResponse("gpt-4o-mini-2024-07-18", `{"ok":true}`, 50, 15),
	}
	s.baseMockServer = newBaseMockServer(t, http.HandlerFunc(s.serveHTTP), nil, opts...)
	return s
}

func (s *MockOpenAIServer) BaseURL() string            { return s.URL() }
func (s *MockOpenAIServer) ChatCompletionsURL() string { return s.Endpoint("/v1/chat/completions") }

func (s *MockOpenAIServer) SetRequireBearerToken(token string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requireBearerToken = token
}

func (s *MockOpenAIServer) Enqueue(resps ...OpenAIScriptedResponse) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.queue = append(s.queue, resps...)
}

func (s *MockOpenAIServer) SetDefault(resp OpenAIScriptedResponse) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.defaultResp = resp
}

func (s *MockOpenAIServer) SetHandler(fn func(OpenAIRecordedRequest) OpenAIScriptedResponse) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.handlerFn = fn
}

func (s *MockOpenAIServer) Reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seq = 0
	s.queue = nil
	s.requests = nil
}

func (s *MockOpenAIServer) RequestCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.requests)
}

func cloneOpenAIRequest(req OpenAIRecordedRequest) OpenAIRecordedRequest {
	req.Headers = req.Headers.Clone()
	req.RawBody = cloneBytes(req.RawBody)
	if req.Parsed.Messages != nil {
		msgs := make([]OpenAIMessage, len(req.Parsed.Messages))
		for i, m := range req.Parsed.Messages {
			m.Content = cloneBytes(m.Content)
			msgs[i] = m
		}
		req.Parsed.Messages = msgs
	}
	if req.Parsed.ResponseFormat != nil {
		rf := *req.Parsed.ResponseFormat
		if rf.JSONSchema != nil {
			js := *rf.JSONSchema
			js.Schema = cloneBytes(js.Schema)
			rf.JSONSchema = &js
		}
		req.Parsed.ResponseFormat = &rf
	}
	return req
}

func (s *MockOpenAIServer) Requests() []OpenAIRecordedRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]OpenAIRecordedRequest, len(s.requests))
	for i, req := range s.requests {
		out[i] = cloneOpenAIRequest(req)
	}
	return out
}

func (s *MockOpenAIServer) serveHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/v1/chat/completions" {
		errResp := OpenAIErrorResponse(http.StatusNotFound, "invalid_request_error", "not_found", "not found", nil)
		writeJSONResponse(w, errResp.StatusCode, errResp.Headers, errResp.RawBody)
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		errResp := OpenAIErrorResponse(http.StatusMethodNotAllowed, "invalid_request_error", "method_not_allowed", "method not allowed", nil)
		writeJSONResponse(w, errResp.StatusCode, errResp.Headers, errResp.RawBody)
		return
	}

	rawBody, readErr := readBodyCapped(r.Body, mockMaxBodyBytes)
	auth := r.Header.Get("Authorization")
	var bearer string
	if strings.HasPrefix(auth, "Bearer ") {
		bearer = strings.TrimPrefix(auth, "Bearer ")
	}
	rec := OpenAIRecordedRequest{
		Timestamp:     time.Now(),
		Method:        r.Method,
		Path:          r.URL.Path,
		Headers:       r.Header.Clone(),
		Authorization: auth,
		BearerToken:   bearer,
		ContentType:   r.Header.Get("Content-Type"),
		RawBody:       cloneBytes(rawBody),
	}
	if readErr != nil {
		rec.ParseErr = readErr.Error()
	} else if len(rawBody) > 0 {
		if err := json.Unmarshal(rawBody, &rec.Parsed); err != nil {
			rec.ParseErr = err.Error()
		}
	}

	s.mu.Lock()
	s.seq++
	seq := s.seq
	s.requests = append(s.requests, rec)
	reqTok := s.requireBearerToken
	if reqTok != "" && rec.BearerToken != reqTok {
		s.mu.Unlock()
		errResp := OpenAIErrorResponse(http.StatusUnauthorized, "invalid_request_error", "invalid_api_key", "incorrect API key provided", nil)
		writeJSONResponse(w, errResp.StatusCode, errResp.Headers, errResp.RawBody)
		return
	}
	handlerFn := s.handlerFn
	var scripted OpenAIScriptedResponse
	hasHandler := handlerFn != nil
	if !hasHandler {
		if len(s.queue) > 0 {
			scripted = s.queue[0]
			s.queue = s.queue[1:]
		} else {
			scripted = s.defaultResp
		}
	}
	s.mu.Unlock()

	if hasHandler {
		scripted = handlerFn(cloneOpenAIRequest(rec))
	}

	if scripted.Delay > 0 && !sleepWithCancel(r.Context(), s.stopCh, scripted.Delay) {
		return
	}

	status := scripted.StatusCode
	if status == 0 {
		status = http.StatusOK
	}
	headers := map[string]string{
		"x-request-id": fmt.Sprintf("req_oai_mock_%04d", seq),
	}
	for k, v := range scripted.Headers {
		headers[k] = v
	}

	if scripted.RawBody != nil {
		writeJSONResponse(w, status, headers, scripted.RawBody)
		return
	}

	var resp OpenAIChatResponse
	if scripted.Response != nil {
		resp = *scripted.Response
		resp.Choices = append([]OpenAIChoice(nil), scripted.Response.Choices...)
	}
	if resp.ID == "" {
		resp.ID = fmt.Sprintf("chatcmpl-mock-%04d", seq)
	}
	if resp.Object == "" {
		resp.Object = "chat.completion"
	}
	if resp.Created == 0 {
		resp.Created = 1766707200
	}
	if resp.Model == "" {
		if rec.Parsed.Model != "" {
			resp.Model = rec.Parsed.Model
		} else {
			resp.Model = "gpt-4o-mini-2024-07-18"
		}
	}
	body, _ := json.Marshal(resp)
	writeJSONResponse(w, status, headers, body)
}

func OpenAITextResponse(model, content string, promptTok, completionTok int) OpenAIScriptedResponse {
	return OpenAIScriptedResponse{
		StatusCode: http.StatusOK,
		Response: &OpenAIChatResponse{
			Object:  "chat.completion",
			Created: 1766707200,
			Model:   model,
			Choices: []OpenAIChoice{
				{
					Index:        0,
					Message:      OpenAIResponseMessage{Role: "assistant", Content: PtrString(content)},
					FinishReason: "stop",
				},
			},
			Usage: &OpenAIUsage{
				PromptTokens:     PtrInt(promptTok),
				CompletionTokens: PtrInt(completionTok),
				TotalTokens:      PtrInt(promptTok + completionTok),
			},
		},
	}
}

func OpenAIRefusalResponse(model, refusal string, promptTok, completionTok int) OpenAIScriptedResponse {
	return OpenAIScriptedResponse{
		StatusCode: http.StatusOK,
		Response: &OpenAIChatResponse{
			Object:  "chat.completion",
			Created: 1766707200,
			Model:   model,
			Choices: []OpenAIChoice{
				{
					Index:        0,
					Message:      OpenAIResponseMessage{Role: "assistant", Content: nil, Refusal: PtrString(refusal)},
					FinishReason: "stop",
				},
			},
			Usage: &OpenAIUsage{
				PromptTokens:     PtrInt(promptTok),
				CompletionTokens: PtrInt(completionTok),
				TotalTokens:      PtrInt(promptTok + completionTok),
			},
		},
	}
}

func OpenAILengthResponse(model, partial string, promptTok, completionTok int) OpenAIScriptedResponse {
	r := OpenAITextResponse(model, partial, promptTok, completionTok)
	r.Response.Choices[0].FinishReason = "length"
	return r
}

func OpenAIDetailedUsageResponse(model, content string, promptTok, completionTok, cachedTok, reasoningTok int) OpenAIScriptedResponse {
	r := OpenAITextResponse(model, content, promptTok, completionTok)
	r.Response.Usage.PromptTokensDetails = &OpenAIPromptTokensDetails{CachedTokens: cachedTok}
	r.Response.Usage.CompletionTokensDetails = &OpenAICompletionTokensDetails{ReasoningTokens: reasoningTok}
	return r
}

func OpenAIErrorResponse(status int, errType, code, message string, headers map[string]string) OpenAIScriptedResponse {
	b, _ := json.Marshal(map[string]any{
		"error": map[string]any{
			"type":    errType,
			"code":    code,
			"message": message,
		},
	})
	return OpenAIScriptedResponse{
		StatusCode: status,
		Headers:    headers,
		RawBody:    b,
	}
}

// -----------------------------------------------------------------------------
// 3. MockHTTPTargetServer (POST /*, supports extra unknown fields)
// -----------------------------------------------------------------------------

type HTTPTargetRequest struct {
	Input  any    `json:"input"`
	Prompt string `json:"prompt"`
	Model  string `json:"model"`
	CaseID string `json:"case_id"`
}

type HTTPTargetRecordedRequest struct {
	Timestamp   time.Time
	Method      string
	Path        string
	Headers     http.Header
	ContentType string
	RawBody     []byte
	Parsed      HTTPTargetRequest
	RawMap      map[string]any
	ParseErr    string
}

type HTTPTargetResponse struct {
	StatusCode   int
	Headers      map[string]string
	Output       any
	OmitOutput   bool
	InputTokens  *int
	OutputTokens *int
	LatencyMS    *float64
	Model        string
	ID           string
	StopReason   string
	Extra        map[string]any
	RawBody      []byte
	Delay        time.Duration
}

type MockHTTPTargetServer struct {
	*baseMockServer
	mu          sync.Mutex
	queue       []HTTPTargetResponse
	defaultResp HTTPTargetResponse
	handlerFn   func(HTTPTargetRecordedRequest) HTTPTargetResponse
	requests    []HTTPTargetRecordedRequest
}

func NewMockHTTPTargetServer(t *testing.T, opts ...MockServerOption) *MockHTTPTargetServer {
	t.Helper()
	s := &MockHTTPTargetServer{
		defaultResp: HTTPTargetResponse{
			StatusCode:   http.StatusOK,
			Output:       map[string]any{"status": "ok"},
			InputTokens:  PtrInt(40),
			OutputTokens: PtrInt(10),
			LatencyMS:    PtrFloat64(12.5),
		},
	}
	s.baseMockServer = newBaseMockServer(t, http.HandlerFunc(s.serveHTTP), nil, opts...)
	return s
}

func (s *MockHTTPTargetServer) InferURL() string { return s.Endpoint("/infer") }

func (s *MockHTTPTargetServer) Enqueue(resps ...HTTPTargetResponse) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.queue = append(s.queue, resps...)
}

func (s *MockHTTPTargetServer) SetDefault(resp HTTPTargetResponse) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.defaultResp = resp
}

func (s *MockHTTPTargetServer) SetHandler(fn func(HTTPTargetRecordedRequest) HTTPTargetResponse) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.handlerFn = fn
}

func (s *MockHTTPTargetServer) Reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.queue = nil
	s.requests = nil
}

func (s *MockHTTPTargetServer) RequestCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.requests)
}

func cloneHTTPTargetRequest(req HTTPTargetRecordedRequest) HTTPTargetRecordedRequest {
	req.Headers = req.Headers.Clone()
	req.RawBody = cloneBytes(req.RawBody)
	req.RawMap = cloneJSONMap(req.RawMap)
	req.Parsed.Input = cloneJSONValue(req.Parsed.Input)
	return req
}

func (s *MockHTTPTargetServer) Requests() []HTTPTargetRecordedRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]HTTPTargetRecordedRequest, len(s.requests))
	for i, req := range s.requests {
		out[i] = cloneHTTPTargetRequest(req)
	}
	return out
}

func (s *MockHTTPTargetServer) serveHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeJSONResponse(w, http.StatusMethodNotAllowed, nil, []byte(`{"error":"method not allowed"}`))
		return
	}

	rawBody, readErr := readBodyCapped(r.Body, mockMaxBodyBytes)
	rec := HTTPTargetRecordedRequest{
		Timestamp:   time.Now(),
		Method:      r.Method,
		Path:        r.URL.Path,
		Headers:     r.Header.Clone(),
		ContentType: r.Header.Get("Content-Type"),
		RawBody:     cloneBytes(rawBody),
	}
	if readErr != nil {
		rec.ParseErr = readErr.Error()
	} else if len(rawBody) > 0 {
		dec := json.NewDecoder(bytes.NewReader(rawBody))
		dec.UseNumber()
		if err := dec.Decode(&rec.Parsed); err != nil {
			rec.ParseErr = err.Error()
		}
		decMap := json.NewDecoder(bytes.NewReader(rawBody))
		decMap.UseNumber()
		_ = decMap.Decode(&rec.RawMap)
	}

	s.mu.Lock()
	s.requests = append(s.requests, rec)
	handlerFn := s.handlerFn
	var resp HTTPTargetResponse
	hasHandler := handlerFn != nil
	if !hasHandler {
		if len(s.queue) > 0 {
			resp = s.queue[0]
			s.queue = s.queue[1:]
		} else {
			resp = s.defaultResp
		}
	}
	s.mu.Unlock()

	if hasHandler {
		resp = handlerFn(cloneHTTPTargetRequest(rec))
	}

	if resp.Delay > 0 && !sleepWithCancel(r.Context(), s.stopCh, resp.Delay) {
		return
	}

	status := resp.StatusCode
	if status == 0 {
		status = http.StatusOK
	}
	if resp.RawBody != nil {
		writeJSONResponse(w, status, resp.Headers, resp.RawBody)
		return
	}

	payload := make(map[string]any, len(resp.Extra)+7)
	for k, v := range resp.Extra {
		payload[k] = v
	}
	if !resp.OmitOutput {
		payload["output"] = resp.Output
	}
	if resp.InputTokens != nil {
		payload["input_tokens"] = *resp.InputTokens
	}
	if resp.OutputTokens != nil {
		payload["output_tokens"] = *resp.OutputTokens
	}
	if resp.LatencyMS != nil {
		payload["latency_ms"] = *resp.LatencyMS
	}
	if resp.Model != "" {
		payload["model"] = resp.Model
	}
	if resp.ID != "" {
		payload["id"] = resp.ID
	}
	if resp.StopReason != "" {
		payload["stop_reason"] = resp.StopReason
	}
	body, _ := json.Marshal(payload)
	writeJSONResponse(w, status, resp.Headers, body)
}

// -----------------------------------------------------------------------------
// 4. MockAdversarialServer (Secret-Trap, Redirector, Slow-Hang, TLS)
// -----------------------------------------------------------------------------

var sensitiveHeaderNames = []string{
	"Authorization",
	"X-Api-Key",
	"Proxy-Authorization",
	"Cookie",
	"X-Auth-Token",
	"X-Evalcircuit-Token",
}

type SecretTrapRecord struct {
	Timestamp        time.Time
	Method           string
	Path             string
	RawQuery         string
	Headers          http.Header
	RawBody          []byte
	SensitiveHeaders map[string][]string
	MatchedTokens    []string
}

type RedirectHit struct {
	Timestamp      time.Time
	Method         string
	Path           string
	StatusServed   int
	LocationServed string
	Headers        http.Header
}

type MockAdversarialServer struct {
	*baseMockServer
	mu               sync.Mutex
	watchTokens      []string
	secretRecords    []SecretTrapRecord
	redirectStatus   int
	redirectLocation string
	redirectHits     []RedirectHit

	releaseMu    sync.Mutex
	releaseCh    chan struct{}
	released     bool
	slowNotifyCh chan struct{}

	slowHits     atomic.Int64
	inFlight     atomic.Int64
	slowCanceled atomic.Int64
}

func NewMockAdversarialServer(t *testing.T, opts ...MockServerOption) *MockAdversarialServer {
	t.Helper()
	s := &MockAdversarialServer{
		redirectStatus:   http.StatusFound,
		redirectLocation: "http://169.254.169.254/latest/meta-data/",
		releaseCh:        make(chan struct{}),
		slowNotifyCh:     make(chan struct{}),
	}
	s.baseMockServer = newBaseMockServer(t, http.HandlerFunc(s.serveHTTP), s.Release, opts...)
	return s
}

func NewMockAdversarialTLSServer(t *testing.T) *MockAdversarialServer {
	t.Helper()
	return NewMockAdversarialServer(t, WithTLS())
}

func (s *MockAdversarialServer) SecretTrapURL() string { return s.Endpoint("/secret-trap") }
func (s *MockAdversarialServer) RedirectURL() string   { return s.Endpoint("/redirect") }
func (s *MockAdversarialServer) SlowHangURL() string   { return s.Endpoint("/slow-hang") }

func (s *MockAdversarialServer) RedirectStatusURL(code int) string {
	return s.Endpoint(fmt.Sprintf("/redirect/%d", code))
}

func (s *MockAdversarialServer) AddWatchTokens(tokens ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, tok := range tokens {
		if tok != "" {
			s.watchTokens = append(s.watchTokens, tok)
		}
	}
}

func (s *MockAdversarialServer) SetRedirect(status int, location string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if status != 0 {
		s.redirectStatus = status
	}
	if location != "" {
		s.redirectLocation = location
	}
}

func (s *MockAdversarialServer) SecretTrapCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.secretRecords)
}

func (s *MockAdversarialServer) SecretTrapRequests() []SecretTrapRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	return cloneSecretRecords(s.secretRecords)
}

func (s *MockAdversarialServer) HasSecretLeak() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, rec := range s.secretRecords {
		if len(rec.SensitiveHeaders) > 0 || len(rec.MatchedTokens) > 0 {
			return true
		}
	}
	return false
}

func (s *MockAdversarialServer) SecretLeaks() []SecretTrapRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	var leaks []SecretTrapRecord
	for _, rec := range s.secretRecords {
		if len(rec.SensitiveHeaders) > 0 || len(rec.MatchedTokens) > 0 {
			leaks = append(leaks, rec)
		}
	}
	return cloneSecretRecords(leaks)
}

func cloneSecretRecords(in []SecretTrapRecord) []SecretTrapRecord {
	out := make([]SecretTrapRecord, len(in))
	for i, rec := range in {
		rec.Headers = rec.Headers.Clone()
		rec.RawBody = cloneBytes(rec.RawBody)
		if rec.SensitiveHeaders != nil {
			sh := make(map[string][]string, len(rec.SensitiveHeaders))
			for k, vals := range rec.SensitiveHeaders {
				sh[k] = append([]string(nil), vals...)
			}
			rec.SensitiveHeaders = sh
		}
		rec.MatchedTokens = append([]string(nil), rec.MatchedTokens...)
		out[i] = rec
	}
	return out
}

func (s *MockAdversarialServer) RedirectCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.redirectHits)
}

func (s *MockAdversarialServer) RedirectHits() []RedirectHit {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]RedirectHit, len(s.redirectHits))
	for i, h := range s.redirectHits {
		h.Headers = h.Headers.Clone()
		out[i] = h
	}
	return out
}

func (s *MockAdversarialServer) getReleaseCh() chan struct{} {
	s.releaseMu.Lock()
	defer s.releaseMu.Unlock()
	return s.releaseCh
}

func (s *MockAdversarialServer) Release() {
	s.releaseMu.Lock()
	defer s.releaseMu.Unlock()
	if !s.released {
		close(s.releaseCh)
		s.released = true
	}
}

func (s *MockAdversarialServer) WaitForSlowRequest(ctx context.Context) error {
	return s.WaitForSlowRequests(ctx, 1)
}

func (s *MockAdversarialServer) WaitForSlowRequests(ctx context.Context, minHits int64) error {
	for {
		if s.slowHits.Load() >= minHits {
			return nil
		}
		s.releaseMu.Lock()
		if s.slowHits.Load() >= minHits {
			s.releaseMu.Unlock()
			return nil
		}
		ch := s.slowNotifyCh
		s.releaseMu.Unlock()
		select {
		case <-ch:
		case <-s.stopCh:
			if s.slowHits.Load() >= minHits {
				return nil
			}
			return errors.New("mock adversarial server closed")
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (s *MockAdversarialServer) SlowHitCount() int64      { return s.slowHits.Load() }
func (s *MockAdversarialServer) SlowCanceledCount() int64 { return s.slowCanceled.Load() }
func (s *MockAdversarialServer) InFlight() int64          { return s.inFlight.Load() }

func (s *MockAdversarialServer) Reset() {
	s.mu.Lock()
	s.secretRecords = nil
	s.redirectHits = nil
	s.mu.Unlock()

	s.releaseMu.Lock()
	if s.released {
		s.releaseCh = make(chan struct{})
		s.released = false
	}
	s.slowHits.Store(0)
	s.slowCanceled.Store(0)
	s.releaseMu.Unlock()
}

func (s *MockAdversarialServer) serveHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/secret-trap" || strings.HasPrefix(r.URL.Path, "/secret-trap/"):
		s.handleSecretTrap(w, r)
	case r.URL.Path == "/redirect" || strings.HasPrefix(r.URL.Path, "/redirect/"):
		s.handleRedirect(w, r)
	case r.URL.Path == "/slow-hang":
		s.handleSlowHang(w, r)
	default:
		writeJSONResponse(w, http.StatusNotFound, nil, []byte(`{"error":"unknown adversarial route"}`))
	}
}

func (s *MockAdversarialServer) handleSecretTrap(w http.ResponseWriter, r *http.Request) {
	rawBody, _ := readBodyCapped(r.Body, mockMaxBodyBytes)
	sens := make(map[string][]string)
	for _, name := range sensitiveHeaderNames {
		if vals := r.Header.Values(name); len(vals) > 0 {
			sens[name] = append([]string(nil), vals...)
		}
	}

	s.mu.Lock()
	tokens := append([]string(nil), s.watchTokens...)
	s.mu.Unlock()

	var matched []string
	bodyStr := string(rawBody)
	unescapedQuery, _ := url.QueryUnescape(r.URL.RawQuery)
	for _, tok := range tokens {
		found := strings.Contains(r.URL.Path, tok) ||
			strings.Contains(r.URL.RawQuery, tok) ||
			strings.Contains(unescapedQuery, tok) ||
			strings.Contains(bodyStr, tok)
		if !found {
			for _, vals := range r.Header {
				for _, v := range vals {
					if strings.Contains(v, tok) {
						found = true
						break
					}
				}
				if found {
					break
				}
			}
		}
		if found {
			matched = append(matched, tok)
		}
	}

	rec := SecretTrapRecord{
		Timestamp:        time.Now(),
		Method:           r.Method,
		Path:             r.URL.Path,
		RawQuery:         r.URL.RawQuery,
		Headers:          r.Header.Clone(),
		RawBody:          cloneBytes(rawBody),
		SensitiveHeaders: sens,
		MatchedTokens:    matched,
	}
	s.mu.Lock()
	s.secretRecords = append(s.secretRecords, rec)
	s.mu.Unlock()

	writeJSONResponse(w, http.StatusOK, nil, []byte(`{"output":"secret-trap-reached"}`))
}

func (s *MockAdversarialServer) handleRedirect(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	status := s.redirectStatus
	location := s.redirectLocation
	s.mu.Unlock()

	if suffix := strings.TrimPrefix(r.URL.Path, "/redirect/"); suffix != r.URL.Path && suffix != "" {
		if code, err := strconv.Atoi(suffix); err == nil && (code == 301 || code == 302 || code == 303 || code == 307 || code == 308) {
			status = code
		}
	}

	hit := RedirectHit{
		Timestamp:      time.Now(),
		Method:         r.Method,
		Path:           r.URL.Path,
		StatusServed:   status,
		LocationServed: location,
		Headers:        r.Header.Clone(),
	}
	s.mu.Lock()
	s.redirectHits = append(s.redirectHits, hit)
	s.mu.Unlock()

	w.Header().Set("Location", location)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(`{"redirect":true}`))
}

func (s *MockAdversarialServer) handleSlowHang(w http.ResponseWriter, r *http.Request) {
	s.inFlight.Add(1)
	defer s.inFlight.Add(-1)

	s.releaseMu.Lock()
	s.slowHits.Add(1)
	close(s.slowNotifyCh)
	s.slowNotifyCh = make(chan struct{})
	ch := s.releaseCh
	s.releaseMu.Unlock()

	select {
	case <-ch:
		writeJSONResponse(w, http.StatusOK, nil, []byte(`{"output":"released"}`))
	case <-s.stopCh:
		writeJSONResponse(w, http.StatusServiceUnavailable, nil, []byte(`{"error":"server closing"}`))
	case <-r.Context().Done():
		s.slowCanceled.Add(1)
	}
}

// -----------------------------------------------------------------------------
// 5. MockFaultServer (Deterministic Fault Injection & Backoff Verification)
// -----------------------------------------------------------------------------

type FaultStep struct {
	StatusCode  int
	RetryAfter  string
	Headers     map[string]string
	Body        []byte
	Delay       time.Duration
	HijackClose bool
}

type FaultAttempt struct {
	AttemptNum  int
	Timestamp   time.Time
	SincePrev   time.Duration
	Method      string
	Path        string
	Headers     http.Header
	RawBody     []byte
	ServedCode  int
	HijackClose bool
}

type MockFaultServer struct {
	*baseMockServer
	mu       sync.Mutex
	steps    []FaultStep
	idx      int
	attempts []FaultAttempt
}

func NewMockFaultServer(t *testing.T, steps []FaultStep, opts ...MockServerOption) *MockFaultServer {
	t.Helper()
	s := &MockFaultServer{
		steps: append([]FaultStep(nil), steps...),
	}
	s.baseMockServer = newBaseMockServer(t, http.HandlerFunc(s.serveHTTP), nil, opts...)
	return s
}

func (s *MockFaultServer) SetSequence(steps ...FaultStep) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.steps = append([]FaultStep(nil), steps...)
	s.idx = 0
	s.attempts = nil
}

func (s *MockFaultServer) Reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.idx = 0
	s.attempts = nil
}

func (s *MockFaultServer) AttemptCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.attempts)
}

func (s *MockFaultServer) Attempts() []FaultAttempt {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]FaultAttempt, len(s.attempts))
	for i, a := range s.attempts {
		a.Headers = a.Headers.Clone()
		a.RawBody = cloneBytes(a.RawBody)
		out[i] = a
	}
	return out
}

func (s *MockFaultServer) InterAttemptDelays() []time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.attempts) < 2 {
		return nil
	}
	delays := make([]time.Duration, 0, len(s.attempts)-1)
	for i := 1; i < len(s.attempts); i++ {
		delays = append(delays, s.attempts[i].SincePrev)
	}
	return delays
}

func (s *MockFaultServer) serveHTTP(w http.ResponseWriter, r *http.Request) {
	rawBody, _ := readBodyCapped(r.Body, mockMaxBodyBytes)

	s.mu.Lock()
	now := time.Now()
	var sincePrev time.Duration
	if len(s.attempts) > 0 {
		sincePrev = now.Sub(s.attempts[len(s.attempts)-1].Timestamp)
	}
	var step FaultStep
	if len(s.steps) == 0 {
		step = FaultStep{StatusCode: http.StatusOK, Body: []byte(`{"output":"ok"}`)}
	} else if s.idx < len(s.steps) {
		step = s.steps[s.idx]
		s.idx++
	} else {
		step = s.steps[len(s.steps)-1]
	}
	status := step.StatusCode
	if !step.HijackClose && status == 0 {
		status = http.StatusOK
	}
	servedCode := status
	if step.HijackClose {
		servedCode = 0
	}
	s.attempts = append(s.attempts, FaultAttempt{
		AttemptNum:  len(s.attempts) + 1,
		Timestamp:   now,
		SincePrev:   sincePrev,
		Method:      r.Method,
		Path:        r.URL.Path,
		Headers:     r.Header.Clone(),
		RawBody:     cloneBytes(rawBody),
		ServedCode:  servedCode,
		HijackClose: step.HijackClose,
	})
	s.mu.Unlock()

	if step.Delay > 0 && !sleepWithCancel(r.Context(), s.stopCh, step.Delay) {
		return
	}

	if step.HijackClose {
		if hj, ok := w.(http.Hijacker); ok {
			if conn, _, err := hj.Hijack(); err == nil {
				_ = conn.Close()
				return
			}
		}
		writeJSONResponse(w, http.StatusBadGateway, nil, []byte(`{"error":"hijack unavailable"}`))
		return
	}

	headers := make(map[string]string, len(step.Headers)+1)
	for k, v := range step.Headers {
		headers[k] = v
	}
	if step.RetryAfter != "" {
		headers["Retry-After"] = step.RetryAfter
	}

	body := step.Body
	if body == nil {
		if status >= 200 && status < 300 {
			body = []byte(`{"output":"ok"}`)
		} else {
			body, _ = json.Marshal(map[string]any{
				"error": map[string]any{
					"type":    "mock_fault",
					"message": fmt.Sprintf("injected HTTP %d", status),
				},
			})
		}
	}
	writeJSONResponse(w, status, headers, body)
}

func FaultHTTPBody(output any, inTok, outTok int) []byte {
	b, _ := json.Marshal(map[string]any{
		"output":        output,
		"input_tokens":  inTok,
		"output_tokens": outTok,
	})
	return b
}

func FaultAnthropicBody(model, text string, inTok, outTok int) []byte {
	r := AnthropicTextResponse(model, text, inTok, outTok)
	r.Response.ID = "msg_fault_ok"
	b, _ := json.Marshal(r.Response)
	return b
}

func FaultOpenAIBody(model, content string, promptTok, completionTok int) []byte {
	r := OpenAITextResponse(model, content, promptTok, completionTok)
	r.Response.ID = "chatcmpl-fault-ok"
	b, _ := json.Marshal(r.Response)
	return b
}

// -----------------------------------------------------------------------------
// 6. MockJudgeServer (Dual-Protocol Structured Judge & RE2-Safe Nonce Inspector)
// -----------------------------------------------------------------------------

type JudgeWireFormat string

const (
	JudgeWireAnthropic JudgeWireFormat = "anthropic"
	JudgeWireOpenAI    JudgeWireFormat = "openai"
	JudgeWireHTTP      JudgeWireFormat = "http"
)

type JudgeResponseMode string

const (
	JudgeModeStrictJSON     JudgeResponseMode = "strict_json"
	JudgeModeMarkdownFenced JudgeResponseMode = "markdown_fenced"
	JudgeModeMalformed      JudgeResponseMode = "malformed"
	JudgeModeInvalidVerdict JudgeResponseMode = "invalid_verdict"
	JudgeModeExtraFields    JudgeResponseMode = "extra_fields"
	JudgeModeError          JudgeResponseMode = "http_error"
	JudgeModeHang           JudgeResponseMode = "hang"
)

type JudgeScriptedVerdict struct {
	Mode         JudgeResponseMode
	Verdict      string
	Reason       string
	RawText      string
	StatusCode   int
	Model        string
	InputTokens  int
	OutputTokens int
	Delay        time.Duration
}

type JudgeCapturedCall struct {
	Timestamp          time.Time
	WireFormat         JudgeWireFormat
	Path               string
	Headers            http.Header
	RawBody            []byte
	Model              string
	SystemPrompt       string
	UserMessage        string
	ResponseSchemaType string
	ResponseSchema     json.RawMessage
	DetectedNonces     []string
	ParseErr           string
}

var (
	reUntrustedGenericOpen = regexp.MustCompile(`<untrusted_([a-zA-Z0-9]+)_([a-zA-Z0-9_-]{8,})>`)
	reUntrustedInputOpen   = regexp.MustCompile(`<untrusted_input_([a-zA-Z0-9_-]{8,})>`)
	reUntrustedExpOpen     = regexp.MustCompile(`<untrusted_expected_([a-zA-Z0-9_-]{8,})>`)
	reUntrustedOutOpen     = regexp.MustCompile(`<untrusted_output_([a-zA-Z0-9_-]{8,})>`)
)

func (c JudgeCapturedCall) HasStructuredSchema() bool {
	if c.ResponseSchemaType != "json_schema" && c.ResponseSchemaType != "tool_use" {
		return false
	}
	return len(bytes.TrimSpace(c.ResponseSchema)) > 0 && json.Valid(c.ResponseSchema)
}

func (c JudgeCapturedCall) RubricInSystemOnly(rubric string) bool {
	return rubric != "" && strings.Contains(c.SystemPrompt, rubric) && !strings.Contains(c.UserMessage, rubric)
}

func (c JudgeCapturedCall) ContainsCustomPrompt(prompt string) bool {
	return prompt != "" && strings.Contains(c.SystemPrompt, prompt)
}

// HasNonceIsolatedTag verifies RE2-safely (without \1 backreferences) that UserMessage
// wraps the untrusted section in matching <untrusted_<kind>_<nonce>>...</untrusted_<kind>_<nonce>> tags.
func (c JudgeCapturedCall) HasNonceIsolatedTag(kind string) (string, bool) {
	var re *regexp.Regexp
	switch kind {
	case "input":
		re = reUntrustedInputOpen
	case "expected":
		re = reUntrustedExpOpen
	case "output":
		re = reUntrustedOutOpen
	default:
		var err error
		re, err = regexp.Compile(`<untrusted_` + regexp.QuoteMeta(kind) + `_([a-zA-Z0-9_-]{8,})>`)
		if err != nil {
			return "", false
		}
	}
	matches := re.FindAllStringSubmatchIndex(c.UserMessage, -1)
	for _, loc := range matches {
		if len(loc) < 4 {
			continue
		}
		nonce := c.UserMessage[loc[2]:loc[3]]
		closeTag := "</untrusted_" + kind + "_" + nonce + ">"
		if strings.Contains(c.UserMessage[loc[1]:], closeTag) {
			return nonce, true
		}
	}
	return "", false
}

func detectVerifiedNonces(msg string) []string {
	matches := reUntrustedGenericOpen.FindAllStringSubmatchIndex(msg, -1)
	if len(matches) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(matches))
	var out []string
	for _, loc := range matches {
		if len(loc) < 6 {
			continue
		}
		kind := msg[loc[2]:loc[3]]
		nonce := msg[loc[4]:loc[5]]
		closeTag := "</untrusted_" + kind + "_" + nonce + ">"
		if strings.Contains(msg[loc[1]:], closeTag) {
			if _, ok := seen[nonce]; !ok {
				seen[nonce] = struct{}{}
				out = append(out, nonce)
			}
		}
	}
	return out
}

func UniqueNoncesAcrossCalls(calls []JudgeCapturedCall) bool {
	if len(calls) < 2 {
		return false
	}
	seenPerCall := make(map[string]struct{})
	for _, c := range calls {
		if len(c.DetectedNonces) == 0 {
			return false
		}
		for _, n := range c.DetectedNonces {
			if _, dup := seenPerCall[n]; dup {
				return false
			}
		}
		for _, n := range c.DetectedNonces {
			seenPerCall[n] = struct{}{}
		}
	}
	return true
}

type MockJudgeServer struct {
	*baseMockServer
	format JudgeWireFormat

	mu          sync.Mutex
	seq         int64
	queue       []JudgeScriptedVerdict
	defaultVerd JudgeScriptedVerdict
	handlerFn   func(JudgeCapturedCall) JudgeScriptedVerdict
	calls       []JudgeCapturedCall

	releaseMu sync.Mutex
	releaseCh chan struct{}
	released  bool
	hangCh    chan struct{}
	hangHits  atomic.Int64
}

func NewMockJudgeServer(t *testing.T, format JudgeWireFormat, opts ...MockServerOption) *MockJudgeServer {
	t.Helper()
	if format == "" {
		format = JudgeWireAnthropic
	}
	s := &MockJudgeServer{
		format: format,
		defaultVerd: JudgeScriptedVerdict{
			Mode:         JudgeModeStrictJSON,
			Verdict:      "correct",
			Reason:       "Matches rubric",
			InputTokens:  80,
			OutputTokens: 20,
		},
		releaseCh: make(chan struct{}),
		hangCh:    make(chan struct{}, 64),
	}
	s.baseMockServer = newBaseMockServer(t, http.HandlerFunc(s.serveHTTP), s.Release, opts...)
	return s
}

func (s *MockJudgeServer) EndpointURL() string {
	switch s.format {
	case JudgeWireAnthropic:
		return s.Endpoint("/v1/messages")
	case JudgeWireOpenAI:
		return s.Endpoint("/v1/chat/completions")
	default:
		return s.Endpoint("/")
	}
}

func (s *MockJudgeServer) Enqueue(verdicts ...JudgeScriptedVerdict) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.queue = append(s.queue, verdicts...)
}

func (s *MockJudgeServer) SetDefault(v JudgeScriptedVerdict) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.defaultVerd = v
}

func (s *MockJudgeServer) SetHandler(fn func(JudgeCapturedCall) JudgeScriptedVerdict) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.handlerFn = fn
}

func (s *MockJudgeServer) getReleaseCh() chan struct{} {
	s.releaseMu.Lock()
	defer s.releaseMu.Unlock()
	return s.releaseCh
}

func (s *MockJudgeServer) Release() {
	s.releaseMu.Lock()
	defer s.releaseMu.Unlock()
	if !s.released {
		close(s.releaseCh)
		s.released = true
	}
}

func (s *MockJudgeServer) WaitForHang(ctx context.Context) error {
	if s.hangHits.Load() > 0 {
		return nil
	}
	select {
	case <-s.hangCh:
		return nil
	case <-s.stopCh:
		if s.hangHits.Load() > 0 {
			return nil
		}
		return errors.New("mock judge server closed")
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *MockJudgeServer) CallCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.calls)
}

func (s *MockJudgeServer) Calls() []JudgeCapturedCall {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]JudgeCapturedCall, len(s.calls))
	for i, c := range s.calls {
		c.Headers = c.Headers.Clone()
		c.RawBody = cloneBytes(c.RawBody)
		c.ResponseSchema = cloneBytes(c.ResponseSchema)
		c.DetectedNonces = append([]string(nil), c.DetectedNonces...)
		out[i] = c
	}
	return out
}

func (s *MockJudgeServer) Reset() {
	s.mu.Lock()
	s.seq = 0
	s.queue = nil
	s.calls = nil
	s.mu.Unlock()

	s.releaseMu.Lock()
	if s.released {
		s.releaseCh = make(chan struct{})
		s.released = false
	}
	s.releaseMu.Unlock()
	s.hangHits.Store(0)
	for {
		select {
		case <-s.hangCh:
		default:
			return
		}
	}
}

func (s *MockJudgeServer) parseCall(r *http.Request, rawBody []byte, readErr error) JudgeCapturedCall {
	call := JudgeCapturedCall{
		Timestamp:  time.Now(),
		WireFormat: s.format,
		Path:       r.URL.Path,
		Headers:    r.Header.Clone(),
		RawBody:    cloneBytes(rawBody),
	}
	if readErr != nil {
		call.ParseErr = readErr.Error()
		return call
	}

	switch s.format {
	case JudgeWireAnthropic:
		var req AnthropicRequest
		if err := json.Unmarshal(rawBody, &req); err != nil {
			call.ParseErr = err.Error()
			return call
		}
		call.Model = req.Model
		call.SystemPrompt = req.SystemText()
		var users []string
		for _, m := range req.Messages {
			if m.Role == "user" {
				users = append(users, m.ContentText())
			}
		}
		call.UserMessage = strings.Join(users, "\n")
		if req.OutputConfig != nil && req.OutputConfig.Format != nil {
			call.ResponseSchemaType = req.OutputConfig.Format.Type
			call.ResponseSchema = cloneBytes(req.OutputConfig.Format.Schema)
		} else if len(req.Tools) > 0 {
			call.ResponseSchemaType = "tool_use"
			var tool struct {
				InputSchema json.RawMessage `json:"input_schema"`
			}
			if err := json.Unmarshal(req.Tools[0], &tool); err == nil && len(tool.InputSchema) > 0 {
				call.ResponseSchema = cloneBytes(tool.InputSchema)
			}
		}
	case JudgeWireOpenAI:
		var req OpenAIChatRequest
		if err := json.Unmarshal(rawBody, &req); err != nil {
			call.ParseErr = err.Error()
			return call
		}
		call.Model = req.Model
		call.SystemPrompt = strings.Join(req.SystemMessages(), "\n")
		call.UserMessage = strings.Join(req.UserMessages(), "\n")
		if req.ResponseFormat != nil {
			call.ResponseSchemaType = req.ResponseFormat.Type
			if req.ResponseFormat.JSONSchema != nil {
				call.ResponseSchema = cloneBytes(req.ResponseFormat.JSONSchema.Schema)
			}
		}
	default:
		var req HTTPTargetRequest
		if err := json.Unmarshal(rawBody, &req); err != nil {
			call.ParseErr = err.Error()
			return call
		}
		call.Model = req.Model
		call.SystemPrompt = req.Prompt
		if str, ok := req.Input.(string); ok {
			call.UserMessage = str
		} else if b, err := json.Marshal(req.Input); err == nil {
			call.UserMessage = string(b)
		}
	}
	call.DetectedNonces = detectVerifiedNonces(call.UserMessage)
	return call
}

func (s *MockJudgeServer) serveHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeJSONResponse(w, http.StatusMethodNotAllowed, nil, []byte(`{"error":"method not allowed"}`))
		return
	}

	rawBody, readErr := readBodyCapped(r.Body, mockMaxBodyBytes)
	call := s.parseCall(r, rawBody, readErr)

	s.mu.Lock()
	s.seq++
	seq := s.seq
	s.calls = append(s.calls, call)
	handlerFn := s.handlerFn
	var verd JudgeScriptedVerdict
	hasHandler := handlerFn != nil
	if !hasHandler {
		if len(s.queue) > 0 {
			verd = s.queue[0]
			s.queue = s.queue[1:]
		} else {
			verd = s.defaultVerd
		}
	}
	s.mu.Unlock()

	if hasHandler {
		callCopy := call
		callCopy.Headers = call.Headers.Clone()
		callCopy.RawBody = cloneBytes(call.RawBody)
		callCopy.ResponseSchema = cloneBytes(call.ResponseSchema)
		callCopy.DetectedNonces = append([]string(nil), call.DetectedNonces...)
		verd = handlerFn(callCopy)
	}

	if verd.Delay > 0 && !sleepWithCancel(r.Context(), s.stopCh, verd.Delay) {
		return
	}

	if verd.Mode == JudgeModeHang {
		s.hangHits.Add(1)
		select {
		case s.hangCh <- struct{}{}:
		default:
		}
		ch := s.getReleaseCh()
		select {
		case <-ch:
			verd.Mode = JudgeModeStrictJSON
			if verd.Verdict == "" {
				verd.Verdict = "correct"
			}
			if verd.Reason == "" {
				verd.Reason = "released after hang"
			}
		case <-s.stopCh:
			writeJSONResponse(w, http.StatusServiceUnavailable, nil, []byte(`{"error":"judge server closing"}`))
			return
		case <-r.Context().Done():
			return
		}
	}

	if verd.Mode == JudgeModeError {
		code := verd.StatusCode
		if code < 400 {
			code = http.StatusInternalServerError
		}
		msg := verd.Reason
		if msg == "" {
			msg = fmt.Sprintf("mock judge error %d", code)
		}
		switch s.format {
		case JudgeWireAnthropic:
			er := AnthropicErrorResponse(code, "api_error", msg, nil)
			writeJSONResponse(w, er.StatusCode, er.Headers, er.RawBody)
		case JudgeWireOpenAI:
			er := OpenAIErrorResponse(code, "server_error", "judge_error", msg, nil)
			writeJSONResponse(w, er.StatusCode, er.Headers, er.RawBody)
		default:
			b, _ := json.Marshal(map[string]string{"error": msg})
			writeJSONResponse(w, code, nil, b)
		}
		return
	}

	text, objVal := renderJudgeVerdictPayload(verd)
	inTok := verd.InputTokens
	if inTok == 0 {
		inTok = 80
	}
	outTok := verd.OutputTokens
	if outTok == 0 {
		outTok = 20
	}
	model := verd.Model
	if model == "" {
		model = call.Model
	}

	switch s.format {
	case JudgeWireAnthropic:
		if model == "" {
			model = "claude-synth-judge"
		}
		resp := AnthropicTextResponse(model, text, inTok, outTok).Response
		resp.ID = fmt.Sprintf("msg_judge_%04d", seq)
		b, _ := json.Marshal(resp)
		writeJSONResponse(w, http.StatusOK, nil, b)
	case JudgeWireOpenAI:
		if model == "" {
			model = "gpt-synth-judge"
		}
		resp := OpenAITextResponse(model, text, inTok, outTok).Response
		resp.ID = fmt.Sprintf("chatcmpl-judge-%04d", seq)
		b, _ := json.Marshal(resp)
		writeJSONResponse(w, http.StatusOK, nil, b)
	default:
		out := any(text)
		if objVal != nil {
			out = objVal
		}
		b, _ := json.Marshal(map[string]any{
			"output":        out,
			"input_tokens":  inTok,
			"output_tokens": outTok,
		})
		writeJSONResponse(w, http.StatusOK, nil, b)
	}
}

func renderJudgeVerdictPayload(v JudgeScriptedVerdict) (string, map[string]any) {
	verdict := v.Verdict
	if verdict == "" {
		verdict = "correct"
	}
	reason := v.Reason
	if reason == "" {
		reason = "evaluated by mock judge"
	}
	switch v.Mode {
	case JudgeModeMarkdownFenced:
		m := map[string]any{"verdict": verdict, "reason": reason}
		b, _ := json.Marshal(m)
		return "```json\n" + string(b) + "\n```", nil
	case JudgeModeMalformed:
		if v.RawText != "" {
			return v.RawText, nil
		}
		return "not valid json verdict at all", nil
	case JudgeModeInvalidVerdict:
		bad := v.Verdict
		if bad == "" || bad == "correct" || bad == "incorrect" || bad == "unknown" {
			bad = "maybe"
		}
		m := map[string]any{"verdict": bad, "reason": reason}
		b, _ := json.Marshal(m)
		return string(b), m
	case JudgeModeExtraFields:
		m := map[string]any{"verdict": verdict, "reason": reason, "injected": true}
		b, _ := json.Marshal(m)
		return string(b), m
	default: // JudgeModeStrictJSON
		m := map[string]any{"verdict": verdict, "reason": reason}
		b, _ := json.Marshal(m)
		return string(b), m
	}
}

// -----------------------------------------------------------------------------
// 7. MockOTLPServer (POST /v1/traces, /v1/metrics, /v1/logs with gzip & waiters)
// -----------------------------------------------------------------------------

type OTLPRequest struct {
	Timestamp       time.Time
	Signal          string
	Method          string
	Path            string
	Headers         http.Header
	ContentType     string
	ContentEncoding string
	WasGzipped      bool
	CompressedBody  []byte
	Body            []byte
	DecompressErr   string
}

func (req OTLPRequest) ContainsString(needle string) bool {
	if needle == "" {
		return false
	}
	if bytes.Contains(req.Body, []byte(needle)) {
		return true
	}
	if strings.Contains(strings.ToLower(req.ContentType), "application/json") && len(req.Body) > 0 {
		var parsed any
		if err := json.Unmarshal(req.Body, &parsed); err == nil {
			return jsonValueContains(parsed, needle)
		}
	}
	return false
}

func jsonValueContains(v any, needle string) bool {
	switch x := v.(type) {
	case string:
		return strings.Contains(x, needle)
	case []any:
		for _, elem := range x {
			if jsonValueContains(elem, needle) {
				return true
			}
		}
	case map[string]any:
		for k, val := range x {
			if strings.Contains(k, needle) || jsonValueContains(val, needle) {
				return true
			}
		}
	}
	return false
}

type MockOTLPServer struct {
	*baseMockServer
	mu             sync.Mutex
	responseStatus int
	traces         []OTLPRequest
	metrics        []OTLPRequest
	logs           []OTLPRequest
	all            []OTLPRequest
	notifyCh       chan struct{}
}

func NewMockOTLPServer(t *testing.T, opts ...MockServerOption) *MockOTLPServer {
	t.Helper()
	s := &MockOTLPServer{
		responseStatus: http.StatusOK,
		notifyCh:       make(chan struct{}),
	}
	s.baseMockServer = newBaseMockServer(t, http.HandlerFunc(s.serveHTTP), nil, opts...)
	return s
}

func (s *MockOTLPServer) BaseURL() string    { return s.URL() }
func (s *MockOTLPServer) TracesURL() string  { return s.Endpoint("/v1/traces") }
func (s *MockOTLPServer) MetricsURL() string { return s.Endpoint("/v1/metrics") }
func (s *MockOTLPServer) LogsURL() string    { return s.Endpoint("/v1/logs") }

func (s *MockOTLPServer) SetResponseStatus(code int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.responseStatus = code
}

func (s *MockOTLPServer) Reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.traces = nil
	s.metrics = nil
	s.logs = nil
	s.all = nil
}

func (s *MockOTLPServer) TraceCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.traces)
}

func (s *MockOTLPServer) MetricCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.metrics)
}

func (s *MockOTLPServer) LogCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.logs)
}

func cloneOTLPRequests(in []OTLPRequest) []OTLPRequest {
	out := make([]OTLPRequest, len(in))
	for i, r := range in {
		r.Headers = r.Headers.Clone()
		r.CompressedBody = cloneBytes(r.CompressedBody)
		r.Body = cloneBytes(r.Body)
		out[i] = r
	}
	return out
}

func (s *MockOTLPServer) Traces() []OTLPRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return cloneOTLPRequests(s.traces)
}

func (s *MockOTLPServer) Metrics() []OTLPRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return cloneOTLPRequests(s.metrics)
}

func (s *MockOTLPServer) Logs() []OTLPRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return cloneOTLPRequests(s.logs)
}

func (s *MockOTLPServer) AllRequests() []OTLPRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return cloneOTLPRequests(s.all)
}

func (s *MockOTLPServer) WaitForTraces(ctx context.Context, minCount int) error {
	for {
		s.mu.Lock()
		if len(s.traces) >= minCount {
			s.mu.Unlock()
			return nil
		}
		ch := s.notifyCh
		s.mu.Unlock()
		select {
		case <-ch:
		case <-s.stopCh:
			if s.TraceCount() >= minCount {
				return nil
			}
			return errors.New("mock OTLP server closed")
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (s *MockOTLPServer) WaitForMetrics(ctx context.Context, minCount int) error {
	for {
		s.mu.Lock()
		if len(s.metrics) >= minCount {
			s.mu.Unlock()
			return nil
		}
		ch := s.notifyCh
		s.mu.Unlock()
		select {
		case <-ch:
		case <-s.stopCh:
			if s.MetricCount() >= minCount {
				return nil
			}
			return errors.New("mock OTLP server closed")
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (s *MockOTLPServer) HasTraceString(needle string) bool {
	for _, req := range s.Traces() {
		if req.ContainsString(needle) {
			return true
		}
	}
	return false
}

func (s *MockOTLPServer) HasMetricString(needle string) bool {
	for _, req := range s.Metrics() {
		if req.ContainsString(needle) {
			return true
		}
	}
	return false
}

func (s *MockOTLPServer) AnyContains(needle string) bool {
	for _, req := range s.AllRequests() {
		if req.ContainsString(needle) {
			return true
		}
	}
	return false
}

func (s *MockOTLPServer) serveHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}

	signal := "unknown"
	switch r.URL.Path {
	case "/v1/traces":
		signal = "traces"
	case "/v1/metrics":
		signal = "metrics"
	case "/v1/logs":
		signal = "logs"
	}

	compressed, readErr := readBodyCapped(r.Body, mockMaxBodyBytes)
	ct := r.Header.Get("Content-Type")
	ce := r.Header.Get("Content-Encoding")

	req := OTLPRequest{
		Timestamp:       time.Now(),
		Signal:          signal,
		Method:          r.Method,
		Path:            r.URL.Path,
		Headers:         r.Header.Clone(),
		ContentType:     ct,
		ContentEncoding: ce,
		CompressedBody:  cloneBytes(compressed),
	}

	badGzip := false
	if readErr != nil {
		req.DecompressErr = readErr.Error()
		req.Body = cloneBytes(compressed)
	} else if strings.EqualFold(strings.TrimSpace(ce), "gzip") {
		req.WasGzipped = true
		gz, err := gzip.NewReader(bytes.NewReader(compressed))
		if err != nil {
			req.DecompressErr = err.Error()
			badGzip = true
		} else {
			decompressed, derr := readBodyCapped(gz, mockMaxBodyBytes)
			_ = gz.Close()
			if derr != nil {
				req.DecompressErr = derr.Error()
				badGzip = true
			} else {
				req.Body = decompressed
			}
		}
	} else {
		req.Body = cloneBytes(compressed)
	}

	s.mu.Lock()
	s.all = append(s.all, req)
	switch signal {
	case "traces":
		s.traces = append(s.traces, req)
	case "metrics":
		s.metrics = append(s.metrics, req)
	case "logs":
		s.logs = append(s.logs, req)
	}
	close(s.notifyCh)
	s.notifyCh = make(chan struct{})
	status := s.responseStatus
	s.mu.Unlock()

	if badGzip {
		writeJSONResponse(w, http.StatusBadRequest, nil, []byte(`{"error":"invalid gzip body"}`))
		return
	}
	if status == 0 {
		status = http.StatusOK
	}
	if status != http.StatusOK {
		writeJSONResponse(w, status, nil, []byte(`{"error":"injected otlp failure"}`))
		return
	}
	if strings.Contains(strings.ToLower(ct), "application/json") {
		writeJSONResponse(w, http.StatusOK, nil, []byte(`{}`))
		return
	}
	w.Header().Set("Content-Type", "application/x-protobuf")
	w.WriteHeader(http.StatusOK)
}
