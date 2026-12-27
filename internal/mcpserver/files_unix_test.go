//go:build unix

package mcpserver

import (
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// Opening a named pipe waits for a writer, and used to block the server.
func TestNamedPipesDoNotBlockTheServer(t *testing.T) {
	dir := t.TempDir()
	if err := syscall.Mkfifo(filepath.Join(dir, "pipe.json"), 0600); err != nil {
		t.Skip(err)
	}
	f, err := openFolder(dir)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := f.read("pipe.json")
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("a named pipe was read")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the server is blocked")
	}
}
