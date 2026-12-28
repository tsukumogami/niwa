package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// Every command that asks [session.before_remove] prints what resolving its
// secrets ran into: that stored values may be stale, and which file couldn't be
// read. These tests cover niwa destroy, an unforced niwa reset and
// niwa reap --verdict-only. niwa cleanup has tests of its own for both lines,
// and an acting removal pass only for the unreadable file; niwa retire and
// niwa watch have none.

// askingCommand is a command that asks the gate: setup makes its workspace and
// returns the root, run runs it once, and asks is how often one run starts the
// workspace's command when it may.
type askingCommand struct {
	name  string
	setup func(t *testing.T) string
	run   func(t *testing.T, root string) (out, errOut string, err error)
	asks  int
	// removes says the command removes the instance once the gate allows it, and
	// forced that it does so over the gate's refusal too.
	removes, forced bool
}

func askingCommands() []askingCommand {
	destroyable := func(force bool) func(t *testing.T) string {
		return func(t *testing.T) string {
			root, _ := destroyScanInstance(t, nil)
			setDestroyFlags(t, force, false, "")
			return root
		}
	}
	// caught runs f, which runs cmd, and returns what cmd printed.
	caught := func(cmd *cobra.Command, f func() error) (string, string, error) {
		var out, errOut bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&errOut)
		err := f()
		return out.String(), errOut.String(), err
	}
	destroyAlpha := func(t *testing.T, _ string) (string, string, error) {
		return caught(destroyCmd, func() error { return runDestroy(destroyCmd, []string{"alpha"}) })
	}
	preview := func(args ...string) func(t *testing.T, root string) (string, string, error) {
		return func(t *testing.T, root string) (string, string, error) {
			// newPassFixture catches what the pass itself prints apart from the
			// command's own standard error.
			pass, ok := reapStderr.(*bytes.Buffer)
			if !ok {
				t.Fatal("the pass's standard error isn't the fixture's")
			}
			pass.Reset()
			out, errOut, err := runReapCommand(t, root, args...)
			return out, errOut + pass.String(), err
		}
	}
	twoInstances := func(t *testing.T) string {
		f := newPassFixture(t)
		t.Setenv("HOME", filepath.Dir(f.jobsDir))
		reapableInstance(t, f.root, "test-ws-second", "5ec0d000-0000-4000-8000-000000000002")
		return f.root
	}
	return []askingCommand{
		{name: "destroy an instance", setup: destroyable(false), run: destroyAlpha, asks: 1, removes: true},
		{name: "destroy --force", setup: destroyable(true), run: destroyAlpha, asks: 1, removes: true, forced: true},
		{name: "destroy the workspace", setup: destroyable(false), run: func(t *testing.T, root string) (string, string, error) {
			return caught(destroyCmd, func() error { return runDestroyWorkspace(destroyCmd, root, "testws") })
		}, asks: 1, removes: true},
		{name: "reset", setup: func(t *testing.T) string {
			root, _, _ := resetCheckInstance(t, nil)
			return root
		}, run: func(t *testing.T, _ string) (string, string, error) {
			cmd := &cobra.Command{}
			cmd.SetContext(context.Background())
			out, errOut, err := caught(cmd, func() error { return runReset(cmd, []string{"alpha"}) })
			if errors.Is(err, errResetSeam) {
				err = nil
			}
			return out, errOut, err
		}, asks: 1, removes: true},
		{name: "reap --verdict-only", setup: twoInstances, run: preview("--verdict-only"), asks: 2},
		{name: "reap --verdict-only --json", setup: twoInstances, run: preview("--verdict-only", "--json"), asks: 2},
	}
}

// assertCleanOutput fails when a warning or a secret is on standard output, or
// when a command that prints JSON printed anything beside it.
func (c askingCommand) assertCleanOutput(t *testing.T, out string) {
	t.Helper()
	if strings.Contains(out, "niwa: warning:") {
		t.Errorf("a warning is on standard output:\n%s", out)
	}
	if strings.HasSuffix(c.name, "--json") && !json.Valid([]byte(out)) {
		t.Errorf("standard output isn't one JSON document:\n%s", out)
	}
	assertNoStoredValue(t, out)
	assertNoTeamValue(t, out)
	assertUnquotedNowhere(t, []string{out})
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

// The vault takes longer than the limit, so the stored values are used because
// niwa stopped waiting, not because the vault said its sign-in expired.
func TestEveryAskingCommandSaysStoredSecretsMayBeStale(t *testing.T) {
	for _, c := range askingCommands() {
		t.Run(c.name, func(t *testing.T) {
			probeRegistry(t, "")
			root := c.setup(t)
			useFailingVaultOnFakeClock(t, failingVault{answers: time.Minute, err: loggedOut()}, time.Second)
			storeValues(t, 3*time.Hour, map[string]string{"store-access": storedAccessValue, "store-secret": storedSecretValue})
			body, log := lengthsGate(t)
			appendConfigText(t, root, failingVaultDecls)
			appendBeforeRemoveConfig(t, root, body)

			out, stderr, err := c.run(t, root)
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
			assertWarnedOnce(t, stderr, "timed out")
			assertNoStoredValue(t, stderr)
			c.assertCleanOutput(t, out)
			if !c.removes {
				assertSameVerdictsUnwarned(t, c, root, out)
			}
		})
	}
}

// verdictsByInstance is what a preview printed for each instance, by the
// instance's name. A pass takes its instances in a random order.
func verdictsByInstance(t *testing.T, out string) map[string]string {
	t.Helper()
	units := map[string]string{}
	if json.Valid([]byte(out)) {
		var doc struct {
			Units []json.RawMessage `json:"units"`
		}
		if err := json.Unmarshal([]byte(out), &doc); err != nil {
			t.Fatal(err)
		}
		for _, raw := range doc.Units {
			var unit struct {
				Instance string `json:"instance"`
			}
			if err := json.Unmarshal(raw, &unit); err != nil {
				t.Fatal(err)
			}
			units[filepath.Base(unit.Instance)] = string(raw)
		}
		return units
	}
	name := ""
	for line := range strings.Lines(out) {
		if !strings.HasPrefix(line, " ") {
			name, _, _ = strings.Cut(line, ":")
		}
		units[name] += line
	}
	return units
}

// assertSameVerdictsUnwarned runs the preview c again on the same workspace,
// with the same secrets but nothing to say about them, and fails unless each
// instance's verdict is what it was with the line, which changes none.
func assertSameVerdictsUnwarned(t *testing.T, c askingCommand, root, warned string) {
	t.Helper()
	resolve := removalpass.ResolveHookSecrets
	defer func() { removalpass.ResolveHookSecrets = resolve }()
	removalpass.ResolveHookSecrets = func(ctx context.Context, req workspace.HookSecretsRequest) *workspace.HookSecrets {
		h := resolve(ctx, req)
		h.Stale = nil
		return h
	}
	out, stderr, err := c.run(t, root)
	if err != nil {
		t.Fatalf("the run without the line failed: %v\n%s", err, stderr)
	}
	if strings.Contains(stderr, "stale") {
		t.Fatalf("the run meant to have no line has one:\n%s", stderr)
	}
	with, without := verdictsByInstance(t, warned), verdictsByInstance(t, out)
	for _, name := range []string{"test-ws-pass", "test-ws-second"} {
		if with[name] == "" {
			t.Errorf("no verdict for %s:\n%s", name, warned)
		}
	}
	if !maps.Equal(with, without) {
		t.Errorf("with the line the preview says\n%s\nand without it\n%s", warned, out)
	}
}

// A forced destroy goes on over the gate's refusal, as before, and names the
// file too. A forced reset asks no command, so it has nothing to warn of.
func TestEveryAskingCommandNamesThePersonalConfigThatDoesNotParse(t *testing.T) {
	for _, c := range askingCommands() {
		t.Run(c.name, func(t *testing.T) {
			probeRegistry(t, "")
			root := c.setup(t)
			useTwoVaults(t, "[global.env.secrets]\nSTORE_ACCESS_KEY = "+unquotedValue+"\n")
			body, log := lengthsGate(t)
			appendConfigText(t, root, teamVaultDecls)
			appendBeforeRemoveConfig(t, root, body)

			out, stderr, err := c.run(t, root)
			if c.forced {
				if err != nil {
					t.Fatalf("the forced command failed: %v\n%s", err, stderr)
				}
				if _, statErr := os.Stat(filepath.Join(root, "alpha")); !os.IsNotExist(statErr) {
					t.Errorf("the instance is still there: %v", statErr)
				}
			} else if c.removes {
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
			c.assertCleanOutput(t, out)
		})
	}
}
