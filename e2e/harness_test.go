//go:build e2e

package e2e

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

const (
	DefaultCLITimeout       = 30 * time.Second
	DefaultWaitDelay        = 3 * time.Second
	DefaultMCPProtocolVer   = "2025-11-25"
	DefaultMCPCallTimeout   = 15 * time.Second
	DefaultDashboardStartup = 10 * time.Second
)

var (
	evalcircuitBin string
	repoRoot       string
)

// -----------------------------------------------------------------------------
// Unified TestMain & Subprocess Self-Test Helpers
// -----------------------------------------------------------------------------

func TestMain(m *testing.M) {
	os.Exit(runMain(m))
}

func runMain(m *testing.M) int {
	// Subprocess helper modes run BEFORE repo discovery or binary compilation.
	switch os.Getenv("EC_E2E_HELPER") {
	case "mock-dashboard":
		return runHelperMockDashboard()
	case "mock-mcp-signal":
		return runHelperMockMCPSignal()
	}

	root, err := findRepoRoot()
	if err != nil {
		fmt.Fprintf(os.Stderr, "e2e harness: failed to locate repo root: %v\n", err)
		return 1
	}
	repoRoot = root

	var tmpDir string
	defer func() {
		cleanupDockerImage()
		if tmpDir != "" {
			_ = os.RemoveAll(tmpDir)
		}
	}()

	if override := strings.TrimSpace(os.Getenv("EVALCIRCUIT_BIN")); override != "" {
		bin, err := resolveOverrideBinary(override, root)
		if err != nil {
			fmt.Fprintf(os.Stderr, "e2e harness: invalid EVALCIRCUIT_BIN=%q: %v\n", override, err)
			return 1
		}
		evalcircuitBin = bin
	} else {
		tmpDir, err = os.MkdirTemp("", "evalcircuit-e2e-bin-*")
		if err != nil {
			fmt.Fprintf(os.Stderr, "e2e harness: failed to create temp dir: %v\n", err)
			return 1
		}
		binName := "evalcircuit"
		if runtime.GOOS == "windows" {
			binName += ".exe"
		}
		binPath := filepath.Join(tmpDir, binName)
		if err := buildEvalCircuitBinary(root, binPath); err != nil {
			fmt.Fprintf(os.Stderr, "e2e harness: failed to build ./cmd/evalcircuit: %v\n", err)
			return 1
		}
		evalcircuitBin = binPath
	}

	return m.Run()
}

func runHelperMockDashboard() int {
	listenAddr := "127.0.0.1:0"
	for i := 1; i < len(os.Args); i++ {
		if os.Args[i] == "--listen" && i+1 < len(os.Args) {
			listenAddr = os.Args[i+1]
			i++
		} else if strings.HasPrefix(os.Args[i], "--listen=") {
			listenAddr = strings.TrimPrefix(os.Args[i], "--listen=")
		}
	}
	ln, err := net.Listen("tcp", listenAddr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "mock-dashboard listen %s: %v\n", listenAddr, err)
		return 1
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})
	mux.HandleFunc("/api/echo", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		resp, _ := json.Marshal(map[string]any{
			"method":              r.Method,
			"host":                r.Host,
			"origin":              r.Header.Get("Origin"),
			"content_type":        r.Header.Get("Content-Type"),
			"authorization":       r.Header.Get("Authorization"),
			"x_evalcircuit_token": r.Header.Get("X-EvalCircuit-Token"),
			"body":                string(body),
		})
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(resp)
	})
	srv := &http.Server{Handler: mux}
	errCh := make(chan error, 1)
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	fmt.Fprintf(os.Stdout, "Dashboard: http://%s\n", ln.Addr().String())

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	select {
	case <-ctx.Done():
		shutCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
		return 0
	case err := <-errCh:
		if err != nil {
			fmt.Fprintf(os.Stderr, "mock-dashboard serve error: %v\n", err)
			return 1
		}
		return 0
	}
}

func runHelperMockMCPSignal() int {
	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigCh)

	eofCh := make(chan struct{})
	go func() {
		defer close(eofCh)
		br := bufio.NewReader(os.Stdin)
		for {
			line, err := br.ReadBytes('\n')
			trimmed := bytes.TrimSpace(line)
			if len(trimmed) > 0 {
				var req struct {
					ID     json.RawMessage `json:"id"`
					Method string          `json:"method"`
				}
				if json.Unmarshal(trimmed, &req) == nil && len(req.ID) > 0 {
					var resp any
					switch req.Method {
					case "initialize":
						resp = map[string]any{
							"jsonrpc": "2.0",
							"id":      req.ID,
							"result": map[string]any{
								"protocolVersion": DefaultMCPProtocolVer,
								"capabilities":    map[string]any{},
								"serverInfo":      map[string]string{"name": "mock-mcp-signal", "version": "1.0.0"},
							},
						}
					case "ping":
						resp = map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{}}
					}
					if resp != nil {
						if b, merr := json.Marshal(resp); merr == nil {
							_, _ = os.Stdout.Write(append(b, '\n'))
						}
					}
				}
			}
			if err != nil {
				return
			}
		}
	}()

	select {
	case <-sigCh:
		return 0
	case <-eofCh:
		return 0
	}
}

func BinaryPath(t *testing.T) string {
	t.Helper()
	if evalcircuitBin == "" {
		t.Fatal("e2e harness not initialized: evalcircuitBin is empty")
	}
	return evalcircuitBin
}

func RepoRoot(t *testing.T) string {
	t.Helper()
	if repoRoot == "" {
		t.Fatal("e2e harness not initialized: repoRoot is empty")
	}
	return repoRoot
}

func RepoPath(t *testing.T, elems ...string) string {
	t.Helper()
	parts := append([]string{RepoRoot(t)}, elems...)
	return filepath.Join(parts...)
}

func isEvalCircuitRoot(dir string) bool {
	modBytes, err := os.ReadFile(filepath.Join(dir, "go.mod"))
	if err != nil {
		return false
	}
	var firstLine string
	for _, line := range strings.Split(string(modBytes), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			firstLine = trimmed
			break
		}
	}
	if firstLine != "module evalcircuit" {
		return false
	}
	_, err = os.Stat(filepath.Join(dir, "cmd", "evalcircuit", "main.go"))
	return err == nil
}

func findRepoRoot() (string, error) {
	if cwd, err := os.Getwd(); err == nil {
		dir := filepath.Clean(cwd)
		for {
			if isEvalCircuitRoot(dir) {
				return dir, nil
			}
			parent := filepath.Dir(dir)
			if parent == dir {
				break
			}
			dir = parent
		}
	}
	if _, file, _, ok := runtime.Caller(0); ok {
		cand := filepath.Clean(filepath.Dir(filepath.Dir(file)))
		if isEvalCircuitRoot(cand) {
			return cand, nil
		}
	}
	return "", errors.New("could not locate evalcircuit repository root (go.mod + cmd/evalcircuit/main.go)")
}

func resolveOverrideBinary(override, root string) (string, error) {
	override = strings.TrimSpace(override)
	if override == "" {
		return "", errors.New("empty binary path")
	}
	var candidates []string
	switch {
	case filepath.IsAbs(override):
		candidates = []string{override}
	case strings.ContainsRune(override, filepath.Separator):
		if abs, err := filepath.Abs(override); err == nil {
			candidates = append(candidates, abs)
		}
		candidates = append(candidates, filepath.Join(root, override))
	default:
		p, err := exec.LookPath(override)
		if err != nil {
			return "", fmt.Errorf("look up %q on PATH: %w", override, err)
		}
		candidates = []string{p}
	}

	var lastErr error
	for _, cand := range candidates {
		info, err := os.Stat(cand)
		if err != nil {
			lastErr = err
			continue
		}
		if info.IsDir() {
			lastErr = fmt.Errorf("%q is a directory", cand)
			continue
		}
		if runtime.GOOS != "windows" && (info.Mode()&0o111) == 0 {
			lastErr = fmt.Errorf("%q is not executable (mode %o)", cand, info.Mode())
			continue
		}
		abs, err := filepath.Abs(cand)
		if err != nil {
			return filepath.Clean(cand), nil
		}
		return filepath.Clean(abs), nil
	}
	if lastErr == nil {
		lastErr = errors.New("binary not found")
	}
	return "", lastErr
}

func buildEvalCircuitBinary(root, outPath string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", "build", "-o", outPath, "./cmd/evalcircuit")
	cmd.Dir = root
	cmd.Env = os.Environ()
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%w\n%s", err, string(out))
	}
	return nil
}

// -----------------------------------------------------------------------------
// Single Env Sanitizer & Shared Concurrency / Network Primitives
// -----------------------------------------------------------------------------

var allowedBaseEnvKeys = []string{
	"PATH",
	"HOME",
	"USER",
	"LOGNAME",
	"TMPDIR",
	"TMP",
	"TEMP",
	"LANG",
	"LC_ALL",
	"TZ",
	"SSL_CERT_FILE",
	"SSL_CERT_DIR",
	"SYSTEMROOT",
}

// SanitizedEnv builds a clean subprocess environment from a strict benign OS allowlist,
// sets NO_PROXY/no_proxy for loopback, removes any unset keys, and applies extra overrides.
func SanitizedEnv(extra map[string]string, unset ...string) []string {
	merged := make(map[string]string, len(allowedBaseEnvKeys)+len(extra)+2)
	for _, k := range allowedBaseEnvKeys {
		if v, ok := os.LookupEnv(k); ok {
			merged[k] = v
		}
	}
	merged["NO_PROXY"] = "127.0.0.1,localhost,::1"
	merged["no_proxy"] = "127.0.0.1,localhost,::1"
	for _, k := range unset {
		delete(merged, k)
	}
	for k, v := range extra {
		merged[k] = v
	}
	keys := make([]string, 0, len(merged))
	for k := range merged {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	env := make([]string, 0, len(keys))
	for _, k := range keys {
		env = append(env, k+"="+merged[k])
	}
	return env
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.Write(p)
}

func (s *syncBuffer) Bytes() []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]byte(nil), s.buf.Bytes()...)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.String()
}

func ReserveLoopbackPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("ReserveLoopbackPort: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

func ReserveLoopbackAddr(t *testing.T) string {
	t.Helper()
	return fmt.Sprintf("127.0.0.1:%d", ReserveLoopbackPort(t))
}

func randHex(nBytes int) string {
	if nBytes <= 0 {
		nBytes = 4
	}
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%x", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}

// -----------------------------------------------------------------------------
// CLI Execution Harness (RunCLI, StartCLI, CLIProcess)
// -----------------------------------------------------------------------------

type CLIOptions struct {
	Dir              string
	Env              map[string]string
	UnsetEnv         []string
	Stdin            []byte
	StdinReader      io.Reader
	InteractiveStdin bool
	Timeout          time.Duration
}

type CLIResult struct {
	Args     []string
	ExitCode int
	Stdout   []byte
	Stderr   []byte
	Duration time.Duration
	TimedOut bool
	Signaled bool
	Signal   os.Signal
	Err      error
}

func (r CLIResult) StdoutString() string { return string(r.Stdout) }
func (r CLIResult) StderrString() string { return string(r.Stderr) }

func (r CLIResult) DecodeJSON(t *testing.T, dst any) {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(r.Stdout))
	dec.UseNumber()
	if err := dec.Decode(dst); err != nil {
		t.Fatalf("DecodeJSON failed for args %v (exit=%d): %v\nstdout:\n%s\nstderr:\n%s",
			r.Args, r.ExitCode, err, r.StdoutString(), r.StderrString())
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		t.Fatalf("DecodeJSON found trailing data after JSON for args %v: err=%v\nstdout:\n%s",
			r.Args, err, r.StdoutString())
	}
}

func (r CLIResult) DecodeMap(t *testing.T) map[string]any {
	t.Helper()
	var out map[string]any
	r.DecodeJSON(t, &out)
	return out
}

func RequireExitCode(t *testing.T, r CLIResult, want int) {
	t.Helper()
	if r.ExitCode != want || r.TimedOut || r.Signaled || r.Err != nil {
		t.Fatalf("CLI exit mismatch for args %v: got exit=%d timedOut=%v signaled=%v sig=%v err=%v; want exit=%d\nstdout:\n%s\nstderr:\n%s",
			r.Args, r.ExitCode, r.TimedOut, r.Signaled, r.Signal, r.Err, want, r.StdoutString(), r.StderrString())
	}
}

func extractProcessOutcome(waitErr error, ctxErr error) (exitCode int, timedOut bool, signaled bool, sig os.Signal, outErr error) {
	if waitErr == nil {
		return 0, false, false, nil, nil
	}
	var exitErr *exec.ExitError
	if errors.As(waitErr, &exitErr) {
		if ws, ok := exitErr.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			signaled = true
			sig = ws.Signal()
		}
	}
	if errors.Is(ctxErr, context.DeadlineExceeded) {
		return -1, true, signaled, sig, context.DeadlineExceeded
	}
	if exitErr != nil {
		if signaled {
			return -1, false, true, sig, waitErr
		}
		return exitErr.ExitCode(), false, false, nil, nil
	}
	return -1, false, false, nil, waitErr
}

func validateCLIOptions(t *testing.T, opts CLIOptions, allowInteractive bool) {
	t.Helper()
	modes := 0
	if len(opts.Stdin) > 0 {
		modes++
	}
	if opts.StdinReader != nil {
		modes++
	}
	if opts.InteractiveStdin {
		if !allowInteractive {
			t.Fatal("CLIOptions.InteractiveStdin is only valid with StartCLI")
		}
		modes++
	}
	if modes > 1 {
		t.Fatal("CLIOptions: Stdin, StdinReader, and InteractiveStdin are mutually exclusive")
	}
}

func RunCLI(t *testing.T, opts CLIOptions, args ...string) CLIResult {
	t.Helper()
	validateCLIOptions(t, opts, false)

	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = DefaultCLITimeout
	}
	dir := opts.Dir
	if dir == "" {
		dir = t.TempDir()
	}

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, BinaryPath(t), args...)
	cmd.Dir = dir
	cmd.Env = SanitizedEnv(opts.Env, opts.UnsetEnv...)
	cmd.WaitDelay = DefaultWaitDelay

	var stdout, stderr syncBuffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	var pipeR, pipeW *os.File
	var closeWOnce sync.Once
	closeW := func() {
		closeWOnce.Do(func() {
			if pipeW != nil {
				_ = pipeW.Close()
			}
		})
	}
	var copyReader io.Reader
	if len(opts.Stdin) > 0 {
		cmd.Stdin = bytes.NewReader(opts.Stdin)
	} else if opts.StdinReader != nil {
		if f, ok := opts.StdinReader.(*os.File); ok {
			cmd.Stdin = f
		} else {
			// Bridge non-*os.File readers through our own os.Pipe so os/exec passes an *os.File
			// directly to the child and cmd.Wait() never deadlocks in awaitGoroutines on timeout.
			var err error
			pipeR, pipeW, err = os.Pipe()
			if err != nil {
				t.Fatalf("RunCLI os.Pipe: %v", err)
			}
			cmd.Stdin = pipeR
			copyReader = opts.StdinReader
		}
	}

	started := time.Now()
	if err := cmd.Start(); err != nil {
		if pipeR != nil {
			_ = pipeR.Close()
		}
		closeW()
		return CLIResult{
			Args:     append([]string(nil), args...),
			ExitCode: -1,
			Duration: time.Since(started),
			Err:      err,
		}
	}
	if pipeR != nil {
		_ = pipeR.Close()
	}
	if copyReader != nil {
		go func() {
			_, _ = io.Copy(pipeW, copyReader)
			closeW()
		}()
	}

	waitErr := cmd.Wait()
	closeW()
	dur := time.Since(started)

	code, timedOut, signaled, sig, outErr := extractProcessOutcome(waitErr, ctx.Err())
	return CLIResult{
		Args:     append([]string(nil), args...),
		ExitCode: code,
		Stdout:   stdout.Bytes(),
		Stderr:   stderr.Bytes(),
		Duration: dur,
		TimedOut: timedOut,
		Signaled: signaled,
		Signal:   sig,
		Err:      outErr,
	}
}

type CLIProcess struct {
	args      []string
	cmd       *exec.Cmd
	cancel    context.CancelFunc
	ctx       context.Context
	stdout    *syncBuffer
	stderr    *syncBuffer
	stdinPipe io.WriteCloser
	stdinMu   sync.Mutex
	done      chan struct{}
	started   time.Time
	resMu     sync.Mutex
	result    CLIResult
}

func StartCLI(t *testing.T, opts CLIOptions, args ...string) *CLIProcess {
	t.Helper()
	validateCLIOptions(t, opts, true)

	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = DefaultCLITimeout
	}
	dir := opts.Dir
	if dir == "" {
		dir = t.TempDir()
	}

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	cmd := exec.CommandContext(ctx, BinaryPath(t), args...)
	cmd.Dir = dir
	cmd.Env = SanitizedEnv(opts.Env, opts.UnsetEnv...)
	cmd.WaitDelay = DefaultWaitDelay

	stdout := &syncBuffer{}
	stderr := &syncBuffer{}
	cmd.Stdout = stdout
	cmd.Stderr = stderr

	var stdinPipe io.WriteCloser
	var bridgeR, bridgeW *os.File
	var closeBridgeWOnce sync.Once
	closeBridgeW := func() {
		closeBridgeWOnce.Do(func() {
			if bridgeW != nil {
				_ = bridgeW.Close()
			}
		})
	}
	var copyReader io.Reader
	var err error
	switch {
	case opts.InteractiveStdin:
		stdinPipe, err = cmd.StdinPipe()
		if err != nil {
			cancel()
			t.Fatalf("StartCLI StdinPipe: %v", err)
		}
	case len(opts.Stdin) > 0:
		cmd.Stdin = bytes.NewReader(opts.Stdin)
	case opts.StdinReader != nil:
		if f, ok := opts.StdinReader.(*os.File); ok {
			cmd.Stdin = f
		} else {
			bridgeR, bridgeW, err = os.Pipe()
			if err != nil {
				cancel()
				t.Fatalf("StartCLI os.Pipe: %v", err)
			}
			cmd.Stdin = bridgeR
			copyReader = opts.StdinReader
		}
	}

	started := time.Now()
	if err := cmd.Start(); err != nil {
		if stdinPipe != nil {
			_ = stdinPipe.Close()
		}
		if bridgeR != nil {
			_ = bridgeR.Close()
		}
		closeBridgeW()
		cancel()
		t.Fatalf("StartCLI start %v: %v", args, err)
	}
	if bridgeR != nil {
		_ = bridgeR.Close()
	}
	if copyReader != nil {
		go func() {
			_, _ = io.Copy(bridgeW, copyReader)
			closeBridgeW()
		}()
	}

	p := &CLIProcess{
		args:      append([]string(nil), args...),
		cmd:       cmd,
		cancel:    cancel,
		ctx:       ctx,
		stdout:    stdout,
		stderr:    stderr,
		stdinPipe: stdinPipe,
		done:      make(chan struct{}),
		started:   started,
	}

	go func() {
		waitErr := cmd.Wait()
		closeBridgeW()
		dur := time.Since(p.started)
		code, timedOut, signaled, sig, outErr := extractProcessOutcome(waitErr, ctx.Err())
		p.resMu.Lock()
		p.result = CLIResult{
			Args:     p.args,
			ExitCode: code,
			Stdout:   p.stdout.Bytes(),
			Stderr:   p.stderr.Bytes(),
			Duration: dur,
			TimedOut: timedOut,
			Signaled: signaled,
			Signal:   sig,
			Err:      outErr,
		}
		p.resMu.Unlock()
		close(p.done)
	}()

	t.Cleanup(func() {
		_ = p.CloseStdin()
		closeBridgeW()
		select {
		case <-p.done:
			cancel()
			return
		default:
		}
		_ = p.SendSIGTERM()
		timer := time.NewTimer(2 * time.Second)
		select {
		case <-p.done:
			timer.Stop()
		case <-timer.C:
			cancel()
			<-p.done
		}
		cancel()
	})
	return p
}

func (p *CLIProcess) PID() int {
	if p.cmd != nil && p.cmd.Process != nil {
		return p.cmd.Process.Pid
	}
	return 0
}

func (p *CLIProcess) Stdin() io.WriteCloser {
	p.stdinMu.Lock()
	defer p.stdinMu.Unlock()
	return p.stdinPipe
}

func (p *CLIProcess) CloseStdin() error {
	p.stdinMu.Lock()
	pipe := p.stdinPipe
	p.stdinPipe = nil
	p.stdinMu.Unlock()
	if pipe != nil {
		return pipe.Close()
	}
	return nil
}

func (p *CLIProcess) Signal(sig os.Signal) error {
	if p.cmd == nil || p.cmd.Process == nil {
		return errors.New("process not started")
	}
	return p.cmd.Process.Signal(sig)
}

func (p *CLIProcess) SendSIGINT() error  { return p.Signal(os.Interrupt) }
func (p *CLIProcess) SendSIGTERM() error { return p.Signal(syscall.SIGTERM) }

func (p *CLIProcess) StdoutString() string { return p.stdout.String() }
func (p *CLIProcess) StderrString() string { return p.stderr.String() }

func (p *CLIProcess) WaitForOutput(substr string, timeout time.Duration) bool {
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	check := func() bool {
		return strings.Contains(p.stdout.String(), substr) || strings.Contains(p.stderr.String(), substr)
	}
	if check() {
		return true
	}
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-p.done:
			return check()
		case <-deadline.C:
			return check()
		case <-ticker.C:
			if check() {
				return true
			}
		}
	}
}

func (p *CLIProcess) Wait(timeout time.Duration) (CLIResult, bool) {
	if timeout <= 0 {
		timeout = DefaultCLITimeout
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-p.done:
		p.resMu.Lock()
		res := p.result
		p.resMu.Unlock()
		return res, true
	case <-timer.C:
		return CLIResult{}, false
	}
}

func (p *CLIProcess) MustWait(t *testing.T, timeout time.Duration) CLIResult {
	t.Helper()
	res, ok := p.Wait(timeout)
	if !ok {
		t.Fatalf("CLIProcess %v did not exit within %v\nstdout:\n%s\nstderr:\n%s",
			p.args, timeout, p.StdoutString(), p.StderrString())
	}
	return res
}

func (p *CLIProcess) Kill() {
	_ = p.CloseStdin()
	p.cancel()
	<-p.done
}

// -----------------------------------------------------------------------------
// Raw MCP JSON-RPC 2.0 Stdio Harness (MCPClient)
// -----------------------------------------------------------------------------

type JSONRPCError struct {
	Code    int64           `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *JSONRPCError) Error() string {
	return fmt.Sprintf("jsonrpc error %d: %s", e.Code, e.Message)
}

type JSONRPCResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *JSONRPCError   `json:"error,omitempty"`
}

type MCPImplementation struct {
	Name    string `json:"name"`
	Title   string `json:"title,omitempty"`
	Version string `json:"version"`
}

type MCPInitializeResult struct {
	ProtocolVersion string            `json:"protocolVersion"`
	Capabilities    map[string]any    `json:"capabilities"`
	ServerInfo      MCPImplementation `json:"serverInfo"`
	Instructions    string            `json:"instructions,omitempty"`
}

// All four hints use *bool to distinguish explicit false from omitted (MCP default true for destructive/openWorld).
type MCPToolAnnotations struct {
	Title           string `json:"title,omitempty"`
	ReadOnlyHint    *bool  `json:"readOnlyHint,omitempty"`
	IdempotentHint  *bool  `json:"idempotentHint,omitempty"`
	DestructiveHint *bool  `json:"destructiveHint,omitempty"`
	OpenWorldHint   *bool  `json:"openWorldHint,omitempty"`
}

type MCPTool struct {
	Name         string              `json:"name"`
	Title        string              `json:"title,omitempty"`
	Description  string              `json:"description,omitempty"`
	InputSchema  json.RawMessage     `json:"inputSchema"`
	OutputSchema json.RawMessage     `json:"outputSchema,omitempty"`
	Annotations  *MCPToolAnnotations `json:"annotations,omitempty"`
}

func (m MCPTool) InputSchemaMap() (map[string]any, error) {
	if len(m.InputSchema) == 0 {
		return nil, errors.New("empty inputSchema")
	}
	var out map[string]any
	if err := json.Unmarshal(m.InputSchema, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (m MCPTool) OutputSchemaMap() (map[string]any, error) {
	if len(m.OutputSchema) == 0 {
		return nil, errors.New("empty outputSchema")
	}
	var out map[string]any
	if err := json.Unmarshal(m.OutputSchema, &out); err != nil {
		return nil, err
	}
	return out, nil
}

type MCPListToolsResult struct {
	Tools      []MCPTool `json:"tools"`
	NextCursor string    `json:"nextCursor,omitempty"`
}

type MCPContentBlock struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	MIMEType string `json:"mimeType,omitempty"`
}

type MCPCallToolResult struct {
	Content           []MCPContentBlock `json:"content"`
	StructuredContent json.RawMessage   `json:"structuredContent,omitempty"`
	IsError           bool              `json:"isError,omitempty"`
}

func (r MCPCallToolResult) Text() string {
	var parts []string
	for _, blk := range r.Content {
		if blk.Type == "text" {
			parts = append(parts, blk.Text)
		}
	}
	return strings.Join(parts, "\n")
}

func (r MCPCallToolResult) UnmarshalTextJSON(dst any) error {
	txt := strings.TrimSpace(r.Text())
	if txt == "" {
		return errors.New("empty text content in tool result")
	}
	dec := json.NewDecoder(strings.NewReader(txt))
	dec.UseNumber()
	return dec.Decode(dst)
}

func (r MCPCallToolResult) UnmarshalStructured(dst any) error {
	if len(bytes.TrimSpace(r.StructuredContent)) == 0 {
		return errors.New("missing structuredContent in tool result")
	}
	dec := json.NewDecoder(bytes.NewReader(r.StructuredContent))
	dec.UseNumber()
	return dec.Decode(dst)
}

type MCPResource struct {
	URI         string `json:"uri"`
	Name        string `json:"name"`
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
	MIMEType    string `json:"mimeType,omitempty"`
	Size        int64  `json:"size,omitempty"`
}

type MCPListResourcesResult struct {
	Resources  []MCPResource `json:"resources"`
	NextCursor string        `json:"nextCursor,omitempty"`
}

type MCPResourceContent struct {
	URI      string `json:"uri"`
	MIMEType string `json:"mimeType,omitempty"`
	Text     string `json:"text,omitempty"`
	Blob     string `json:"blob,omitempty"`
}

type MCPReadResourceResult struct {
	Contents []MCPResourceContent `json:"contents"`
}

type MCPPromptArgument struct {
	Name        string `json:"name"`
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
	Required    bool   `json:"required,omitempty"`
}

type MCPPrompt struct {
	Name        string              `json:"name"`
	Title       string              `json:"title,omitempty"`
	Description string              `json:"description,omitempty"`
	Arguments   []MCPPromptArgument `json:"arguments,omitempty"`
}

type MCPListPromptsResult struct {
	Prompts    []MCPPrompt `json:"prompts"`
	NextCursor string      `json:"nextCursor,omitempty"`
}

type MCPPromptMessage struct {
	Role    string          `json:"role"`
	Content MCPContentBlock `json:"content"`
}

type MCPGetPromptResult struct {
	Description string             `json:"description,omitempty"`
	Messages    []MCPPromptMessage `json:"messages"`
}

type MCPWaitResult struct {
	ExitCode int
	Signaled bool
	Signal   os.Signal
	Err      error
}

type MCPOptions struct {
	Binary          string
	Args            []string
	Env             map[string]string
	WorkDir         string
	ProtocolVersion string
	CallTimeout     time.Duration
}

type MCPClient struct {
	cmd         *exec.Cmd
	stdin       io.WriteCloser
	stdout      io.ReadCloser
	stderr      *syncBuffer
	callTimeout time.Duration

	nextID  atomic.Int64
	writeMu sync.Mutex

	mu            sync.Mutex
	pending       map[int64]chan *JSONRPCResponse
	rawWaiter     chan []byte
	notifications [][]byte
	readErr       error
	stdinClosed   bool

	readDone chan struct{}

	waitOnce   sync.Once
	waitResult MCPWaitResult

	closeOnce sync.Once
}

func StartMCPRaw(t *testing.T, opts MCPOptions) *MCPClient {
	t.Helper()
	bin := opts.Binary
	if bin == "" {
		bin = BinaryPath(t)
	}
	args := opts.Args
	if args == nil {
		args = []string{"mcp"}
	}
	workDir := opts.WorkDir
	if workDir == "" {
		workDir = t.TempDir()
	}
	callTimeout := opts.CallTimeout
	if callTimeout <= 0 {
		callTimeout = DefaultMCPCallTimeout
	}

	cmd := exec.Command(bin, args...)
	cmd.Dir = workDir
	cmd.Env = SanitizedEnv(opts.Env)
	cmd.WaitDelay = DefaultWaitDelay

	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatalf("StartMCPRaw StdinPipe: %v", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		t.Fatalf("StartMCPRaw StdoutPipe: %v", err)
	}
	stderr := &syncBuffer{}
	cmd.Stderr = stderr

	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		t.Fatalf("StartMCPRaw start %s %v: %v", bin, args, err)
	}

	c := &MCPClient{
		cmd:         cmd,
		stdin:       stdin,
		stdout:      stdout,
		stderr:      stderr,
		callTimeout: callTimeout,
		pending:     make(map[int64]chan *JSONRPCResponse),
		readDone:    make(chan struct{}),
	}
	go c.readLoop()
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func StartMCP(t *testing.T, opts MCPOptions) (*MCPClient, MCPInitializeResult) {
	t.Helper()
	c := StartMCPRaw(t, opts)
	proto := opts.ProtocolVersion
	if proto == "" {
		proto = DefaultMCPProtocolVer
	}
	ctx, cancel := context.WithTimeout(context.Background(), c.callTimeout)
	defer cancel()
	initRes, err := c.Initialize(ctx, proto)
	if err != nil {
		t.Fatalf("StartMCP initialize failed: %v\nstderr:\n%s", err, c.Stderr())
	}
	return c, initRes
}

func NewMCPClientFromPipes(t *testing.T, stdin io.WriteCloser, stdout io.ReadCloser) *MCPClient {
	t.Helper()
	c := &MCPClient{
		stdin:       stdin,
		stdout:      stdout,
		stderr:      &syncBuffer{},
		callTimeout: DefaultMCPCallTimeout,
		pending:     make(map[int64]chan *JSONRPCResponse),
		readDone:    make(chan struct{}),
	}
	go c.readLoop()
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func (c *MCPClient) readLoop() {
	br := bufio.NewReaderSize(c.stdout, 64*1024)
	var finalErr error
	for {
		line, err := br.ReadBytes('\n')
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) > 0 {
			c.dispatchLine(trimmed)
		}
		if err != nil {
			finalErr = err
			break
		}
	}
	if finalErr == nil {
		finalErr = io.EOF
	}
	c.mu.Lock()
	c.readErr = finalErr
	for id, ch := range c.pending {
		close(ch)
		delete(c.pending, id)
	}
	if c.rawWaiter != nil {
		close(c.rawWaiter)
		c.rawWaiter = nil
	}
	c.mu.Unlock()
	close(c.readDone)
}

func (c *MCPClient) dispatchLine(trimmed []byte) {
	c.mu.Lock()
	if c.rawWaiter != nil {
		w := c.rawWaiter
		c.rawWaiter = nil
		c.mu.Unlock()
		w <- append([]byte(nil), trimmed...)
		return
	}
	c.mu.Unlock()

	var env struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Method  string          `json:"method"`
		Result  json.RawMessage `json:"result"`
		Error   *JSONRPCError   `json:"error"`
	}
	if err := json.Unmarshal(trimmed, &env); err != nil {
		return
	}
	idRaw := bytes.TrimSpace(env.ID)
	if env.Method != "" && (len(idRaw) == 0 || bytes.Equal(idRaw, []byte("null"))) {
		c.mu.Lock()
		c.notifications = append(c.notifications, append([]byte(nil), trimmed...))
		c.mu.Unlock()
		return
	}
	id, err := strconv.ParseInt(string(idRaw), 10, 64)
	if err != nil {
		return
	}
	c.mu.Lock()
	ch, ok := c.pending[id]
	if ok {
		delete(c.pending, id)
	}
	c.mu.Unlock()
	if ok {
		ch <- &JSONRPCResponse{
			JSONRPC: env.JSONRPC,
			ID:      append([]byte(nil), idRaw...),
			Result:  append([]byte(nil), env.Result...),
			Error:   env.Error,
		}
	}
}

func (c *MCPClient) writeLine(payload []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if len(payload) == 0 || payload[len(payload)-1] != '\n' {
		buf := make([]byte, len(payload)+1)
		copy(buf, payload)
		buf[len(payload)] = '\n'
		payload = buf
	}
	_, err := c.stdin.Write(payload)
	return err
}

func (c *MCPClient) ReadErr() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.readErr
}

func (c *MCPClient) Notifications() [][]byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([][]byte, len(c.notifications))
	for i, n := range c.notifications {
		out[i] = append([]byte(nil), n...)
	}
	return out
}

func (c *MCPClient) Stderr() string {
	return c.stderr.String()
}

func (c *MCPClient) Notify(method string, params any) error {
	msg := map[string]any{
		"jsonrpc": "2.0",
		"method":  method,
	}
	if params != nil {
		msg["params"] = params
	}
	b, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	return c.writeLine(b)
}

func (c *MCPClient) RawRequest(ctx context.Context, method string, params any) (*JSONRPCResponse, error) {
	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), c.callTimeout)
		defer cancel()
	}
	id := c.nextID.Add(1)
	ch := make(chan *JSONRPCResponse, 1)

	c.mu.Lock()
	if c.readErr != nil {
		err := c.readErr
		c.mu.Unlock()
		return nil, err
	}
	c.pending[id] = ch
	c.mu.Unlock()

	msg := map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  method,
	}
	if params != nil {
		msg["params"] = params
	}
	b, err := json.Marshal(msg)
	if err != nil {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return nil, err
	}
	if err := c.writeLine(b); err != nil {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return nil, err
	}

	select {
	case resp, ok := <-ch:
		if !ok {
			if rerr := c.ReadErr(); rerr != nil {
				return nil, rerr
			}
			return nil, io.EOF
		}
		return resp, nil
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return nil, ctx.Err()
	}
}

func (c *MCPClient) SendRawLine(ctx context.Context, raw []byte) ([]byte, error) {
	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), c.callTimeout)
		defer cancel()
	}
	waiter := make(chan []byte, 1)

	c.mu.Lock()
	if c.readErr != nil {
		err := c.readErr
		c.mu.Unlock()
		return nil, err
	}
	c.rawWaiter = waiter
	c.mu.Unlock()

	if err := c.writeLine(raw); err != nil {
		c.mu.Lock()
		if c.rawWaiter == waiter {
			c.rawWaiter = nil
		}
		c.mu.Unlock()
		return nil, err
	}

	select {
	case line, ok := <-waiter:
		if !ok {
			if rerr := c.ReadErr(); rerr != nil {
				return nil, rerr
			}
			return nil, io.EOF
		}
		return line, nil
	case <-c.readDone:
		if rerr := c.ReadErr(); rerr != nil {
			return nil, rerr
		}
		return nil, io.EOF
	case <-ctx.Done():
		c.mu.Lock()
		if c.rawWaiter == waiter {
			c.rawWaiter = nil
		}
		c.mu.Unlock()
		return nil, ctx.Err()
	}
}

func (c *MCPClient) callTyped(ctx context.Context, method string, params any, dst any) error {
	resp, err := c.RawRequest(ctx, method, params)
	if err != nil {
		return err
	}
	if resp.Error != nil {
		return resp.Error
	}
	if dst != nil && len(resp.Result) > 0 {
		if err := json.Unmarshal(resp.Result, dst); err != nil {
			return fmt.Errorf("unmarshal %s result: %w (raw: %s)", method, err, string(resp.Result))
		}
	}
	return nil
}

func (c *MCPClient) Initialize(ctx context.Context, protocolVersion string) (MCPInitializeResult, error) {
	if protocolVersion == "" {
		protocolVersion = DefaultMCPProtocolVer
	}
	var res MCPInitializeResult
	params := map[string]any{
		"protocolVersion": protocolVersion,
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]string{"name": "evalcircuit-e2e", "version": "1.0.0"},
	}
	if err := c.callTyped(ctx, "initialize", params, &res); err != nil {
		return res, err
	}
	if err := c.Notify("notifications/initialized", map[string]any{}); err != nil {
		return res, fmt.Errorf("send notifications/initialized: %w", err)
	}
	return res, nil
}

func (c *MCPClient) ListTools(ctx context.Context) (MCPListToolsResult, error) {
	var res MCPListToolsResult
	err := c.callTyped(ctx, "tools/list", map[string]any{}, &res)
	return res, err
}

func (c *MCPClient) CallTool(ctx context.Context, name string, args any) (MCPCallToolResult, error) {
	if args == nil {
		args = map[string]any{}
	}
	var res MCPCallToolResult
	err := c.callTyped(ctx, "tools/call", map[string]any{"name": name, "arguments": args}, &res)
	return res, err
}

func (c *MCPClient) ListResources(ctx context.Context) (MCPListResourcesResult, error) {
	var res MCPListResourcesResult
	err := c.callTyped(ctx, "resources/list", map[string]any{}, &res)
	return res, err
}

func (c *MCPClient) ReadResource(ctx context.Context, uri string) (MCPReadResourceResult, error) {
	var res MCPReadResourceResult
	err := c.callTyped(ctx, "resources/read", map[string]any{"uri": uri}, &res)
	return res, err
}

func (c *MCPClient) ListPrompts(ctx context.Context) (MCPListPromptsResult, error) {
	var res MCPListPromptsResult
	err := c.callTyped(ctx, "prompts/list", map[string]any{}, &res)
	return res, err
}

func (c *MCPClient) GetPrompt(ctx context.Context, name string, args map[string]string) (MCPGetPromptResult, error) {
	params := map[string]any{"name": name}
	if args != nil {
		params["arguments"] = args
	}
	var res MCPGetPromptResult
	err := c.callTyped(ctx, "prompts/get", params, &res)
	return res, err
}

func (c *MCPClient) Signal(sig os.Signal) error {
	if c.cmd == nil || c.cmd.Process == nil {
		return errors.New("MCPClient has no subprocess")
	}
	return c.cmd.Process.Signal(sig)
}

func (c *MCPClient) waitCmdOnce() MCPWaitResult {
	c.waitOnce.Do(func() {
		if c.cmd == nil {
			c.waitResult = MCPWaitResult{ExitCode: 0}
			return
		}
		waitErr := c.cmd.Wait()
		code, _, signaled, sig, outErr := extractProcessOutcome(waitErr, nil)
		c.waitResult = MCPWaitResult{
			ExitCode: code,
			Signaled: signaled,
			Signal:   sig,
			Err:      outErr,
		}
	})
	return c.waitResult
}

func (c *MCPClient) Wait(timeout time.Duration) MCPWaitResult {
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	// Always drain readDone before calling cmd.Wait() to satisfy os/exec StdoutPipe ordering.
	select {
	case <-c.readDone:
		return c.waitCmdOnce()
	case <-timer.C:
		if c.cmd != nil && c.cmd.Process != nil {
			_ = c.cmd.Process.Kill()
		}
		killTimer := time.NewTimer(2 * time.Second)
		select {
		case <-c.readDone:
			killTimer.Stop()
			_ = c.waitCmdOnce()
		case <-killTimer.C:
			// Do not call cmd.Wait() while readLoop is still reading StdoutPipe.
		}
		return MCPWaitResult{ExitCode: -1, Err: context.DeadlineExceeded}
	}
}

func (c *MCPClient) Close() error {
	c.closeOnce.Do(func() {
		c.mu.Lock()
		closed := c.stdinClosed
		c.stdinClosed = true
		c.mu.Unlock()
		if !closed && c.stdin != nil {
			_ = c.stdin.Close()
		}

		if c.cmd != nil {
			timer := time.NewTimer(3 * time.Second)
			select {
			case <-c.readDone:
				timer.Stop()
			case <-timer.C:
				if c.cmd.Process != nil {
					_ = c.cmd.Process.Kill()
				}
				<-c.readDone
			}
			_ = c.waitCmdOnce()
		} else {
			if c.stdout != nil {
				_ = c.stdout.Close()
			}
			<-c.readDone
		}
	})
	return nil
}

// -----------------------------------------------------------------------------
// Dashboard HTTP Client & Subprocess Server Harness
// -----------------------------------------------------------------------------

type DashboardClient struct {
	BaseURL                 string
	DefaultHost             string
	DefaultOrigin           string
	DefaultBearerToken      string
	DefaultEvalCircuitToken string
	Timeout                 time.Duration

	transport *http.Transport
	http      *http.Client
}

type DashboardRequest struct {
	Method           string
	Path             string
	Host             string
	Origin           string
	OmitOrigin       bool
	ContentType      string
	OmitContentType  bool
	BearerToken      string
	EvalCircuitToken string
	OmitAuth         bool
	Headers          map[string]string
	Body             []byte
	BodyReader       io.Reader
	ContentLength    int64
	JSONBody         any
	Timeout          time.Duration
}

type DashboardResponse struct {
	StatusCode int
	Header     http.Header
	Body       []byte
	Location   string
}

func (r DashboardResponse) DecodeJSON(dst any) error {
	dec := json.NewDecoder(bytes.NewReader(r.Body))
	dec.UseNumber()
	return dec.Decode(dst)
}

func (r DashboardResponse) RequireStatus(t *testing.T, want int) {
	t.Helper()
	if r.StatusCode != want {
		body := string(r.Body)
		if len(body) > 512 {
			body = body[:512] + "...(truncated)"
		}
		t.Fatalf("unexpected HTTP status: got %d, want %d\nheaders: %v\nbody:\n%s",
			r.StatusCode, want, r.Header, body)
	}
}

func (r DashboardResponse) RequireSecurityHeaders(t *testing.T) {
	t.Helper()
	if strings.TrimSpace(r.Header.Get("Content-Security-Policy")) == "" {
		t.Errorf("missing Content-Security-Policy header")
	}
	if got := strings.TrimSpace(r.Header.Get("X-Frame-Options")); got != "DENY" {
		t.Errorf("X-Frame-Options = %q, want %q", got, "DENY")
	}
	if got := strings.TrimSpace(r.Header.Get("X-Content-Type-Options")); got != "nosniff" {
		t.Errorf("X-Content-Type-Options = %q, want %q", got, "nosniff")
	}
	if got := strings.TrimSpace(r.Header.Get("Referrer-Policy")); got != "no-referrer" {
		t.Errorf("Referrer-Policy = %q, want %q", got, "no-referrer")
	}
	if got := strings.ToLower(r.Header.Get("Cache-Control")); !strings.Contains(got, "no-store") {
		t.Errorf("Cache-Control = %q, want to contain %q", got, "no-store")
	}
}

func NewDashboardClient(baseURL string) *DashboardClient {
	tr := &http.Transport{
		DialContext:     (&net.Dialer{Timeout: 5 * time.Second}).DialContext,
		MaxIdleConns:    16,
		IdleConnTimeout: 30 * time.Second,
	}
	trimmed := strings.TrimRight(baseURL, "/")
	return &DashboardClient{
		BaseURL:       trimmed,
		DefaultOrigin: trimmed,
		Timeout:       15 * time.Second,
		transport:     tr,
		http: &http.Client{
			Transport: tr,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
}

func (c *DashboardClient) Close() {
	if c != nil && c.transport != nil {
		c.transport.CloseIdleConnections()
	}
}

func (c *DashboardClient) Do(ctx context.Context, r DashboardRequest) (DashboardResponse, error) {
	method := r.Method
	if method == "" {
		method = http.MethodGet
	}
	path := r.Path
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	targetURL := c.BaseURL + path

	timeout := r.Timeout
	if timeout <= 0 {
		timeout = c.Timeout
	}
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	if ctx == nil {
		ctx = context.Background()
	}
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var bodyReader io.Reader
	var contentLength int64 = -1
	contentType := r.ContentType
	switch {
	case r.JSONBody != nil:
		b, err := json.Marshal(r.JSONBody)
		if err != nil {
			return DashboardResponse{}, fmt.Errorf("marshal JSONBody: %w", err)
		}
		bodyReader = bytes.NewReader(b)
		contentLength = int64(len(b))
		if contentType == "" && !r.OmitContentType {
			contentType = "application/json"
		}
	case r.Body != nil:
		bodyReader = bytes.NewReader(r.Body)
		contentLength = int64(len(r.Body))
	case r.BodyReader != nil:
		bodyReader = r.BodyReader
		if r.ContentLength > 0 {
			contentLength = r.ContentLength
		}
	}

	req, err := http.NewRequestWithContext(reqCtx, method, targetURL, bodyReader)
	if err != nil {
		return DashboardResponse{}, err
	}
	if contentLength >= 0 {
		req.ContentLength = contentLength
	}

	// Go's net/http ignores req.Header["Host"]; assign req.Host explicitly.
	if r.Host != "" {
		req.Host = r.Host
	} else if c.DefaultHost != "" {
		req.Host = c.DefaultHost
	}

	for k, v := range r.Headers {
		req.Header.Set(k, v)
	}
	if !r.OmitContentType && contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if !r.OmitOrigin {
		origin := r.Origin
		if origin == "" && method == http.MethodPost {
			origin = c.DefaultOrigin
		}
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
	}
	if !r.OmitAuth {
		bearer := r.BearerToken
		if bearer == "" {
			bearer = c.DefaultBearerToken
		}
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		tok := r.EvalCircuitToken
		if tok == "" {
			tok = c.DefaultEvalCircuitToken
		}
		if tok != "" {
			req.Header.Set("X-EvalCircuit-Token", tok)
		}
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return DashboardResponse{}, err
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, mockMaxBodyBytes))
	if err != nil {
		return DashboardResponse{}, err
	}
	return DashboardResponse{
		StatusCode: resp.StatusCode,
		Header:     resp.Header.Clone(),
		Body:       respBody,
		Location:   resp.Header.Get("Location"),
	}, nil
}

func (c *DashboardClient) Get(ctx context.Context, path string) (DashboardResponse, error) {
	return c.Do(ctx, DashboardRequest{Method: http.MethodGet, Path: path})
}

func (c *DashboardClient) PostJSON(ctx context.Context, path string, payload any) (DashboardResponse, error) {
	return c.Do(ctx, DashboardRequest{Method: http.MethodPost, Path: path, JSONBody: payload})
}

func (c *DashboardClient) PostRaw(ctx context.Context, path, contentType string, body []byte) (DashboardResponse, error) {
	return c.Do(ctx, DashboardRequest{
		Method:      http.MethodPost,
		Path:        path,
		ContentType: contentType,
		Body:        body,
	})
}

// PostOversized sends a valid JSON object padded to sizeBytes (e.g. 4<<20 + 4096)
// so MaxBytesReader cleanly replies 413 without triggering premature client EPIPE flakes.
func (c *DashboardClient) PostOversized(ctx context.Context, path string, sizeBytes int) (DashboardResponse, error) {
	const prefix = `{"padding":"`
	const suffix = `"}`
	padLen := sizeBytes - len(prefix) - len(suffix)
	if padLen < 1 {
		padLen = 1
	}
	buf := make([]byte, 0, len(prefix)+padLen+len(suffix))
	buf = append(buf, prefix...)
	buf = append(buf, bytes.Repeat([]byte("a"), padLen)...)
	buf = append(buf, suffix...)
	return c.PostRaw(ctx, path, "application/json", buf)
}

var reListenAddr = regexp.MustCompile(`(?i)(?:https?://)?(127\.0\.0\.1|localhost|\[::1\]|\[::\]|0\.0\.0\.0):([1-9][0-9]{0,4})\b`)

func parseListenAddr(line string) (host, port string, ok bool) {
	matches := reListenAddr.FindAllStringSubmatch(line, -1)
	for _, m := range matches {
		if len(m) < 3 {
			continue
		}
		p, err := strconv.Atoi(m[2])
		if err != nil || p < 1 || p > 65535 {
			continue
		}
		return m[1], m[2], true
	}
	return "", "", false
}

type addrDetectWriter struct {
	buf    *syncBuffer
	mu     sync.Mutex
	line   bytes.Buffer
	addrCh chan string
	sent   bool
}

func (w *addrDetectWriter) Write(p []byte) (int, error) {
	_, _ = w.buf.Write(p)
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.sent {
		w.line.Write(p)
		for {
			data := w.line.Bytes()
			idx := bytes.IndexAny(data, "\r\n")
			if idx < 0 {
				// Wait for line terminator so port numbers split across pipe reads are never truncated.
				break
			}
			oneLine := string(data[:idx])
			w.line.Next(idx + 1)
			if host, port, ok := parseListenAddr(oneLine); ok {
				w.emitLocked(host, port)
				w.line.Reset()
				break
			}
		}
	}
	return len(p), nil
}

func (w *addrDetectWriter) emitLocked(host, port string) {
	if w.sent {
		return
	}
	addr := host + ":" + port
	select {
	case w.addrCh <- addr:
		w.sent = true
	default:
		w.sent = true
	}
}

type DashboardOptions struct {
	Binary                   string
	Listen                   string
	UIDir                    string
	AuthTokenEnv             string
	AuthTokenValue           string
	AllowUnauthenticatedBind bool
	AllowedHosts             []string
	AllowedOrigins           []string
	StoreDir                 string
	ExtraArgs                []string
	Env                      map[string]string
	WorkDir                  string
	StartupTimeout           time.Duration
}

type DashboardServer struct {
	Addr     string
	DialAddr string
	BaseURL  string
	Port     int

	cmd      *exec.Cmd
	stdout   *syncBuffer
	stderr   *syncBuffer
	client   *DashboardClient
	exitCh   chan struct{}
	waitMu   sync.Mutex
	exitCode int
	waitErr  error
	stopOnce sync.Once
}

func normalizeDialAddr(listen string) (dialAddr string, port int, err error) {
	host, portStr, err := net.SplitHostPort(listen)
	if err != nil {
		return "", 0, err
	}
	p, err := strconv.Atoi(portStr)
	if err != nil || p < 1 || p > 65535 {
		return "", 0, fmt.Errorf("invalid port %q", portStr)
	}
	switch host {
	case "", "0.0.0.0":
		host = "127.0.0.1"
	case "::":
		host = "::1"
	}
	return net.JoinHostPort(host, portStr), p, nil
}

func StartDashboard(t *testing.T, opts DashboardOptions) *DashboardServer {
	t.Helper()
	bin := opts.Binary
	if bin == "" {
		bin = BinaryPath(t)
	}
	listen := opts.Listen
	if listen == "" {
		listen = "127.0.0.1:0"
	}
	workDir := opts.WorkDir
	if workDir == "" {
		workDir = t.TempDir()
	}
	startupTimeout := opts.StartupTimeout
	if startupTimeout <= 0 {
		startupTimeout = DefaultDashboardStartup
	}

	args := []string{"serve", "--listen", listen}
	if opts.UIDir != "" {
		args = append(args, "--ui", opts.UIDir)
	}
	if opts.AuthTokenEnv != "" {
		args = append(args, "--auth-token-env", opts.AuthTokenEnv)
	}
	if opts.AllowUnauthenticatedBind {
		args = append(args, "--allow-unauthenticated-bind")
	}
	if len(opts.AllowedHosts) > 0 {
		args = append(args, "--allowed-hosts", strings.Join(opts.AllowedHosts, ","))
	}
	if len(opts.AllowedOrigins) > 0 {
		args = append(args, "--allowed-origins", strings.Join(opts.AllowedOrigins, ","))
	}
	if opts.StoreDir != "" {
		args = append(args, "--store-dir", opts.StoreDir)
	}
	args = append(args, opts.ExtraArgs...)

	envOverlay := make(map[string]string, len(opts.Env)+1)
	if opts.AuthTokenEnv != "" && opts.AuthTokenValue != "" {
		envOverlay[opts.AuthTokenEnv] = opts.AuthTokenValue
	}
	for k, v := range opts.Env {
		envOverlay[k] = v
	}

	stdout := &syncBuffer{}
	stderr := &syncBuffer{}
	addrCh := make(chan string, 1)

	cmd := exec.Command(bin, args...)
	cmd.Dir = workDir
	cmd.Env = SanitizedEnv(envOverlay)
	cmd.WaitDelay = DefaultWaitDelay
	cmd.Stdout = &addrDetectWriter{buf: stdout, addrCh: addrCh}
	cmd.Stderr = &addrDetectWriter{buf: stderr, addrCh: addrCh}

	if err := cmd.Start(); err != nil {
		t.Fatalf("StartDashboard start %s %v: %v", bin, args, err)
	}

	srv := &DashboardServer{
		cmd:    cmd,
		stdout: stdout,
		stderr: stderr,
		exitCh: make(chan struct{}),
	}
	go func() {
		waitErr := cmd.Wait()
		code, _, _, _, outErr := extractProcessOutcome(waitErr, nil)
		srv.waitMu.Lock()
		srv.exitCode = code
		srv.waitErr = outErr
		srv.waitMu.Unlock()
		close(srv.exitCh)
	}()
	t.Cleanup(srv.Stop)

	deadline := time.Now().Add(startupTimeout)

	// Resolve bound address: wait for log line if port is 0, else use explicit listen addr.
	_, listenPortStr, splitErr := net.SplitHostPort(listen)
	boundAddr := listen
	if splitErr == nil && listenPortStr == "0" {
		rem := time.Until(deadline)
		if rem <= 0 {
			rem = time.Second
		}
		timer := time.NewTimer(rem)
		select {
		case addr := <-addrCh:
			timer.Stop()
			boundAddr = addr
		case <-srv.exitCh:
			timer.Stop()
			code, werr := srv.exitOutcome()
			t.Fatalf("StartDashboard exited before binding port (exit=%d err=%v)\nstdout:\n%s\nstderr:\n%s",
				code, werr, srv.Stdout(), srv.Stderr())
		case <-timer.C:
			t.Fatalf("StartDashboard timed out waiting for bound port on stdout/stderr\nstdout:\n%s\nstderr:\n%s",
				srv.Stdout(), srv.Stderr())
		}
	}

	dialAddr, port, err := normalizeDialAddr(boundAddr)
	if err != nil {
		t.Fatalf("StartDashboard invalid bound addr %q: %v", boundAddr, err)
	}
	srv.Addr = boundAddr
	srv.DialAddr = dialAddr
	srv.Port = port
	srv.BaseURL = "http://" + dialAddr
	srv.client = NewDashboardClient(srv.BaseURL)
	if opts.AuthTokenValue != "" {
		srv.client.DefaultBearerToken = opts.AuthTokenValue
	}

	probeHost := dialAddr
	if len(opts.AllowedHosts) > 0 && strings.TrimSpace(opts.AllowedHosts[0]) != "" {
		probeHost = strings.TrimSpace(opts.AllowedHosts[0])
	}
	if err := pollDashboardReady(srv.client, probeHost, srv.exitCh, deadline); err != nil {
		code, werr := srv.exitOutcome()
		t.Fatalf("StartDashboard failed readiness on %s (exit=%d err=%v): %v\nstdout:\n%s\nstderr:\n%s",
			srv.BaseURL, code, werr, err, srv.Stdout(), srv.Stderr())
	}
	return srv
}

func pollDashboardReady(client *DashboardClient, probeHost string, exitCh <-chan struct{}, deadline time.Time) error {
	for {
		select {
		case <-exitCh:
			return errors.New("server process exited during readiness polling")
		default:
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("readiness timed out for %s", client.BaseURL)
		}
		resp, err := client.Do(context.Background(), DashboardRequest{
			Method:   http.MethodGet,
			Path:     "/healthz",
			Host:     probeHost,
			OmitAuth: true,
			Timeout:  250 * time.Millisecond,
		})
		if err == nil {
			if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
				return nil
			}
			if resp.StatusCode == http.StatusNotFound {
				rootResp, rerr := client.Do(context.Background(), DashboardRequest{
					Method:   http.MethodGet,
					Path:     "/",
					Host:     probeHost,
					OmitAuth: true,
					Timeout:  250 * time.Millisecond,
				})
				if rerr == nil && rootResp.StatusCode > 0 {
					return nil
				}
			}
		}
		timer := time.NewTimer(25 * time.Millisecond)
		select {
		case <-exitCh:
			timer.Stop()
			return errors.New("server process exited during readiness polling")
		case <-timer.C:
		}
	}
}

func (s *DashboardServer) exitOutcome() (int, error) {
	select {
	case <-s.exitCh:
		s.waitMu.Lock()
		defer s.waitMu.Unlock()
		return s.exitCode, s.waitErr
	default:
		return -1, nil
	}
}

func (s *DashboardServer) Client() *DashboardClient { return s.client }
func (s *DashboardServer) Stdout() string           { return s.stdout.String() }
func (s *DashboardServer) Stderr() string           { return s.stderr.String() }

func (s *DashboardServer) Signal(sig os.Signal) error {
	if s.cmd == nil || s.cmd.Process == nil {
		return errors.New("dashboard process not started")
	}
	return s.cmd.Process.Signal(sig)
}

func (s *DashboardServer) Wait(timeout time.Duration) (int, error) {
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-s.exitCh:
		s.waitMu.Lock()
		defer s.waitMu.Unlock()
		return s.exitCode, s.waitErr
	case <-timer.C:
		return -1, context.DeadlineExceeded
	}
}

func (s *DashboardServer) Stop() {
	s.stopOnce.Do(func() {
		defer func() {
			if s.client != nil {
				s.client.Close()
			}
		}()
		select {
		case <-s.exitCh:
			return
		default:
		}
		if s.cmd != nil && s.cmd.Process != nil {
			_ = s.cmd.Process.Signal(syscall.SIGTERM)
			timer := time.NewTimer(3 * time.Second)
			select {
			case <-s.exitCh:
				timer.Stop()
				return
			case <-timer.C:
				_ = s.cmd.Process.Kill()
				killTimer := time.NewTimer(2 * time.Second)
				select {
				case <-s.exitCh:
					killTimer.Stop()
				case <-killTimer.C:
				}
			}
		}
	})
}

// -----------------------------------------------------------------------------
// Docker Harness (Image Caching, Container CLI, Inspection & Detached Dashboard)
// -----------------------------------------------------------------------------

var (
	dockerImageOnce  sync.Once
	dockerImageMu    sync.Mutex
	dockerImageTag   string
	dockerImageErr   error
	dockerImageOwned bool
	dockerSeq        atomic.Int64
)

func uniqueDockerImageTag() string {
	return fmt.Sprintf("evalcircuit-e2e:%d-%s", os.Getpid(), randHex(4))
}

func uniqueDockerContainerName() string {
	seq := dockerSeq.Add(1)
	return fmt.Sprintf("evalcircuit-e2e-%d-%d-%s", os.Getpid(), seq, randHex(4))
}

func DockerAvailable(ctx context.Context) (string, error) {
	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
	}
	cmd := exec.CommandContext(ctx, "docker", "info", "--format", "{{.ServerVersion}}")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("docker info failed: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	ver := strings.TrimSpace(string(out))
	if ver == "" {
		return "", errors.New("docker info returned empty server version")
	}
	return ver, nil
}

func RequireDocker(t *testing.T) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ver, err := DockerAvailable(ctx)
	if err != nil {
		t.Fatalf("Docker daemon required but unavailable: %v", err)
	}
	return ver
}

func EnsureDockerImage(t *testing.T) string {
	t.Helper()
	RequireDocker(t)
	root := RepoRoot(t)

	dockerImageOnce.Do(func() {
		if override := strings.TrimSpace(os.Getenv("EVALCIRCUIT_DOCKER_IMAGE")); override != "" {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			out, err := exec.CommandContext(ctx, "docker", "image", "inspect", override).CombinedOutput()
			if err != nil {
				dockerImageErr = fmt.Errorf("EVALCIRCUIT_DOCKER_IMAGE=%q inspect failed: %w\n%s", override, err, string(out))
				return
			}
			dockerImageMu.Lock()
			dockerImageTag = override
			dockerImageOwned = false
			dockerImageMu.Unlock()
			return
		}

		tag := uniqueDockerImageTag()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		cmd := exec.CommandContext(ctx, "docker", "build",
			"-t", tag,
			"--label", "evalcircuit.e2e=true",
			"-f", filepath.Join(root, "Dockerfile"),
			root,
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			dockerImageErr = fmt.Errorf("docker build %s failed: %w\n%s", tag, err, string(out))
			return
		}
		dockerImageMu.Lock()
		dockerImageTag = tag
		dockerImageOwned = true
		dockerImageMu.Unlock()
	})

	if dockerImageErr != nil {
		t.Fatalf("EnsureDockerImage: %v", dockerImageErr)
	}
	dockerImageMu.Lock()
	defer dockerImageMu.Unlock()
	return dockerImageTag
}

func cleanupDockerImage() {
	dockerImageMu.Lock()
	tag := dockerImageTag
	owned := dockerImageOwned
	dockerImageOwned = false
	dockerImageMu.Unlock()

	if !owned || tag == "" || os.Getenv("EVALCIRCUIT_KEEP_DOCKER_IMAGE") != "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_ = exec.CommandContext(ctx, "docker", "rmi", "-f", tag).Run()
}

func BuildDockerImage(t *testing.T, contextDir, dockerfilePath string) string {
	t.Helper()
	RequireDocker(t)
	tag := uniqueDockerImageTag()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	args := []string{"build", "-t", tag, "--label", "evalcircuit.e2e=true"}
	if dockerfilePath != "" {
		args = append(args, "-f", dockerfilePath)
	}
	args = append(args, contextDir)

	out, err := exec.CommandContext(ctx, "docker", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("BuildDockerImage %s failed: %v\n%s", tag, err, string(out))
	}
	t.Cleanup(func() {
		rmCtx, rmCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer rmCancel()
		_ = exec.CommandContext(rmCtx, "docker", "rmi", "-f", tag).Run()
	})
	return tag
}

func dockerForceRemove(name string) {
	if name == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	_ = exec.CommandContext(ctx, "docker", "rm", "-f", name).Run()
}

type DockerRunOptions struct {
	Entrypoint string
	Env        map[string]string
	Mounts     []string
	Timeout    time.Duration
}

func DockerRunCLI(t *testing.T, image string, opts DockerRunOptions, args ...string) CLIResult {
	t.Helper()
	RequireDocker(t)
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = DefaultCLITimeout
	}

	name := uniqueDockerContainerName()
	defer dockerForceRemove(name)

	dockerArgs := []string{"run", "--rm", "--name", name, "--label", "evalcircuit.e2e=true"}
	if opts.Entrypoint != "" {
		dockerArgs = append(dockerArgs, "--entrypoint", opts.Entrypoint)
	}
	envKeys := make([]string, 0, len(opts.Env))
	for k := range opts.Env {
		envKeys = append(envKeys, k)
	}
	sort.Strings(envKeys)
	for _, k := range envKeys {
		dockerArgs = append(dockerArgs, "-e", k+"="+opts.Env[k])
	}
	for _, m := range opts.Mounts {
		dockerArgs = append(dockerArgs, "-v", m)
	}
	dockerArgs = append(dockerArgs, image)
	dockerArgs = append(dockerArgs, args...)

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, "docker", dockerArgs...)
	cmd.WaitDelay = DefaultWaitDelay
	var stdout, stderr syncBuffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	started := time.Now()
	waitErr := cmd.Run()
	dur := time.Since(started)

	code, timedOut, signaled, sig, outErr := extractProcessOutcome(waitErr, ctx.Err())
	return CLIResult{
		Args:     append([]string(nil), args...),
		ExitCode: code,
		Stdout:   stdout.Bytes(),
		Stderr:   stderr.Bytes(),
		Duration: dur,
		TimedOut: timedOut,
		Signaled: signaled,
		Signal:   sig,
		Err:      outErr,
	}
}

func DockerInspectUID(t *testing.T, image string) (int, string) {
	t.Helper()
	res := DockerRunCLI(t, image, DockerRunOptions{Entrypoint: "/bin/sh"}, "-c", "id -u && id -un")
	RequireExitCode(t, res, 0)
	lines := strings.Split(strings.TrimSpace(res.StdoutString()), "\n")
	if len(lines) < 2 {
		t.Fatalf("DockerInspectUID unexpected output: %q", res.StdoutString())
	}
	uid, err := strconv.Atoi(strings.TrimSpace(lines[0]))
	if err != nil {
		t.Fatalf("DockerInspectUID parse uid %q: %v", lines[0], err)
	}
	return uid, strings.TrimSpace(lines[1])
}

func DockerInspectCACerts(t *testing.T, image string) (string, int64) {
	t.Helper()
	const certPath = "/etc/ssl/certs/ca-certificates.crt"
	res := DockerRunCLI(t, image, DockerRunOptions{Entrypoint: "/bin/sh"},
		"-c", "test -s "+certPath+" && wc -c < "+certPath)
	RequireExitCode(t, res, 0)
	size, err := strconv.ParseInt(strings.TrimSpace(res.StdoutString()), 10, 64)
	if err != nil || size <= 0 {
		t.Fatalf("DockerInspectCACerts invalid size %q: %v", res.StdoutString(), err)
	}
	return certPath, size
}

func DockerInspectImageUser(t *testing.T, image string) string {
	t.Helper()
	RequireDocker(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "docker", "image", "inspect", "--format", "{{.Config.User}}", image).CombinedOutput()
	if err != nil {
		t.Fatalf("DockerInspectImageUser %s: %v\n%s", image, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func parseDockerPort(output string) (string, int, error) {
	var ipv6Addr string
	var ipv6Port int
	for _, rawLine := range strings.Split(output, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		host, portStr, err := net.SplitHostPort(line)
		if err != nil {
			continue
		}
		port, err := strconv.Atoi(portStr)
		if err != nil || port < 1 || port > 65535 {
			continue
		}
		switch host {
		case "127.0.0.1", "0.0.0.0":
			return fmt.Sprintf("127.0.0.1:%d", port), port, nil
		case "::1", "::":
			if ipv6Addr == "" {
				ipv6Addr = fmt.Sprintf("[::1]:%d", port)
				ipv6Port = port
			}
		default:
			if ip := net.ParseIP(host); ip != nil && ip.To4() != nil {
				return net.JoinHostPort(host, portStr), port, nil
			}
		}
	}
	if ipv6Addr != "" {
		return ipv6Addr, ipv6Port, nil
	}
	return "", 0, fmt.Errorf("could not parse docker port from %q", strings.TrimSpace(output))
}

type DockerDashboardOptions struct {
	ContainerPort  int
	HostPort       int
	Env            map[string]string
	Mounts         []string
	Args           []string
	ArgsFunc       func(hostPort int) []string
	AuthTokenValue string
	ProbeHost      string
	StartupTimeout time.Duration
}

type DockerContainer struct {
	Name     string
	Image    string
	Addr     string
	HostPort int
	BaseURL  string

	client   *DashboardClient
	stopOnce sync.Once
}

func DockerStartDashboard(t *testing.T, image string, opts DockerDashboardOptions) *DockerContainer {
	t.Helper()
	RequireDocker(t)

	containerPort := opts.ContainerPort
	if containerPort <= 0 {
		containerPort = 8080
	}
	startupTimeout := opts.StartupTimeout
	if startupTimeout <= 0 {
		startupTimeout = 15 * time.Second
	}

	maxAttempts := 1
	if opts.ArgsFunc != nil && opts.HostPort == 0 {
		maxAttempts = 2
	}

	var name string
	var startErr error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		name = uniqueDockerContainerName()
		hostPort := opts.HostPort
		args := opts.Args
		if opts.ArgsFunc != nil {
			if hostPort == 0 {
				hostPort = ReserveLoopbackPort(t)
			}
			args = opts.ArgsFunc(hostPort)
		}

		portSpec := fmt.Sprintf("127.0.0.1:%d:%d", hostPort, containerPort)
		dockerArgs := []string{"run", "-d", "--name", name, "--label", "evalcircuit.e2e=true", "-p", portSpec}
		envKeys := make([]string, 0, len(opts.Env))
		for k := range opts.Env {
			envKeys = append(envKeys, k)
		}
		sort.Strings(envKeys)
		for _, k := range envKeys {
			dockerArgs = append(dockerArgs, "-e", k+"="+opts.Env[k])
		}
		for _, m := range opts.Mounts {
			dockerArgs = append(dockerArgs, "-v", m)
		}
		dockerArgs = append(dockerArgs, image)
		dockerArgs = append(dockerArgs, args...)

		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		out, err := exec.CommandContext(ctx, "docker", dockerArgs...).CombinedOutput()
		cancel()
		if err == nil {
			startErr = nil
			break
		}
		dockerForceRemove(name)
		startErr = fmt.Errorf("docker run -d %s failed: %w\n%s", name, err, string(out))
	}
	if startErr != nil {
		t.Fatalf("DockerStartDashboard: %v", startErr)
	}

	c := &DockerContainer{Name: name, Image: image}
	t.Cleanup(c.Stop)

	portCtx, portCancel := context.WithTimeout(context.Background(), 10*time.Second)
	portOut, err := exec.CommandContext(portCtx, "docker", "port", name, fmt.Sprintf("%d/tcp", containerPort)).CombinedOutput()
	portCancel()
	if err != nil {
		t.Fatalf("DockerStartDashboard docker port %s: %v\nlogs:\n%s", name, err, c.Logs())
	}
	addr, mappedPort, err := parseDockerPort(string(portOut))
	if err != nil {
		t.Fatalf("DockerStartDashboard parseDockerPort: %v\nlogs:\n%s", err, c.Logs())
	}
	c.Addr = addr
	c.HostPort = mappedPort
	c.BaseURL = "http://" + addr
	c.client = NewDashboardClient(c.BaseURL)
	if opts.AuthTokenValue != "" {
		c.client.DefaultBearerToken = opts.AuthTokenValue
	}

	probeHost := opts.ProbeHost
	if probeHost == "" {
		probeHost = addr
	}

	deadline := time.Now().Add(startupTimeout)
	for {
		resp, err := c.client.Do(context.Background(), DashboardRequest{
			Method:   http.MethodGet,
			Path:     "/healthz",
			Host:     probeHost,
			OmitAuth: true,
			Timeout:  300 * time.Millisecond,
		})
		if err == nil {
			if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
				return c
			}
			if resp.StatusCode == http.StatusNotFound {
				rootResp, rerr := c.client.Do(context.Background(), DashboardRequest{
					Method:   http.MethodGet,
					Path:     "/",
					Host:     probeHost,
					OmitAuth: true,
					Timeout:  300 * time.Millisecond,
				})
				if rerr == nil && rootResp.StatusCode > 0 {
					return c
				}
			}
		}
		running, exitCode, ierr := c.Running()
		if ierr == nil && !running {
			t.Fatalf("DockerStartDashboard container %s exited prematurely (exit=%d)\nlogs:\n%s",
				c.Name, exitCode, c.Logs())
		}
		if time.Now().After(deadline) {
			t.Fatalf("DockerStartDashboard timed out waiting for %s\nlogs:\n%s", c.BaseURL, c.Logs())
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func (c *DockerContainer) Client() *DashboardClient { return c.client }

func (c *DockerContainer) Logs() string {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, _ := exec.CommandContext(ctx, "docker", "logs", c.Name).CombinedOutput()
	return string(out)
}

func (c *DockerContainer) Running() (bool, int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "docker", "inspect", "--format", "{{.State.Running}} {{.State.ExitCode}}", c.Name).CombinedOutput()
	if err != nil {
		return false, -1, err
	}
	fields := strings.Fields(strings.TrimSpace(string(out)))
	if len(fields) < 2 {
		return false, -1, fmt.Errorf("unexpected inspect output %q", string(out))
	}
	running := fields[0] == "true"
	code, _ := strconv.Atoi(fields[1])
	return running, code, nil
}

func (c *DockerContainer) Stop() {
	c.stopOnce.Do(func() {
		if c.client != nil {
			c.client.Close()
		}
		dockerForceRemove(c.Name)
	})
}
