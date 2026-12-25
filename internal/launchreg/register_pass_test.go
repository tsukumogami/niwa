package launchreg_test

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/launchreg"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/workspace"
)

const passDispatch = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// preparedInstance is an instance a program just had prepared, in a workspace
// a removal pass can read.
func preparedInstance(t *testing.T) (root, instance string) {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	t.Setenv("HOME", filepath.Join(base, "home"))
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	must(t, os.MkdirAll(filepath.Join(base, "home", ".claude", "jobs"), 0o700))
	root = filepath.Join(base, "root")
	instance = filepath.Join(root, "ws+-aaaaaaaa")
	must(t, os.MkdirAll(filepath.Join(root, ".niwa"), 0o755))
	must(t, os.WriteFile(filepath.Join(root, ".niwa", "workspace.toml"), []byte("[workspace]\nname = \"ws\"\n"), 0o644))
	must(t, workspace.MarkProvisioning(instance, time.Now()))
	must(t, workspace.RestoreLifecycle(instance, workspace.LifecycleReady))
	must(t, launchreg.WritePrepared(instance, passDispatch, time.Now()))
	return root, instance
}

func registerIn(root, instance string) error {
	_, err := launchreg.Register(launchreg.Held{
		Root: root, Instance: instance,
		SessionID: "11111111-1111-4111-8111-111111111111", DispatchID: passDispatch, CallerKey: strings.Repeat("ab", 32),
		Program: "a.program", CopyID: "copy 1", PreparedAt: time.Now(),
		Launch:    workspace.LaunchRecord{Agent: "claude", Settings: "{}", DispatchMode: "auto"},
		ClaudeDir: filepath.Join(os.Getenv("HOME"), ".claude"),
	})
	return err
}

// A process that dies while it writes the hold leaves the temporary file, and
// no hold. The file is niwa's own, so a pass past the wait takes the instance.
func TestRegister_KilledWritingTheHold(t *testing.T) {
	if instance := os.Getenv("LAUNCHREG_DIE_WRITING"); instance != "" {
		workspace.BeforeStoreRename = func(path string) {
			if path == filepath.Join(instance, removal.DispatchRetainMarker) {
				os.Exit(9)
			}
		}
		t.Fatalf("still here: %v", registerIn(filepath.Dir(instance), instance))
	}
	root, instance := preparedInstance(t)
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestRegister_KilledWritingTheHold$")
	cmd.Env = append(os.Environ(), "LAUNCHREG_DIE_WRITING="+instance)
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 9 {
		t.Fatalf("the process didn't die at the write: %v\n%s", err, out)
	}
	left, err := filepath.Glob(filepath.Join(instance, removal.DispatchRetainMarker+".*"))
	must(t, err)
	if held, _ := removal.DispatchRetained(instance); held || len(left) != 1 {
		t.Fatalf("held is %v, and the write left %q", held, left)
	}
	if passPastTheWait(t, root, instance) {
		t.Error("the leftover file kept the instance")
	}
}

// passPastTheWait runs a removal pass as one just past the wait would, and
// says whether the instance is still there.
func passPastTheWait(t *testing.T, root, instance string) bool {
	t.Helper()
	var out bytes.Buffer
	_, err := removalpass.Run(t.Context(), root, removalpass.PassActAll, removalpass.PassScope{
		JobsDir: filepath.Join(os.Getenv("HOME"), ".claude", "jobs"),
		Now:     time.Now().Add(removalpass.DispatchBackstopTTL + time.Minute),
		Out:     &out, Grace: &sessionlist.GraceWarning{Out: &out},
	})
	must(t, err)
	t.Logf("the pass said:\n%s", out.String())
	_, err = os.Lstat(instance)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	return err == nil
}

// A registration that stops between two writes and is still running has the
// instance's lock, so a pass past the wait leaves the instance after every
// write, the first included, and the registration goes on to its end.
func TestRegister_PausedKeepsItsInstanceThroughAPass(t *testing.T) {
	for i, s := range launchreg.StepNames() {
		t.Run(s, func(t *testing.T) {
			root, instance := preparedInstance(t)
			passed := false
			defer launchreg.SetAfterStep(func(at string) {
				if at != s {
					return
				}
				passed = true
				if held, _ := removal.DispatchRetained(instance); held != (i >= 1) {
					t.Errorf("held is %v after write %d", held, i+1)
				}
				if !passPastTheWait(t, root, instance) {
					t.Error("the pass took the instance")
				}
			})()
			must(t, registerIn(root, instance))
			if !passed {
				t.Fatal("no pass ran")
			}
			if h, err := launchreg.ReadHolder(root, "11111111-1111-4111-8111-111111111111"); err != nil || !h.Finished() {
				t.Errorf("the registration didn't finish: %+v, %v", h, err)
			}
		})
	}
}

// A registration whose process died has no lock. After the first write the
// instance isn't held yet, so a pass past the wait takes it; from the second
// on the hold keeps it.
func TestRegister_KilledAndThenAPass(t *testing.T) {
	if s := os.Getenv("LAUNCHREG_PASS_DIE_AFTER"); s != "" {
		launchreg.SetAfterStep(func(at string) {
			if at == s {
				os.Exit(9)
			}
		})
		t.Fatalf("still here: %v", registerIn(os.Getenv("LAUNCHREG_ROOT"), os.Getenv("LAUNCHREG_INSTANCE")))
	}
	for i, s := range launchreg.StepNames() {
		t.Run(s, func(t *testing.T) {
			root, instance := preparedInstance(t)
			cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestRegister_KilledAndThenAPass$")
			cmd.Env = append(os.Environ(), "LAUNCHREG_PASS_DIE_AFTER="+s, "LAUNCHREG_ROOT="+root, "LAUNCHREG_INSTANCE="+instance)
			out, err := cmd.CombinedOutput()
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != 9 {
				t.Fatalf("the process didn't die at the step: %v\n%s", err, out)
			}
			if there := passPastTheWait(t, root, instance); there != (i >= 1) {
				t.Errorf("killed after write %d, the instance is there after the pass: %v", i+1, there)
			}
		})
	}
}
