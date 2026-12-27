package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/claudeconfig"
	"github.com/tsukumogami/niwa/internal/cli/sessionattach"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The golden tests pin what `niwa resume` prints and how it exits without
// --json: standard output, standard error and the exit code of a resume into
// a present instance, of one that restores a destroyed instance, and of every
// refusal. Each case's file under testdata/resume_flagless holds the three,
// with the scratch workspace root written as $ROOT, the scratch home as $HOME
// and the commit the workspace's one repository is cloned at as $COMMIT. Run
// the tests with -update-resume-golden to rewrite the files from the
// command's output.
//
// The cases run the command the way niwa does, cobra's argument check
// included, and read what niwa prints for an error through executeOutcome,
// the retask golden test's copy of cli.Execute's error path.

var updateResumeGolden = flag.Bool("update-resume-golden", false, "rewrite the resume golden files from the command's output")

// resumeGoldenDir holds the flagless golden files (see goldenDir).
var resumeGoldenDir = goldenDir("resume_flagless")

// resumeRefusalWords are the state words a resume refusal can carry. Resume
// leaves them out of its text, but a refusal still holds one.
var resumeRefusalWords = []string{
	retaskUnknownTarget,
	retaskAmbiguousTarget,
	retaskInvalidRecord,
	retaskInstanceOccupied,
	retaskTranscriptGone,
	retaskTranscriptDirGone,
	retaskHooksMissing,
	retaskDirNotTrusted,
	retaskStateUnknown,
	retaskPolicyTightened,
	retaskAgentUnsupported,
	retaskCopyKept,
	retaskStraySession,
}

// resumeGoldenCase is one recorded run. Every case starts from the fixture's
// launch record and the session's transcript, with the instance destroyed
// unless present says otherwise.
type resumeGoldenCase struct {
	// name is the golden file's base name.
	name string
	// word is the state word the refusal holds, empty for a resume that
	// succeeds and for a refusal that holds none.
	word string
	// cmdline marks a command-line error: a wrong argument count or a
	// prompt resume refuses.
	cmdline bool
	// args is the command line after "resume"; nil means the instance name
	// alone.
	args    []string
	present bool
	mod     func(*workspace.LaunchRecord)
	before  func(*testing.T, *resumeFixture)
	// after checks what the run left behind.
	after func(*testing.T, *resumeFixture)
	// outside runs the command from a folder outside any workspace.
	outside bool
}

// commandLine is the case's arguments after "resume".
func (c resumeGoldenCase) commandLine() []string {
	if c.args != nil {
		return c.args
	}
	return []string{resumeTestInstance}
}

// resumeGoldenCases is every recorded run. Every refusal but one is reached
// with nothing restored, so it prints no restore lines: the checks come first,
// a failed restore leaves nothing behind, and the mapping-write and launch
// failures run against a present instance. restored-launch-failed restores
// the instance before its launch fails, so it prints the restore lines and
// resume rolls the restored instance back.
func resumeGoldenCases() []resumeGoldenCase {
	return []resumeGoldenCase{
		{name: "present-instance", present: true},
		{
			name: "restored",
			after: func(t *testing.T, f *resumeFixture) {
				if _, err := os.Stat(filepath.Join(f.instancePath(), "tools", "app")); err != nil {
					t.Errorf("the restored instance isn't at %s: %v", f.instancePath(), err)
				}
			},
		},
		{name: "unknown-target", word: retaskUnknownTarget, args: []string{"rs+other-89abcdef"}},
		{
			name: "ambiguous-target", word: retaskAmbiguousTarget, args: []string{resumeTestName},
			before: func(t *testing.T, f *resumeFixture) {
				other := f.record()
				other.DispatchID = "9b1c2d3e-4f50-4a6b-8c7d-8e9fa0b1c2d3"
				other.SessionID = retaskTestOtherSID
				other.InstanceName = "rs+work-89abcdef"
				f.writeRecord(t, other)
			},
		},
		{name: "prompt-empty", cmdline: true, args: []string{resumeTestInstance, "   "}},
		{name: "prompt-too-long", cmdline: true, args: []string{resumeTestInstance, strings.Repeat("a", maxArgStringBytes+1)}},
		{name: "prompt-nul", cmdline: true, args: []string{resumeTestInstance, "a\x00b"}},
		{name: "argument-count-none", cmdline: true, args: []string{}},
		{name: "argument-count-many", cmdline: true, args: []string{resumeTestInstance, "one", "two"}},
		{name: "not-in-workspace", outside: true},
		{
			name: "invalid-record", word: retaskInvalidRecord,
			mod: func(r *workspace.LaunchRecord) { r.SessionName = "-x" },
		},
		{
			// The record names a dispatch profile the configuration no
			// longer declares.
			name: "profile-drift", word: retaskInvalidRecord,
			mod: func(r *workspace.LaunchRecord) { r.DispatchProfile = "lean" },
		},
		{
			// The machine's dispatch permission mode is one resume can't
			// order against the recorded mode.
			name: "policy-tightened", word: retaskPolicyTightened,
			before: func(t *testing.T, f *resumeFixture) { f.setHostMode(t, "dontAsk") },
		},
		{
			name: "agent-unsupported", word: retaskAgentUnsupported,
			mod: func(r *workspace.LaunchRecord) { r.Agent = "nosuch" },
		},
		{
			// An agent niwa knows that declares no way to resume a session.
			name: "agent-not-resumable", word: retaskAgentUnsupported,
			mod: func(r *workspace.LaunchRecord) { r.Agent = string(agent.AgentCodex) },
		},
		{
			name: "concurrency",
			before: func(t *testing.T, f *resumeFixture) {
				holdRealInstanceLock(t, f.home, f.instancePath(), "test-holder")
			},
		},
		{
			name: "instance-occupied", word: retaskInstanceOccupied,
			before: func(t *testing.T, f *resumeFixture) {
				if err := os.WriteFile(f.instancePath(), []byte("x"), 0o644); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "transcript-gone", word: retaskTranscriptGone,
			before: func(t *testing.T, f *resumeFixture) {
				if err := os.Remove(sessionattach.TranscriptPath(f.home, f.instancePath(), resumeTestSessionID)); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			// The transcript is a worktree's that isn't there.
			name: "transcript-dir-gone", word: retaskTranscriptDirGone,
			before: func(t *testing.T, f *resumeFixture) {
				wt := filepath.Join(f.instancePath(), ".niwa", "worktrees", "niwa-abcd1234")
				moveTranscript(t, f.home, f.instancePath(), wt, resumeTestSessionID, withCwd(t, tAssistantEnd("claude-opus-5-5"), wt))
			},
		},
		{
			// The transcript is a worktree's that has none of the hooks the
			// workspace declares.
			name: "hooks-missing", word: retaskHooksMissing, present: true,
			before: func(t *testing.T, f *resumeFixture) {
				declareStartDirGate(t, f.root)
				wt := addGitWorktree(t, f.instancePath(), filepath.Join(f.instancePath(), ".niwa", "worktrees", "app-abcd1234"))
				moveTranscript(t, f.home, f.instancePath(), wt, resumeTestSessionID, withCwd(t, tAssistantEnd("claude-opus-5-5"), wt))
			},
		},
		{
			// The transcript is a worktree's whose repository Claude Code
			// doesn't trust.
			name: "dir-not-trusted", word: retaskDirNotTrusted, present: true,
			before: func(t *testing.T, f *resumeFixture) {
				wt := addGitWorktree(t, f.instancePath(), filepath.Join(f.instancePath(), ".niwa", "worktrees", "app-abcd1234"))
				untrust(t, f.root)
				moveTranscript(t, f.home, f.instancePath(), wt, resumeTestSessionID, withCwd(t, tAssistantEnd("claude-opus-5-5"), wt))
			},
		},
		{
			// The home directory can't be resolved once the record is read,
			// so the transcript can't be checked.
			name: "state-unknown", word: retaskStateUnknown,
			before: func(t *testing.T, _ *resumeFixture) {
				prev := enginebase.HomeDir
				enginebase.HomeDir = func() string { return "" }
				t.Cleanup(func() { enginebase.HomeDir = prev })
			},
		},
		{
			name: "running-session", present: true,
			before: func(t *testing.T, f *resumeFixture) { f.listJob(t, "done", 4242) },
		},
		{
			// The same, with its instance gone, which niwa retask refuses.
			name: "running-session-instance-gone",
			before: func(_ *testing.T, f *resumeFixture) {
				f.sessions = []removalpass.ClaudeSessionRow{{ID: retaskTestShort, SessionID: resumeTestSessionID, PID: 4242}}
			},
		},
		{
			// A stopped session whose job entry Claude Code still lists, in
			// an instance that is there.
			name: "job-entry-listed", present: true,
			before: func(t *testing.T, f *resumeFixture) { f.listJob(t, "stopped", 0) },
		},
		{
			// The same, with a job state niwa retask refuses too.
			name: "job-entry-listed-not-retasked", present: true,
			before: func(t *testing.T, f *resumeFixture) { f.listJob(t, "starting", 0) },
		},
		{
			name: "listing-failed",
			before: func(_ *testing.T, f *resumeFixture) {
				f.listErr = errors.New("listing broke")
			},
		},
		{
			name: "agent-binary-missing",
			before: func(t *testing.T, _ *resumeFixture) {
				prev := lookAgentBinary
				lookAgentBinary = func(string) (string, error) { return "", errors.New("not found") }
				t.Cleanup(func() { lookAgentBinary = prev })
			},
		},
		{
			// The provisioner fails and leaves nothing behind; resume
			// refuses without printing a restore line.
			name: "restore-failed",
			before: func(t *testing.T, _ *resumeFixture) {
				prev := provisionInstanceNamedFunc
				provisionInstanceNamedFunc = func(context.Context, string, string) (provisionResult, error) {
					return provisionResult{}, errors.New("clone failed")
				}
				t.Cleanup(func() { provisionInstanceNamedFunc = prev })
			},
			after: func(t *testing.T, f *resumeFixture) {
				if _, err := os.Lstat(f.instancePath()); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("a failed restore left something at %s (%v)", f.instancePath(), err)
				}
				if _, err := workspace.ReadSessionMapping(f.root, resumeTestSessionID); err == nil {
					t.Error("a failed restore wrote a session mapping")
				}
			},
		},
		{
			// A directory where the session's record is first written, so
			// the store can be read and the mapping write fails.
			name: "mapping-write-failed", present: true,
			before: func(t *testing.T, f *resumeFixture) {
				if err := os.MkdirAll(filepath.Join(f.root, workspace.StateDir, "sessions", resumeTestSessionID+".json.tmp"), 0o755); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			// A session runs in the instance under an id no record has.
			name: "stray-session", word: retaskStraySession, present: true,
			before: func(t *testing.T, f *resumeFixture) {
				f.sessions = []removalpass.ClaudeSessionRow{{ID: "99999999", SessionID: rekeyThirdSession, Cwd: f.instancePath(), PID: 4242}}
			},
		},
		{
			// A regular file where the session mapping store's directory
			// goes, so niwa can't tell which id the session runs under.
			name: "session-records-unreadable", word: retaskStateUnknown, present: true,
			before: func(t *testing.T, f *resumeFixture) {
				if err := os.WriteFile(filepath.Join(f.root, workspace.StateDir, "sessions"), []byte("x"), 0o644); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			// Claude Code ran the session under a new id its state can't
			// move to, and the job holds work found nowhere else.
			name: "copy-kept", word: retaskCopyKept, present: true,
			before: func(t *testing.T, f *resumeFixture) {
				_, jobDir := makeUnfinishable(t, f)
				place, _ := untrackedCopyWork().prepare(t, f.root, jobDir)
				beforeStopOf(t, lifecycleNewID[:8], place)
			},
		},
		{
			name: "launch-failed", present: true,
			before: func(t *testing.T, _ *resumeFixture) {
				prev := resumeLaunchFunc
				resumeLaunchFunc = func(context.Context, string, []string, string, []string) error {
					return errors.New("exit status 7")
				}
				t.Cleanup(func() { resumeLaunchFunc = prev })
			},
			after: func(t *testing.T, f *resumeFixture) {
				if _, err := workspace.ReadSessionMapping(f.root, resumeTestSessionID); err == nil {
					t.Error("a failed launch left its session mapping")
				}
			},
		},
		{
			// The instance is destroyed, resume restores it, and the launch
			// fails: the restored instance is rolled back and no mapping is
			// left, since none was there before.
			name: "restored-launch-failed",
			before: func(t *testing.T, _ *resumeFixture) {
				prev := resumeLaunchFunc
				resumeLaunchFunc = func(context.Context, string, []string, string, []string) error {
					return errors.New("exit status 7")
				}
				t.Cleanup(func() { resumeLaunchFunc = prev })
			},
			after: func(t *testing.T, f *resumeFixture) {
				if _, err := os.Lstat(f.instancePath()); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("the restored instance wasn't rolled back: %s is still there (%v)", f.instancePath(), err)
				}
				if _, err := workspace.ReadSessionMapping(f.root, resumeTestSessionID); err == nil {
					t.Error("a failed launch after a restore left its session mapping")
				}
			},
		},
	}
}

// listJob lists the recorded session, idle in process pid or, with 0, with no
// process, and writes the session mapping and the job entry, in state, that
// retask reads for it.
func (f *resumeFixture) listJob(t *testing.T, state string, pid int) {
	t.Helper()
	row := removalpass.ClaudeSessionRow{ID: retaskTestShort, SessionID: resumeTestSessionID, Cwd: f.instancePath()}
	if pid > 0 {
		row.PID, row.Status = pid, "idle"
	}
	f.sessions = []removalpass.ClaudeSessionRow{row}
	rec := f.record()
	if err := workspace.WriteSessionMapping(f.root, workspace.SessionMapping{
		SessionID:    resumeTestSessionID,
		InstanceName: resumeTestInstance,
		InstancePath: f.instancePath(),
		Agent:        rec.Agent,
		Ephemeral:    true,
		Origin:       workspace.MappingOriginDispatch,
		SessionName:  rec.SessionName,
		DispatchID:   rec.DispatchID,
		Handle:       retaskTestShort,
		Created:      time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
	}); err != nil {
		t.Fatal(err)
	}
	doc, err := json.Marshal(map[string]any{
		"sessionId": resumeTestSessionID, "cwd": f.instancePath(),
		"state": state, "tempo": "idle", "respawnFlags": recordRespawn(rec),
	})
	if err != nil {
		t.Fatal(err)
	}
	job := filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), "jobs", retaskTestShort)
	if err := os.MkdirAll(job, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(job, "state.json"), doc, 0o600); err != nil {
		t.Fatal(err)
	}
	prev := retaskClaudeVersionFunc
	retaskClaudeVersionFunc = func(context.Context, string) (string, error) { return "2.1.400 (Claude Code)", nil }
	t.Cleanup(func() { retaskClaudeVersionFunc = prev })
}

// installResumeGoldenSeams makes a run's output the same on every machine: the
// launch succeeds without starting anything, the capture reports the recorded
// session under its short id, and a restore leaves out the key report and the
// notices, which depend on the machine's vault and store.
func installResumeGoldenSeams(t *testing.T) {
	t.Helper()
	prevProvision, prevLaunch, prevCapture := provisionInstanceNamedFunc, resumeLaunchFunc, dispatchCapture
	provisionInstanceNamedFunc = func(ctx context.Context, root, name string) (provisionResult, error) {
		res, err := prevProvision(ctx, root, name)
		res.Keys, res.Notices = nil, nil
		return res, err
	}
	resumeLaunchFunc = func(context.Context, string, []string, string, []string) error { return nil }
	dispatchCapture = func(agentplan.SessionRecords, string, string, time.Duration, func() time.Time, time.Duration) (string, string, error) {
		return resumeTestSessionID, retaskTestShort, nil
	}
	t.Cleanup(func() {
		provisionInstanceNamedFunc, resumeLaunchFunc, dispatchCapture = prevProvision, prevLaunch, prevCapture
	})
}

// newResumeTestCommand is a command that runs resume as niwa does, cobra's
// argument check and resume's flag error func included, with resumeCmd's own
// flags and nothing merged in
// from the root command.
func newResumeTestCommand(t *testing.T) *cobra.Command {
	t.Helper()
	cmd := &cobra.Command{
		Use:           resumeCmd.Use,
		Args:          resumeCmd.Args,
		RunE:          resumeCmd.RunE,
		SilenceErrors: true,
		SilenceUsage:  true,
	}
	resumeCmd.Flags().VisitAll(func(f *pflag.Flag) {
		if f.Name == "help" || rootCmd.PersistentFlags().Lookup(f.Name) != nil {
			return
		}
		if f.Value.Type() != "bool" {
			t.Fatalf("resume flag --%s is a %s; the test command copies booleans only", f.Name, f.Value.Type())
		}
		cmd.Flags().Bool(f.Name, false, f.Usage)
	})
	cmd.SetFlagErrorFunc(resumeCmd.FlagErrorFunc())
	return cmd
}

// runResumeCommandLine runs resume with args and returns what niwa would
// print and its exit code, as runRetaskCommandLine does for retask.
func runResumeCommandLine(t *testing.T, args []string) (stdout, stderr string, code int, err error) {
	t.Helper()
	var outBuf, errBuf bytes.Buffer
	cmd := newResumeTestCommand(t)
	cmd.SetArgs(args)
	cmd.SetOut(&outBuf)
	cmd.SetErr(&errBuf)
	cmd.SetContext(context.Background())
	err = cmd.Execute()
	line, code := executeOutcome(err)
	return outBuf.String(), errBuf.String() + line, code, err
}

// runResumeCase sets up c's fixture and runs it with extra ahead of its
// command line, then runs its after check.
func runResumeCase(t *testing.T, c resumeGoldenCase, extra ...string) (f *resumeFixture, stdout, stderr string, code int, err error) {
	t.Helper()
	f = newResumeFixture(t, "")
	rec := f.record()
	if c.mod != nil {
		c.mod(&rec)
	}
	f.writeRecord(t, rec)
	f.writeTranscript(t, resumeTestSessionID)
	// The fixture's folders aren't its home's defaults. With a choice recorded
	// a resume hands its session to the watcher without a line about them.
	if err := observe.WriteWatcherFolders(f.home, nil); err != nil {
		t.Fatal(err)
	}
	if c.present {
		f.presentInstance(t)
	}
	installResumeGoldenSeams(t)
	if c.before != nil {
		c.before(t, f)
	}
	if c.outside {
		chdir(t, canonicalTempDir(t))
	}
	// Never nil, even with no arguments: cobra reads a nil list as "take
	// os.Args", which here are the test binary's flags.
	args := append(append([]string{}, extra...), c.commandLine()...)
	stdout, stderr, code, err = runResumeCommandLine(t, args)
	if c.after != nil {
		c.after(t, f)
	}
	return f, stdout, stderr, code, err
}

// runResumeGoldenCase runs c and returns the fixture with the normalized
// golden text.
func runResumeGoldenCase(t *testing.T, c resumeGoldenCase) (*resumeFixture, string) {
	t.Helper()
	f, stdout, stderr, code, _ := runResumeCase(t, c)
	return f, f.normalizeResumeGolden(retaskGoldenText(code, stdout, stderr))
}

// normalizeResumeGolden writes the scratch workspace root as $ROOT, or as
// $ENCODED_ROOT in a project folder's name, the scratch home as $HOME and the
// repository's commit as $COMMIT.
func (f *resumeFixture) normalizeResumeGolden(s string) string {
	s = strings.ReplaceAll(s, claudeconfig.EncodeProjectDir(f.root), "$ENCODED_ROOT")
	s = strings.ReplaceAll(s, f.root, "$ROOT")
	s = strings.ReplaceAll(s, f.home, "$HOME")
	if f.bareHead != "" {
		s = strings.ReplaceAll(s, f.bareHead, "$COMMIT")
	}
	return s
}

func TestResumeFlaglessGolden(t *testing.T) {
	for _, c := range resumeGoldenCases() {
		t.Run(c.name, func(t *testing.T) {
			_, got := runResumeGoldenCase(t, c)
			path := filepath.Join(resumeGoldenDir, c.name+".golden")
			if *updateResumeGolden {
				if err := os.MkdirAll(resumeGoldenDir, 0o755); err != nil {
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
				t.Errorf("resume %q printed:\n%s\nwant (%s):\n%s", c.name, got, path, want)
			}
		})
	}
}

func TestResumeFlaglessGoldenCoversEveryWord(t *testing.T) {
	covered := map[string]bool{}
	for _, c := range resumeGoldenCases() {
		if c.word == "" {
			continue
		}
		if !slices.Contains(resumeRefusalWords, c.word) {
			t.Errorf("case %s holds %s, which isn't a word resume refuses with", c.name, c.word)
		}
		covered[c.word] = true
	}
	for _, w := range resumeRefusalWords {
		if !covered[w] {
			t.Errorf("state word %s has no golden case", w)
		}
		if !slices.Contains(retaskStateWords, w) {
			t.Errorf("%s isn't one of the shared state words", w)
		}
	}
}

func TestResumeFlaglessGoldenFilesHaveCases(t *testing.T) {
	names := map[string]bool{}
	for _, c := range resumeGoldenCases() {
		if names[c.name] {
			t.Errorf("two golden cases are named %s", c.name)
		}
		names[c.name] = true
		if _, err := os.Stat(filepath.Join(resumeGoldenDir, c.name+".golden")); err != nil {
			t.Errorf("golden case %s has no file: %v", c.name, err)
		}
	}
	entries, err := os.ReadDir(resumeGoldenDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		name, ok := strings.CutSuffix(e.Name(), ".golden")
		if !ok || !names[name] {
			t.Errorf("%s holds %s, which no golden case writes", resumeGoldenDir, e.Name())
		}
	}
}
