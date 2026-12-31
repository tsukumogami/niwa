package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/filelock"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// Every form of niwa sessions is a plain read, what runs before it included:
// it starts, replaces and stops no session watcher, and changes no file.

// plainReadName is the name Claude Code has for the fixture's session.
const plainReadName = "renamed-by-its-person"

// plainReadHost is a home and a workspace with one dispatched session that has
// facts, a last message and a current name.
func plainReadHost(t *testing.T) guardHost {
	t.Helper()
	f := newModeFixture(t, "auto")
	f.writeTranscript(t, lastMessageTranscript)
	sessionsJob(t, f.jobs, modeTestSession, stopJob(modeTestSession, stopJobIdle+`,"name":"`+plainReadName+`"`))
	home := enginebase.HomeDir()
	// The child process has no XDG_CONFIG_HOME, so its registry is under its
	// home.
	probeWriteFile(t, filepath.Join(home, ".config", "niwa", "config.toml"), probeEntry("ws", f.root))
	return guardHost{home: home, root: f.root}
}

// watchOneSession gives h a watched session and no watcher.
func watchOneSession(t *testing.T, h guardHost) {
	t.Helper()
	if err := os.Rename(filepath.Join(watchedHome(t), ".niwa"), filepath.Join(h.home, ".niwa")); err != nil {
		t.Fatal(err)
	}
}

// treeWithChangeTimes is snapshotTree with each path's change time, so a file
// written and put back shows too, and one made and removed shows on its
// folder.
func treeWithChangeTimes(t *testing.T, dirs ...string) map[string]string {
	t.Helper()
	tree := snapshotTree(t, dirs)
	for p := range tree {
		info, err := os.Lstat(p)
		if err != nil {
			t.Fatal(err)
		}
		tree[p] += fmt.Sprintf(" changed %d", changeTimeNS(info.Sys().(*syscall.Stat_t)))
	}
	return tree
}

func TestSessionsStartsAndStopsNoWatcherAndChangesNoFile(t *testing.T) {
	forms := []struct {
		args []string
		code int
	}{
		{[]string{"sessions"}, 0},
		{[]string{"sessions", "--json"}, 0},
		{[]string{"sessions", "--session-role", "none", "--json"}, 0},
		{[]string{"sessions", modeTestSession}, 0},
		{[]string{"sessions", modeTestSession, "--json"}, 0},
		{[]string{"sessions", modeTestSession, "--last-message"}, 0},
		{[]string{"sessions", modeTestSession, "--last-message", "--json"}, 0},
		{[]string{"sessions", "no-such-session", "--json"}, 1},
	}
	for _, host := range []struct {
		name string
		set  func(t *testing.T, h guardHost)
		// says is how the line niwa list prints there starts, and does what it
		// does to the watcher.
		says string
		does []string
	}{
		{"no watcher running", watchOneSession, observerRestartedLine, []string{"started"}},
		{"an older watcher running", func(t *testing.T, h guardHost) {
			watchOneSession(t, h)
			release, err := filelock.TryFileLock(hostdir.ObserverLockPath(h.home), "niwa observe run 4242")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(release)
		}, "niwa: replaced the session watcher", []string{"started", "stopped"}},
	} {
		t.Run(host.name, func(t *testing.T) {
			h := plainReadHost(t)
			host.set(t, h)
			for _, form := range forms {
				line := "niwa " + strings.Join(form.args, " ")
				before := treeWithChangeTimes(t, h.home, h.root)
				run := runNiwaCommand(t, h.home, h.root, "", form.args...)
				changed := diffSnapshots(before, treeWithChangeTimes(t, h.home, h.root))
				if run.code != form.code {
					t.Errorf("%s: exit %d, want %d\nstdout: %s\nstderr: %s", line, run.code, form.code, run.stdout, run.stderr)
				}
				if slices.Contains(run.watcher, "started") {
					t.Errorf("%s starts the session watcher", line)
				}
				if slices.Contains(run.watcher, "stopped") {
					t.Errorf("%s stops the running session watcher", line)
				}
				if strings.Contains(run.stderr, "session watcher") {
					t.Errorf("%s speaks of the session watcher: %q", line, run.stderr)
				}
				if len(changed) != 0 {
					t.Errorf("%s changes files:\n%s", line, strings.Join(changed, "\n"))
				}
			}
			// Last, since it acts on the watcher: the host does give the check
			// something to do.
			list := runNiwaCommand(t, h.home, h.root, "", "list")
			if list.code != 0 || !strings.HasPrefix(list.stderr, host.says) || !slices.Equal(list.watcher, host.does) {
				t.Errorf("niwa list: exit %d, did %v to the watcher, stderr %q; want exit 0, %v and a line starting %q",
					list.code, list.watcher, list.stderr, host.does, host.says)
			}
		})
	}
}

// Asked for one session from a workspace left mid-refresh, niwa sessions says so
// and leaves it as it is: the configuration isn't put back, no lock is taken
// and no file changes, at the root, below it and inside an instance.
func TestSessionsLeavesAWorkspaceLeftMidRefreshAsItIs(t *testing.T) {
	for name, set := range map[string]func(t *testing.T, root string){
		"no configuration folder": func(t *testing.T, root string) {
			configDir := filepath.Join(root, config.ConfigDir)
			if err := os.Rename(configDir, configDir+config.PrevSuffix); err != nil {
				t.Fatal(err)
			}
		},
		"a configuration folder with a state file only": setConfigAside,
	} {
		t.Run(name, func(t *testing.T) {
			h := plainReadHost(t)
			watchOneSession(t, h)
			below := filepath.Join(h.root, "notes")
			instance := filepath.Join(h.root, "inst-mode")
			if err := os.MkdirAll(below, 0o755); err != nil {
				t.Fatal(err)
			}
			writeTestFile(t, filepath.Join(instance, ".niwa", "instance.json"), "{}")
			set(t, h.root)
			before := treeWithChangeTimes(t, h.home, h.root)
			for _, cwd := range []string{h.root, below, instance} {
				for _, args := range [][]string{
					{"sessions", modeTestSession, "--json"},
					{"sessions", modeTestSession, "--last-message", "--json"},
				} {
					line := "niwa " + strings.Join(args, " ") + " in " + cwd
					run := runNiwaCommand(t, h.home, cwd, "", args...)
					if doc := decodeRefusal(t, []byte(run.stdout)); run.code != 1 || doc.Reason != clidoc.ReasonMidRefresh {
						t.Errorf("%s: exit %d, reason %q, want 1 and %q\nstderr: %s", line, run.code, doc.Reason, clidoc.ReasonMidRefresh, run.stderr)
					}
					if len(run.watcher) != 0 {
						t.Errorf("%s did %v to the session watcher", line, run.watcher)
					}
					if changed := diffSnapshots(before, treeWithChangeTimes(t, h.home, h.root)); len(changed) != 0 {
						t.Fatalf("%s changes files:\n%s", line, strings.Join(changed, "\n"))
					}
				}
			}
		})
	}
}

// The refusal for a workspace left mid-refresh lasts until something else ends
// it, so its text says what does: niwa list at the root puts the configuration
// back when .niwa is missing, and names the two folders for a person when it is
// there without its workspace.toml. The listing still answers in both states.
func TestSessionsRefusesUntilTheRefreshIsEnded(t *testing.T) {
	const missing, halfMade = "no configuration folder", "a configuration folder with a state file only"
	for name, set := range map[string]func(t *testing.T, root string){
		missing: func(t *testing.T, root string) {
			configDir := filepath.Join(root, config.ConfigDir)
			if err := os.Rename(configDir, configDir+config.PrevSuffix); err != nil {
				t.Fatal(err)
			}
		},
		halfMade: setConfigAside,
	} {
		t.Run(name, func(t *testing.T) {
			h := plainReadHost(t)
			watchOneSession(t, h)
			root := workspace.CanonicalPath(h.root)
			set(t, root)
			wayOut := ".niwa is missing and .niwa.prev holds the configuration. If a second try says the same, run niwa list at " + root + ", which puts it back"
			if name == halfMade {
				wayOut = ".niwa has no workspace.toml, and .niwa.prev is beside it. Run niwa list at " + root + ", which names both folders for a person to compare; niwa moves neither"
			}
			refuses := func(says string, args ...string) {
				t.Helper()
				run := runNiwaCommand(t, h.home, root, "", args...)
				doc := decodeRefusal(t, []byte(run.stdout))
				if run.code != 1 || doc.Reason != clidoc.ReasonMidRefresh || !strings.Contains(doc.Detail, says) {
					t.Errorf("niwa %s: exit %d, reason %q, detail %q\nwant 1, %q and %q", strings.Join(args, " "), run.code, doc.Reason, doc.Detail, clidoc.ReasonMidRefresh, says)
				}
			}
			held := "the workspace at " + root + ", which holds this folder, was left partway through a configuration refresh: " + wayOut
			target := []string{"sessions", modeTestSession, "--json"}
			for range 3 {
				refuses(held, target...)
			}
			refuses(held, "sessions", modeTestSession, "--last-message", "--json")
			refuses(root+" was left partway through a configuration refresh: "+wayOut, "workspace", "check", root, "--json")

			run := runNiwaCommand(t, h.home, root, "", "sessions", "--json")
			var listing struct {
				Workspaces []struct {
					State string `json:"state"`
				} `json:"workspaces"`
			}
			if err := json.Unmarshal([]byte(run.stdout), &listing); err != nil {
				t.Fatalf("niwa sessions --json: exit %d, stdout %q: %v", run.code, run.stdout, err)
			}
			if run.code != 0 || len(listing.Workspaces) != 1 || listing.Workspaces[0].State != clidoc.RowMidRefresh {
				t.Errorf("niwa sessions --json: exit %d, workspaces %+v; want 0 and one in state %s", run.code, listing.Workspaces, clidoc.RowMidRefresh)
			}

			list := runNiwaCommand(t, h.home, root, "", "list")
			if name == missing {
				if after := runNiwaCommand(t, h.home, root, "", target...); list.code != 0 || after.code != 0 {
					t.Errorf("niwa list exits %d and the next read %d, want 0 and 0\nstderr: %s%s", list.code, after.code, list.stderr, after.stderr)
				}
				return
			}
			configDir := filepath.Join(root, config.ConfigDir)
			if list.code == 0 || !strings.Contains(list.stderr, configDir+" has no workspace.toml, and "+configDir+config.PrevSuffix+" is beside it") {
				t.Errorf("niwa list: exit %d, stderr %q; want a failure naming both folders", list.code, list.stderr)
			}
			assertStillAside(t, root)
			refuses(held, target...)
		})
	}
}

// The plain read gives a program the three fields it lists sessions by.
func TestSessionsPlainReadGivesIDNameAndExists(t *testing.T) {
	h := plainReadHost(t)
	watchOneSession(t, h)
	run := runNiwaCommand(t, h.home, h.root, "", "sessions", "--json")
	var doc struct {
		Sessions []struct {
			Session map[string]any `json:"session"`
			Exists  string         `json:"exists"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal([]byte(run.stdout), &doc); err != nil {
		t.Fatalf("exit %d, stdout %q, stderr %q: %v", run.code, run.stdout, run.stderr, err)
	}
	if len(doc.Sessions) != 1 {
		t.Fatalf("%d rows, want 1: %s", len(doc.Sessions), run.stdout)
	}
	got := doc.Sessions[0].Session
	if got["session_id"] != modeTestSession || got["current_name"] != plainReadName {
		t.Errorf("session_id %v, current_name %v, want %s and %s", got["session_id"], got["current_name"], modeTestSession, plainReadName)
	}
	if exists := doc.Sessions[0].Exists; exists != sessionlist.SessionExistsYes {
		t.Errorf("exists = %q, want %q", exists, sessionlist.SessionExistsYes)
	}
}

// Only the sessions command itself skips the check, not whatever command has
// its name.
func TestAnotherCommandNamedSessionsStillChecksTheWatcher(t *testing.T) {
	home := watchedHome(t)
	parent := &cobra.Command{Use: "other"}
	named := &cobra.Command{Use: "sessions"}
	parent.AddCommand(named)
	if out := runRootHook(t, named); out != observerRestartedLine+"\n" || observerSpawnsFor(home) != 1 {
		t.Errorf("printed %q and started %d watchers, want %q and 1", out, observerSpawnsFor(home), observerRestartedLine)
	}
}

// Programs look for this sentence in the help to tell that the installed niwa
// has the plain read, so its words stay as they are, on one line. Asking for
// the help makes no check either.
func TestSessionsHelpSaysItStartsNoWatcher(t *testing.T) {
	h := plainReadHost(t)
	watchOneSession(t, h)
	before := treeWithChangeTimes(t, h.home, h.root)
	run := runNiwaCommand(t, h.home, h.root, "", "sessions", "--help")
	if run.code != 0 || !strings.Contains(run.stdout, "It starts no session watcher") {
		t.Errorf("exit %d; the help doesn't say %q on one line", run.code, "It starts no session watcher")
	}
	if changed := diffSnapshots(before, treeWithChangeTimes(t, h.home, h.root)); len(run.watcher) != 0 || len(changed) != 0 {
		t.Errorf("niwa sessions --help did %v to the watcher and changed %v, want nothing", run.watcher, changed)
	}
}

// A command that reads only, but that the watcher check runs before, says so
// in its help.
func TestHelpOfReadsAfterTheWatcherCheckSaysSo(t *testing.T) {
	const says = "Before it runs, niwa checks that the session watcher is up, and may start or replace it."
	for _, cmd := range []*cobra.Command{
		observeAtLoginStatusCmd, observeFoldersCmd, watchDraftCmd, newInstanceStatePathCmd(),
		sourceCmd, sourceInspectCmd, newWorkspaceCmd(), newWorkspaceListCmd(), newWorkspaceCheckCmd(),
		watchScheduleInstallCmd, // its --dry-run
	} {
		if help := strings.Join(strings.Fields(cmd.Long), " "); !strings.Contains(help, says) {
			t.Errorf("the help of %s doesn't say %q", cmd.CommandPath(), says)
		}
	}
}
