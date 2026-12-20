package removal

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/agent"
)

const presenceSessionID = "44444444-4444-4444-4444-444444444444"

// writePresenceEntry writes body as the job state of presenceSessionID under
// jobsDir, in the directory named by the full id.
func writePresenceEntry(t *testing.T, jobsDir, body string) string {
	t.Helper()
	dir := filepath.Join(jobsDir, presenceSessionID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "state.json")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// rootWithMode returns a fresh jobs root set to mode, with the user's own
// primary group, so a row doesn't depend on the runner's umask or on the
// group a temporary directory inherits.
func rootWithMode(t *testing.T, mode os.FileMode) string {
	t.Helper()
	jobs := t.TempDir()
	if err := os.Chown(jobs, -1, os.Getgid()); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(jobs, mode); err != nil {
		t.Fatal(err)
	}
	return jobs
}

// A Claude Code session is gone only when a jobs root niwa trusts holds no
// entry for it. An entry that exists and can't be read or decoded, and a root
// that is missing, isn't a directory or is writable by everyone, each say
// nothing about whether the session still exists, so each reads unreadable,
// with a reason that names what failed (#1409).
func TestSessionStatePresence(t *testing.T) {
	// A root that can't be trusted is named, with what is wrong with it and
	// the two ways out: fix the directory or the variable that moves it, or
	// destroy an instance the person knows is finished.
	rootWayOut := []string{"Claude Code's jobs directory", "jobs", "set CLAUDE_CONFIG_DIR to the directory Claude Code uses", "niwa destroy <name>"}
	for _, tc := range []struct {
		name   string
		setup  func(t *testing.T) string
		want   SessionVerdict
		reason []string
	}{
		{"an entry that names the session", func(t *testing.T) string {
			jobs := rootWithMode(t, 0o700)
			writePresenceEntry(t, jobs, `{"sessionId":"`+presenceSessionID+`"}`)
			return jobs
		}, SessionLive, nil},
		{"no entry at all", func(t *testing.T) string { return rootWithMode(t, 0o700) }, SessionGone, nil},
		{"an entry that doesn't decode", func(t *testing.T) string {
			jobs := rootWithMode(t, 0o700)
			writePresenceEntry(t, jobs, `{"sessionId":`)
			return jobs
		}, SessionUnreadable, []string{"job record", "state.json"}},
		{"an entry that records no session id", func(t *testing.T) string {
			jobs := rootWithMode(t, 0o700)
			writePresenceEntry(t, jobs, `{"state":"idle"}`)
			return jobs
		}, SessionUnreadable, []string{"job record"}},
		{"an entry that can't be opened", func(t *testing.T) string {
			jobs := rootWithMode(t, 0o700)
			path := writePresenceEntry(t, jobs, `{"sessionId":"`+presenceSessionID+`"}`)
			if err := os.Chmod(path, 0); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { os.Chmod(path, 0o644) })
			return jobs
		}, SessionUnreadable, []string{"job record", "state.json"}},
		{"an entry that is a directory", func(t *testing.T) string {
			jobs := rootWithMode(t, 0o700)
			if err := os.MkdirAll(filepath.Join(jobs, presenceSessionID, "state.json"), 0o755); err != nil {
				t.Fatal(err)
			}
			return jobs
		}, SessionUnreadable, []string{"job record"}},
		{"a jobs root that doesn't exist", func(t *testing.T) string {
			return filepath.Join(t.TempDir(), "jobs")
		}, SessionUnreadable, append([]string{"doesn't exist"}, rootWayOut...)},
		{"a jobs root that is a file", func(t *testing.T) string {
			jobs := filepath.Join(t.TempDir(), "jobs")
			if err := os.WriteFile(jobs, nil, 0o644); err != nil {
				t.Fatal(err)
			}
			return jobs
		}, SessionUnreadable, append([]string{"isn't a directory"}, rootWayOut...)},
		{"a jobs root that is a symlink", func(t *testing.T) string {
			base := t.TempDir()
			real := filepath.Join(base, "real")
			if err := os.Mkdir(real, 0o700); err != nil {
				t.Fatal(err)
			}
			link := filepath.Join(base, "jobs")
			if err := os.Symlink(real, link); err != nil {
				t.Fatal(err)
			}
			return link
		}, SessionUnreadable, append([]string{"symlink"}, rootWayOut...)},
		{"a jobs root everyone can write", func(t *testing.T) string {
			return rootWithMode(t, 0o777)
		}, SessionUnreadable, append([]string{"writable by everyone (mode 0777)", "chmod go-w "}, rootWayOut...)},
		{"no jobs root niwa can name", func(*testing.T) string { return "" }, SessionUnreadable, []string{"Claude Code's jobs directory", "niwa destroy <name>"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.name == "an entry that can't be opened" && os.Geteuid() == 0 {
				t.Skip("root opens a file whatever its mode")
			}
			jobs := tc.setup(t)
			got, reason := SessionState(LivenessEnv{JobsDir: jobs}, string(agent.AgentClaude), presenceSessionID, "/nowhere/inst")
			if got != tc.want {
				t.Fatalf("verdict = %v (%q), want %v", got, reason, tc.want)
			}
			for _, want := range tc.reason {
				if !strings.Contains(reason, want) {
					t.Errorf("reason %q doesn't name %q", reason, want)
				}
			}
			// The path goes last, so a reason cut short keeps what is wrong.
			if tc.want == SessionUnreadable && jobs != "" && !strings.HasSuffix(reason, jobs) {
				t.Errorf("reason %q doesn't end with the jobs directory %s", reason, jobs)
			}
			if tc.want == SessionUnreadable && !strings.Contains(strings.ToLower(reason), "claude") {
				t.Errorf("reason %q doesn't name the agent", reason)
			}
		})
	}
}

// Under umask 002 a jobs root is group-writable. With the user's private
// group it is trusted, so the session reads as usual. The user's primary
// group shared with other accounts (macOS's staff, a Linux host's users)
// isn't, with chmod g-w as the way out, and nor is a group whose members
// can't be read. Each root's group is the user's primary group, the group the
// old same-gid rule trusted.
func TestSessionStateGroupWritableRoot(t *testing.T) {
	rootWayOut := []string{"Claude Code's jobs directory", "set CLAUDE_CONFIG_DIR to the directory Claude Code uses", "niwa destroy <name>"}
	privateGroup := func(uint32) (bool, error) { return true, nil }
	sharedGroup := func(uint32) (bool, error) { return false, nil }
	unreadableGroup := func(uint32) (bool, error) { return false, errors.New("/etc/group can't be read") }
	for _, tc := range []struct {
		name   string
		entry  bool
		group  func(uint32) (bool, error)
		want   SessionVerdict
		reason []string
	}{
		{"no entry, a private group", false, privateGroup, SessionGone, nil},
		{"an entry, a private group", true, privateGroup, SessionLive, nil},
		{"no entry, a shared group", false, sharedGroup, SessionUnreadable,
			append([]string{"writable by its group", "isn't the user's private group", "chmod g-w "}, rootWayOut...)},
		{"an entry, a shared group", true, sharedGroup, SessionUnreadable,
			append([]string{"writable by its group", "chmod g-w "}, rootWayOut...)},
		{"a group whose members can't be read", false, unreadableGroup, SessionUnreadable,
			append([]string{"writable by its group", "can't be read", "chmod g-w "}, rootWayOut...)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			jobs := rootWithMode(t, 0o775)
			if tc.entry {
				writePresenceEntry(t, jobs, `{"sessionId":"`+presenceSessionID+`"}`)
			}
			got, reason := SessionState(LivenessEnv{JobsDir: jobs, GroupIsPrivate: tc.group}, string(agent.AgentClaude), presenceSessionID, "/nowhere/inst")
			if got != tc.want {
				t.Fatalf("verdict = %v (%q), want %v", got, reason, tc.want)
			}
			for _, want := range tc.reason {
				if !strings.Contains(reason, want) {
					t.Errorf("reason %q doesn't name %q", reason, want)
				}
			}
			if tc.want == SessionUnreadable && !strings.HasSuffix(reason, jobs) {
				t.Errorf("reason %q doesn't end with the jobs directory %s", reason, jobs)
			}
		})
	}
}

// The kept line cuts a reason at 200 characters. Under a deep jobs root, what
// is wrong with the entry still has to show: the entry is named from the root,
// and the root goes last.
func TestSessionStateEntryReasonSurvivesTheCut(t *testing.T) {
	jobs := filepath.Join(t.TempDir(), strings.Repeat("d", 60), strings.Repeat("e", 60), strings.Repeat("f", 60), "jobs")
	if err := os.MkdirAll(jobs, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(jobs, presenceSessionID)); err != nil {
		t.Fatal(err)
	}
	got, reason := SessionState(LivenessEnv{JobsDir: jobs}, string(agent.AgentClaude), presenceSessionID, "/nowhere/inst")
	if got != SessionUnreadable {
		t.Fatalf("verdict = %v (%q), want unreadable", got, reason)
	}
	shown := ScrubEvidence(reason, 200)
	if want := "the job directory " + presenceSessionID + " is a symlink"; !strings.Contains(shown, want) {
		t.Errorf("the reason as the kept line shows it, %q, doesn't say %q", shown, want)
	}
	if !strings.HasSuffix(reason, jobs) {
		t.Errorf("reason %q doesn't end with the jobs root", reason)
	}
}
