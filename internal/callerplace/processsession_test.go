package callerplace

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunsClaude(t *testing.T) {
	const versioned = "/home/u/.local/share/claude/versions/2.1.347"
	const bundled = "/home/u/.local/share/claude/versions/bundles/2.1.357/claude.app/Contents/MacOS/claude"
	for _, tc := range []struct {
		info ProcInfo
		want bool
	}{
		{ProcInfo{Argv0: "claude", Comm: "2.1.347", Exe: versioned}, true},
		{ProcInfo{Argv0: versioned, Comm: "2.1.347", Exe: versioned}, true},
		{ProcInfo{Argv0: bundled, Comm: "claude", Exe: bundled}, true},
		{ProcInfo{Argv0: "ugrep", Comm: "2.1.347", Exe: versioned}, false},
		{ProcInfo{Argv0: "rg", Comm: "claude", Exe: bundled}, false},
		{ProcInfo{Argv0: "bfs", Comm: "2.1.347", Exe: versioned}, false},
		{ProcInfo{Argv0: "-zsh", Comm: "zsh", Exe: "/bin/zsh"}, false},
	} {
		if got := RunsClaude(tc.info); got != tc.want {
			t.Errorf("RunsClaude(%+v) = %v, want %v", tc.info, got, tc.want)
		}
	}
}

func TestProcessSession(t *testing.T) {
	pid := os.Getpid()
	me, err := ReadProc(pid)
	if err != nil {
		t.Fatal(err)
	}
	const sid = "11111111-1111-4111-8111-111111111111"
	start, earlier := formatProcStart(me.Start), formatProcStart(me.Start-60_000_000)
	for _, tc := range []struct {
		name, record, want string
		bad                bool
	}{
		{"this process", fmt.Sprintf(`{"sessionId":%q,"procStart":%q}`, sid, start), sid, false},
		{"no procStart", fmt.Sprintf(`{"sessionId":%q}`, sid), sid, false},
		{"a procStart in an unknown form", fmt.Sprintf(`{"sessionId":%q,"procStart":"2026-12-22T10:00:00Z"}`, sid), sid, false},
		{"an earlier process", fmt.Sprintf(`{"sessionId":%q,"procStart":%q}`, sid, earlier), "", false},
		{"no session id", `{}`, "", true},
		{"cut short", `{"sessionId":"1`, "", true},
		{"too large", fmt.Sprintf(`{"sessionId":%q,"x":%q}`, sid, strings.Repeat("x", MaxSessionRecordBytes)), "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("%d.json", pid)), []byte(tc.record), 0o600); err != nil {
				t.Fatal(err)
			}
			got, err := ProcessSession(dir, pid)
			if got != tc.want || (err != nil) != tc.bad {
				t.Errorf("ProcessSession = %q, %v; want %q, an error: %v", got, err, tc.want, tc.bad)
			}
		})
	}
	// A process that exits between the listing and this read.
	gone := exec.Command("true")
	if err := gone.Run(); err != nil {
		t.Fatal(err)
	}
	dir, left := t.TempDir(), gone.Process.Pid
	if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("%d.json", left)), []byte(fmt.Sprintf(`{"sessionId":%q,"procStart":%q}`, sid, start)), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := ProcessSession(dir, left); got != sid || err != nil {
		t.Errorf("a process just gone: %q, %v; want its session and no error", got, err)
	}
	if got, err := ProcessSession(t.TempDir(), pid); got != "" || err != nil {
		t.Errorf("no record: %q, %v; want neither", got, err)
	}
}

// TestReadProcessRecord: the job's short id comes with the session, and an
// earlier process's record gives neither.
func TestReadProcessRecord(t *testing.T) {
	pid := os.Getpid()
	me, err := ReadProc(pid)
	if err != nil {
		t.Fatal(err)
	}
	const sid, job = "11111111-1111-4111-8111-111111111111", "0ddba115"
	for _, tc := range []struct {
		name, record string
		want         ProcessRecord
	}{
		{"a job's process", fmt.Sprintf(`{"sessionId":%q,"jobId":%q,"procStart":%q}`, sid, job, formatProcStart(me.Start)), ProcessRecord{sid, job}},
		{"a process of no job", fmt.Sprintf(`{"sessionId":%q}`, sid), ProcessRecord{SessionID: sid}},
		{"an earlier process", fmt.Sprintf(`{"sessionId":%q,"jobId":%q,"procStart":%q}`, sid, job, formatProcStart(me.Start-60_000_000)), ProcessRecord{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("%d.json", pid)), []byte(tc.record), 0o600); err != nil {
				t.Fatal(err)
			}
			if got, err := ReadProcessRecord(dir, pid); got != tc.want || err != nil {
				t.Errorf("ReadProcessRecord = %+v, %v; want %+v", got, err, tc.want)
			}
		})
	}
}
