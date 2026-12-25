package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/claudeconfig"
	"github.com/tsukumogami/niwa/internal/cli/sessionattach"
	"github.com/tsukumogami/niwa/internal/onboard"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The golden tests pin what `niwa retask` prints and how it exits without
// --json: standard output, standard error and the exit code of a delivered
// retask and of every refusal. Each case's file under
// testdata/retask_flagless holds the three, with the scratch workspace root
// written as $ROOT and the scratch home as $HOME. Run the tests with
// -update-retask-golden to rewrite the files from the command's output.
//
// The files were recorded after retask's state classification moved onto
// observeWorker, so they pin that code's output; the move was checked
// against the earlier classifier by reading, not by these files.

var updateRetaskGolden = flag.Bool("update-retask-golden", false, "rewrite the retask golden files from the command's output")

// retaskGoldenDir holds the flagless golden files.
var retaskGoldenDir = goldenDir("retask_flagless")

// goldenDir returns the absolute path of testdata/<name>, resolved when the
// test binary starts in the package directory. Other tests in this package
// change the working directory and don't always restore it, so a relative
// path would be read from wherever the last of them left the process.
func goldenDir(name string) string {
	dir, err := filepath.Abs(filepath.Join("testdata", name))
	if err != nil {
		panic(err)
	}
	return dir
}

// retaskGoldenCase is one recorded run.
type retaskGoldenCase struct {
	// name is the golden file's base name.
	name string
	// word is the state word the refusal carries, empty for a delivered
	// retask and for a refusal that carries none.
	word string
	// args is the command line after "retask"; nil means the target (the
	// instance name unless target says otherwise) and the prompt
	// (retaskTestPrompt unless prompt says otherwise).
	args   []string
	target string
	prompt string
	mod    func(*testing.T, *retaskFixture, *retaskSetup)
	before func(*testing.T, *retaskFixture)
	// outside runs the command from a folder outside any workspace.
	outside bool
}

// commandLine is the case's arguments after "retask".
func (c retaskGoldenCase) commandLine() []string {
	if c.args != nil {
		return c.args
	}
	target, prompt := c.target, c.prompt
	if target == "" {
		target = resumeTestInstance
	}
	if prompt == "" {
		prompt = retaskTestPrompt
	}
	return []string{target, prompt}
}

// delivered reports whether the case is a delivered retask rather than a
// refusal: "delivered" or a name starting "delivered-".
func (c retaskGoldenCase) delivered() bool {
	return c.name == "delivered" || strings.HasPrefix(c.name, "delivered-")
}

// retaskGoldenCases is every recorded run: the delivered retasks, one refusal
// per state word, the prompt refusals, a refusal from the shared resolver and
// an argument-count error.
func retaskGoldenCases() []retaskGoldenCase {
	return []retaskGoldenCase{
		{name: "delivered"},
		{
			// A worker niwa stop left, stopped at a clean end of turn, is
			// woken in place (niwa#602). This case replaced the
			// state-unknown refusal the same worker used to get.
			name: "delivered-stopped",
			mod:  func(_ *testing.T, rf *retaskFixture, s *retaskSetup) { stoppedWorker(rf, s) },
		},
		{
			// A stopped worker that had asked a question in prose: the
			// follow-up is its answer, and the output says one was open
			// without quoting it.
			name: "delivered-open-ask",
			mod:  func(_ *testing.T, rf *retaskFixture, s *retaskSetup) { stoppedWorker(rf, s) },
			before: func(t *testing.T, rf *retaskFixture) {
				rf.setJobFields(t, withNeedsAsk)
			},
		},
		{name: "unknown-target", word: retaskUnknownTarget, target: "rs+other-89abcdef"},
		{
			name: "ambiguous-target", word: retaskAmbiguousTarget, target: resumeTestName,
			before: func(t *testing.T, rf *retaskFixture) {
				other := rf.rec
				other.DispatchID = "9b1c2d3e-4f50-4a6b-8c7d-8e9fa0b1c2d3"
				other.SessionID = retaskTestOtherSID
				other.InstanceName = "rs+work-89abcdef"
				rf.writeRecord(t, other)
			},
		},
		{
			name: "invalid-record", word: retaskInvalidRecord,
			mod: func(_ *testing.T, _ *retaskFixture, s *retaskSetup) { s.Record.SessionName = "-x" },
		},
		{
			name: "instance-gone", word: retaskInstanceGone,
			before: func(t *testing.T, rf *retaskFixture) {
				if err := os.RemoveAll(rf.instancePath()); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "instance-occupied", word: retaskInstanceOccupied,
			before: func(t *testing.T, rf *retaskFixture) {
				if err := os.RemoveAll(rf.instancePath()); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(rf.instancePath(), []byte("x"), 0o644); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "transcript-gone", word: retaskTranscriptGone,
			before: func(t *testing.T, rf *retaskFixture) {
				if err := os.Remove(sessionattach.TranscriptPath(rf.home, rf.instancePath(), resumeTestSessionID)); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			// The transcript is a worktree's that isn't there.
			name: "transcript-dir-gone", word: retaskTranscriptDirGone,
			before: func(t *testing.T, rf *retaskFixture) {
				wt := filepath.Join(rf.instancePath(), ".niwa", "worktrees", "niwa-abcd1234")
				moveTranscript(t, rf.home, rf.instancePath(), wt, resumeTestSessionID, withCwd(t, tAssistantEnd("claude-opus-5-5"), wt))
			},
		},
		{
			// The transcript is a worktree's that has none of the hooks the
			// workspace declares.
			name: "hooks-missing", word: retaskHooksMissing,
			before: func(t *testing.T, rf *retaskFixture) {
				declareStartDirGate(t, rf.root)
				wt := addGitWorktree(t, rf.instancePath(), filepath.Join(rf.instancePath(), ".niwa", "worktrees", "app-abcd1234"))
				moveTranscript(t, rf.home, rf.instancePath(), wt, resumeTestSessionID, withCwd(t, tAssistantEnd("claude-opus-5-5"), wt))
			},
		},
		{
			// The transcript is a worktree's whose repository Claude Code
			// doesn't trust.
			name: "dir-not-trusted", word: retaskDirNotTrusted,
			before: func(t *testing.T, rf *retaskFixture) {
				wt := addGitWorktree(t, rf.instancePath(), filepath.Join(rf.instancePath(), ".niwa", "worktrees", "app-abcd1234"))
				untrust(t, rf.root)
				moveTranscript(t, rf.home, rf.instancePath(), wt, resumeTestSessionID, withCwd(t, tAssistantEnd("claude-opus-5-5"), wt))
			},
		},
		{
			name: "job-entry-gone", word: retaskJobEntryGone,
			mod: func(_ *testing.T, _ *retaskFixture, s *retaskSetup) { s.Session = nil },
		},
		{
			// A live worker Claude Code lists under a status retask doesn't
			// act on. (A stopped worker whose job state reads stopped
			// used to be this case; it is woken now, delivered-stopped.)
			name: "state-unknown", word: retaskStateUnknown,
			mod: func(_ *testing.T, _ *retaskFixture, s *retaskSetup) {
				s.Session.Status = "compacting"
			},
		},
		{
			name: "held-for-person", word: retaskHeldForPerson,
			mod: func(t *testing.T, rf *retaskFixture, _ *retaskSetup) {
				writeHoldRecord(t, rf.root, resumeTestSessionID, "need the API key", holdTestSetAt)
			},
		},
		{
			name: "hold-unreadable", word: retaskHoldUnreadable,
			mod: func(t *testing.T, rf *retaskFixture, _ *retaskSetup) {
				if err := os.MkdirAll(workspace.HoldDir(rf.root), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(workspace.HoldDir(rf.root), resumeTestSessionID+".json"), []byte("{"), 0o600); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "busy", word: retaskBusy,
			mod: func(_ *testing.T, _ *retaskFixture, s *retaskSetup) {
				s.Session.Status, s.Session.State, s.Session.Tempo = "busy", "working", "active"
			},
		},
		{
			name: "policy-tightened", word: retaskPolicyTightened,
			mod: func(t *testing.T, rf *retaskFixture, s *retaskSetup) {
				s.Record.PermissionMode = "bypassPermissions"
				rf.setHostMode(t, "plan")
			},
		},
		{
			name: "options-drift", word: retaskOptionsDrift,
			mod: func(_ *testing.T, _ *retaskFixture, s *retaskSetup) {
				s.Session.Respawn = recordRespawn(s.Record)
				s.Session.Respawn[slices.Index(s.Session.Respawn, "--permission-mode")+1] = "plan"
			},
		},
		{
			name: "stray-session", word: retaskStraySession,
			before: func(t *testing.T, rf *retaskFixture) {
				addStray(t, rf, filepath.Join(rf.instancePath(), "tools", "app"))
			},
		},
		{
			name: "open-elsewhere", word: retaskOpenElsewhere,
			mod: func(_ *testing.T, rf *retaskFixture, s *retaskSetup) { stoppedWorker(rf, s) },
			before: func(t *testing.T, rf *retaskFixture) {
				openElsewhere(t, resumeTestSessionID, rf.instancePath(), true)
			},
		},
		{
			name: "concurrency", word: retaskConcurrency,
			before: func(t *testing.T, rf *retaskFixture) {
				holdRealInstanceLock(t, rf.home, rf.instancePath(), "test-holder")
			},
		},
		{
			name: "agent-unsupported", word: retaskAgentUnsupported,
			mod: func(_ *testing.T, _ *retaskFixture, s *retaskSetup) { s.Record.Agent = string(agent.AgentCodex) },
		},
		{
			name: "build-forks", word: retaskBuildForks,
			before: func(t *testing.T, rf *retaskFixture) { setKnob(t, rf, "VERSION", "2.1.313") },
		},
		{
			name: "stop-failed", word: retaskStopFailed,
			before: func(t *testing.T, rf *retaskFixture) { setKnob(t, rf, "STOP_FAIL", "1") },
		},
		{
			name: "settle-timeout", word: retaskSettleTimeout,
			before: func(t *testing.T, rf *retaskFixture) {
				setKnob(t, rf, "SETTLE_LISTINGS", "100000")
				shortenRetaskBounds(t, 60*time.Millisecond, 5*time.Second)
			},
		},
		{
			name: "copy-started", word: retaskCopyStarted,
			before: func(t *testing.T, rf *retaskFixture) { setKnob(t, rf, "ALWAYS_COPY", "1") },
		},
		{
			name: "copy-left", word: retaskCopyLeft,
			before: func(t *testing.T, rf *retaskFixture) {
				setKnob(t, rf, "ALWAYS_COPY", "1")
				setKnob(t, rf, "RM_FAIL", "1")
			},
		},
		{
			name: "copy-kept", word: retaskCopyKept,
			before: func(t *testing.T, rf *retaskFixture) {
				setKnob(t, rf, "ALWAYS_COPY", "1")
				place, _ := untrackedCopyWork().prepare(t, rf.root, filepath.Join(testJobsRoot(), stubCopyShort))
				beforeStopOf(t, stubCopyShort, place)
			},
		},
		{
			name: "wake-unconfirmed", word: retaskWakeUnconfirmed,
			before: func(t *testing.T, rf *retaskFixture) { setKnob(t, rf, "WAKE", "vanish") },
		},
		{
			name: "woke-with-drift", word: retaskWokeWithDrift,
			before: func(t *testing.T, rf *retaskFixture) {
				after := recordRespawn(rf.rec)
				after[slices.Index(after, "--permission-mode")+1] = "plan"
				data, err := json.Marshal(after)
				if err != nil {
					t.Fatal(err)
				}
				setKnob(t, rf, "WAKE_RESPAWN", string(data))
			},
		},
		{name: "prompt-empty", prompt: "   "},
		{name: "prompt-too-long", prompt: strings.Repeat("a", maxArgStringBytes+1)},
		{name: "prompt-nul", prompt: "a\x00b"},
		{name: "not-in-workspace", outside: true},
		{name: "argument-count", args: []string{resumeTestInstance}},
	}
}

// retaskGoldenSkips names each state word no golden case reaches, with the
// reason the seams can't reach it. It is empty: every word has a case.
var retaskGoldenSkips = map[string]string{}

// newRetaskTestCommand is a command that runs retask as niwa does, cobra's
// argument check and retask's flag error func included, with retaskCmd's own
// flags and nothing merged in
// from the root command. Running retaskCmd through the root command would
// add the root's persistent flags and help to its flag set.
func newRetaskTestCommand(t *testing.T) *cobra.Command {
	t.Helper()
	cmd := &cobra.Command{
		Use:           retaskCmd.Use,
		Args:          retaskCmd.Args,
		RunE:          retaskCmd.RunE,
		SilenceErrors: true,
		SilenceUsage:  true,
	}
	retaskCmd.Flags().VisitAll(func(f *pflag.Flag) {
		if f.Name == "help" || rootCmd.PersistentFlags().Lookup(f.Name) != nil {
			return
		}
		if f.Value.Type() != "bool" {
			t.Fatalf("retask flag --%s is a %s; the test command copies booleans only", f.Name, f.Value.Type())
		}
		cmd.Flags().Bool(f.Name, false, f.Usage)
	})
	cmd.SetFlagErrorFunc(retaskCmd.FlagErrorFunc())
	return cmd
}

// runRetaskCommandLine runs retask with args and returns what niwa would
// print and its exit code: the command's standard output, its standard error
// followed by the line cli.Execute prints for an error, and the code
// cli.Execute exits with. err is the error the command returned.
func runRetaskCommandLine(t *testing.T, args []string) (stdout, stderr string, code int, err error) {
	t.Helper()
	var outBuf, errBuf bytes.Buffer
	cmd := newRetaskTestCommand(t)
	cmd.SetArgs(args)
	cmd.SetOut(&outBuf)
	cmd.SetErr(&errBuf)
	cmd.SetContext(context.Background())
	err = cmd.Execute()
	line, code := executeOutcome(err)
	return outBuf.String(), errBuf.String() + line, code, err
}

// executeOutcome is what cli.Execute prints on standard error for err and the
// code it exits with, through the same typed errors in the same order.
func executeOutcome(err error) (string, int) {
	if err == nil {
		return "", 0
	}
	var ece *sessionattach.ExitCodeError
	if errors.As(err, &ece) {
		if ece.Msg != "" {
			return ece.Msg + "\n", ece.Code
		}
		return "", ece.Code
	}
	var ice *workspace.InitConflictError
	if errors.As(err, &ice) && ice.ExitCode > 0 {
		return err.Error() + "\n", ice.ExitCode
	}
	var oce *onboard.ExitCodeError
	if errors.As(err, &oce) {
		if oce.Msg != "" {
			return oce.Msg + "\n", oce.Code
		}
		return "", oce.Code
	}
	var xe *exitCodeError
	if errors.As(err, &xe) {
		return err.Error() + "\n", xe.code
	}
	return errorText(err), 1
}

// runRetaskGoldenCase sets up c's fixture, runs it and returns the fixture
// with the normalized golden text.
func runRetaskGoldenCase(t *testing.T, c retaskGoldenCase, extra ...string) (*retaskFixture, string) {
	t.Helper()
	rf := newRetaskFixture(t, func(rf *retaskFixture, s *retaskSetup) {
		if c.mod != nil {
			c.mod(t, rf, s)
		}
	})
	if c.before != nil {
		c.before(t, rf)
	}
	if c.outside {
		chdir(t, canonicalTempDir(t))
	}
	stdout, stderr, code, _ := runRetaskCommandLine(t, append(slices.Clone(extra), c.commandLine()...))
	return rf, rf.normalizeGolden(retaskGoldenText(code, stdout, stderr))
}

// retaskGoldenText is the golden file's text for one run.
func retaskGoldenText(code int, stdout, stderr string) string {
	return fmt.Sprintf("exit: %d\n-- stdout --\n%s-- stderr --\n%s", code, stdout, stderr)
}

// normalizeGolden writes the scratch workspace root as $ROOT, or as
// $ENCODED_ROOT in a project folder's name, and the scratch home as $HOME.
func (rf *retaskFixture) normalizeGolden(s string) string {
	s = strings.ReplaceAll(s, claudeconfig.EncodeProjectDir(rf.root), "$ENCODED_ROOT")
	s = strings.ReplaceAll(s, rf.root, "$ROOT")
	s = strings.ReplaceAll(s, rf.home, "$HOME")
	// A hold's age grows with the clock.
	return holdAgeText.ReplaceAllString(s, "(<age> ago)")
}

func TestRetaskFlaglessGolden(t *testing.T) {
	for _, c := range retaskGoldenCases() {
		t.Run(c.name, func(t *testing.T) {
			_, got := runRetaskGoldenCase(t, c)
			path := filepath.Join(retaskGoldenDir, c.name+".golden")
			if *updateRetaskGolden {
				if err := os.MkdirAll(retaskGoldenDir, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
					t.Fatal(err)
				}
				return
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if got != string(want) {
				t.Errorf("retask %q printed:\n%s\nwant (%s):\n%s", c.name, got, path, want)
			}
		})
	}
}

func TestRetaskFlaglessGoldenCoversEveryWord(t *testing.T) {
	covered := map[string]bool{}
	for _, c := range retaskGoldenCases() {
		if c.word != "" {
			covered[c.word] = true
		}
	}
	for _, w := range retaskStateWords {
		reason, skipped := retaskGoldenSkips[w]
		switch {
		case covered[w] && skipped:
			t.Errorf("state word %s has a golden case and a skip entry (%s); drop the skip", w, reason)
		case !covered[w] && !skipped:
			t.Errorf("state word %s has neither a golden case nor a skip entry naming why the seams can't reach it", w)
		case skipped && strings.TrimSpace(reason) == "":
			t.Errorf("state word %s is skipped without a reason", w)
		}
	}
	for w := range retaskGoldenSkips {
		if !slices.Contains(retaskStateWords, w) {
			t.Errorf("skip entry %s isn't a retask state word", w)
		}
	}
}

func TestRetaskFlaglessGoldenFilesHaveCases(t *testing.T) {
	names := map[string]bool{}
	for _, c := range retaskGoldenCases() {
		if names[c.name] {
			t.Errorf("two golden cases are named %s", c.name)
		}
		names[c.name] = true
	}
	entries, err := os.ReadDir(retaskGoldenDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		name, ok := strings.CutSuffix(e.Name(), ".golden")
		if !ok || !names[name] {
			t.Errorf("%s holds %s, which no golden case writes", retaskGoldenDir, e.Name())
		}
	}
}
