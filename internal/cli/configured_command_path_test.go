package cli

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// ---- The configured commands' PATH ----
//
// [session.on_reap] and [session.before_remove] run with the removal pass's
// filtered PATH for the workspace root, or config.DefaultAnswerPath when
// nothing survives the filter. These tests plant a harmless shell script that
// only creates a marker file in a scratch directory, and run real commands
// under /bin/sh in a scratch workspace. Nothing here reads or removes anything
// outside t.TempDir().

// probeProgram is the name of the program the commands below call. Nothing on
// a real PATH carries it.
const probeProgram = "niwa-test-path-probe"

// plantProbe writes an executable probeProgram into dir that creates marker
// and exits 0, and returns its path.
func plantProbe(t *testing.T, dir, marker string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, probeProgram)
	script := fmt.Sprintf("#!/bin/sh\n: > '%s'\nexit 0\n", marker)
	if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// plantedKinds are the PATH entries a planted program was found through before
// the filter: a directory inside the workspace root, and a relative entry,
// which resolves against the command's working directory, the root.
var plantedKinds = []string{"inside the root", "relative entry"}

// plantOnPATH plants probeProgram for kind under root, puts its entry first on
// niwa's PATH (ahead of the test's own, so niwa's own tools stay reachable),
// and returns the marker the probe would create.
func plantOnPATH(t *testing.T, root, kind string) (marker string) {
	t.Helper()
	var entry, dir string
	switch kind {
	case "inside the root":
		dir = filepath.Join(root, "planted-bin")
		entry = dir
	case "relative entry":
		dir = filepath.Join(root, "rel-bin")
		entry = "rel-bin"
	default:
		t.Fatalf("unknown kind %q", kind)
	}
	marker = filepath.Join(t.TempDir(), "ran")
	plantProbe(t, dir, marker)
	t.Setenv("PATH", entry+string(os.PathListSeparator)+os.Getenv("PATH"))
	return marker
}

// envPATHs returns every PATH value in an `env` dump.
func envPATHs(t *testing.T, file string) []string {
	t.Helper()
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatalf("the command did not run: %v", err)
	}
	var out []string
	for _, line := range strings.Split(strings.TrimRight(string(data), "\n"), "\n") {
		if v, ok := strings.CutPrefix(line, "PATH="); ok {
			out = append(out, v)
		}
	}
	return out
}

// runBoth runs the workspace's on_reap command once and asks its
// before_remove command once, and fails the test unless both succeed.
func runBoth(t *testing.T, root string) {
	t.Helper()
	var buf bytes.Buffer
	if removalpass.NewOnReapStep(root, &buf).Run(removalpass.RemovedSession{SessionID: reapDeadSessionID, ReapKey: reapDeadSessionID}) != removalpass.OnReapSucceeded {
		t.Fatalf("on_reap run failed: %s", buf.String())
	}
	if allowed, reason := removalpass.NewRemovalGate(root, removalpass.RemoveStepReap, &buf).Check(filepath.Join(root, "gone"), nil); !allowed {
		t.Fatalf("before_remove kept the path: %s", reason)
	}
}

// dumpEnvConfig declares both commands as `env > <file>` with the given env
// list and returns the two dump files.
func dumpEnvConfig(t *testing.T, root, envList string) (onReapDump, beforeRemoveDump string) {
	t.Helper()
	dir := t.TempDir()
	onReapDump = filepath.Join(dir, "on-reap.env")
	beforeRemoveDump = filepath.Join(dir, "before-remove.env")
	appendOnReapConfig(t, root, fmt.Sprintf("command = %q\nenv = [%s]", "env > '"+onReapDump+"'", envList))
	appendBeforeRemoveConfig(t, root, fmt.Sprintf("command = %q\nenv = [%s]", "env > '"+beforeRemoveDump+"'", envList))
	return onReapDump, beforeRemoveDump
}

// TestConfiguredCommandPATH_MatchesRemovalFilter: the commands' PATH is the
// removal pass's filtered PATH for the same root, and the fallback when that
// is empty.
func TestConfiguredCommandPATH_MatchesRemovalFilter(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	sep := string(os.PathListSeparator)

	t.Setenv("PATH", filepath.Join(root, "bin")+sep+"rel"+sep+outside)
	if got, want := removalpass.ConfiguredCommandPATH(root), removal.FilteredPATH(os.Getenv("PATH"), root); got != want || want == "" {
		t.Errorf("configuredCommandPATH = %q, want the filtered %q", got, want)
	}

	t.Setenv("PATH", filepath.Join(root, "bin")+sep+"rel")
	if got := removalpass.ConfiguredCommandPATH(root); got != config.DefaultAnswerPath {
		t.Errorf("configuredCommandPATH with nothing surviving = %q, want %q", got, config.DefaultAnswerPath)
	}
}

// TestBeforeRemove_PlantedProgramDoesNotRun: a program named like the one a
// before_remove command calls, planted in a directory inside the workspace
// root or in a relative PATH entry, doesn't run, and the removal path is kept.
func TestBeforeRemove_PlantedProgramDoesNotRun(t *testing.T) {
	for _, kind := range plantedKinds {
		t.Run(kind, func(t *testing.T) {
			root := setupHookWorkspace(t, true)
			marker := plantOnPATH(t, root, kind)
			appendBeforeRemoveConfig(t, root, fmt.Sprintf("command = %q", probeProgram))
			inst := reapableInstance(t, root, "test-ws-planted", reapDeadSessionID)
			destroyed := stubDestroyAll(t)
			out := captureReapStderr(t)

			n, err := reapWorkspace(root, emptyJobsRoot(t), time.Now())
			if err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(marker); err == nil {
				t.Error("the planted program ran")
			}
			if n != 0 || len(*destroyed) != 0 {
				t.Errorf("reaped %d, destroyed %v; want the path kept", n, *destroyed)
			}
			if _, err := os.Stat(inst); err != nil {
				t.Errorf("instance gone: %v", err)
			}
			if kept := keptLines(out.String()); len(kept) != 1 {
				t.Errorf("spare lines = %q, want one", kept)
			}
		})
	}
}

// TestOnReap_PlantedProgramDoesNotRun: the same planted program for an
// on_reap command doesn't run; the run counts as a failure and the mapping's
// failure count goes up by one.
func TestOnReap_PlantedProgramDoesNotRun(t *testing.T) {
	for _, kind := range plantedKinds {
		t.Run(kind, func(t *testing.T) {
			root := setupHookWorkspace(t, true)
			marker := plantOnPATH(t, root, kind)
			appendOnReapConfig(t, root, fmt.Sprintf("command = %q", probeProgram))
			stubDestroyRemoving(t)
			stderr := captureReapStderr(t)
			inst := makeReapInstance(t, root, "test-ws-dead")
			mapEphemeral(t, root, reapDeadSessionID, inst, true)

			n, err := reapWorkspace(root, emptyJobsRoot(t), time.Now())
			if err != nil || n != 1 {
				t.Fatalf("reap = %d, %v; want 1, nil", n, err)
			}
			if _, err := os.Stat(marker); err == nil {
				t.Error("the planted program ran")
			}
			if w := onReapWarnings(stderr.String()); len(w) != 1 {
				t.Errorf("warnings = %q, want one", w)
			}
			m, err := workspace.ReadSessionMapping(root, reapDeadSessionID)
			if err != nil {
				t.Fatalf("the mapping was not kept after a failed run: %v", err)
			}
			if m.OnReapFailures != 1 {
				t.Errorf("failure count = %d, want 1", m.OnReapFailures)
			}
		})
	}
}

// TestConfiguredCommands_FallbackPATH: with niwa's PATH unset, empty, or
// holding only entries inside the root, both commands see exactly
// PATH=/usr/local/bin:/usr/bin:/bin.
func TestConfiguredCommands_FallbackPATH(t *testing.T) {
	cases := []struct {
		name string
		set  func(t *testing.T, root string)
	}{
		{"unset", func(t *testing.T, _ string) { t.Setenv("PATH", ""); os.Unsetenv("PATH") }},
		{"empty", func(t *testing.T, _ string) { t.Setenv("PATH", "") }},
		{"only inside the root", func(t *testing.T, root string) {
			bin := filepath.Join(root, "bin")
			if err := os.MkdirAll(bin, 0o755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", bin+string(os.PathListSeparator)+root)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := setupHookWorkspace(t, true)
			onReapDump, beforeRemoveDump := dumpEnvConfig(t, root, "")
			tc.set(t, root)
			runBoth(t, root)
			for _, dump := range []string{onReapDump, beforeRemoveDump} {
				paths := envPATHs(t, dump)
				if len(paths) != 1 || paths[0] != "/usr/local/bin:/usr/bin:/bin" {
					t.Errorf("%s: PATH entries = %q, want exactly [/usr/local/bin:/usr/bin:/bin]", filepath.Base(dump), paths)
				}
			}
		})
	}
}

// TestConfiguredCommands_DeclaredPATHIsIgnored: a command whose env lists
// PATH still sees the filtered value, and its environment holds exactly one
// PATH entry.
func TestConfiguredCommands_DeclaredPATHIsIgnored(t *testing.T) {
	root := setupHookWorkspace(t, true)
	inRoot := filepath.Join(root, "bin")
	if err := os.MkdirAll(inRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	sep := string(os.PathListSeparator)
	t.Setenv("PATH", inRoot+sep+"rel-bin"+sep+os.Getenv("PATH"))
	want := removalpass.ConfiguredCommandPATH(root)
	if want == os.Getenv("PATH") || strings.Contains(want, "rel-bin") {
		t.Fatalf("filtered PATH %q kept an unfiltered entry", want)
	}

	onReapDump, beforeRemoveDump := dumpEnvConfig(t, root, `"PATH"`)
	runBoth(t, root)
	for _, dump := range []string{onReapDump, beforeRemoveDump} {
		paths := envPATHs(t, dump)
		if len(paths) != 1 || paths[0] != want {
			t.Errorf("%s: PATH entries = %q, want exactly [%q]", filepath.Base(dump), paths, want)
		}
	}
}

// TestConfiguredCommands_OutsideAndAbsoluteRunAsToday: a program in an
// absolute directory outside the root, found through PATH, still runs, and so
// does a program the command names by absolute path.
func TestConfiguredCommands_OutsideAndAbsoluteRunAsToday(t *testing.T) {
	cases := []struct {
		name    string
		onPATH  bool
		command func(probe string) string
	}{
		{"found through an outside PATH directory", true, func(string) string { return probeProgram }},
		{"named by absolute path", false, func(probe string) string { return "'" + probe + "'" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := setupHookWorkspace(t, true)
			marker := filepath.Join(t.TempDir(), "ran")
			probe := plantProbe(t, t.TempDir(), marker)
			if tc.onPATH {
				t.Setenv("PATH", filepath.Dir(probe)+string(os.PathListSeparator)+os.Getenv("PATH"))
			}
			appendOnReapConfig(t, root, fmt.Sprintf("command = %q", tc.command(probe)))
			appendBeforeRemoveConfig(t, root, fmt.Sprintf("command = %q", tc.command(probe)))

			var buf bytes.Buffer
			if removalpass.NewOnReapStep(root, &buf).Run(removalpass.RemovedSession{SessionID: reapDeadSessionID, ReapKey: reapDeadSessionID}) != removalpass.OnReapSucceeded {
				t.Fatalf("on_reap run failed: %s", buf.String())
			}
			if _, err := os.Stat(marker); err != nil {
				t.Errorf("the on_reap program did not run: %v", err)
			}
			if err := os.Remove(marker); err != nil {
				t.Fatal(err)
			}
			if allowed, reason := removalpass.NewRemovalGate(root, removalpass.RemoveStepReap, &buf).Check(filepath.Join(root, "gone"), nil); !allowed {
				t.Fatalf("before_remove kept the path: %s", reason)
			}
			if _, err := os.Stat(marker); err != nil {
				t.Errorf("the before_remove program did not run: %v", err)
			}
		})
	}
}
