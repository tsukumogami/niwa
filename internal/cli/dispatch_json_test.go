package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/clidoc"
)

// The --json tests run dispatch through the same fixture as the flagless
// golden tests, so a run under --json can be held against the recorded text:
// standard error and the exit code are what the golden file says, and only
// standard output changes.

// dispatchTestDispatchID is the dispatch id the fixed 0xab byte source gives.
const dispatchTestDispatchID = "abababab-abab-4bab-abab-abababababab"

// dispatchTestInstanceName is the instance an unnamed dispatch provisions
// with the fixed byte source.
const dispatchTestInstanceName = "test-ws+-abababab"

// splitDispatchGolden splits golden text into its exit line, standard output
// and standard error.
func splitDispatchGolden(t *testing.T, text string) (exit, stdout, stderr string) {
	t.Helper()
	exit, rest, ok := strings.Cut(text, "\n-- stdout --\n")
	if !ok {
		t.Fatalf("golden text without a stdout part:\n%s", text)
	}
	stdout, stderr, ok = strings.Cut(rest, "-- stderr --\n")
	if !ok {
		t.Fatalf("golden text without a stderr part:\n%s", text)
	}
	return exit, stdout, stderr
}

// dispatchGoldenCaseNamed returns the flagless golden case called name.
func dispatchGoldenCaseNamed(t *testing.T, name string) dispatchGoldenCase {
	t.Helper()
	for _, c := range dispatchGoldenCases() {
		if c.name == name {
			return c
		}
	}
	t.Fatalf("no golden case %s", name)
	return dispatchGoldenCase{}
}

// decodeOneDispatchDoc decodes stdout, which must be one niwa.dispatch/v1
// document on one line with its schema first.
func decodeOneDispatchDoc(t *testing.T, stdout string) dispatchDoc {
	t.Helper()
	if !strings.HasSuffix(stdout, "\n") || strings.Count(stdout, "\n") != 1 {
		t.Fatalf("stdout isn't one line: %q", stdout)
	}
	if !strings.HasPrefix(stdout, `{"schema":"niwa.dispatch/v1",`) {
		t.Fatalf("stdout doesn't open with the dispatch schema: %q", stdout)
	}
	dec := json.NewDecoder(strings.NewReader(stdout))
	dec.DisallowUnknownFields()
	var doc dispatchDoc
	if err := dec.Decode(&doc); err != nil {
		t.Fatalf("stdout isn't a dispatch document: %v: %q", err, stdout)
	}
	if _, err := dec.Token(); err != io.EOF {
		t.Fatalf("stdout holds more than one JSON value: %q", stdout)
	}
	return doc
}

// A detached dispatch under --json prints one niwa.dispatch/v1 document in
// place of its report, exits 0, and says on stderr what it says without the
// flag.
func TestDispatchJSONDetachedPrintsOneDocument(t *testing.T) {
	for _, tc := range []struct {
		golden string
		agent  string
	}{
		{golden: "detached_success", agent: "claude"},
		{golden: "detached_codex_success", agent: "codex"},
	} {
		t.Run(tc.golden, func(t *testing.T) {
			c := dispatchGoldenCaseNamed(t, tc.golden)
			root, f, got, err := runDispatchGoldenCase(t, c, "--json")
			if err != nil {
				t.Fatalf("dispatch --detach --json failed: %v", err)
			}
			exit, stdout, stderr := splitDispatchGolden(t, got)
			wantExit, _, wantStderr := splitDispatchGolden(t, readDispatchGolden(t, tc.golden))
			if exit != wantExit || exit != "exit: 0" {
				t.Errorf("%s, want %s", exit, wantExit)
			}
			if stderr != wantStderr {
				t.Errorf("stderr under --json:\n%s\nwant the flagless stderr:\n%s", stderr, wantStderr)
			}
			want := `{"schema":"niwa.dispatch/v1","session":{` +
				`"dispatch_id":"` + dispatchTestDispatchID + `",` +
				`"session_id":"` + dispatchTestSessionID + `",` +
				`"short_id":"` + dispatchTestShortID + `",` +
				`"instance_name":"` + dispatchTestInstanceName + `",` +
				`"instance_path":"$ROOT/` + dispatchTestInstanceName + `",` +
				`"workspace_root":"$ROOT",` +
				`"agent":"` + tc.agent + `"}}` + "\n"
			if stdout != want {
				t.Errorf("stdout = %q, want %q", stdout, want)
			}
			doc := decodeOneDispatchDoc(t, strings.ReplaceAll(stdout, "$ROOT", root))
			if doc.Session.InstancePath != filepath.Join(root, dispatchTestInstanceName) {
				t.Errorf("instance_path = %q, want the provisioned instance", doc.Session.InstancePath)
			}
			if f.launchCalled != 1 || f.attachCalled != 0 {
				t.Errorf("launched %d times and attached %d times, want one launch and no attach", f.launchCalled, f.attachCalled)
			}
		})
	}
}

// A named dispatch's document carries the session name the worker was given.
// sanitizeInstanceSlug turns the dash in --name fix-it into an underscore,
// since a dispatch slug is dash-free, so the name is fix_it-abababab.
func TestDispatchJSONCarriesTheSessionName(t *testing.T) {
	c := dispatchGoldenCase{name: "named", args: []string{"--detach", "--name", "fix-it", "do a thing"}}
	_, _, got, err := runDispatchGoldenCase(t, c, "--json")
	if err != nil {
		t.Fatalf("dispatch failed: %v", err)
	}
	_, stdout, _ := splitDispatchGolden(t, got)
	doc := decodeOneDispatchDoc(t, stdout)
	if doc.Session.SessionName != "fix_it-abababab" || doc.Session.InstanceName != "test-ws+fix_it-abababab" {
		t.Errorf("session = %+v, want session name fix_it-abababab in instance test-ws+fix_it-abababab", doc.Session)
	}
}

// dispatchTreeSnapshot lists every path under root with its kind, and each
// regular file's content, so a run that creates, removes or changes anything
// there shows.
func dispatchTreeSnapshot(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		out = append(out, rel+" "+d.Type().String())
		if d.Type().IsRegular() {
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			out = append(out, rel+" = "+string(b))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// --json without --detach is refused first, before anything exists: no
// instance, no session record, no lineage entry and no authority record, and
// niwa doesn't turn --detach on itself.
func TestDispatchJSONWithoutDetachRefusesFirst(t *testing.T) {
	for _, args := range [][]string{
		{"--json", "do a thing"},
		{"--json", "--harness", "codex", "do a thing"},
		// Even a run that would refuse later for its own reason refuses
		// here first.
		{"--json", "--harness", "gemini", "do a thing"},
		{"--json"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			root, f := newDispatchGoldenFixture(t, false)
			before := dispatchTreeSnapshot(t, root)
			stdout, stderr, code, err := runDispatchCommandLine(t, args)
			if !errors.Is(err, errDetachRequired) {
				t.Fatalf("error = %v, want the detach-required refusal", err)
			}
			if code != 1 {
				t.Errorf("exit %d, want 1", code)
			}
			if stderr != errDetachRequired.Error()+"\n" {
				t.Errorf("stderr = %q, want the refusal line alone", stderr)
			}
			doc := decodeRefusal(t, []byte(stdout))
			if doc.Command != verbDispatch || doc.Reason != clidoc.ReasonDetachRequired || len(doc.Request) != 0 {
				t.Errorf("refusal = %+v, want command dispatch, reason detach-required and an empty request", doc)
			}
			if doc.Detail != errDetachRequired.Error() {
				t.Errorf("detail = %q, want %q", doc.Detail, errDetachRequired.Error())
			}
			if doc.Session != nil {
				t.Errorf("refusal carries a session %+v", doc.Session)
			}
			if dispatchDetach {
				t.Error("dispatch turned --detach on itself")
			}
			if f.provisionCalled != 0 || f.launchCalled != 0 || f.captureCalled != 0 {
				t.Errorf("provisioned %d, launched %d, captured %d times; want nothing", f.provisionCalled, f.launchCalled, f.captureCalled)
			}
			after := dispatchTreeSnapshot(t, root)
			if strings.Join(before, "\n") != strings.Join(after, "\n") {
				t.Errorf("the workspace changed:\nbefore %q\nafter  %q", before, after)
			}
		})
	}
}

// Without --json the detach-required check is never reached: a dispatch
// without --detach runs as it always has, the foreground one included.
func TestDispatchWithoutJSONNeverReachesTheDetachCheck(t *testing.T) {
	for _, name := range []string{"foreground_success", "attached_success"} {
		t.Run(name, func(t *testing.T) {
			_, f, got, err := runDispatchGoldenCase(t, dispatchGoldenCaseNamed(t, name))
			if err != nil {
				t.Fatalf("dispatch failed: %v", err)
			}
			if got != readDispatchGolden(t, name) {
				t.Errorf("dispatch printed:\n%s\nwant the golden text", got)
			}
			if strings.Contains(got, errDetachRequired.Error()) || strings.Contains(got, `"schema"`) {
				t.Errorf("a run without --json printed the --json refusal or a document:\n%s", got)
			}
			if f.launchCalled != 1 {
				t.Errorf("launched %d times, want once", f.launchCalled)
			}
		})
	}
}

// A refusal under --json prints its document on stdout and leaves stderr and
// the exit code as the flagless golden file records them.
func TestDispatchJSONRefusalsKeepTheFlaglessText(t *testing.T) {
	for _, tc := range []struct {
		golden string
		reason string
	}{
		{golden: "usage_unknown_flag", reason: clidoc.ReasonUsage},
		{golden: "usage_flag_missing_value", reason: clidoc.ReasonUsage},
		{golden: "usage_extra_argument", reason: clidoc.ReasonUsage},
		{golden: "empty_prompt", reason: clidoc.ReasonUsage},
		{golden: "no_prompt_no_terminal", reason: clidoc.ReasonUsage},
		{golden: "capture_end_of_input", reason: clidoc.ReasonUsage},
		{golden: "capture_blank", reason: clidoc.ReasonUsage},
		{golden: "unknown_harness", reason: clidoc.ReasonUsage},
		{golden: "bad_skill", reason: clidoc.ReasonUsage},
		{golden: "first_read_zero", reason: clidoc.ReasonUsage},
		{golden: "first_read_without_brief", reason: clidoc.ReasonUsage},
		{golden: "outside_workspace", reason: clidoc.ReasonNotInWorkspace},
		{golden: "capture_canceled", reason: clidoc.ReasonFailed},
		{golden: "provision_failed", reason: clidoc.ReasonFailed},
		{golden: "launch_failed", reason: clidoc.ReasonFailed},
		{golden: "detached_capture_failed", reason: clidoc.ReasonSessionUnknown},
	} {
		t.Run(tc.golden, func(t *testing.T) {
			c := dispatchGoldenCaseNamed(t, tc.golden)
			// --json and --detach go first, so a flag that fails to parse
			// later in the line finds --json already read.
			_, _, got, err := runDispatchGoldenCase(t, c, "--json", "--detach")
			if err == nil {
				t.Fatal("the refusal didn't happen under --json")
			}
			exit, stdout, stderr := splitDispatchGolden(t, got)
			wantExit, wantStdout, wantStderr := splitDispatchGolden(t, readDispatchGolden(t, tc.golden))
			if wantStdout != "" {
				t.Fatalf("golden %s has a report on stdout; it isn't a refusal", tc.golden)
			}
			if exit != wantExit || exit != "exit: 1" {
				t.Errorf("%s, want %s", exit, wantExit)
			}
			if stderr != wantStderr {
				t.Errorf("stderr under --json:\n%s\nwant the flagless stderr:\n%s", stderr, wantStderr)
			}
			doc := decodeRefusal(t, []byte(stdout))
			if doc.Command != verbDispatch || doc.Reason != tc.reason || len(doc.Request) != 0 {
				t.Errorf("refusal = %+v, want command dispatch, reason %s and an empty request", doc, tc.reason)
			}
			// The detail is the error's text, the last line of stderr.
			lines := strings.Split(strings.TrimSuffix(wantStderr, "\n"), "\n")
			if wantLine := lines[len(lines)-1]; doc.Detail != wantLine {
				t.Errorf("detail = %q, want the error line %q", doc.Detail, wantLine)
			}
		})
	}
}

// The detached capture failure is a typed error whose text is the one
// dispatch always printed, and which names the dispatch and its instance.
// Under --json its refusal is session-unknown with those three in session.
func TestDispatchJSONSessionUnknownNamesTheDispatch(t *testing.T) {
	c := dispatchGoldenCaseNamed(t, "detached_capture_failed")

	root, _, got, err := runDispatchGoldenCase(t, c)
	if want := readDispatchGolden(t, c.name); got != want {
		t.Errorf("flagless dispatch printed:\n%s\nwant:\n%s", got, want)
	}
	var su *sessionUnknownError
	if !errors.As(err, &su) {
		t.Fatalf("error %T %v isn't a sessionUnknownError", err, err)
	}
	if err.Error() != "niwa: error: capturing dispatch session id: boom" {
		t.Errorf("error text = %q", err.Error())
	}
	if su.dispatchID != dispatchTestDispatchID || su.instanceName != dispatchTestInstanceName || su.instancePath != filepath.Join(root, dispatchTestInstanceName) {
		t.Errorf("error names dispatch %q, instance %q at %q", su.dispatchID, su.instanceName, su.instancePath)
	}

	_, _, got, err = runDispatchGoldenCase(t, c, "--json")
	if !errors.As(err, &su) {
		t.Fatalf("error %T %v under --json isn't a sessionUnknownError", err, err)
	}
	_, stdout, _ := splitDispatchGolden(t, got)
	want := `{"schema":"niwa.refusal/v1","command":"dispatch","request":{},"reason":"session-unknown",` +
		`"detail":"niwa: error: capturing dispatch session id: boom",` +
		`"session":{"dispatch_id":"` + dispatchTestDispatchID + `","instance_name":"` + dispatchTestInstanceName + `","instance_path":"$ROOT/` + dispatchTestInstanceName + `"}}` + "\n"
	if stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
}

// A session member holds only the fields that pass their checks.
func TestSessionUnknownLeavesOutAFieldThatFailsItsCheck(t *testing.T) {
	err := &sessionUnknownError{err: errors.New("boom"), dispatchID: "not-an-id", instanceName: "a/b", instancePath: "/w/ws+-abababab"}
	s := err.RefusalSession()
	if s == nil || *s != (clidoc.Session{InstancePath: "/w/ws+-abababab"}) {
		t.Errorf("session = %+v, want the instance path alone", s)
	}
}

// The disk-floor wrap keeps admission's text byte for byte and its error
// reachable, and gives the refusal its own word and a detail that says what
// to free.
func TestDiskFloorRefusalKeepsTheAdmissionError(t *testing.T) {
	recordHome(t)
	stubFree(t, 10<<30, nil)
	orig := admitLaunch(io.Discard, gateConfig(1000000), t.TempDir(), false)
	if orig == nil {
		t.Fatal("admission didn't refuse under the floor")
	}
	wrapped := diskFloorRefusal(orig, "")
	if !bytes.Equal([]byte(wrapped.Error()), []byte(orig.Error())) {
		t.Errorf("wrapped text %q differs from admission's %q", wrapped.Error(), orig.Error())
	}
	if !errors.Is(wrapped, orig) || errors.Unwrap(wrapped) != orig {
		t.Error("the wrapped error doesn't reach admission's")
	}
	reason, detail := refusalReasonAndDetail(wrapped)
	if reason != clidoc.ReasonDiskFloor || detail != diskFloorDetail {
		t.Errorf("reason %q detail %q, want %q %q", reason, detail, clidoc.ReasonDiskFloor, diskFloorDetail)
	}
}

// A dispatch under --json that admission refuses prints a disk-floor
// refusal, provisions nothing, and prints admission's text on stderr
// unchanged.
func TestDispatchJSONReachesTheDiskFloor(t *testing.T) {
	c := dispatchGoldenCase{name: "disk_floor", args: []string{"--detach", "do a thing"}, setup: func(t *testing.T, _ *dispatchFakes) {
		recordHome(t)
		setHostConfig(t, "[global.admission]\ndisk_floor_gib = 1000000\n")
		stubFree(t, 10<<30, nil)
	}}
	root, f, got, err := runDispatchGoldenCase(t, c, "--json")
	var dr *dispatchRefusal
	if !errors.As(err, &dr) || dr.reason != clidoc.ReasonDiskFloor {
		t.Fatalf("error %T %v isn't the disk-floor refusal", err, err)
	}
	inner := errors.Unwrap(err)
	if inner == nil || !bytes.Equal([]byte(err.Error()), []byte(inner.Error())) || !errors.Is(err, inner) {
		t.Errorf("the refusal's text or chain differs from admission's error")
	}
	exit, stdout, stderr := splitDispatchGolden(t, got)
	if exit != "exit: 1" {
		t.Errorf("%s, want exit: 1", exit)
	}
	// Admission's text names the volume by the workspace root, which the
	// golden text shows as $ROOT. The dispatch line follows it.
	if !strings.HasSuffix(stderr, strings.ReplaceAll(err.Error(), root, "$ROOT")+"\n"+dr.after+"\n") || strings.Contains(stderr, authorityLinePrefix) {
		t.Errorf("stderr = %q, want admission's text, the dispatch line and no authority line", stderr)
	}
	doc := decodeRefusal(t, []byte(stdout))
	if doc.Command != verbDispatch || doc.Reason != clidoc.ReasonDiskFloor || doc.Detail != diskFloorDetail {
		t.Errorf("refusal = %+v, want a disk-floor refusal with its detail", doc)
	}
	if f.provisionCalled != 0 {
		t.Errorf("provisioned %d times under the floor", f.provisionCalled)
	}
}

// A dispatch admission refuses says so first: its stderr opens with the
// refusal, the way-out block follows, and the dispatch line comes last, once.
// Without --json stdout stays empty.
func TestDispatchRefusedPrintsTheRefusalBeforeTheDispatchLine(t *testing.T) {
	c := dispatchGoldenCase{name: "disk_floor_order", args: []string{"--detach", "do a thing"}, setup: func(t *testing.T, _ *dispatchFakes) {
		recordHome(t)
		setHostConfig(t, "[global.admission]\ndisk_floor_gib = 1000000\n")
		stubFree(t, 10<<30, nil)
	}}
	root, f, got, err := runDispatchGoldenCase(t, c)
	var dr *dispatchRefusal
	if !errors.As(err, &dr) || dr.reason != clidoc.ReasonDiskFloor {
		t.Fatalf("error %T %v isn't the disk-floor refusal", err, err)
	}
	if !strings.HasPrefix(dr.after, "niwa: 0 stopped units not retired, 0 B; ") {
		t.Fatalf("the refusal carries %q, want the dispatch line", dr.after)
	}
	exit, stdout, stderr := splitDispatchGolden(t, got)
	if exit != "exit: 1" || stdout != "" {
		t.Errorf("%s with stdout %q, want exit: 1 and no stdout", exit, stdout)
	}
	refusal := strings.ReplaceAll(err.Error(), root, "$ROOT")
	if !strings.HasPrefix(refusal, "niwa: refused: free disk is under this machine's launch floor; nothing was created\n") {
		t.Fatalf("refusal text %q doesn't open with the refusal line", refusal)
	}
	if want := refusal + "\n" + dr.after + "\n"; stderr != want {
		t.Errorf("stderr = %q, want the refusal and its way-out block, then the dispatch line:\n%q", stderr, want)
	}
	if n := strings.Count(stderr, "stopped units not retired"); n != 1 {
		t.Errorf("the dispatch line is printed %d times, want once", n)
	}
	if f.provisionCalled != 0 {
		t.Errorf("provisioned %d times under the floor", f.provisionCalled)
	}
}

// An unknown agent named outside the command line is not a usage error: the
// value comes from NIWA_DISPATCH_HARNESS, so the refusal is failed, while the
// same value from --harness is usage.
func TestDispatchJSONHarnessFromTheEnvironmentIsFailed(t *testing.T) {
	c := dispatchGoldenCase{name: "env_harness", args: []string{"do a thing"}, setup: func(t *testing.T, _ *dispatchFakes) {
		t.Setenv("NIWA_DISPATCH_HARNESS", "gemini")
	}}
	_, f, got, err := runDispatchGoldenCase(t, c, "--json", "--detach")
	if err == nil {
		t.Fatal("dispatch accepted an unknown agent from the environment")
	}
	var dr *dispatchRefusal
	if errors.As(err, &dr) {
		t.Errorf("error %v carries the %s word; a value from the environment isn't on the command line", err, dr.reason)
	}
	exit, stdout, _ := splitDispatchGolden(t, got)
	if exit != "exit: 1" {
		t.Errorf("%s, want exit: 1", exit)
	}
	doc := decodeRefusal(t, []byte(stdout))
	if doc.Command != verbDispatch || doc.Reason != clidoc.ReasonFailed {
		t.Errorf("refusal = %+v, want a failed dispatch refusal", doc)
	}
	if f.provisionCalled != 0 {
		t.Errorf("provisioned %d times with an unknown agent", f.provisionCalled)
	}
}

// --no-profile beside a non-empty --profile is a flag combination the command
// line alone rules out, so under --json it refuses with usage, before
// anything is provisioned. Standard error and the exit code are what the same
// run prints without the flag.
func TestDispatchJSONProfileCombinationIsUsage(t *testing.T) {
	c := dispatchGoldenCase{name: "profile_combination", args: []string{"--detach", "--no-profile", "--profile", "worker", "do a thing"}}
	_, _, flagless, err := runDispatchGoldenCase(t, c)
	if err == nil {
		t.Fatal("dispatch accepted --no-profile beside --profile")
	}
	var dr *dispatchRefusal
	if !errors.As(err, &dr) || dr.reason != clidoc.ReasonUsage {
		t.Fatalf("error %T %v isn't a usage refusal", err, err)
	}
	_, f, got, err := runDispatchGoldenCase(t, c, "--json")
	if !errors.As(err, &dr) || dr.reason != clidoc.ReasonUsage {
		t.Fatalf("error %T %v under --json isn't a usage refusal", err, err)
	}
	exit, stdout, stderr := splitDispatchGolden(t, got)
	wantExit, wantStdout, wantStderr := splitDispatchGolden(t, flagless)
	if wantStdout != "" {
		t.Errorf("the flagless run printed a report: %q", wantStdout)
	}
	if exit != wantExit || exit != "exit: 1" {
		t.Errorf("%s, want %s", exit, wantExit)
	}
	if stderr != wantStderr {
		t.Errorf("stderr under --json:\n%s\nwant the flagless stderr:\n%s", stderr, wantStderr)
	}
	if !strings.Contains(stderr, "--no-profile and --profile") {
		t.Errorf("stderr doesn't carry the combination refusal: %q", stderr)
	}
	doc := decodeRefusal(t, []byte(stdout))
	if doc.Command != verbDispatch || doc.Reason != clidoc.ReasonUsage || len(doc.Request) != 0 {
		t.Errorf("refusal = %+v, want command dispatch, reason usage and an empty request", doc)
	}
	if f.provisionCalled != 0 || f.launchCalled != 0 {
		t.Errorf("provisioned %d and launched %d times; want nothing", f.provisionCalled, f.launchCalled)
	}
}

// An empty --environment value is a command-line error, so under --json it
// refuses with usage before anything is provisioned, and standard error and
// the exit code are what the same run prints without the flag.
func TestDispatchJSONEmptyEnvironmentIsUsage(t *testing.T) {
	c := dispatchGoldenCase{name: "environment_empty", args: []string{"--detach", "--environment=", "do a thing"}}
	_, _, flagless, err := runDispatchGoldenCase(t, c)
	var dr *dispatchRefusal
	if !errors.As(err, &dr) || dr.reason != clidoc.ReasonUsage {
		t.Fatalf("error %T %v isn't a usage refusal", err, err)
	}
	_, f, got, err := runDispatchGoldenCase(t, c, "--json")
	if !errors.As(err, &dr) || dr.reason != clidoc.ReasonUsage {
		t.Fatalf("error %T %v under --json isn't a usage refusal", err, err)
	}
	exit, stdout, stderr := splitDispatchGolden(t, got)
	wantExit, wantStdout, wantStderr := splitDispatchGolden(t, flagless)
	if wantStdout != "" {
		t.Errorf("the flagless run printed a report: %q", wantStdout)
	}
	if exit != wantExit || exit != "exit: 1" {
		t.Errorf("%s, want %s", exit, wantExit)
	}
	if stderr != wantStderr {
		t.Errorf("stderr under --json:\n%s\nwant the flagless stderr:\n%s", stderr, wantStderr)
	}
	const want = `niwa: error: --environment needs a file, or "-" for standard input`
	if !strings.HasSuffix(stderr, want+"\n") {
		t.Errorf("stderr doesn't end with the empty-value refusal: %q", stderr)
	}
	doc := decodeRefusal(t, []byte(stdout))
	if doc.Command != verbDispatch || doc.Reason != clidoc.ReasonUsage || doc.Detail != want || len(doc.Request) != 0 {
		t.Errorf("refusal = %+v, want command dispatch, reason usage, the refusal as detail and an empty request", doc)
	}
	if f.provisionCalled != 0 || f.launchCalled != 0 {
		t.Errorf("provisioned %d and launched %d times; want nothing", f.provisionCalled, f.launchCalled)
	}
}

// firstReadIsUsage names resolveFirstRead's command-line refusals and none of
// the others.
func TestFirstReadIsUsage(t *testing.T) {
	brief := []byte("one\ntwo\nthree\n")
	for _, tc := range []struct {
		name  string
		n     int
		brief string
		want  bool
	}{
		{name: "a negative count", n: -1, brief: "brief.md", want: true},
		{name: "no brief", n: 3, brief: "", want: true},
		{name: "a count that covers the brief", n: 3, brief: "brief.md", want: true},
		{name: "a count past the brief", n: 9, brief: "brief.md", want: true},
		{name: "a count inside the brief", n: 2, brief: "brief.md", want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			content := brief
			if tc.brief == "" {
				content = nil
			}
			if got := firstReadIsUsage(tc.n, tc.brief, content); got != tc.want {
				t.Errorf("firstReadIsUsage(%d, %q) = %v, want %v", tc.n, tc.brief, got, tc.want)
			}
		})
	}
}

// Notices and warnings stay on stderr under --json: with the lineage entry's
// completion failing, the dispatch warns and goes on, and stdout is still one
// JSON object.
func TestDispatchJSONKeepsWarningsOnStderr(t *testing.T) {
	for _, harness := range []string{"claude", "codex"} {
		t.Run(harness, func(t *testing.T) {
			c := dispatchGoldenCase{name: "warning", args: []string{"--harness", harness, "--detach", "do a thing"}, setup: func(t *testing.T, _ *dispatchFakes) {
				prev := completeLineageEntryFunc
				completeLineageEntryFunc = func(string, string, string) error { return errors.New("disk full") }
				t.Cleanup(func() { completeLineageEntryFunc = prev })
			}}
			_, _, got, err := runDispatchGoldenCase(t, c, "--json")
			if err != nil {
				t.Fatalf("dispatch failed: %v", err)
			}
			_, stdout, stderr := splitDispatchGolden(t, got)
			if !strings.Contains(stderr, "niwa: warning: could not record the session id in the lineage entry") {
				t.Fatalf("the setup produced no warning; stderr = %q", stderr)
			}
			if !strings.Contains(stderr, authorityLinePrefix) {
				t.Errorf("the authority line isn't on stderr: %q", stderr)
			}
			if !json.Valid([]byte(stdout)) {
				t.Fatalf("stdout isn't one JSON value: %q", stdout)
			}
			var obj map[string]json.RawMessage
			if err := json.Unmarshal([]byte(stdout), &obj); err != nil {
				t.Fatalf("stdout isn't one JSON object: %v: %q", err, stdout)
			}
			decodeOneDispatchDoc(t, stdout)
		})
	}
}

// A blank or unknown --level and an empty entry in a --grant or --role list
// are mistakes on the command line alone, so under --json they refuse with
// usage, as every other bad flag does (niwa#608). Standard error and the exit
// code are what the same run prints without --json, and nothing is
// provisioned. A grant name the policy doesn't know depends on more than the
// command line and keeps failed.
func TestDispatchJSONAuthorityFlagMistakesAreUsage(t *testing.T) {
	cases := []struct {
		name   string
		args   []string
		reason string
	}{
		{name: "level_blank", args: []string{"--level=", "do a thing"}, reason: clidoc.ReasonUsage},
		{name: "level_unknown", args: []string{"--level", "overlord", "do a thing"}, reason: clidoc.ReasonUsage},
		{name: "grant_empty_entry", args: []string{"--grant", "merge-pr,", "do a thing"}, reason: clidoc.ReasonUsage},
		{name: "role_empty_entry", args: []string{"--role", " ", "do a thing"}, reason: clidoc.ReasonUsage},
		{name: "grant_unknown_name", args: []string{"--grant", "rule-the-world", "do a thing"}, reason: clidoc.ReasonFailed},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := dispatchGoldenCase{name: tc.name, args: append([]string{"--detach"}, tc.args...)}
			_, _, flagless, err := runDispatchGoldenCase(t, c)
			if err == nil {
				t.Fatalf("dispatch accepted %v", tc.args)
			}
			_, f, got, err := runDispatchGoldenCase(t, c, "--json")
			if err == nil {
				t.Fatalf("dispatch --json accepted %v", tc.args)
			}
			exit, stdout, stderr := splitDispatchGolden(t, got)
			wantExit, _, wantStderr := splitDispatchGolden(t, flagless)
			if exit != wantExit {
				t.Errorf("%s, want the flagless %s", exit, wantExit)
			}
			if stderr != wantStderr {
				t.Errorf("stderr under --json:\n%s\nwant the flagless stderr:\n%s", stderr, wantStderr)
			}
			doc := decodeRefusal(t, []byte(stdout))
			if doc.Command != verbDispatch || doc.Reason != tc.reason {
				t.Errorf("dispatch --json %v refuses with reason `%s`, want `%s` (command %q)", tc.args, doc.Reason, tc.reason, doc.Command)
			}
			if f.provisionCalled != 0 || f.launchCalled != 0 {
				t.Errorf("provisioned %d and launched %d times; want nothing", f.provisionCalled, f.launchCalled)
			}
		})
	}
}
