package removal

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/jobstate"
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
// group a temporary directory inherits. The directory above it is opened to
// 0755, so it isn't one closed to other accounts that would make the root's
// write bits moot.
func rootWithMode(t *testing.T, mode os.FileMode) string {
	t.Helper()
	jobs := t.TempDir()
	if err := os.Chmod(filepath.Dir(jobs), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(jobs, -1, os.Getgid()); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(jobs, mode); err != nil {
		t.Fatal(err)
	}
	return jobs
}

// dirWithMode makes dir and sets it to mode with the user's own primary
// group, whatever the runner's umask.
func dirWithMode(t *testing.T, dir string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(dir, -1, os.Getgid()); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, mode); err != nil {
		t.Fatal(err)
	}
}

// The kept line cuts a reason at 200 characters, so a mode fault's way out
// has to come right after the fault: the chmod that clears it must survive
// the cut for every mode fault, under the longest jobs root a person
// plausibly has (a 32-character account name and a long CLAUDE_CONFIG_DIR),
// with a group id at its widest and the longest explanation.
func TestSessionStateModeFaultFixSurvivesTheCut(t *testing.T) {
	sharedGroup := func(uint32) (bool, error) { return false, nil }
	unreadableGroup := func(uint32) (bool, error) {
		return false, errors.New("/etc/nsswitch.conf names sss as well as files for group, so whether another account uses group 4294967294 can't be read from the account files alone")
	}
	for _, tc := range []struct {
		name  string
		mode  os.FileMode
		group func(uint32) (bool, error)
		fix   string
	}{
		{"writable by everyone, 0777", 0o777, sharedGroup, "chmod go-w"},
		{"writable by everyone, 0757", 0o757, sharedGroup, "chmod go-w"},
		{"writable by a shared group", 0o775, sharedGroup, "chmod g-w"},
		{"writable by a group whose members can't be read", 0o775, unreadableGroup, "chmod g-w"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := t.TempDir()
			if err := os.Chmod(base, 0o755); err != nil {
				t.Fatal(err)
			}
			home := filepath.Join(base, strings.Repeat("u", 32))
			dirWithMode(t, home, 0o755)
			cfg := filepath.Join(home, strings.Repeat("c", 40), strings.Repeat("d", 40))
			dirWithMode(t, filepath.Dir(cfg), 0o755)
			dirWithMode(t, cfg, 0o755)
			jobs := filepath.Join(cfg, "jobs")
			dirWithMode(t, jobs, tc.mode)
			got, reason := SessionState(LivenessEnv{JobsDir: jobs, Home: home, GroupIsPrivate: tc.group}, string(agent.AgentClaude), presenceSessionID, "/nowhere/inst")
			if got != SessionUnreadable {
				t.Fatalf("verdict = %v (%q), want unreadable", got, reason)
			}
			shown := ScrubEvidence(reason, 200)
			if !strings.Contains(shown, tc.fix+" ") {
				t.Errorf("the reason as the kept line shows it, %q, doesn't hold %q", shown, tc.fix)
			}
			if !strings.Contains(reason, tc.fix+" "+jobs) {
				t.Errorf("reason %q doesn't give %q with the jobs directory", reason, tc.fix)
			}
		})
	}
}

// The jobs root's other faults take the same shape: the directory and what is
// wrong with it come first, then the way out, and under a jobs directory of
// normal length the kept line's 200-character cut keeps all of it, the
// destroy hint whole. The directory is made under /tmp with a short name, not
// t.TempDir(), whose path (long on macOS, and long on Linux from the test's
// name) would leave room for no way out at all.
func TestSessionStateRootFaultDirectorySurvivesTheCut(t *testing.T) {
	const destroy = "run niwa destroy <name> if the instance is finished"
	for _, tc := range []struct {
		name    string
		arrange func(t *testing.T, jobs string)
		why     string
	}{
		{"missing", func(*testing.T, string) {}, "doesn't exist"},
		{"a symbolic link", func(t *testing.T, jobs string) {
			target := filepath.Join(filepath.Dir(jobs), "elsewhere")
			dirWithMode(t, target, 0o755)
			if err := os.Symlink(target, jobs); err != nil {
				t.Fatal(err)
			}
		}, "is a symlink"},
		{"not a directory", func(t *testing.T, jobs string) {
			if err := os.WriteFile(jobs, []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
		}, "isn't a directory"},
		// Not parallel: currentUID is package state.
		{"not owned", func(t *testing.T, jobs string) {
			dirWithMode(t, jobs, 0o755)
			other := os.Getuid() + 1
			currentUID = func() int { return other }
			t.Cleanup(func() { currentUID = os.Getuid })
		}, "isn't owned by the current user"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base, err := os.MkdirTemp("/tmp", "niwa-cut-")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { os.RemoveAll(base) })
			if err := os.Chmod(base, 0o755); err != nil {
				t.Fatal(err)
			}
			claude := filepath.Join(base, ".claude")
			dirWithMode(t, claude, 0o755)
			jobs := filepath.Join(claude, "jobs")
			tc.arrange(t, jobs)

			got, reason := SessionState(LivenessEnv{JobsDir: jobs, Home: base}, string(agent.AgentClaude), presenceSessionID, "/nowhere/inst")
			if got != SessionUnreadable {
				t.Fatalf("verdict = %v (%q), want unreadable", got, reason)
			}
			checkRootFaultCut(t, reason, jobs, tc.why)

			// The same fault's words, from the presence read, under the
			// jobs directories people have: a one-letter Linux account, a
			// macOS one and a 32-character account name.
			_, err = jobstate.CheckPresence(jobs, presenceSessionID, currentUID(), func(uint32) (bool, error) { return true, nil }, func(string) (bool, error) { return false, nil })
			var root *jobstate.RootError
			if !errors.As(err, &root) {
				t.Fatalf("presence error = %v; want a jobs root fault", err)
			}
			for _, dir := range []string{"/home/a/.claude/jobs", "/Users/someone/.claude/jobs", "/home/" + strings.Repeat("u", 32) + "/.claude/jobs"} {
				root.Dir = dir
				checkRootFaultCut(t, rootFaultReason(root, destroy, "set CLAUDE_CONFIG_DIR to the directory Claude Code uses", agent.AgentClaude), dir, tc.why)
			}
		})
	}
}

// checkRootFaultCut checks a jobs root fault's reason as the kept line shows
// it, cut at 200 characters: it starts with the fault and the directory, and
// it holds the destroy hint whole.
func checkRootFaultCut(t *testing.T, reason, dir, why string) {
	t.Helper()
	const destroy = "run niwa destroy <name> if the instance is finished"
	shown := ScrubEvidence(reason, 200)
	if lead := "Claude Code's jobs directory " + dir + " " + why; !strings.HasPrefix(shown, lead) {
		t.Errorf("the kept line %q doesn't start with %q", shown, lead)
	}
	if !strings.Contains(shown, destroy) {
		t.Errorf("the kept line %q for %s doesn't hold the whole way out %q", shown, dir, destroy)
	}
}

// The check before claude rm accepts a jobs root's write bits when a
// directory on the way from the home directory to it is closed to other
// accounts, as Claude Code makes ~/.claude (0700). The presence read takes
// the same rule, so under umask 002 a jobs root made 0775 inside a 0700
// ~/.claude is trusted by both. A ~/.claude other accounts can search, or
// one that is a symbolic link, closes nothing, and the root's write bit is
// judged as before.
func TestSessionStateClosedDirectoryAbove(t *testing.T) {
	sharedGroup := func(uint32) (bool, error) { return false, nil }
	for _, tc := range []struct {
		name   string
		claude os.FileMode
		link   bool
		jobs   os.FileMode
		want   SessionVerdict
		reason []string
	}{
		{"~/.claude 0700, jobs 0775", 0o700, false, 0o775, SessionGone, nil},
		{"~/.claude 0700, jobs 0777", 0o700, false, 0o777, SessionGone, nil},
		{"~/.claude 0710 with a shared group, jobs 0775", 0o710, false, 0o775, SessionUnreadable, []string{"writable by its group", "chmod g-w "}},
		{"~/.claude 0775, jobs 0775", 0o775, false, 0o775, SessionUnreadable, []string{"writable by its group", "chmod g-w "}},
		{"~/.claude 0755, jobs 0775", 0o755, false, 0o775, SessionUnreadable, []string{"writable by its group", "chmod g-w "}},
		{"~/.claude a link to a 0700 directory, jobs 0775", 0o700, true, 0o775, SessionUnreadable, []string{"writable by its group", "chmod g-w "}},
		{"~/.claude a link to a 0700 directory, jobs 0755", 0o700, true, 0o755, SessionGone, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			claude := filepath.Join(home, ".claude")
			if tc.link {
				real := filepath.Join(t.TempDir(), "claude-config")
				dirWithMode(t, real, tc.claude)
				if err := os.Symlink(real, claude); err != nil {
					t.Fatal(err)
				}
			} else {
				dirWithMode(t, claude, tc.claude)
			}
			jobs := filepath.Join(claude, "jobs")
			dirWithMode(t, jobs, tc.jobs)
			got, reason := SessionState(LivenessEnv{JobsDir: jobs, Home: home, GroupIsPrivate: sharedGroup}, string(agent.AgentClaude), presenceSessionID, "/nowhere/inst")
			if got != tc.want {
				t.Fatalf("verdict = %v (%q), want %v", got, reason, tc.want)
			}
			for _, want := range tc.reason {
				if !strings.Contains(reason, want) {
					t.Errorf("reason %q doesn't name %q", reason, want)
				}
			}
		})
	}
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
			// A mode fault gives the path in its chmod, straight after the
			// fault; any other jobs root fault gives it first, with the
			// fault; an entry's reason ends with it, so a reason cut short
			// keeps what is wrong.
			switch {
			case tc.want != SessionUnreadable || jobs == "":
			case strings.Contains(reason, "chmod go-w "):
				if !strings.Contains(reason, "chmod go-w "+jobs+",") {
					t.Errorf("reason %q doesn't give chmod go-w with the jobs directory %s", reason, jobs)
				}
			case strings.HasPrefix(reason, "Claude Code's jobs directory "):
				if !strings.HasPrefix(reason, "Claude Code's jobs directory "+jobs+" ") {
					t.Errorf("reason %q doesn't give the jobs directory %s straight after naming it", reason, jobs)
				}
			case !strings.HasSuffix(reason, jobs):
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
			if tc.want == SessionUnreadable && !strings.Contains(reason, "chmod g-w "+jobs+",") {
				t.Errorf("reason %q doesn't give chmod g-w with the jobs directory %s", reason, jobs)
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
