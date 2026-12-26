package cli

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// setConfigAside moves root's .niwa to .niwa.prev and leaves a .niwa with only
// a state file in its place.
func setConfigAside(t *testing.T, root string) {
	t.Helper()
	configDir := filepath.Join(root, config.ConfigDir)
	if err := os.Rename(configDir, configDir+config.PrevSuffix); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(configDir, workspace.StateFile), "{}")
}

// assertStillAside checks that both folders hold what setConfigAside left.
func assertStillAside(t *testing.T, root string) {
	t.Helper()
	configDir := filepath.Join(root, config.ConfigDir)
	entries, err := os.ReadDir(configDir)
	if err != nil || len(entries) != 1 || entries[0].Name() != workspace.StateFile {
		t.Errorf("%s holds %v (%v), want only its state file", configDir, entries, err)
	}
	if _, err := os.Stat(filepath.Join(configDir+config.PrevSuffix, config.ConfigFile)); err != nil {
		t.Errorf("the configuration in %s%s: %v", configDir, config.PrevSuffix, err)
	}
}

// TestCommandsAtARootWithItsConfigInPrev: list, create, apply, go, destroy,
// reset and dissociate stop at such a root with one line that names both
// folders, change neither, and touch no instance.
func TestCommandsAtARootWithItsConfigInPrev(t *testing.T) {
	bare := func(run func(*cobra.Command, []string) error) func(*testing.T) error {
		return func(*testing.T) error {
			cmd := &cobra.Command{}
			cmd.SetOut(&strings.Builder{})
			cmd.SetErr(&strings.Builder{})
			return run(cmd, nil)
		}
	}
	for name, run := range map[string]func(*testing.T) error{
		"list":       bare(runList),
		"create":     bare(runCreate),
		"destroy":    bare(runDestroy),
		"reset":      bare(runReset),
		"dissociate": bare(runDissociate),
		"apply": func(*testing.T) error {
			_, err := workspace.ResolveApplyScope(mustGetwd(t), "")
			return err
		},
		"go": func(t *testing.T) error {
			_, _, err := runGoTest(t, nil, "", "")
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			root, instance := setupTestWorkspace(t)
			setupGlobalConfig(t, "")
			setConfigAside(t, root)
			chdir(t, root)

			err := run(t)
			if !errors.Is(err, config.ErrConfigAside) {
				t.Fatalf("%s = %v, want ErrConfigAside", name, err)
			}
			configDir := filepath.Join(root, config.ConfigDir)
			if msg := err.Error(); strings.Contains(msg, "\n") || !strings.Contains(msg, configDir+" has no") || !strings.Contains(msg, configDir+config.PrevSuffix) {
				t.Errorf("message = %q", msg)
			}
			assertStillAside(t, root)
			if _, err := os.Stat(filepath.Join(instance, workspace.StateDir, workspace.StateFile)); err != nil {
				t.Errorf("the instance's state: %v", err)
			}
		})
	}
}

func mustGetwd(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

// TestWatcherStaysQuietWithTheConfigInPrev: the running watcher keeps passing
// over a session of such a workspace. It prints nothing, changes neither
// folder, and records on each pass just as many lines as it does for the same
// session of a workspace whose .niwa is whole.
func TestWatcherStaysQuietWithTheConfigInPrev(t *testing.T) {
	const passes = 5
	run := func(t *testing.T, aside bool) (lines [passes]int) {
		f := newAnswerFixture(t, "")
		if aside {
			setConfigAside(t, f.root)
		}
		var log strings.Builder
		cfg := f.config()
		cfg.Log = &log
		f.w = observe.NewWatcher(cfg, "v")
		for i := range lines {
			f.pass(t)
			lines[i] = recordedLines(t, f.home)
		}
		if log.Len() != 0 {
			t.Errorf("the watcher printed %q", log.String())
		}
		if aside {
			assertStillAside(t, f.root)
		}
		return lines
	}

	var whole, aside [passes]int
	t.Run("whole", func(t *testing.T) { whole = run(t, false) })
	t.Run("aside", func(t *testing.T) { aside = run(t, true) })
	if aside != whole {
		t.Errorf("lines recorded after each pass = %v, want the %v of a whole workspace", aside, whole)
	}
}

// recordedLines counts the lines in the watcher's record under home.
func recordedLines(t *testing.T, home string) int {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(hostdir.ObserverRecordDir(home), "*.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, p := range files {
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		n += strings.Count(string(data), "\n")
	}
	return n
}
