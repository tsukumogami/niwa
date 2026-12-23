package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/tsukumogami/niwa/internal/workspace"
)

// kotoDispatcherNotice runs the correction and returns its outcome in words,
// "" when it has nothing to report.
func kotoDispatcherNotice(ctx context.Context, workspaceRoot, sessionID, dir string) string {
	if o := correctKotoDispatcher(ctx, workspaceRoot, sessionID, dir); o != nil {
		return o.message
	}
	return ""
}

// kotoLogHome points HOME at a fresh directory and returns the path of the
// koto dispatcher log there.
func kotoLogHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	return filepath.Join(home, ".niwa", kotoDispatcherLogFile)
}

// oneKotoLogLine requires the log at path to hold exactly one line, and
// returns it.
func oneKotoLogLine(t *testing.T, path string) map[string]any {
	t.Helper()
	lines := recordLines(t, path)
	if len(lines) != 1 {
		t.Fatalf("the koto dispatcher log holds %d lines, want 1: %v", len(lines), lines)
	}
	return lines[0]
}

// kotoHookContext makes an instance under root, runs the session-start hook
// there for the test session, and returns the additionalContext it printed.
func kotoHookContext(t *testing.T, root string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(root, workspace.StateDir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, workspace.StateDir, workspace.WorkspaceConfigFile), []byte("[workspace]\nname = \"w\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	inst := filepath.Join(root, "w+-0123abcd")
	if err := os.MkdirAll(inst, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := workspace.SaveState(inst, &workspace.InstanceState{SchemaVersion: workspace.SchemaVersion}); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	payload := instanceHookPayload{HookEventName: hookEventSessionStart, SessionID: kotoTestSessionID, Cwd: inst, Source: "startup"}
	if err := writeInstanceContext(&out, inst, payload); err != nil {
		t.Fatal(err)
	}
	var inj sessionStartInjection
	if err := json.Unmarshal([]byte(out.String()), &inj); err != nil {
		t.Fatal(err)
	}
	return inj.HookSpecificOutput.AdditionalContext
}

// TestKotoDispatcherOutcomes: an outcome says which dispatcher stands, what
// the correction came to, what is left, and which koto command that rests on,
// so a session whose questions may go missing can be told from one that's
// fine. A correction that was needed and failed reads wrong; one that only
// compared the prefix of the right dispatcher reads right. None of them
// reaches the agent's context.
func TestKotoDispatcherOutcomes(t *testing.T) {
	const correct = "koto session anchor correct"
	const origin = "koto session origin anchor-" + kotoTestSessionID
	exit := func(code int) *int { return &code }
	storage := func() ([]byte, int, error) { return []byte(`{"error":"bucket unreachable"}`), 3, nil }
	hang := func() ([]byte, int, error) { return nil, -1, fmt.Errorf("koto %w", errKotoNoAnswer) }

	for _, c := range []struct {
		name   string
		prefix string // the launch record's
		koto   fakeOrigin
		// fail, when set, answers in koto's place for the nth origin read or
		// correction, both counted from 1.
		failCommand string
		failFrom    int
		fail        func() ([]byte, int, error)

		stands, result string
		left           []string
		command        string
		exit           *int
	}{
		{name: "wrong dispatcher corrected", koto: fakeOrigin{dispatcher: callerDispatcher},
			stands: "right", result: "written", command: correct, exit: exit(0)},
		{name: "no dispatcher corrected",
			stands: "right", result: "written", command: correct, exit: exit(0)},
		{name: "wrong dispatcher, storage fails", koto: fakeOrigin{dispatcher: callerDispatcher}, failCommand: "anchor", failFrom: 1, fail: storage,
			stands: "wrong", result: "not-written", command: correct, exit: exit(3)},
		{name: "no dispatcher, storage fails", failCommand: "anchor", failFrom: 1, fail: storage,
			stands: "wrong", result: "not-written", command: correct, exit: exit(3)},
		{name: "wrong dispatcher, koto hangs", koto: fakeOrigin{dispatcher: callerDispatcher}, failCommand: "anchor", failFrom: 1, fail: hang,
			stands: "unknown", result: "unknown", command: correct},
		{name: "wrong dispatcher, its own anchor gone", koto: fakeOrigin{dispatcher: callerDispatcher, gone: true},
			stands: "wrong", result: "not-written", command: correct, exit: exit(2)},
		{name: "right dispatcher, storage fails", prefix: testDispatcherPrefix, koto: fakeOrigin{dispatcher: testDispatcher}, failCommand: "anchor", failFrom: 1, fail: storage,
			stands: "right", result: "not-written", left: []string{"prefix-unchecked"}, command: correct, exit: exit(3)},
		{name: "right dispatcher, koto hangs", prefix: testDispatcherPrefix, koto: fakeOrigin{dispatcher: testDispatcher}, failCommand: "anchor", failFrom: 1, fail: hang,
			stands: "right", result: "unknown", left: []string{"prefix-unchecked"}, command: correct},
		{name: "right dispatcher, its anchor gone", prefix: testDispatcherPrefix, koto: fakeOrigin{dispatcher: testDispatcher, prefix: callerPrefix, gone: true},
			stands: "right", result: "unchanged", left: []string{"prefix-unchecked"}, command: correct, exit: exit(2)},
		{name: "wrong prefix corrected", prefix: testDispatcherPrefix, koto: fakeOrigin{dispatcher: testDispatcher, prefix: callerPrefix},
			stands: "right", result: "written", command: correct, exit: exit(0)},
		{name: "wrong prefix corrected, the check fails", prefix: testDispatcherPrefix, koto: fakeOrigin{dispatcher: testDispatcher, prefix: callerPrefix}, failCommand: "origin", failFrom: 2, fail: storage,
			stands: "right", result: "written", left: []string{"prefix-unchecked"}, command: origin, exit: exit(3)},
		{name: "corrected, push owed", koto: fakeOrigin{dispatcher: callerDispatcher, pushExit: 3},
			stands: "right", result: "written", left: []string{"push-owed"}, command: correct, exit: exit(3)},
		{name: "corrected, push refused", koto: fakeOrigin{dispatcher: callerDispatcher, pushExit: 1},
			stands: "right", result: "written", left: []string{"push-refused"}, command: correct, exit: exit(1)},
		{name: "nothing to correct, push owed", prefix: testDispatcherPrefix, koto: fakeOrigin{dispatcher: testDispatcher, prefix: testDispatcherPrefix, pushExit: 3},
			stands: "right", result: "unchanged", left: []string{"push-owed"}, command: correct, exit: exit(3)},
		{name: "link missing", koto: fakeOrigin{dispatcher: testDispatcher, linkless: true},
			stands: "right", result: "unchanged", left: []string{"link-missing"}, command: origin, exit: exit(0)},
		{name: "link missing, storage fails", prefix: testDispatcherPrefix, koto: fakeOrigin{dispatcher: testDispatcher, linkless: true}, failCommand: "anchor", failFrom: 2, fail: storage,
			stands: "right", result: "not-written", left: []string{"prefix-unchecked", "link-missing"}, command: correct, exit: exit(3)},
		{name: "link can't be checked", koto: fakeOrigin{dispatcher: testDispatcher, linkless: true}, failCommand: "origin", failFrom: 2, fail: storage,
			stands: "right", result: "unchanged", left: []string{"link-unchecked"}, command: origin, exit: exit(3)},
		{name: "wrong dispatcher behind an unrecorded origin, the second read fails", koto: fakeOrigin{dispatcher: callerDispatcher, linkless: true}, failCommand: "origin", failFrom: 2, fail: storage,
			stands: "wrong", result: "not-written", command: origin, exit: exit(3)},
		{name: "unrecorded origin, storage fails", koto: fakeOrigin{dispatcher: testDispatcher, linkless: true}, failCommand: "anchor", failFrom: 1, fail: storage,
			stands: "unknown", result: "not-written", command: correct, exit: exit(3)},
		{name: "origin can't be read", koto: fakeOrigin{dispatcher: testDispatcher}, failCommand: "origin", failFrom: 1, fail: storage,
			stands: "unknown", result: "not-written", command: origin, exit: exit(3)},
	} {
		t.Run(c.name, func(t *testing.T) {
			fresh := func() {
				koto, ran := c.koto, 0
				stubKoto(t, true, func(args []string) ([]byte, int, error) {
					if args[1] == c.failCommand {
						if ran++; ran >= c.failFrom {
							return c.fail()
						}
					}
					return koto.run(args)
				})
			}
			fresh()
			root := writeKotoTestRecord(t, kotoTestEnv(c.prefix))
			o := correctKotoDispatcher(context.Background(), root, kotoTestSessionID, root)
			if o == nil {
				t.Fatal("no outcome")
			}
			if o.dispatcher != testDispatcher || o.stands != c.stands || o.result != c.result || !slices.Equal(o.left, c.left) {
				t.Errorf("dispatcher %s stands %q, result %q, left %q; want %s, %q, %q, %q", o.dispatcher, o.stands, o.result, o.left, testDispatcher, c.stands, c.result, c.left)
			}
			if o.command != c.command || (o.exit == nil) != (c.exit == nil) || (o.exit != nil && *o.exit != *c.exit) {
				t.Errorf("command %q exit %v, want %q exit %v", o.command, exitText(o.exit), c.command, exitText(c.exit))
			}
			if o.message == "" || strings.Contains(o.message, "bucket unreachable") {
				t.Errorf("message %q; want one without koto's storage error", o.message)
			}

			// The same through the session-start hook, against a koto that
			// starts over: the outcome is logged, and the agent isn't told.
			log := kotoLogHome(t)
			fresh()
			text := kotoHookContext(t, root)
			if line := oneKotoLogLine(t, log); line["stands"] != c.stands || line["result"] != c.result {
				t.Errorf("log line %v, want stands %q and result %q", line, c.stands, c.result)
			}
			if !strings.Contains(text, "This directory is a niwa instance root.") || strings.Contains(text, "koto") {
				t.Errorf("want the layout and nothing about koto in the agent's context, got:\n%s", text)
			}
		})
	}
}

// TestKotoDispatcherCorrectionKilled: a koto that a signal ends has no exit
// code, and may have written the correction first.
func TestKotoDispatcherCorrectionKilled(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "koto")
	script := `[ "$2" = origin ] && echo '{"origin":{"state":"none"}}' && exit 0; kill -KILL $$`
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	oldLook := lookKoto
	t.Cleanup(func() { lookKoto = oldLook })
	lookKoto = func() (string, error) { return bin, nil }
	root := writeKotoTestRecord(t, kotoTestEnv(""))
	o := correctKotoDispatcher(context.Background(), root, kotoTestSessionID, root)
	if o == nil {
		t.Fatal("no outcome")
	}
	if o.stands != "unknown" || o.result != "unknown" || o.exit != nil || o.command != "koto session anchor correct" || !strings.Contains(o.message, "was stopped by a signal") {
		t.Errorf("outcome %+v, exit %s; want nothing known of the correction and no exit code", *o, exitText(o.exit))
	}
}

func exitText(code *int) string {
	if code == nil {
		return "none"
	}
	return fmt.Sprint(*code)
}

// TestHookKotoCorrectionLog: the log is the owner's alone, takes one line for
// each start that has something to report and none for one that doesn't, and
// keeps no source it doesn't know.
func TestHookKotoCorrectionLog(t *testing.T) {
	log := kotoLogHome(t)
	root := writeKotoTestRecord(t, kotoTestEnv(""))
	koto := &fakeOrigin{dispatcher: callerDispatcher}
	stubKoto(t, true, koto.run)
	payload := instanceHookPayload{SessionID: kotoTestSessionID, Cwd: root, Source: "made\nup"}

	runHookKotoCorrection(root, payload)
	line := oneKotoLogLine(t, log)
	if koto.dispatcher != testDispatcher || line["result"] != "written" {
		t.Errorf("koto holds %q, log line %v; want the wrong dispatcher corrected and logged", koto.dispatcher, line)
	}
	if source, ok := line["source"]; ok {
		t.Errorf("the log kept source %q", source)
	}
	for path, want := range map[string]os.FileMode{log: 0o600, filepath.Dir(log): 0o700} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != want {
			t.Errorf("%s has mode %o, want %o", path, got, want)
		}
	}

	// Nothing is left to correct, so the next start has nothing to report.
	runHookKotoCorrection(root, payload)
	oneKotoLogLine(t, log)
}

// TestHookKotoCorrectionLogsAStorageFailure: when koto's storage fails while
// niwa compares the prefix of the right dispatcher, the log has the session,
// the koto command and its exit code, and not koto's error.
func TestHookKotoCorrectionLogsAStorageFailure(t *testing.T) {
	log := kotoLogHome(t)
	root := writeKotoTestRecord(t, kotoTestEnv(testDispatcherPrefix))
	koto := &fakeOrigin{dispatcher: testDispatcher, prefix: testDispatcherPrefix}
	stubKoto(t, true, func(args []string) ([]byte, int, error) {
		if args[1] == "anchor" {
			return []byte(`{"command":"session anchor correct","error":"bucket unreachable"}`), kotoInfrastructureError, nil
		}
		return koto.run(args)
	})
	runHookKotoCorrection(root, instanceHookPayload{SessionID: kotoTestSessionID, Cwd: root, Source: "startup"})

	line := oneKotoLogLine(t, log)
	for key, want := range map[string]any{
		"session_id": kotoTestSessionID,
		"source":     "startup",
		"dispatcher": testDispatcher,
		"stands":     "right",
		"result":     "not-written",
		"command":    "koto session anchor correct",
		"exit_code":  float64(kotoInfrastructureError),
	} {
		if line[key] != want {
			t.Errorf("the log's %s = %v, want %v", key, line[key], want)
		}
	}
	if raw, _ := os.ReadFile(log); strings.Contains(string(raw), "bucket") {
		t.Errorf("the log holds koto's storage error: %s", raw)
	}
}

// TestLogKotoOutcomeCutsTheMessage: a message can carry koto's refusal, which
// has no bound of its own.
func TestLogKotoOutcomeCutsTheMessage(t *testing.T) {
	log := kotoLogHome(t)
	o := &kotoDispatcherOutcome{message: "x" + strings.Repeat("é", kotoLogMessageMax)}
	if err := logKotoOutcome(time.Now(), instanceHookPayload{SessionID: kotoTestSessionID}, o); err != nil {
		t.Fatal(err)
	}
	message, _ := oneKotoLogLine(t, log)["message"].(string)
	if len(message) > kotoLogMessageMax || len(message) < kotoLogMessageMax-utf8.UTFMax || !strings.HasSuffix(message, "é") {
		t.Errorf("the message is %d bytes ending %q, want at most %d ending on a whole character", len(message), message[len(message)-2:], kotoLogMessageMax)
	}
}

// TestInstanceContextWithoutAWritableKotoLog: when the log can't be written
// the session starts as if there were nothing to log.
func TestInstanceContextWithoutAWritableKotoLog(t *testing.T) {
	_, inst, _ := hookDispatch(t, r8aExample, withCallerDispatcher)
	log := kotoLogHome(t)
	want := hookContext(t, inst, dispatchTestSessionID, "startup")
	if lines := recordLines(t, log); len(lines) != 1 {
		t.Fatalf("the log holds %d lines, want the failed correction: %v", len(lines), lines)
	}
	if err := os.Remove(log); err != nil {
		t.Fatal(err)
	}
	breakRecord(t, log)
	if got := hookContext(t, inst, dispatchTestSessionID, "startup"); got != want {
		t.Errorf("with a log it can't write the hook's context is\n%s\nwant\n%s", got, want)
	}
}

// TestSessionStart_DispatchMapping_LogsKotoCorrection: a dispatched session
// that starts at the workspace root has its dispatcher corrected there too,
// and a failure goes to the log, not into what the hook prints.
func TestSessionStart_DispatchMapping_LogsKotoCorrection(t *testing.T) {
	log := kotoLogHome(t)
	root := setupHookWorkspace(t, true)
	if err := workspace.WriteSessionMapping(root, workspace.SessionMapping{
		SessionID:    kotoTestSessionID,
		InstanceName: "ws-dispatched",
		InstancePath: filepath.Join(root, "ws-dispatched"),
		Ephemeral:    true,
		Origin:       workspace.MappingOriginDispatch,
		DispatchID:   resumeTestDispatchID,
	}); err != nil {
		t.Fatal(err)
	}
	if err := workspace.WriteLaunchRecord(root, workspace.LaunchRecord{DispatchID: resumeTestDispatchID, SessionID: kotoTestSessionID, Env: kotoTestEnv(testDispatcherPrefix)}); err != nil {
		t.Fatal(err)
	}
	koto := &fakeOrigin{dispatcher: testDispatcher}
	stubKoto(t, true, func(args []string) ([]byte, int, error) {
		if args[1] == "anchor" {
			return []byte(`{"error":"bucket unreachable"}`), kotoInfrastructureError, nil
		}
		return koto.run(args)
	})
	out, _, err := runStart(t, instanceHookPayload{HookEventName: hookEventSessionStart, SessionID: kotoTestSessionID, Cwd: root, Source: "resume"}, t.TempDir())
	if err != nil || out != "" {
		t.Errorf("the hook printed %q (%v), want nothing", out, err)
	}
	if line := oneKotoLogLine(t, log); line["source"] != "resume" || line["stands"] != "right" || line["exit_code"] != float64(3) {
		t.Errorf("log line %v; want the resume's failed correction, with the right dispatcher standing", line)
	}
}
