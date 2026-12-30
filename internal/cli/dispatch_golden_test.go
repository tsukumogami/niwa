package cli

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/launchreg"
	"github.com/tsukumogami/niwa/internal/lineage"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/promptcapture"
)

// The golden tests pin what `niwa dispatch` prints and how it exits without
// --json: standard output, standard error and the exit code of a detached, an
// attached and a foreground dispatch, and of every refusal the seams can
// reach. Each case's file under testdata/dispatch_flagless holds the three,
// with the scratch workspace root written as $ROOT. The instance token and the
// dispatch id come from a fixed byte source and the session ids from the fake
// capture, so nothing else varies. Run the tests with -update-dispatch-golden
// to rewrite the files from the command's output.
//
// dispatchRefusalPaths lists every refusal dispatch has, with its wording and
// either the golden case that records it or why none does.

var updateDispatchGolden = flag.Bool("update-dispatch-golden", false, "rewrite the dispatch golden files from the command's output")

// dispatchGoldenDir holds the flagless golden files.
var dispatchGoldenDir = goldenDir("dispatch_flagless")

// dispatchSourceFile is dispatch.go, resolved while the test binary still
// runs in the package directory.
var dispatchSourceFile = func() string {
	path, err := filepath.Abs("dispatch.go")
	if err != nil {
		panic(err)
	}
	return path
}()

// dispatchGoldenCase is one recorded run.
type dispatchGoldenCase struct {
	// name is the golden file's base name.
	name string
	// args is the command line after "niwa dispatch".
	args []string
	// outside runs the command from a directory outside any workspace.
	outside bool
	// setup changes the fakes or the environment before the run.
	setup func(t *testing.T, f *dispatchFakes)
}

// budgetReader hands out left bytes of 0xab, then fails with err.
type budgetReader struct {
	left int
	err  error
}

func (r *budgetReader) Read(p []byte) (int, error) {
	if r.left == 0 {
		return 0, r.err
	}
	n := min(len(p), r.left)
	for i := range n {
		p[i] = 0xab
	}
	r.left -= n
	return n, nil
}

// interactiveCapture makes the prompt capture reachable and has it return
// prompt and err.
func interactiveCapture(t *testing.T, prompt string, err error) {
	t.Helper()
	prevInteractive, prevCapture := dispatchInteractive, dispatchPromptCapture
	dispatchInteractive = func() bool { return true }
	dispatchPromptCapture = func() (string, error) { return prompt, err }
	t.Cleanup(func() { dispatchInteractive, dispatchPromptCapture = prevInteractive, prevCapture })
}

// failCapture makes the session-id capture fail with err.
func failCapture(t *testing.T, err error) {
	t.Helper()
	prev := dispatchCapture
	dispatchCapture = func(agentplan.SessionRecords, string, string, time.Duration, func() time.Time, time.Duration) (string, string, error) {
		return "", "", err
	}
	t.Cleanup(func() { dispatchCapture = prev })
}

func dispatchGoldenCases() []dispatchGoldenCase {
	boom := errors.New("boom")
	return []dispatchGoldenCase{
		{name: "detached_success", args: []string{"--detach", "do a thing"}},
		{name: "attached_success", args: []string{"do a thing"}},
		{name: "foreground_success", args: []string{"--harness", "codex", "do a thing"}},
		{name: "detached_codex_success", args: []string{"--harness", "codex", "--detach", "do a thing"}},
		{
			name:  "foreground_capture_failed",
			args:  []string{"--harness", "codex", "do a thing"},
			setup: func(t *testing.T, _ *dispatchFakes) { failCapture(t, boom) },
		},
		{name: "usage_extra_argument", args: []string{"do a thing", "and more"}},
		{name: "usage_unknown_flag", args: []string{"--bogus", "do a thing"}},
		{name: "usage_flag_missing_value", args: []string{"do a thing", "--name"}},
		{name: "empty_prompt", args: []string{"--detach", ""}},
		{name: "outside_workspace", args: []string{"do a thing"}, outside: true},
		{name: "unknown_harness", args: []string{"--harness", "gemini", "do a thing"}},
		{name: "authority_refused", args: []string{"--grant", "merge-pr", "do a thing"}},
		{
			name: "binary_missing",
			args: []string{"do a thing"},
			setup: func(t *testing.T, _ *dispatchFakes) {
				prev := lookAgentBinary
				lookAgentBinary = func(string) (string, error) { return "", errors.New("not found") }
				t.Cleanup(func() { lookAgentBinary = prev })
			},
		},
		{name: "no_prompt_no_terminal", args: []string{}},
		{
			name:  "capture_canceled",
			args:  []string{},
			setup: func(t *testing.T, _ *dispatchFakes) { interactiveCapture(t, "", promptcapture.ErrCanceled) },
		},
		{
			name:  "capture_end_of_input",
			args:  []string{},
			setup: func(t *testing.T, _ *dispatchFakes) { interactiveCapture(t, "", promptcapture.ErrEndOfInput) },
		},
		{
			name:  "capture_blank",
			args:  []string{},
			setup: func(t *testing.T, _ *dispatchFakes) { interactiveCapture(t, "  \n", nil) },
		},
		{
			name:  "capture_read_failed",
			args:  []string{},
			setup: func(t *testing.T, _ *dispatchFakes) { interactiveCapture(t, "", boom) },
		},
		{name: "bad_skill", args: []string{"--skill", "nocolon", "do a thing"}},
		{name: "unknown_purpose", args: []string{"--purpose", "deploy", "do a thing"}},
		{name: "empty_purpose", args: []string{"--purpose", "", "do a thing"}},
		{name: "unknown_dispatch_role", args: []string{"--dispatch-role", "coordinator", "do a thing"}},
		{name: "empty_dispatch_role", args: []string{"--dispatch-role", "", "do a thing"}},
		{name: "first_read_zero", args: []string{"--first-read", "0", "do a thing"}},
		{name: "first_read_without_brief", args: []string{"--first-read", "3", "do a thing"}},
		{
			name: "token_randomness_failed",
			args: []string{"do a thing"},
			setup: func(t *testing.T, _ *dispatchFakes) {
				stubDispatchRand(t, &budgetReader{err: errors.New("randomness unavailable")})
			},
		},
		{
			name: "dispatch_id_randomness_failed",
			args: []string{"do a thing"},
			setup: func(t *testing.T, _ *dispatchFakes) {
				stubDispatchRand(t, &budgetReader{left: 4, err: errors.New("randomness unavailable")})
			},
		},
		{
			name: "provision_failed",
			args: []string{"--detach", "do a thing"},
			setup: func(t *testing.T, _ *dispatchFakes) {
				prev := provisionInstanceFunc
				provisionInstanceFunc = func(context.Context, string, string, string, string, int) (provisionResult, error) {
					return provisionResult{}, boom
				}
				t.Cleanup(func() { provisionInstanceFunc = prev })
			},
		},
		{
			name: "authority_record_write_failed",
			args: []string{"--detach", "do a thing"},
			setup: func(t *testing.T, _ *dispatchFakes) {
				prev := launchreg.WriteAuthorityRecord
				launchreg.WriteAuthorityRecord = func(string, authority.Record) error { return boom }
				t.Cleanup(func() { launchreg.WriteAuthorityRecord = prev })
			},
		},
		{
			name: "lineage_entry_write_failed",
			args: []string{"--detach", "do a thing"},
			setup: func(t *testing.T, _ *dispatchFakes) {
				prev := launchreg.CreateLineageEntry
				launchreg.CreateLineageEntry = func(string, lineage.Entry) error { return boom }
				t.Cleanup(func() { launchreg.CreateLineageEntry = prev })
			},
		},
		{
			name: "launch_failed",
			args: []string{"--detach", "do a thing"},
			setup: func(t *testing.T, _ *dispatchFakes) {
				prev := dispatchLaunch
				dispatchLaunch = func(context.Context, launchRequest) error { return boom }
				t.Cleanup(func() { dispatchLaunch = prev })
			},
		},
		{
			name:  "detached_capture_failed",
			args:  []string{"--detach", "do a thing"},
			setup: func(t *testing.T, _ *dispatchFakes) { failCapture(t, boom) },
		},
	}
}

// dispatchRefusalPath is one way dispatch refuses: its wording as the code
// writes it, and the golden case that records it or why none can.
type dispatchRefusalPath struct {
	// where names the step that refuses.
	where string
	// wording is the message, as a format string where the code builds it
	// with one.
	wording string
	// golden is the golden case that records the refusal.
	golden string
	// why says why no golden case records it.
	why string
}

// dispatchRefusalPaths lists every refusal in the order dispatch can reach
// them. A refusal whose text comes from cobra or pflag is listed in their
// wording; one built from another package's error names that package.
var dispatchRefusalPaths = []dispatchRefusalPath{
	{where: "argument count", wording: "accepts at most %d arg(s), received %d", golden: "usage_extra_argument"},
	{where: "flag parse", wording: "unknown flag: %s", golden: "usage_unknown_flag"},
	{where: "flag parse", wording: "flag needs an argument: %s", golden: "usage_flag_missing_value"},
	{where: "flag parse", wording: "invalid argument %q for %q flag: %v", why: "pflag's wording around the value parser's own error"},
	{where: "dispatch purpose", wording: "niwa: error: --purpose %q is neither %s nor %s", golden: "unknown_purpose"},
	{where: "dispatch role", wording: "niwa: error: --dispatch-role %q is not one of %s, %s or %s", golden: "unknown_dispatch_role"},
	{where: "working directory", wording: "niwa: error: getting working directory: %w", why: "needs os.Getwd to fail, which no seam reaches"},
	{where: "working directory", wording: "niwa: error: classifying working directory: %w", why: "needs a filesystem fault inside the workspace lookup, which no seam reaches"},
	{where: "working directory", wording: "niwa: error: not inside a niwa workspace; run dispatch from within a workspace", golden: "outside_workspace"},
	{where: "machine config", wording: "niwa: error: loading %s: %w", why: "quotes the TOML parser's error about the machine's own config file"},
	{where: "machine config", wording: "niwa: error: %w (in %s)", why: "quotes the config package's check of the machine's dispatch_permission_mode"},
	{where: "machine authority", wording: "niwa: error: <the machine authority error> (in <the machine config>)", why: "quotes the config package's check of the machine's authority keys"},
	{where: "agent resolution", wording: "niwa: error: %w", golden: "unknown_harness"},
	{where: "launch declaration", wording: "niwa: error: %w", why: "every agent resolution accepts has a launch declaration, so the lookup can't fail"},
	{where: "launch declaration", wording: "niwa: error: niwa dispatch cannot launch a background worker for the %q agent. %s %s, or open a session yourself and run the task there", why: "every agent niwa knows declares the launch implemented; reaching it needs a substituted declaration"},
	{where: "dispatch profile", wording: "niwa: error: %w", why: "quotes the profile resolver's errors, which need a workspace that declares profiles"},
	{where: "interactive mark", wording: "niwa: error: %w", why: "quotes resolveDispatchMode's refusal of --interactive for an agent whose launch takes no settings document; TestDispatchInteractive_RefusedWithoutSettingsEnv pins its text and that nothing is provisioned"},
	{where: "authority", wording: "niwa: error: <each authority refusal line>", golden: "authority_refused"},
	{where: "agent binary", wording: "niwa: error: %s binary not found in PATH; install it before dispatching", golden: "binary_missing"},
	{where: "record store", wording: "niwa: error: can't dispatch a %s worker: %s", why: "quotes removal.StoreRootUnresolved's reason, which names the agent's home variable as the dispatcher's environment set it; TestDispatch_UnresolvedRecordStore_RefusesBeforeLaunch pins the text and that nothing is provisioned or launched"},
	{where: "GitHub API address", wording: "niwa: error: %w", why: "quotes the check of NIWA_GITHUB_API_URL; TestCommandsCheckTheGitHubAPIURL pins its text, its word and that nothing is provisioned"},
	{where: "workspace trust", wording: "niwa: error: Claude Code doesn't trust %s, ...", why: "names the workspace root by its full path; the tests in dispatch_trust_test.go pin its text, its word and that nothing is provisioned"},
	{where: "prompt capture", wording: "niwa: error: no prompt given and this is not an interactive terminal; pass the prompt as an argument: niwa dispatch \"<task>\"", golden: "no_prompt_no_terminal"},
	{where: "prompt capture", wording: "niwa: canceled", golden: "capture_canceled"},
	{where: "prompt capture", wording: "niwa: error: dispatch prompt must not be empty", golden: "capture_end_of_input"},
	{where: "prompt capture", wording: "niwa: error: dispatch prompt must not be empty", golden: "capture_blank"},
	{where: "prompt capture", wording: "niwa: error: reading prompt: %w", golden: "capture_read_failed"},
	{where: "requested skill", wording: "niwa: error: %w", golden: "bad_skill"},
	{where: "brief file", wording: "niwa: error: %w", why: "quotes the brief reader's error, which carries the operating system's text"},
	{where: "first read", wording: "niwa: error: --first-read 0: the count of lines must be 1 or more", golden: "first_read_zero"},
	{where: "first read", wording: "niwa: error: %w", golden: "first_read_without_brief"},
	{where: "launch environment", wording: "niwa: error: --environment needs a file, or \"-\" for standard input", why: "a usage refusal for an empty value, given as --environment= or --environment \"\"; TestDispatchJSONEmptyEnvironmentIsUsage pins its text, its word and that nothing is created"},
	{where: "launch environment", wording: "niwa: error: --environment: ...", why: "the --environment document's, its directories' and the agent's checks, built in dispatch_environment.go; the launch-environment unit tests and functional scenarios pin each one"},
	{where: "instance token", wording: "niwa: error: generating instance name: %w", golden: "token_randomness_failed"},
	{where: "dispatch id", wording: "niwa: error: generating the dispatch id: %w", golden: "dispatch_id_randomness_failed"},
	{where: "disk admission", wording: "niwa: refused: free disk is under this machine's launch floor; nothing was created ...", why: "admission's text, built from the free-space reading and the machine's floor; the admission gate tests pin it"},
	{where: "provisioning", wording: "niwa: error: dispatch %w %s", why: "needs a signal delivered while the instance is provisioned"},
	{where: "provisioning", wording: "niwa: error: no session was started and nothing in the folder was changed: %w. Run the command again: it takes another name", why: "names the folder already there by its full path; TestDispatch_RefusesAFolderAlreadyThere pins its text and that nothing is launched or changed"},
	{where: "provisioning", wording: "niwa: error: provisioning dispatch instance: %w", golden: "provision_failed"},
	{where: "pending marker", wording: "niwa: error: writing dispatch pending-marker: %w", why: "needs a write inside the instance to fail, which no seam reaches"},
	{where: "first read record", wording: "niwa: error: recording the brief's first read: %w", why: "needs a write inside the instance to fail, which no seam reaches"},
	{where: "authority recheck", wording: "niwa: error: re-reading <the workspace config> after provisioning: ...; the instance was removed", why: "needs the workspace config to change between the authority check and its recheck"},
	{where: "authority record", wording: "niwa: error: writing the dispatch's authority record: %w", golden: "authority_record_write_failed"},
	{where: "authority record copy", wording: "niwa: error: writing the copy of the dispatch's authority record: %w", why: "needs a write under the workspace's .niwa to fail, which no seam reaches"},
	{where: "pass-on right", wording: "niwa: error: recording the dispatch's pass-on right: %w", why: "needs a rewrite of a record just written to fail, which no seam reaches"},
	{where: "lineage entry", wording: "niwa: error: writing the dispatch's lineage entry: %w", golden: "lineage_entry_write_failed"},
	{where: "declared plugins", wording: "niwa: error: declared plugins: ...", why: "under [claude] leave_user_config, the launch plugin list's and its copies' checks, built in dispatch_environment.go after the instance exists; the rollback removes it, and the leave-user-config unit tests and functional scenarios pin each one"},
	{where: "first read guard", wording: "niwa: error: locating niwa for the first-read guard: %w", why: "needs os.Executable to fail"},
	{where: "launch settings", wording: "niwa: error: %w", why: "needs a dispatch profile whose settings collide with one dispatch adds"},
	{where: "launch settings", wording: "niwa: error: internal: a launch setting was added for the %q agent, which has no settings flag", why: "an internal check no shipped declaration reaches"},
	{where: "launch plugin directories", wording: "niwa: error: internal: plugin directories were given for the %q agent, which has no plugin directory flag", why: "an internal check: a launch environment for an agent with no plugin directory flag is refused earlier, as environment-unusable"},
	{where: "before launch", wording: "niwa: error: dispatch %w %s", why: "needs a signal delivered before the worker is launched"},
	{where: "capture window", wording: "niwa: error: recording the pending session capture: %w", why: "needs a write inside the instance to fail, which no seam reaches"},
	{where: "launch", wording: "niwa: error: launching dispatch worker: %w", golden: "launch_failed"},
	{where: "launch", wording: "<the refusal above>\n<what to trust>", why: "added when Claude Code refused the launch for trust, and names the workspace root; TestDispatch_LaunchRefusedForTrustNamesTheRoot pins it"},
	{where: "session id capture", wording: "niwa: error: capturing dispatch session id: %w", golden: "detached_capture_failed"},
	{where: "session mapping", wording: "niwa: error: writing dispatch session mapping: %w", why: "needs the mapping store to refuse a write after the instance exists, which no seam reaches"},
	{where: "rollback", wording: "<the refusal>, with \"the instance was removed\" read as \"the instance was kept\"", why: "the rollback keeps an instance only when a removal check holds it, which these fakes never do"},
}

// newDispatchTestCommand is a command that runs dispatch as niwa does:
// dispatchCmd's argument check, flag error func and run function, with a copy
// of each of dispatchCmd's own flags. A copy shares its value with the flag it
// came from, so it still sets the package variable, but its changed mark is
// its own, so one run's flags never read as given in the next.
func newDispatchTestCommand(t *testing.T) *cobra.Command {
	t.Helper()
	cmd := &cobra.Command{
		Use:           dispatchCmd.Use,
		Args:          dispatchCmd.Args,
		RunE:          dispatchCmd.RunE,
		SilenceErrors: true,
		SilenceUsage:  true,
	}
	dispatchCmd.Flags().VisitAll(func(f *pflag.Flag) {
		if f.Name == "help" || rootCmd.PersistentFlags().Lookup(f.Name) != nil {
			return
		}
		nf := *f
		nf.Changed = false
		cmd.Flags().AddFlag(&nf)
	})
	cmd.SetFlagErrorFunc(dispatchCmd.FlagErrorFunc())
	return cmd
}

// runDispatchCommandLine runs dispatch with args and returns what niwa would
// print and its exit code.
func runDispatchCommandLine(t *testing.T, args []string) (stdout, stderr string, code int, err error) {
	t.Helper()
	var outBuf, errBuf bytes.Buffer
	cmd := newDispatchTestCommand(t)
	// Never nil: cobra reads a nil list as "take os.Args".
	cmd.SetArgs(append([]string{}, args...))
	cmd.SetOut(&outBuf)
	cmd.SetErr(&errBuf)
	cmd.SetContext(context.Background())
	err = cmd.Execute()
	line, code := executeOutcome(err)
	return outBuf.String(), errBuf.String() + line, code, err
}

// newDispatchGoldenFixture sets up a workspace, the dispatch fakes, a fixed
// byte source and a capture that is never interactive, and returns the
// workspace root. The run happens from the root, or from a directory outside
// any workspace when outside is set.
func newDispatchGoldenFixture(t *testing.T, outside bool) (string, *dispatchFakes) {
	t.Helper()
	root := setupDispatchWorkspace(t)
	if outside {
		chdir(t, canonicalTempDir(t))
	} else {
		chdir(t, root)
	}
	setHostConfig(t, "")
	t.Setenv("NIWA_DISPATCH_HARNESS", "")
	t.Setenv("NIWA_AGENT", "")
	f := installDispatchFakes(t, root)
	// The fakes keep niwa's and Claude Code's configuration outside the home,
	// so a dispatch would say it started no session watcher. Record the
	// default folders, in a home no other test shares.
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := observe.WriteWatcherFolders(home, nil); err != nil {
		t.Fatal(err)
	}
	stubDispatchRand(t, constByteReader(0xab))

	prevSkip, prevParallel := dispatchSkipAdmission, dispatchParallel
	dispatchSkipAdmission, dispatchParallel = false, 0
	prevInteractive, prevCapture := dispatchInteractive, dispatchPromptCapture
	dispatchInteractive = func() bool { return false }
	dispatchPromptCapture = func() (string, error) {
		t.Error("the prompt capture ran without a terminal")
		return "", errors.New("no terminal")
	}
	t.Cleanup(func() {
		dispatchSkipAdmission, dispatchParallel = prevSkip, prevParallel
		dispatchInteractive, dispatchPromptCapture = prevInteractive, prevCapture
	})
	return root, f
}

// runDispatchGoldenCase sets up c's fixture, runs it and returns the fixture
// with the normalized golden text.
func runDispatchGoldenCase(t *testing.T, c dispatchGoldenCase, extra ...string) (string, *dispatchFakes, string, error) {
	t.Helper()
	root, f := newDispatchGoldenFixture(t, c.outside)
	if c.setup != nil {
		c.setup(t, f)
	}
	stdout, stderr, code, err := runDispatchCommandLine(t, append(append([]string{}, extra...), c.args...))
	got := strings.ReplaceAll(retaskGoldenText(code, stdout, stderr), root, "$ROOT")
	return root, f, got, err
}

// readDispatchGolden returns the recorded text of the named case.
func readDispatchGolden(t *testing.T, name string) string {
	t.Helper()
	want, err := os.ReadFile(filepath.Join(dispatchGoldenDir, name+".golden"))
	if err != nil {
		t.Fatal(err)
	}
	return string(want)
}

func TestDispatchFlaglessGolden(t *testing.T) {
	for _, c := range dispatchGoldenCases() {
		t.Run(c.name, func(t *testing.T) {
			_, _, got, _ := runDispatchGoldenCase(t, c)
			path := filepath.Join(dispatchGoldenDir, c.name+".golden")
			if *updateDispatchGolden {
				if err := os.MkdirAll(dispatchGoldenDir, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
					t.Fatal(err)
				}
				return
			}
			if want := readDispatchGolden(t, c.name); got != want {
				t.Errorf("dispatch %q printed:\n%s\nwant (%s):\n%s", c.name, got, path, want)
			}
		})
	}
}

// TestDispatchFlaglessHeadline pins the first line of a dispatch's report.
func TestDispatchFlaglessHeadline(t *testing.T) {
	for _, name := range []string{"detached_success", "attached_success", "foreground_success", "detached_codex_success"} {
		got := readDispatchGolden(t, name)
		if !strings.Contains(got, "-- stdout --\nDispatched session "+dispatchTestSessionID+"\n") {
			t.Errorf("%s doesn't open its report with the headline:\n%s", name, got)
		}
	}
}

func TestDispatchFlaglessGoldenFilesHaveCases(t *testing.T) {
	names := map[string]bool{}
	for _, c := range dispatchGoldenCases() {
		if names[c.name] {
			t.Errorf("two golden cases are named %s", c.name)
		}
		names[c.name] = true
	}
	entries, err := os.ReadDir(dispatchGoldenDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		name, ok := strings.CutSuffix(e.Name(), ".golden")
		if !ok || !names[name] {
			t.Errorf("%s holds %s, which no golden case writes", dispatchGoldenDir, e.Name())
		}
	}
}

// TestDispatchRefusalPathsAreListed checks the refusal list: each entry
// either names a golden case or says why there is none, and every
// "niwa: ..." error dispatch.go builds with fmt.Errorf has an entry with its
// wording, once for each place the code builds it.
func TestDispatchRefusalPathsAreListed(t *testing.T) {
	cases := map[string]bool{}
	for _, c := range dispatchGoldenCases() {
		cases[c.name] = true
	}
	listed := map[string]int{}
	for _, p := range dispatchRefusalPaths {
		listed[p.wording]++
		switch {
		case p.golden != "" && p.why != "":
			t.Errorf("%s (%q) names a golden case and a reason; keep one", p.where, p.wording)
		case p.golden == "" && strings.TrimSpace(p.why) == "":
			t.Errorf("%s (%q) names neither a golden case nor why there is none", p.where, p.wording)
		case p.golden != "" && !cases[p.golden]:
			t.Errorf("%s (%q) names golden case %s, which doesn't exist", p.where, p.wording, p.golden)
		}
	}

	src, err := os.ReadFile(dispatchSourceFile)
	if err != nil {
		t.Fatal(err)
	}
	built := map[string]int{}
	for _, m := range regexp.MustCompile(`fmt\.Errorf\(("(?:[^"\\]|\\.)*")`).FindAllStringSubmatch(string(src), -1) {
		wording, err := strconv.Unquote(m[1])
		if err != nil {
			t.Fatalf("reading %s: %v", m[1], err)
		}
		if strings.HasPrefix(wording, "niwa:") {
			built[wording]++
		}
	}
	if len(built) == 0 {
		t.Fatalf("found no niwa errors in %s", dispatchSourceFile)
	}
	for wording, n := range built {
		if listed[wording] < n {
			t.Errorf("dispatch.go builds %q in %d places and the refusal list has it %d times", wording, n, listed[wording])
		}
	}
}
