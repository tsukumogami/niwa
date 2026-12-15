package gate

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/filelock"
	"github.com/tsukumogami/niwa/internal/shellops"
)

// logDir is a private 0700 directory for a test log, as the lock file needs.
func logDir(t *testing.T) string {
	t.Helper()
	d := filepath.Join(t.TempDir(), "niwa")
	if err := os.Mkdir(d, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(d, 0o700); err != nil {
		t.Fatal(err)
	}
	return d
}

// readLogLines returns the log's lines, failing on any that isn't a whole
// JSON object.
func readLogLines(t *testing.T, path string) []map[string]any {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var out []map[string]any
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 0, MaxLogLine), 1<<20)
	for sc.Scan() {
		line := sc.Bytes()
		if len(line)+1 >= MaxLogLine {
			t.Errorf("log line of %d bytes, want under %d", len(line)+1, MaxLogLine)
		}
		var m map[string]any
		if err := json.Unmarshal(line, &m); err != nil {
			t.Fatalf("log line %q isn't one JSON object: %v", line, err)
		}
		out = append(out, m)
	}
	if len(b) > 0 && b[len(b)-1] != '\n' {
		t.Error("log doesn't end in a newline")
	}
	return out
}

// TestGateLogOneLinePerAskDenyExplain: every explain call and every hook
// call that asks or denies is logged, one JSON line under 4 KiB each, to a
// file of mode 0600; a hook call with verdict none isn't. Oversized and
// control-character fields are cut and cleaned, and a line carries no argv:
// only the closed-vocabulary rule and reason, never the command.
func TestGateLogOneLinePerAskDenyExplain(t *testing.T) {
	for _, tc := range []struct {
		call, verdict string
		want          bool
	}{
		{LogCallHook, VerdictNone, false},
		{LogCallHook, VerdictAsk, true},
		{LogCallHook, VerdictDeny, true},
		{LogCallExplain, VerdictNone, true},
		{LogCallExplain, VerdictDeny, true},
	} {
		if got := ShouldLog(tc.call, tc.verdict); got != tc.want {
			t.Errorf("ShouldLog(%s, %s) = %v, want %v", tc.call, tc.verdict, got, tc.want)
		}
	}

	path := filepath.Join(logDir(t), "gate.log")
	secret := "hunter2-secret-token"
	p := Floor()
	v := Decide(classify("gh issue close 34 --comment "+secret, p), p,
		binder(bound(authority.Autonomous, "", authority.MergePR)), "default")
	if v.Verdict != VerdictDeny {
		t.Fatalf("setup: verdict %q, want deny", v.Verdict)
	}
	AppendLog(path, LogEntry{
		Time: time.Unix(1700000000, 0), Call: LogCallHook, Session: "s-1", Instance: "inst", Tool: "Bash",
		Verdict: v.Verdict, Rule: v.Rule, Reason: v.Reason, Operations: v.Operations,
	})
	AppendLog(path, LogEntry{Call: LogCallExplain, Session: "s-1", Verdict: VerdictAsk, Rule: "unresolved", Reason: "x"})
	many := make([]shellops.Kind, 2000)
	for i := range many {
		many[i] = shellops.PRMerge
	}
	AppendLog(path, LogEntry{
		Call: LogCallHook, Session: strings.Repeat("s", 10000) + "\x1b[31m\n", Instance: "in\nst",
		Tool: strings.Repeat("t", 5000), Verdict: VerdictDeny, Rule: strings.Repeat("r", 5000),
		Reason: strings.Repeat("why ", 2000), Operations: many, Failure: "timeout",
	})

	lines := readLogLines(t, path)
	if len(lines) != 3 {
		t.Fatalf("%d log lines, want 3", len(lines))
	}
	first := lines[0]
	if first["verdict"] != VerdictDeny || first["call"] != LogCallHook || first["session"] != "s-1" ||
		first["rule"] != "operation:issue-close" || first["time"] != "2023-11-14T22:13:20Z" {
		t.Errorf("first line %v", first)
	}
	if ops, _ := first["operations"].([]any); len(ops) != 1 || ops[0] != "issue-close" {
		t.Errorf("first line operations %v", first["operations"])
	}
	allowed := map[string]bool{"time": true, "call": true, "session": true, "instance": true, "tool": true,
		"verdict": true, "rule": true, "reason": true, "operations": true, "failure": true}
	for i, l := range lines {
		for k := range l {
			if !allowed[k] {
				t.Errorf("line %d has field %q", i, k)
			}
		}
	}
	raw, _ := os.ReadFile(path)
	if bytes.Contains(raw, []byte(secret)) || bytes.Contains(raw, []byte("--comment")) {
		t.Error("the log carries command text")
	}
	if bytes.ContainsAny(raw[:len(raw)-1], "\x1b") || bytes.Count(raw, []byte("\n")) != 3 {
		t.Error("a control character reached the log")
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("log mode %v (%v), want 0600", info.Mode().Perm(), err)
	}
}

// TestGateLogParallelAppends: 50 appends from parallel goroutines each land
// as a whole line, none interleaved with another.
func TestGateLogParallelAppends(t *testing.T) {
	path := filepath.Join(logDir(t), "gate.log")
	const n = 50
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			AppendLog(path, LogEntry{
				Call: LogCallHook, Session: fmt.Sprintf("session-%02d", i), Verdict: VerdictDeny,
				Rule: RuleUnresolved, Reason: strings.Repeat("r", MaxReason),
			})
		}(i)
	}
	wg.Wait()
	lines := readLogLines(t, path)
	if len(lines) != n {
		t.Fatalf("%d lines, want %d", len(lines), n)
	}
	seen := map[string]bool{}
	for _, l := range lines {
		s, _ := l["session"].(string)
		if seen[s] {
			t.Errorf("session %q logged twice", s)
		}
		seen[s] = true
	}
}

// TestGateLogRotatesUnderLock: a log at LogRotateSize is renamed to
// <path>.1 before the next append, but only by a caller that takes the
// lock; while another holds it, the append goes to the full log.
func TestGateLogRotatesUnderLock(t *testing.T) {
	path := filepath.Join(logDir(t), "gate.log")
	if err := os.WriteFile(path, []byte("old\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(path, LogRotateSize); err != nil {
		t.Fatal(err)
	}
	entry := LogEntry{Call: LogCallHook, Verdict: VerdictAsk}

	release, err := filelock.TryFileLock(path+".lock", "test")
	if err != nil {
		t.Fatal(err)
	}
	AppendLog(path, entry)
	release()
	if _, err := os.Stat(path + ".1"); !os.IsNotExist(err) {
		t.Fatal("the log rotated while another caller held the lock")
	}
	if info, _ := os.Stat(path); info.Size() <= LogRotateSize {
		t.Error("the append under a held lock didn't reach the log")
	}

	AppendLog(path, entry)
	old, err := os.Stat(path + ".1")
	if err != nil || old.Size() <= LogRotateSize {
		t.Fatalf("rotated log: %v, %v", old, err)
	}
	if lines := readLogLines(t, path); len(lines) != 1 {
		t.Errorf("new log holds %d lines, want 1", len(lines))
	}
	// A log under the size isn't rotated again.
	AppendLog(path, entry)
	if lines := readLogLines(t, path); len(lines) != 2 {
		t.Errorf("new log holds %d lines, want 2", len(lines))
	}
}

// TestGateLogFailureChangesNothing: a log that can't be written is skipped
// without a panic and without creating anything.
func TestGateLogFailureChangesNothing(t *testing.T) {
	dir := logDir(t)
	entry := LogEntry{Call: LogCallHook, Verdict: VerdictDeny}

	missing := filepath.Join(dir, "no", "such", "gate.log")
	AppendLog(missing, entry)
	if _, err := os.Stat(filepath.Join(dir, "no")); !os.IsNotExist(err) {
		t.Error("a missing directory was created")
	}

	asDir := filepath.Join(dir, "gate.log")
	if err := os.Mkdir(asDir, 0o700); err != nil {
		t.Fatal(err)
	}
	AppendLog(asDir, entry)
	if list, _ := os.ReadDir(asDir); len(list) != 0 {
		t.Error("writing to a directory path changed it")
	}

	if os.Geteuid() == 0 {
		t.Skip("root writes through file modes")
	}
	ro := filepath.Join(dir, "ro")
	if err := os.Mkdir(ro, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(ro, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(ro, 0o700) })
	AppendLog(filepath.Join(ro, "gate.log"), entry)
	if list, _ := os.ReadDir(ro); len(list) != 0 {
		t.Error("a read-only directory gained a file")
	}
}
