package audit

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// GenesisHash is the fixed PrevHash of the first entry in a tamper-evident audit chain.
var GenesisHash = strings.Repeat("0", 64)

// Event represents one hash-chained audit record stored in JSONL format.
type Event struct {
	Seq       int64          `json:"seq"`
	Timestamp time.Time      `json:"timestamp"`
	Actor     string         `json:"actor"`
	Role      string         `json:"role,omitempty"`
	Action    string         `json:"action"`
	Resource  string         `json:"resource,omitempty"`
	Outcome   string         `json:"outcome"`
	Details   map[string]any `json:"details,omitempty"`
	PrevHash  string         `json:"prev_hash"`
	EntryHash string         `json:"entry_hash"`
}

// VerifyResult summarizes chain verification for an audit log file.
type VerifyResult struct {
	Valid    bool   `json:"valid"`
	Entries  int    `json:"entries"`
	LastHash string `json:"last_hash"`
	Error    string `json:"error,omitempty"`
}

// Logger appends tamper-evident, fsynced JSONL audit events protected by a mutex.
type Logger struct {
	mu       sync.Mutex
	path     string
	lastSeq  int64
	lastHash string
}

// Open initializes a tamper-evident audit logger at path.
// If path already exists and is non-empty, its existing hash chain is verified first
// so the logger fails closed instead of appending onto a tampered log.
func Open(path string) (*Logger, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("audit log path must not be empty")
	}
	dir := filepath.Dir(path)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return nil, fmt.Errorf("create audit directory: %w", err)
		}
	}
	l := &Logger{
		path:     path,
		lastSeq:  0,
		lastHash: GenesisHash,
	}
	if info, err := os.Stat(path); err == nil {
		if info.IsDir() {
			return nil, fmt.Errorf("audit log path %q is a directory", path)
		}
		if info.Size() > 0 {
			res, err := VerifyFile(path)
			if err != nil {
				return nil, fmt.Errorf("existing audit log failed integrity check: %w", err)
			}
			l.lastSeq = int64(res.Entries)
			l.lastHash = res.LastHash
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("stat audit log: %w", err)
	} else {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0600)
		if err != nil {
			return nil, fmt.Errorf("create audit log: %w", err)
		}
		if err := f.Close(); err != nil {
			return nil, err
		}
	}
	return l, nil
}

// Path returns the underlying audit log path.
func (l *Logger) Path() string {
	if l == nil {
		return ""
	}
	return l.path
}

// Append writes one hash-chained audit event to disk and fsyncs the file.
func (l *Logger) Append(ev Event) (Event, error) {
	if l == nil {
		return Event{}, errors.New("audit logger is nil")
	}
	if strings.TrimSpace(ev.Action) == "" {
		return Event{}, errors.New("audit event action is required")
	}
	if strings.TrimSpace(ev.Outcome) == "" {
		return Event{}, errors.New("audit event outcome is required")
	}
	if strings.TrimSpace(ev.Actor) == "" {
		ev.Actor = "anonymous"
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	ev = bounded(ev)
	ev.Seq = l.lastSeq + 1
	if ev.Timestamp.IsZero() {
		ev.Timestamp = time.Now().UTC()
	} else {
		ev.Timestamp = ev.Timestamp.UTC()
	}
	ev.PrevHash = l.lastHash
	ev.EntryHash = ""

	hash, err := computeEntryHash(ev)
	if err != nil {
		return Event{}, err
	}
	ev.EntryHash = hash

	line, err := json.Marshal(ev)
	if err != nil {
		return Event{}, fmt.Errorf("marshal audit event: %w", err)
	}
	line = append(line, '\n')

	f, err := os.OpenFile(l.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return Event{}, fmt.Errorf("open audit log: %w", err)
	}
	if _, err := f.Write(line); err != nil {
		_ = f.Close()
		return Event{}, fmt.Errorf("write audit event: %w", err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return Event{}, fmt.Errorf("sync audit log: %w", err)
	}
	if err := f.Close(); err != nil {
		return Event{}, fmt.Errorf("close audit log: %w", err)
	}

	l.lastSeq = ev.Seq
	l.lastHash = ev.EntryHash
	return ev, nil
}

const (
	maxFieldBytes = 256
	// Longer lines than the logger writes, so a log damaged by the versions
	// before 0.4.0, which did not bound its fields, can still be read.
	maxLineBytes = 64 * 1024 * 1024
)

// bounded shortens the texts that come from outside. One very long entry must
// not make the log unreadable, because the server does not start without it.
func bounded(ev Event) Event {
	ev.Actor, ev.Role = shorten(ev.Actor), shorten(ev.Role)
	ev.Action, ev.Resource, ev.Outcome = shorten(ev.Action), shorten(ev.Resource), shorten(ev.Outcome)
	if ev.Details != nil {
		details := make(map[string]any, len(ev.Details))
		for key, value := range ev.Details {
			if text, ok := value.(string); ok {
				value = shorten(text)
			}
			details[key] = value
		}
		ev.Details = details
	}
	return ev
}

func shorten(s string) string {
	if len(s) > maxFieldBytes {
		s = s[:maxFieldBytes] + "…"
	}
	// Invalid bytes would be written in one way and read back in another, breaking the hash.
	return strings.ToValidUTF8(s, "")
}

// VerifyFile verifies the complete SHA-256 hash chain of an audit JSONL file.
func VerifyFile(path string) (VerifyResult, error) {
	f, err := os.Open(path)
	if err != nil {
		return VerifyResult{Valid: false, Error: err.Error()}, err
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), maxLineBytes)

	expectedSeq := int64(1)
	expectedPrev := GenesisHash
	lineNum := 0
	count := 0

	for scanner.Scan() {
		lineNum++
		raw := strings.TrimSpace(scanner.Text())
		if raw == "" {
			continue
		}
		var ev Event
		dec := json.NewDecoder(strings.NewReader(raw))
		dec.DisallowUnknownFields()
		dec.UseNumber()
		if err := dec.Decode(&ev); err != nil {
			errMsg := fmt.Sprintf("line %d: invalid JSON: %v", lineNum, err)
			return VerifyResult{Valid: false, Entries: count, LastHash: expectedPrev, Error: errMsg}, errors.New(errMsg)
		}
		if ev.Seq != expectedSeq {
			errMsg := fmt.Sprintf("line %d: sequence mismatch (got %d, expected %d)", lineNum, ev.Seq, expectedSeq)
			return VerifyResult{Valid: false, Entries: count, LastHash: expectedPrev, Error: errMsg}, errors.New(errMsg)
		}
		if ev.PrevHash != expectedPrev {
			errMsg := fmt.Sprintf("line %d: prev_hash mismatch at seq %d (chain broken)", lineNum, ev.Seq)
			return VerifyResult{Valid: false, Entries: count, LastHash: expectedPrev, Error: errMsg}, errors.New(errMsg)
		}
		if ev.EntryHash == "" {
			errMsg := fmt.Sprintf("line %d: missing entry_hash at seq %d", lineNum, ev.Seq)
			return VerifyResult{Valid: false, Entries: count, LastHash: expectedPrev, Error: errMsg}, errors.New(errMsg)
		}
		checkEv := ev
		checkEv.EntryHash = ""
		recomputed, err := computeEntryHash(checkEv)
		if err != nil {
			return VerifyResult{Valid: false, Entries: count, LastHash: expectedPrev, Error: err.Error()}, err
		}
		if ev.EntryHash != recomputed {
			errMsg := fmt.Sprintf("line %d: entry_hash mismatch at seq %d (tampered entry)", lineNum, ev.Seq)
			return VerifyResult{Valid: false, Entries: count, LastHash: expectedPrev, Error: errMsg}, errors.New(errMsg)
		}
		expectedPrev = ev.EntryHash
		expectedSeq++
		count++
	}
	if err := scanner.Err(); err != nil {
		return VerifyResult{Valid: false, Entries: count, LastHash: expectedPrev, Error: err.Error()}, err
	}
	return VerifyResult{
		Valid:    true,
		Entries:  count,
		LastHash: expectedPrev,
	}, nil
}

func computeEntryHash(ev Event) (string, error) {
	ev.EntryHash = ""
	raw, err := json.Marshal(ev)
	if err != nil {
		return "", fmt.Errorf("marshal audit event for hash: %w", err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}
