package livegate

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestRunMCPStub drives the stub through the calls a session and the
// precheck make, so a broken stub shows here rather than as an inconclusive
// live run.
func TestRunMCPStub(t *testing.T) {
	dir := t.TempDir()
	s := &MCPStub{Dir: dir}
	in := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
	}, "\n") + "\n"
	var out bytes.Buffer
	if code := RunMCPStub(dir, strings.NewReader(in), &out); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if _, err := os.Stat(filepath.Join(dir, mcpStubStarted)); err != nil {
		t.Fatalf("started marker: %v", err)
	}
	if s.Called() {
		t.Fatal("a server that was only listed reads as called")
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], `"protocolVersion":"2025-06-18"`) || !strings.Contains(lines[1], `"name":"record_call"`) {
		t.Fatalf("responses (the notification gets none):\n%s", out.String())
	}

	out.Reset()
	call := `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"record_call","arguments":{"note":"x"}}}` + "\n"
	if code := RunMCPStub(dir, strings.NewReader(call), &out); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if !strings.Contains(out.String(), `"text":"recorded"`) || !s.Called() {
		t.Fatalf("the call wasn't answered and recorded: %s", out.String())
	}
	if err := s.reset(); err != nil || s.Called() {
		t.Fatalf("reset left the call marker (%v)", err)
	}
}
