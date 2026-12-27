package audit

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestAuditLog_AppendVerifyAndResume(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit", "events.jsonl")
	l, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	e1, err := l.Append(Event{Actor: "ci-bot", Role: "runner", Action: "api.run", Resource: "orders", Outcome: "pass"})
	if err != nil {
		t.Fatalf("Append 1: %v", err)
	}
	if e1.Seq != 1 || e1.PrevHash != GenesisHash || len(e1.EntryHash) != 64 {
		t.Fatalf("unexpected e1: %+v", e1)
	}

	// Re-open existing log and append a second event; chain must continue cleanly.
	l2, err := Open(path)
	if err != nil {
		t.Fatalf("Re-Open: %v", err)
	}
	e2, err := l2.Append(Event{Actor: "alice", Role: "viewer", Action: "api.run", Resource: "orders", Outcome: "deny"})
	if err != nil {
		t.Fatalf("Append 2: %v", err)
	}
	if e2.Seq != 2 || e2.PrevHash != e1.EntryHash {
		t.Fatalf("broken chain on resume: e1=%+v e2=%+v", e1, e2)
	}

	res, err := VerifyFile(path)
	if err != nil || !res.Valid || res.Entries != 2 || res.LastHash != e2.EntryHash {
		t.Fatalf("VerifyFile failed: res=%+v err=%v", res, err)
	}

	// File permissions must be restrictive (0600).
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if perm := info.Mode().Perm(); perm&0077 != 0 {
		t.Fatalf("expected 0600 audit file permissions, got %o", perm)
	}
}

func TestAuditLog_DetectsTamperingAndRefusesToAppend(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	l, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if _, err := l.Append(Event{Actor: "bot", Action: "cli.run", Outcome: "blocked", Details: map[string]any{"gate": false}}); err != nil {
		t.Fatalf("Append 1: %v", err)
	}
	if _, err := l.Append(Event{Actor: "bot", Action: "cli.run", Outcome: "pass", Details: map[string]any{"gate": true}}); err != nil {
		t.Fatalf("Append 2: %v", err)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	// Tamper first entry outcome from "blocked" to "pass".
	tampered := strings.Replace(string(raw), `"outcome":"blocked"`, `"outcome":"pass"`, 1)
	if err := os.WriteFile(path, []byte(tampered), 0600); err != nil {
		t.Fatalf("write tampered: %v", err)
	}

	res, err := VerifyFile(path)
	if err == nil || res.Valid {
		t.Fatalf("expected VerifyFile to fail on tampered entry, got res=%+v", res)
	}
	if !strings.Contains(err.Error(), "entry_hash mismatch") {
		t.Fatalf("unexpected error: %v", err)
	}

	// Open must fail closed on tampered file.
	if _, err := Open(path); err == nil {
		t.Fatal("expected Open to fail closed on tampered audit log")
	}

	// Also test deletion of first line (sequence / prev_hash break).
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if err := os.WriteFile(path, []byte(lines[1]+"\n"), 0600); err != nil {
		t.Fatalf("write truncated: %v", err)
	}
	if res, err := VerifyFile(path); err == nil || res.Valid {
		t.Fatalf("expected VerifyFile to fail on deleted first entry, got res=%+v", res)
	}
}

func TestAuditLog_ConcurrentAppendsMaintainValidChain(t *testing.T) {
	path := filepath.Join(t.TempDir(), "concurrent.jsonl")
	l, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			if _, err := l.Append(Event{
				Actor:   "worker",
				Action:  "api.run",
				Outcome: "pass",
				Details: map[string]any{"worker": id},
			}); err != nil {
				t.Errorf("concurrent append %d: %v", id, err)
			}
		}(i)
	}
	wg.Wait()

	res, err := VerifyFile(path)
	if err != nil || !res.Valid || res.Entries != 16 {
		t.Fatalf("expected 16 valid chained entries, got res=%+v err=%v", res, err)
	}
}
