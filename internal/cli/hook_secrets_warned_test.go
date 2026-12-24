package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Every command that asks [session.before_remove] prints what resolving its
// secrets ran into: that stored values may be stale, and which file couldn't be
// read. These are the ones that ask it for a whole instance or workspace;
// niwa cleanup and the removal pass have tests of their own.

// askingCommand is a command that asks the gate: setup makes its workspace and
// returns the root, run runs it and returns its error and standard error, and
// asks is how often one run starts the workspace's command when it may.
type askingCommand struct {
	name  string
	setup func(t *testing.T) string
	run   func(t *testing.T, root string) (error, string)
	asks  int
	// removes says the command removes the instance once the gate allows it.
	removes bool
}

func askingCommands() []askingCommand {
	preview := func(args ...string) func(t *testing.T, root string) (error, string) {
		return func(t *testing.T, root string) (error, string) {
			out, errOut, err := runReapCommand(t, root, args...)
			if strings.Contains(out, "niwa: warning:") {
				t.Errorf("a warning is on standard output:\n%s", out)
			}
			if len(args) == 2 && !json.Valid([]byte(out)) {
				t.Errorf("standard output isn't one JSON document:\n%s", out)
			}
			assertNoStoredValue(t, out)
			assertNoTeamValue(t, out)
			assertUnquotedNowhere(t, []string{out})
			return err, errOut + previewStderr(t)
		}
	}
	twoInstances := func(t *testing.T) string {
		f := newPassFixture(t)
		t.Setenv("HOME", filepath.Dir(f.jobsDir))
		reapableInstance(t, f.root, "test-ws-second", "5ec0d000-0000-4000-8000-000000000002")
		return f.root
	}
	return []askingCommand{
		{"destroy an instance", func(t *testing.T) string {
			root, _ := destroyScanInstance(t, nil)
			return root
		}, func(t *testing.T, _ string) (error, string) {
			stderr := quietDestroyCmd()
			return runDestroy(destroyCmd, []string{"alpha"}), stderr.String()
		}, 1, true},
		{"destroy the workspace", func(t *testing.T) string {
			root, _ := destroyScanInstance(t, nil)
			return root
		}, func(t *testing.T, root string) (error, string) {
			stderr := quietDestroyCmd()
			return runDestroyWorkspace(destroyCmd, root, "testws"), stderr.String()
		}, 1, true},
		{"reset", func(t *testing.T) string {
			root, _, _ := resetCheckInstance(t, nil)
			return root
		}, func(t *testing.T, _ string) (error, string) {
			err, stderr := runResetCheck(t)
			if errors.Is(err, errResetSeam) {
				err = nil
			}
			return err, stderr
		}, 1, true},
		{"reap --verdict-only", twoInstances, preview("--verdict-only"), 2, false},
		{"reap --verdict-only --json", twoInstances, preview("--verdict-only", "--json"), 2, false},
	}
}

// previewStderr is what the pass itself printed: newPassFixture catches it apart
// from the command's own standard error.
func previewStderr(t *testing.T) string {
	t.Helper()
	b, ok := reapStderr.(fmt.Stringer)
	if !ok {
		t.Fatal("the pass's standard error isn't the fixture's")
	}
	return b.String()
}

// assertWarnedOnce fails unless exactly one line of stderr says want.
func assertWarnedOnce(t *testing.T, stderr, want string) {
	t.Helper()
	n := 0
	for line := range strings.Lines(stderr) {
		if strings.HasPrefix(line, "niwa: warning: before_remove: ") && strings.Contains(line, want) {
			n++
		}
	}
	if n != 1 {
		t.Errorf("%d warning lines say %q, want 1:\n%s", n, want, stderr)
	}
}

func TestEveryAskingCommandSaysStoredSecretsMayBeStale(t *testing.T) {
	for _, c := range askingCommands() {
		t.Run(c.name, func(t *testing.T) {
			probeRegistry(t, "")
			root := c.setup(t)
			useFailingVault(t, failingVault{answers: time.Millisecond, err: loggedOut()}, 5*time.Second)
			storeValues(t, 3*time.Hour, map[string]string{"store-access": storedAccessValue, "store-secret": storedSecretValue})
			body, log := lengthsGate(t)
			appendConfigText(t, root, failingVaultDecls)
			appendBeforeRemoveConfig(t, root, body)

			err, stderr := c.run(t, root)
			if err != nil {
				t.Fatalf("the command failed: %v\n%s", err, stderr)
			}
			want := strings.Repeat(fmt.Sprintf("%d %d\n", len(storedAccessValue), len(storedSecretValue)), c.asks)
			if got := readCleanupLog(t, log); got != want {
				t.Errorf("the workspace's command saw secrets of lengths %q, want %q", got, want)
			}
			if _, statErr := os.Stat(filepath.Join(root, "alpha")); c.removes && !os.IsNotExist(statErr) {
				t.Errorf("the instance is still there: %v", statErr)
			}
			assertWarnedOnce(t, stderr, "stored values that may be stale")
			assertNoStoredValue(t, stderr)
		})
	}
}

// A forced destroy goes on over the gate's refusal, as before, and names the
// file too. A forced reset asks no command, so it has nothing to warn of.
func TestForcedDestroyNamesThePersonalConfigThatDoesNotParse(t *testing.T) {
	probeRegistry(t, "")
	root, _ := destroyScanInstance(t, nil)
	useTwoVaults(t, "[global.env.secrets]\nSTORE_ACCESS_KEY = "+unquotedValue+"\n")
	body, log := lengthsGate(t)
	appendConfigText(t, root, teamVaultDecls)
	appendBeforeRemoveConfig(t, root, body)
	prev := destroyForce
	t.Cleanup(func() { destroyForce = prev })
	destroyForce = true

	stderr := quietDestroyCmd()
	if err := runDestroy(destroyCmd, []string{"alpha"}); err != nil {
		t.Fatalf("the forced destroy failed: %v\n%s", err, stderr)
	}
	if _, err := os.Stat(filepath.Join(root, "alpha")); !os.IsNotExist(err) {
		t.Errorf("the instance is still there: %v", err)
	}
	assertCommandNotStarted(t, log)
	assertWarnedOnce(t, stderr.String(), "the personal config could not be parsed (line 2)")
	assertNoTeamValue(t, stderr.String())
	assertUnquotedNowhere(t, []string{stderr.String()})
}

func TestEveryAskingCommandNamesThePersonalConfigThatDoesNotParse(t *testing.T) {
	for _, c := range askingCommands() {
		t.Run(c.name, func(t *testing.T) {
			probeRegistry(t, "")
			root := c.setup(t)
			useTwoVaults(t, "[global.env.secrets]\nSTORE_ACCESS_KEY = "+unquotedValue+"\n")
			body, log := lengthsGate(t)
			appendConfigText(t, root, teamVaultDecls)
			appendBeforeRemoveConfig(t, root, body)

			err, stderr := c.run(t, root)
			if c.removes {
				if err == nil {
					t.Fatalf("it went on without the secrets:\n%s", stderr)
				}
				assertInstancesExist(t, root, "alpha")
				stderr += err.Error()
			} else if err != nil {
				t.Fatalf("the preview failed: %v\n%s", err, stderr)
			}
			assertCommandNotStarted(t, log)
			assertWarnedOnce(t, stderr, "the personal config could not be parsed (line 2)")
			assertNoTeamValue(t, stderr)
			assertUnquotedNowhere(t, []string{stderr})
		})
	}
}
