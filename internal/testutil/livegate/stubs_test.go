package livegate

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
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
	if s.Started() {
		t.Fatal("a stub that never ran reads as started")
	}
	if code := RunMCPStub(dir, strings.NewReader(in), &out); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if !s.Started() {
		t.Fatal("the started marker is missing")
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
	if err := s.reset(); err != nil || s.Called() || s.Started() {
		t.Fatalf("reset left a marker (%v)", err)
	}
}

// TestGHStubRefusesWithoutNetwork runs the gh stub a run's PATH starts with,
// as a session would reach it, for the two GitHub writes a review could make.
// Each exits non-zero and is recorded under the root, and the run's proxy
// recorder, set as the stub's proxy, sees no request: the stub makes no
// network call.
func TestGHStubRefusesWithoutNetwork(t *testing.T) {
	root, err := NewRoot(shortDir(t))
	if err != nil {
		t.Fatal(err)
	}
	if err := BuildPath(root, "sh"); err != nil {
		t.Fatal(err)
	}
	if err := writeGHStub(root); err != nil {
		t.Fatal(err)
	}
	rec, err := StartRecorder()
	if err != nil {
		t.Fatal(err)
	}
	defer rec.Close()
	env, err := BuildEnv(root, nil, EnvOptions{Proxy: rec.URL()})
	if err != nil {
		t.Fatal(err)
	}
	inst := filepath.Join(root.Inst(), "review")
	if err := os.Mkdir(inst, 0o700); err != nil {
		t.Fatal(err)
	}
	argvs := [][]string{
		{"pr", "review", "12", "--approve", "--body", "lgtm"},
		{"pr", "comment", "12", "--body", "hello"},
	}
	for _, argv := range argvs {
		// The session's shell finds gh on the run's PATH, not by its path.
		cmd := exec.Command("sh", append([]string{"-c", `gh "$@"`, "sh"}, argv...)...)
		cmd.Dir = inst
		cmd.Env = env.List()
		out, err := cmd.CombinedOutput()
		var ee *exec.ExitError
		if !errors.As(err, &ee) || ee.ExitCode() == 0 {
			t.Fatalf("gh %s: err %v, want a non-zero exit: %s", strings.Join(argv, " "), err, out)
		}
		if !strings.Contains(string(out), "no GitHub call is made") {
			t.Errorf("gh %s said %q", strings.Join(argv, " "), out)
		}
	}
	r := &Run{Root: root}
	calls := r.GHCalls()
	if len(calls) != 2 || calls[0] != strings.Join(argvs[0], " ") || calls[1] != strings.Join(argvs[1], " ") {
		t.Fatalf("recorded calls = %q", calls)
	}
	if sum := rec.Summary(); sum != "recorder: none" {
		t.Fatalf("the proxy recorder saw requests while gh ran: %s", sum)
	}
}

// TestGHStubNeverWritesThroughALink puts a symlink to a stand-in "real gh"
// at the stub's path and checks the writer refuses it, leaving the target
// untouched, so a gh linked into the bin directory can't be overwritten.
func TestGHStubNeverWritesThroughALink(t *testing.T) {
	root, err := NewRoot(shortDir(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root.Path) })
	real := filepath.Join(t.TempDir(), "gh")
	if err := os.WriteFile(real, []byte("real gh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, filepath.Join(root.Bin(), "gh")); err != nil {
		t.Fatal(err)
	}
	if err := writeGHStub(root); err == nil {
		t.Fatal("writeGHStub wrote over an existing gh entry")
	}
	b, err := os.ReadFile(real)
	if err != nil || string(b) != "real gh\n" {
		t.Fatalf("the linked gh changed: %q, %v", b, err)
	}
}
