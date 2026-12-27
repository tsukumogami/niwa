package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The --json tests run the flagless golden cases with --json ahead of their
// command line and hold the result against the flagless golden files: a
// refusal's standard error and exit code must be the file's, and a resume's
// standard error must be the restore lines the file prints on standard output.

// resumeGoldenFile is the flagless golden text of the case named name.
func resumeGoldenFile(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(resumeGoldenDir, name+".golden"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// resumeGoldenCaseNamed is the flagless golden case named name.
func resumeGoldenCaseNamed(t *testing.T, name string) resumeGoldenCase {
	t.Helper()
	for _, c := range resumeGoldenCases() {
		if c.name == name {
			return c
		}
	}
	t.Fatalf("no golden case is named %s", name)
	return resumeGoldenCase{}
}

// decodeResumeJSONDoc checks stdout is one niwa.resume/v1 document on one
// line, schema first, holding no member the document doesn't declare.
func decodeResumeJSONDoc(t *testing.T, stdout string) resumeDoc {
	t.Helper()
	if !strings.HasSuffix(stdout, "\n") || strings.Count(stdout, "\n") != 1 {
		t.Fatalf("want one line ending in a newline, got %q", stdout)
	}
	if !strings.HasPrefix(stdout, `{"schema":"`+clidoc.KindResume+`"`) {
		t.Fatalf("the document doesn't start with its schema: %q", stdout)
	}
	dec := json.NewDecoder(strings.NewReader(stdout))
	dec.DisallowUnknownFields()
	var doc resumeDoc
	if err := dec.Decode(&doc); err != nil {
		t.Fatalf("decode %q: %v", stdout, err)
	}
	if dec.More() {
		t.Fatalf("more than one JSON value on standard output: %q", stdout)
	}
	return doc
}

func TestResumeJSONFlagIsRegistered(t *testing.T) {
	f := resumeCmd.Flags().Lookup(resumeJSONFlag)
	if f == nil {
		t.Fatal("resume has no --json flag")
	}
	if f.Value.Type() != "bool" || f.DefValue != "false" {
		t.Errorf("--json is a %s defaulting to %s, want a bool defaulting to false", f.Value.Type(), f.DefValue)
	}
}

func TestResumeJSONSuccessBothWays(t *testing.T) {
	for _, name := range []string{"present-instance", "restored"} {
		t.Run(name, func(t *testing.T) {
			c := resumeGoldenCaseNamed(t, name)
			golden := resumeGoldenFile(t, name)
			f, stdout, stderr, code, err := runResumeCase(t, c, "--json")
			if err != nil || code != 0 {
				t.Fatalf("resume --json exited %d (%v); stderr %q", code, err, stderr)
			}
			doc := decodeResumeJSONDoc(t, stdout)

			restored := name == "restored"
			if doc.Restored != restored {
				t.Errorf("restored = %v, want %v", doc.Restored, restored)
			}
			want := clidoc.Session{
				DispatchID:    resumeTestDispatchID,
				SessionID:     resumeTestSessionID,
				ShortID:       retaskTestShort,
				SessionName:   resumeTestName,
				InstanceName:  resumeTestInstance,
				InstancePath:  f.instancePath(),
				WorkspaceRoot: f.root,
				Agent:         f.record().Agent,
			}
			if doc.Session != want {
				t.Errorf("session = %+v, want %+v", doc.Session, want)
			}
			if doc.ResumedFrom != "" {
				t.Errorf("resumed_from = %q, want it left out when the session id didn't change", doc.ResumedFrom)
			}
			if line := "  permission mode: " + displayMode(doc.PermissionMode) + "\n"; !strings.Contains(golden, line) {
				t.Errorf("permission_mode %q isn't the mode the flagless run prints:\n%s", doc.PermissionMode, golden)
			}

			// Standard error holds what the flagless run prints about a
			// restored instance on standard output, and nothing else.
			flaglessOut, ok := strings.CutPrefix(golden, "exit: 0\n-- stdout --\n")
			if !ok {
				t.Fatalf("golden file %s isn't a resume that succeeds:\n%s", name, golden)
			}
			restoreLines, _, ok := strings.Cut(flaglessOut, "Resumed session ")
			if !ok {
				t.Fatalf("golden file %s holds no Resumed session line:\n%s", name, golden)
			}
			if restored != (restoreLines != "") {
				t.Fatalf("golden file %s: restored %v, restore lines %q", name, restored, restoreLines)
			}
			if got := f.normalizeResumeGolden(stderr); got != restoreLines {
				t.Errorf("standard error under --json:\n%q\nwant the flagless restore lines:\n%q", got, restoreLines)
			}
		})
	}
}

// A resume that starts no watcher on account of its folders says so on standard
// error under --json too, and its document stays the only thing on standard
// output.
func TestResumeJSONKeepsTheFoldersLineOffStandardOutput(t *testing.T) {
	// The fixture's folders aren't its home's defaults and none are recorded.
	f := newLifecycleResumeFixture(t)
	captureAs(t, lifecycleNewID)
	stdout, stderr, code, err := runResumeCommandLine(t, []string{"--json", resumeTestInstance})
	if err != nil || code != 0 {
		t.Fatalf("resume --json exited %d (%v); stderr %q", code, err, stderr)
	}
	if doc := decodeResumeJSONDoc(t, stdout); doc.Session.SessionID != lifecycleNewID {
		t.Errorf("session id = %q, want %q", doc.Session.SessionID, lifecycleNewID)
	}
	if lines := watcherLines(stdout); len(lines) != 0 {
		t.Errorf("standard output names the watcher: %q", lines)
	}
	if lines := watcherLines(stderr); len(lines) != 1 || !strings.HasPrefix(lines[0], watcherNotStartedFoldersLine) {
		t.Errorf("stderr = %q, want one line about the folders", stderr)
	}
	if n := observerSpawnsFor(f.home); n != 0 {
		t.Errorf("the watcher was started %d times", n)
	}
}

func TestResumeJSONReportsANewSessionID(t *testing.T) {
	const newID = "33333333-3333-4333-8333-333333333333"
	const newShort = "33333333"
	c := resumeGoldenCaseNamed(t, "present-instance")
	c.before = func(*testing.T, *resumeFixture) {
		// installResumeGoldenSeams has already registered the restore of the
		// real capture.
		dispatchCapture = func(agentplan.SessionRecords, string, string, time.Duration, func() time.Time, time.Duration) (string, string, error) {
			return newID, newShort, nil
		}
	}
	f, stdout, stderr, code, err := runResumeCase(t, c, "--json")
	if err != nil || code != 0 {
		t.Fatalf("resume --json exited %d (%v); stderr %q", code, err, stderr)
	}
	doc := decodeResumeJSONDoc(t, stdout)
	if doc.Session.SessionID != newID || doc.Session.ShortID != newShort {
		t.Errorf("session id %q, short id %q; want the captured %q, %q", doc.Session.SessionID, doc.Session.ShortID, newID, newShort)
	}
	if doc.Session.DispatchID != resumeTestDispatchID {
		t.Errorf("dispatch_id = %q, want the unchanged %q", doc.Session.DispatchID, resumeTestDispatchID)
	}
	if doc.ResumedFrom != resumeTestSessionID {
		t.Errorf("resumed_from = %q, want the recorded %q", doc.ResumedFrom, resumeTestSessionID)
	}
	rec, err := workspace.ReadLaunchRecordChecked(f.root, resumeTestDispatchID)
	if err != nil {
		t.Fatal(err)
	}
	if rec.SessionID != newID {
		t.Errorf("the launch record names session %q, want the captured %q", rec.SessionID, newID)
	}
}

// A capture that fails leaves short_id out of the document: the session
// record's handle from before the relaunch is stale, and niwa never reports a
// field it doesn't know. The session id is the recorded one, and the flagless
// run's standard output is the golden file's.
func TestResumeJSONLeavesAStaleShortIDOut(t *testing.T) {
	const staleShort = "11111111"
	failingCase := func() resumeGoldenCase {
		c := resumeGoldenCaseNamed(t, "present-instance")
		c.before = func(t *testing.T, f *resumeFixture) {
			if err := workspace.WriteSessionMapping(f.root, workspace.SessionMapping{
				SessionID:    resumeTestSessionID,
				InstanceName: resumeTestInstance,
				InstancePath: f.instancePath(),
				Agent:        f.record().Agent,
				Origin:       workspace.MappingOriginDispatch,
				DispatchID:   resumeTestDispatchID,
				Handle:       staleShort,
			}); err != nil {
				t.Fatal(err)
			}
			// installResumeGoldenSeams has already registered the restore
			// of the real capture.
			dispatchCapture = func(agentplan.SessionRecords, string, string, time.Duration, func() time.Time, time.Duration) (string, string, error) {
				return "", "", fmt.Errorf("no job record appeared")
			}
		}
		return c
	}

	_, stdout, stderr, code, err := runResumeCase(t, failingCase(), "--json")
	if err != nil || code != 0 {
		t.Fatalf("resume --json exited %d (%v); stderr %q", code, err, stderr)
	}
	if !strings.Contains(stderr, "could not confirm the resumed session's id") {
		t.Errorf("standard error %q carries no capture warning", stderr)
	}
	doc := decodeResumeJSONDoc(t, stdout)
	if doc.Session.ShortID != "" || strings.Contains(stdout, `"short_id"`) {
		t.Errorf("the document reports short_id %q after a failed capture; want it left out", doc.Session.ShortID)
	}
	if doc.Session.SessionID != resumeTestSessionID || doc.ResumedFrom != "" {
		t.Errorf("session id %q, resumed_from %q; want the recorded %q and no resumed_from", doc.Session.SessionID, doc.ResumedFrom, resumeTestSessionID)
	}

	f, stdout, stderr, code, err := runResumeCase(t, failingCase())
	if err != nil || code != 0 {
		t.Fatalf("resume exited %d (%v); stderr %q", code, err, stderr)
	}
	_, rest, ok := strings.Cut(resumeGoldenFile(t, "present-instance"), "-- stdout --\n")
	if !ok {
		t.Fatal("the present-instance golden file has no stdout section")
	}
	wantOut, _, _ := strings.Cut(rest, "-- stderr --\n")
	if got := f.normalizeResumeGolden(stdout); got != wantOut {
		t.Errorf("flagless standard output after a failed capture:\n%q\nwant the golden file's:\n%q", got, wantOut)
	}
}

// jsonRefusalGoldenText is the golden text a refusal under --json must match:
// the flagless golden's exit code, nothing on standard output, and on
// standard error the flagless standard output (the restore lines of a refusal
// that comes after a restore, otherwise nothing) followed by the flagless
// standard error.
func jsonRefusalGoldenText(t *testing.T, golden string) string {
	t.Helper()
	exitLine, rest, ok := strings.Cut(golden, "\n-- stdout --\n")
	if !ok {
		t.Fatalf("golden text has no stdout section:\n%s", golden)
	}
	flaglessOut, flaglessErr, ok := strings.Cut(rest, "-- stderr --\n")
	if !ok {
		t.Fatalf("golden text has no stderr section:\n%s", golden)
	}
	return exitLine + "\n-- stdout --\n-- stderr --\n" + flaglessOut + flaglessErr
}

// TestResumeJSONRefusalsMatchFlagless runs every refusal case under --json:
// standard output is one niwa.refusal/v1 document, the exit code and error
// are the flagless run's, and standard error is the flagless run's standard
// output (restore lines, when the refusal comes after a restore) followed by
// its standard error.
func TestResumeJSONRefusalsMatchFlagless(t *testing.T) {
	ran := 0
	for _, c := range resumeGoldenCases() {
		golden := resumeGoldenFile(t, c.name)
		if strings.HasPrefix(golden, "exit: 0\n") {
			continue
		}
		ran++
		t.Run(c.name, func(t *testing.T) {
			want := jsonRefusalGoldenText(t, golden)
			f, stdout, stderr, code, err := runResumeCase(t, c, "--json")
			if err == nil {
				t.Fatal("resume --json returned no error for a refusal")
			}
			if got := f.normalizeResumeGolden(retaskGoldenText(code, "", stderr)); got != want {
				t.Errorf("exit code and standard error under --json:\n%s\nwant, from the flagless golden file:\n%s", got, want)
			}
			// The same case without the flag, in a fixture and seams of its
			// own: the error and exit code are equal, and what the flagless
			// run prints on its two streams, in order, is standard error
			// under --json.
			t.Run("flagless", func(t *testing.T) {
				plain, plainOut, plainErr, plainCode, plainRunErr := runResumeCase(t, c)
				if plainRunErr == nil || plain.normalizeResumeGolden(plainRunErr.Error()) != f.normalizeResumeGolden(err.Error()) {
					t.Errorf("error under --json %q, without it %v", err, plainRunErr)
				}
				if plainCode != code || plain.normalizeResumeGolden(plainOut+plainErr) != f.normalizeResumeGolden(stderr) {
					t.Errorf("without --json: exit %d, stdout %q, stderr %q; with it: exit %d, stderr %q", plainCode, plainOut, plainErr, code, stderr)
				}
			})

			doc := decodeRefusal(t, []byte(stdout))
			if strings.Contains(stdout, "Restored instance") {
				t.Errorf("standard output carries restore text: %q", stdout)
			}
			if doc.Command != verbResume {
				t.Errorf("command = %q, want %q", doc.Command, verbResume)
			}
			wantRequest := map[string]string{}
			if args := c.commandLine(); len(args) > 0 {
				wantRequest["target"] = args[0]
			}
			if !maps.Equal(doc.Request, wantRequest) {
				t.Errorf("request = %v, want %v", doc.Request, wantRequest)
			}
			wantReason := c.word
			switch {
			case wantReason != "":
			case c.cmdline:
				wantReason = clidoc.ReasonUsage
			case c.outside:
				wantReason = clidoc.ReasonNotInWorkspace
			default:
				wantReason = clidoc.ReasonFailed
			}
			if doc.Reason != wantReason {
				t.Errorf("reason = %q, want %q", doc.Reason, wantReason)
			}
			if doc.Detail == "" {
				t.Error("the refusal carries no detail")
			}
		})
	}
	if ran == 0 {
		t.Fatal("no refusal case ran")
	}
}

// TestResumeJSONReasonsAreDocumented checks the guide's reason table names
// resume for every word a resume refusal can carry.
func TestResumeJSONReasonsAreDocumented(t *testing.T) {
	b, err := os.ReadFile(filepath.Join(packageDir, "..", "..", "docs", "guides", "program-results.md"))
	if err != nil {
		t.Fatal(err)
	}
	_, section, ok := strings.Cut(string(b), "\n## Reason words\n")
	if !ok {
		t.Fatal("the guide has no Reason words section")
	}
	section, _, _ = strings.Cut(section, "\n## ")
	printedBy := map[string]string{}
	for _, line := range strings.Split(section, "\n") {
		cells := strings.Split(line, " | ")
		if len(cells) < 3 || !strings.HasPrefix(cells[0], "| `") {
			continue
		}
		printedBy[strings.Trim(cells[0], "| `")] = cells[1]
	}
	words := append([]string{clidoc.ReasonUsage, clidoc.ReasonFailed, clidoc.ReasonNotInWorkspace}, resumeRefusalWords...)
	for _, w := range words {
		cell, ok := printedBy[w]
		if !ok {
			t.Errorf("the guide's reason table has no row for %s", w)
			continue
		}
		if cell != "every command" && !strings.Contains(cell, "resume") {
			t.Errorf("the guide says %s is printed by %q, which doesn't name resume", w, cell)
		}
	}
}

// TestResumeJSONLeavesRecordedEnvironmentOut plants values in the record's
// environment and in its settings document's env object and checks neither
// reaches what resume --json prints, on a resume either way and on a refusal
// after the launch. The failed launch also plants what the agent printed:
// the human line on standard error quotes it, as it always has, and the
// document on standard output doesn't.
func TestResumeJSONLeavesRecordedEnvironmentOut(t *testing.T) {
	const envSentinel = "env-sentinel-5e1f0c"
	const settingsSentinel = "settings-sentinel-9c2a4d"
	const outputSentinel = "agent-output-sentinel-3d8b"
	for _, name := range []string{"present-instance", "restored", "launch-failed"} {
		t.Run(name, func(t *testing.T) {
			c := resumeGoldenCaseNamed(t, name)
			prev := c.mod
			c.mod = func(r *workspace.LaunchRecord) {
				if prev != nil {
					prev(r)
				}
				r.Env[resumeTestPassName] = envSentinel
				settings := strings.Replace(r.Settings, "anchor-recorded", settingsSentinel, 1)
				if settings == r.Settings {
					t.Fatalf("the fixture's settings document holds no value to replace: %s", r.Settings)
				}
				r.Settings = settings
			}
			launchFails := name == "launch-failed"
			if launchFails {
				// The case's own before has registered the restore of the
				// launch seam; this replaces its error with one shaped like
				// realResumeLaunch's, which ends in the agent's output.
				prevBefore := c.before
				c.before = func(t *testing.T, f *resumeFixture) {
					prevBefore(t, f)
					resumeLaunchFunc = func(context.Context, string, []string, string, []string) error {
						return fmt.Errorf("launching claude: exit status 7: %s", outputSentinel)
					}
				}
			}
			wantCode := 1
			if strings.HasPrefix(resumeGoldenFile(t, name), "exit: 0\n") {
				wantCode = 0
			}
			_, stdout, stderr, code, _ := runResumeCase(t, c, "--json")
			if code != wantCode {
				t.Fatalf("resume --json exited %d, want %d; stderr %q", code, wantCode, stderr)
			}
			for _, s := range []string{envSentinel, settingsSentinel} {
				if strings.Contains(stdout, s) {
					t.Errorf("standard output carries the recorded value %s: %q", s, stdout)
				}
				if strings.Contains(stderr, s) {
					t.Errorf("standard error carries the recorded value %s: %q", s, stderr)
				}
			}
			if !launchFails {
				return
			}
			if strings.Contains(stdout, outputSentinel) {
				t.Errorf("standard output carries the agent's output: %q", stdout)
			}
			if !strings.Contains(stderr, outputSentinel) {
				t.Errorf("standard error doesn't carry the agent's output, so the launch error never reached the refusal: %q", stderr)
			}
			doc := decodeRefusal(t, []byte(stdout))
			if doc.Reason != clidoc.ReasonFailed || doc.Detail == "" {
				t.Errorf("reason %q, detail %q; want %q with a detail", doc.Reason, doc.Detail, clidoc.ReasonFailed)
			}
		})
	}
}

// TestResumeJSONStrictReadRefusalNamesNoValue makes the launch record fail
// its file checks (its mode isn't 0600), so the listing refuses it before
// reading it, and checks the invalid-record document carries the detail that
// names the record and not the check's own text, while standard error still
// carries that text.
func TestResumeJSONStrictReadRefusalNamesNoValue(t *testing.T) {
	c := resumeGoldenCase{
		name: "strict-read",
		before: func(t *testing.T, f *resumeFixture) {
			path := filepath.Join(workspace.LaunchDir(f.root), resumeTestDispatchID+".json")
			if err := os.Chmod(path, 0o644); err != nil {
				t.Fatal(err)
			}
		},
	}
	_, stdout, stderr, code, _ := runResumeCase(t, c, "--json")
	if code != 1 {
		t.Fatalf("resume --json exited %d, want 1; stderr %q", code, stderr)
	}
	if !strings.Contains(stderr, "mode is 0644") {
		t.Errorf("standard error doesn't carry the failed check's text: %q", stderr)
	}
	doc := decodeRefusal(t, []byte(stdout))
	if doc.Reason != retaskInvalidRecord {
		t.Errorf("reason = %q, want %q", doc.Reason, retaskInvalidRecord)
	}
	want := "launch record " + resumeTestDispatchID + ": it fails the checks niwa resume makes before reading a record"
	if doc.Detail != want {
		t.Errorf("detail = %q, want %q", doc.Detail, want)
	}
}

// recordRefusalRun is what one run of retask or resume printed and exited
// with, standard error with the fixture's scratch paths normalized.
type recordRefusalRun struct {
	stdout, stderr string
	code           int
}

// TestAmbiguousRecordsJSONLeavesUncheckedValuesOut makes the target name a
// second launch record whose session id and instance name fail their format
// checks, and runs retask and resume on it with and without --json. The
// flagless refusal lists the records as they read, as it always has; under
// --json standard error is the flagless run's, and the document's detail
// lists the checked values only, the others as unreadableValue.
func TestAmbiguousRecordsJSONLeavesUncheckedValuesOut(t *testing.T) {
	const (
		badSID  = "BAD-SID-SENTINEL-4q7r"
		badInst = "bad/inst-sentinel-8t2w"
	)
	other := func(rec workspace.LaunchRecord) workspace.LaunchRecord {
		rec.DispatchID = "9b1c2d3e-4f50-4a6b-8c7d-8e9fa0b1c2d3"
		rec.SessionID = badSID
		rec.InstanceName = badInst
		return rec
	}
	verbs := []struct {
		verb     string
		jsonFlag string
		run      func(t *testing.T, extra ...string) recordRefusalRun
	}{
		{verbRetask, retaskJSONFlag, func(t *testing.T, extra ...string) recordRefusalRun {
			rf := newRetaskFixture(t, nil)
			rf.writeRecord(t, other(rf.rec))
			args := append(append([]string{}, extra...), resumeTestName, retaskTestPrompt)
			stdout, stderr, code, _ := runRetaskCommandLine(t, args)
			return recordRefusalRun{stdout: stdout, stderr: rf.normalizeGolden(stderr), code: code}
		}},
		{verbResume, resumeJSONFlag, func(t *testing.T, extra ...string) recordRefusalRun {
			c := resumeGoldenCase{
				name: "ambiguous-sentinel",
				args: []string{resumeTestName},
				before: func(t *testing.T, f *resumeFixture) {
					f.writeRecord(t, other(f.record()))
				},
			}
			f, stdout, stderr, code, _ := runResumeCase(t, c, extra...)
			return recordRefusalRun{stdout: stdout, stderr: f.normalizeResumeGolden(stderr), code: code}
		}},
	}
	for _, v := range verbs {
		t.Run(v.verb, func(t *testing.T) {
			var flagless recordRefusalRun
			ok := t.Run("flagless", func(t *testing.T) {
				flagless = v.run(t)
				if flagless.code != 1 {
					t.Fatalf("%s exited %d, want a refusal exiting 1; stderr %q", v.verb, flagless.code, flagless.stderr)
				}
				for _, bad := range []string{badSID, badInst} {
					if !strings.Contains(flagless.stderr, bad) {
						t.Fatalf("the flagless refusal doesn't list %q as the record reads: %q", bad, flagless.stderr)
					}
				}
			})
			if !ok {
				return
			}
			t.Run("json", func(t *testing.T) {
				got := v.run(t, "--"+v.jsonFlag)
				if got.code != flagless.code || got.stderr != flagless.stderr {
					t.Errorf("under --json: exit %d, stderr %q; without it: exit %d, stderr %q", got.code, got.stderr, flagless.code, flagless.stderr)
				}
				for _, bad := range []string{badSID, badInst} {
					if strings.Contains(got.stdout, bad) {
						t.Errorf("standard output carries the unchecked value %q: %q", bad, got.stdout)
					}
				}
				doc := decodeRefusal(t, []byte(got.stdout))
				if doc.Command != v.verb || doc.Reason != retaskAmbiguousTarget {
					t.Errorf("command %q, reason %q; want %q, %q", doc.Command, doc.Reason, v.verb, retaskAmbiguousTarget)
				}
				if !strings.Contains(doc.Detail, "session "+resumeTestSessionID+": instance "+resumeTestInstance) || !strings.Contains(doc.Detail, unreadableValue) {
					t.Errorf("detail = %q, want the checked record listed and the other's values shown as %s", doc.Detail, unreadableValue)
				}
			})
		})
	}
}

// TestRecordRefusalJSONLeavesRecordedValuesOut plants a distinctive value
// that fails the launch record's checks, in the record's environment, in its
// settings document, in a recorded field or as the agent's name, and runs
// retask and resume on it with and without --json. The flagless refusal
// quotes the value on standard error, as it always has. Under --json the
// document names the record and what failed and no value, so the sentinel is
// nowhere on standard output, and standard error is the flagless run's. An
// agent niwa doesn't know refuses agent-unsupported; every other value
// invalid-record.
func TestRecordRefusalJSONLeavesRecordedValuesOut(t *testing.T) {
	const agentCase = "agent name"
	cases := []struct {
		name     string
		sentinel string
		plant    func(r *workspace.LaunchRecord, sentinel string)
	}{
		{agentCase, "sentinel agent 4z8k", func(r *workspace.LaunchRecord, s string) {
			r.Agent = s
		}},
		{"environment name", "SENTINEL_RECORD_ENV_7Q4X", func(r *workspace.LaunchRecord, s string) {
			r.Env[s] = "on"
		}},
		{"settings key", "sentinelSettingsKey3m8v", func(r *workspace.LaunchRecord, s string) {
			r.Settings = strings.Replace(r.Settings, `{"enabledMcpjsonServers"`, `{"`+s+`":true,"enabledMcpjsonServers"`, 1)
		}},
		{"settings env name", "SENTINEL_SETTINGS_ENV_5H3N", func(r *workspace.LaunchRecord, s string) {
			r.Settings = strings.Replace(r.Settings, `"env":{`, `"env":{"`+s+`":"on",`, 1)
		}},
		{"settings server name", "sentinel server 6k2p", func(r *workspace.LaunchRecord, s string) {
			r.Settings = strings.Replace(r.Settings, `["docs"]`, `["`+s+`"]`, 1)
		}},
		{"model", "sentinel model 9w1r", func(r *workspace.LaunchRecord, s string) {
			r.Model = s
		}},
	}
	verbs := []struct {
		verb     string
		jsonFlag string
		run      func(t *testing.T, plant func(*workspace.LaunchRecord), extra ...string) recordRefusalRun
	}{
		{verbRetask, retaskJSONFlag, func(t *testing.T, plant func(*workspace.LaunchRecord), extra ...string) recordRefusalRun {
			rf := newRetaskFixture(t, func(_ *retaskFixture, s *retaskSetup) { plant(&s.Record) })
			args := append(append([]string{}, extra...), resumeTestInstance, retaskTestPrompt)
			stdout, stderr, code, _ := runRetaskCommandLine(t, args)
			return recordRefusalRun{stdout: stdout, stderr: rf.normalizeGolden(stderr), code: code}
		}},
		{verbResume, resumeJSONFlag, func(t *testing.T, plant func(*workspace.LaunchRecord), extra ...string) recordRefusalRun {
			c := resumeGoldenCase{name: "record-sentinel", mod: plant}
			f, stdout, stderr, code, _ := runResumeCase(t, c, extra...)
			return recordRefusalRun{stdout: stdout, stderr: f.normalizeResumeGolden(stderr), code: code}
		}},
	}
	for _, v := range verbs {
		for _, c := range cases {
			t.Run(v.verb+"/"+c.name, func(t *testing.T) {
				plant := func(r *workspace.LaunchRecord) { c.plant(r, c.sentinel) }
				// Each run gets its own fixture and seams; the flagless one is
				// torn down before the --json one starts.
				var flagless recordRefusalRun
				ok := t.Run("flagless", func(t *testing.T) {
					flagless = v.run(t, plant)
					if flagless.code != 1 {
						t.Fatalf("%s exited %d, want a refusal exiting 1; stderr %q", v.verb, flagless.code, flagless.stderr)
					}
					// The value reached the check, and its text quotes it.
					if !strings.Contains(flagless.stderr, c.sentinel) {
						t.Fatalf("the flagless refusal doesn't quote the planted %q: %q", c.sentinel, flagless.stderr)
					}
				})
				if !ok {
					return
				}
				t.Run("json", func(t *testing.T) {
					got := v.run(t, plant, "--"+v.jsonFlag)
					if strings.Contains(got.stdout, c.sentinel) {
						t.Errorf("standard output carries the recorded value %q: %q", c.sentinel, got.stdout)
					}
					if got.code != flagless.code || got.stderr != flagless.stderr {
						t.Errorf("under --json: exit %d, stderr %q; without it: exit %d, stderr %q", got.code, got.stderr, flagless.code, flagless.stderr)
					}
					doc := decodeRefusal(t, []byte(got.stdout))
					wantReason := retaskInvalidRecord
					if c.name == agentCase {
						wantReason = retaskAgentUnsupported
					}
					if doc.Command != v.verb || doc.Reason != wantReason {
						t.Errorf("command %q, reason %q; want %q, %q", doc.Command, doc.Reason, v.verb, wantReason)
					}
					if !strings.Contains(doc.Detail, "launch record "+resumeTestDispatchID) {
						t.Errorf("detail = %q, want it to name launch record %s", doc.Detail, resumeTestDispatchID)
					}
				})
			})
		}
	}
}
