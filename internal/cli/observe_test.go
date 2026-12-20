package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/observe"
)

// TestObserveHelpPrintsTheClassTable fails when observe's help stops carrying
// the class table exactly as the code renders it.
func TestObserveHelpPrintsTheClassTable(t *testing.T) {
	if !strings.Contains(observeCmd.Long, observe.RenderClassTable()) {
		t.Fatalf("observe's help doesn't carry the class table; it reads:\n%s", observeCmd.Long)
	}
}

func TestObserveRunIsHidden(t *testing.T) {
	if !observeRunCmd.Hidden {
		t.Fatal("observe run must be hidden")
	}
}

// TestRootHookDoesOnlyTheCaptureForTheWatcher runs the root's hook for
// observe run and for observe log: both take the response file out of the
// environment, and only the one that isn't the watcher goes on to the rest
// of the setup (here, reading NO_COLOR).
func TestRootHookDoesOnlyTheCaptureForTheWatcher(t *testing.T) {
	prevColor, prevFile := noColor, niwaResponseFile
	t.Cleanup(func() { noColor, niwaResponseFile = prevColor, prevFile })
	t.Setenv("NO_COLOR", "1")
	for _, tc := range []struct {
		cmd       *cobra.Command
		wantColor bool
	}{
		{observeRunCmd, false},
		{observeLogCmd, true},
	} {
		noColor = false
		t.Setenv(niwaResponseFileEnv, filepathJoinTemp(t))
		if err := rootPersistentPreRun(tc.cmd, nil); err != nil {
			t.Fatal(err)
		}
		if _, ok := os.LookupEnv(niwaResponseFileEnv); ok {
			t.Fatalf("%s: the response file is still in the environment", tc.cmd.Name())
		}
		if noColor != tc.wantColor {
			t.Fatalf("%s: noColor = %v, want %v", tc.cmd.Name(), noColor, tc.wantColor)
		}
	}
}

func runObserveLog(t *testing.T, session string) (string, error) {
	t.Helper()
	prev := observeLogSession
	observeLogSession = session
	t.Cleanup(func() { observeLogSession = prev })
	var out, errOut bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	err := observeLogCmd.RunE(cmd, nil)
	logStderr(t, &errOut)
	return out.String(), err
}

// TestObserveRunRecordsAPass runs the watcher with no runner on an empty PATH:
// it still records passes, each saying the listing was unreadable.
func TestObserveRunRecordsAPass(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := hostdir.EnsureObserverTree(home); err != nil {
		t.Fatal(err)
	}
	m := observerMarker(dispatchTestSessionID, "d-1", "/ws", "/ws/inst", time.Now())
	if err := observe.WriteMarker(hostdir.ObserverWatchedDir(home), m); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	var log bytes.Buffer
	done := make(chan error, 1)
	go func() { done <- runObserver(ctx, home, "", &log) }()

	deadline := time.Now().Add(10 * time.Second)
	var out string
	for {
		var err error
		out, err = runObserveLog(t, dispatchTestSessionID[:8])
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(out, `"kind":"pass"`) || time.Now().After(deadline) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 2 {
		t.Fatalf("log:\n%s", out)
	}
	var pass, session map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &pass); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(lines[1]), &session); err != nil {
		t.Fatal(err)
	}
	if pass["unreadable"] != true || session["class"] != "can't tell" || session["reason"] != observe.ReasonListingUnreadable {
		t.Fatalf("log:\n%s", out)
	}
	if !strings.Contains(log.String(), "niwa observe:") {
		t.Fatalf("the missing runner wasn't said: %q", log.String())
	}
}

// runObserveCmd runs one of observe's commands with the given flag values
// set for the run, and returns its standard output.
func runObserveCmd(t *testing.T, c *cobra.Command, args []string, flags map[*string]string, json bool) (string, error) {
	t.Helper()
	for p, v := range flags {
		prev := *p
		*p = v
		t.Cleanup(func() { *p = prev })
	}
	prevJSON := observeSummaryJSON
	observeSummaryJSON = json
	t.Cleanup(func() { observeSummaryJSON = prevJSON })
	var out, errOut bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	err := c.RunE(cmd, args)
	logStderr(t, &errOut)
	return out.String(), err
}

func TestObserveLogRefusesABadTime(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, tc := range []map[*string]string{
		{&observeLogSince: "yesterday"},
		{&observeLogUntil: "12/03/2026"},
		{&observeLogSince: "2026-12-03", &observeLogUntil: "2026-12-02"},
	} {
		_, err := runObserveCmd(t, observeLogCmd, nil, tc, false)
		if err == nil {
			t.Fatalf("%v: accepted", tc)
		}
		if !strings.Contains(err.Error(), "RFC 3339") && !strings.Contains(err.Error(), "is before") {
			t.Fatalf("%v: %v", tc, err)
		}
	}
	if _, err := runObserveCmd(t, observeLogCmd, nil, map[*string]string{&observeLogSince: "2026-12-02", &observeLogUntil: "2026-12-03T10:00:00Z"}, false); err != nil {
		t.Fatalf("a good span: %v", err)
	}
}

func TestObservePlantCorrectAndSummary(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	out, err := runObserveCmd(t, observeSummaryCmd, nil, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	var s map[string]any
	if err := json.Unmarshal([]byte(out), &s); err != nil || s["schema"] != "niwa.observe.summary/v1" || s["stops"] != float64(0) || s["pass"] != false {
		t.Fatalf("an empty record's summary: %s (%v)", out, err)
	}
	out, err = runObserveCmd(t, observePlantCmd, []string{dispatchTestSessionID}, map[*string]string{&observePlantClass: "finished"}, false)
	if err != nil || !strings.Contains(out, "planted "+dispatchTestSessionID) {
		t.Fatalf("plant: %q, %v", out, err)
	}
	if _, err := runObserveCmd(t, observePlantCmd, []string{dispatchTestSessionID}, map[*string]string{&observePlantClass: "asleep"}, false); err == nil {
		t.Fatal("planted an unknown class")
	}
	out, err = runObserveCmd(t, observeSummaryCmd, nil, nil, false)
	if err != nil || !strings.Contains(out, dispatchTestSessionID) || !strings.Contains(out, "no stop recorded yet") || !strings.Contains(out, "record: fail") {
		t.Fatalf("summary: %q, %v", out, err)
	}
	if _, err := runObserveCmd(t, observeCorrectCmd, []string{dispatchTestSessionID}, map[*string]string{&observeCorrectAt: "now", &observeCorrectClass: "finished"}, false); err == nil || !strings.Contains(err.Error(), "RFC 3339") {
		t.Fatalf("a bad --at: %v", err)
	}
	if _, err := runObserveCmd(t, observeCorrectCmd, []string{dispatchTestSessionID}, map[*string]string{&observeCorrectAt: "2026-12-03T10:00:00Z", &observeCorrectClass: "finished"}, false); err == nil || !strings.Contains(err.Error(), "no stop") {
		t.Fatalf("a time that starts no stop: %v", err)
	}
}

// TestObservePlantRetire retires a planted case through plant --retire: the
// summary lists it as retired with its reason, and the flags that don't go
// together are refused before anything is written.
func TestObservePlantRetire(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if _, err := runObserveCmd(t, observePlantCmd, []string{dispatchTestSessionID}, nil, false); err == nil || !strings.Contains(err.Error(), "--class") {
		t.Fatalf("plant with no --class: %v", err)
	}
	if _, err := runObserveCmd(t, observePlantCmd, []string{dispatchTestSessionID}, map[*string]string{&observePlantClass: "process died"}, false); err != nil {
		t.Fatal(err)
	}
	for name, flags := range map[string]map[*string]string{
		"no reason":    {&observePlantRetire: dispatchTestSessionID, &observePlantClass: ""},
		"with a class": {&observePlantRetire: dispatchTestSessionID, &observePlantReason: "r", &observePlantClass: "finished"},
		"reason alone": {&observePlantReason: "r", &observePlantClass: "finished"},
		"not planted":  {&observePlantRetire: "ffffffff", &observePlantReason: "r", &observePlantClass: ""},
		"blank reason": {&observePlantRetire: dispatchTestSessionID, &observePlantReason: "  ", &observePlantClass: ""},
		"long reason":  {&observePlantRetire: dispatchTestSessionID, &observePlantReason: strings.Repeat("x", 2048), &observePlantClass: ""},
	} {
		args := []string{dispatchTestSessionID}
		if flags[&observePlantRetire] != "" {
			args = nil
		}
		if _, err := runObserveCmd(t, observePlantCmd, args, flags, false); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}

	// --retire takes no session argument; without it plant takes exactly one.
	restore := observePlantRetire
	observePlantRetire = dispatchTestSessionID
	if err := observePlantCmd.Args(observePlantCmd, []string{dispatchTestSessionID}); err == nil {
		t.Error("--retire took a session argument")
	}
	if err := observePlantCmd.Args(observePlantCmd, nil); err != nil {
		t.Errorf("--retire alone: %v", err)
	}
	observePlantRetire = ""
	if err := observePlantCmd.Args(observePlantCmd, nil); err == nil {
		t.Error("plant took no session")
	}
	observePlantRetire = restore

	out, err := runObserveCmd(t, observePlantCmd, nil, map[*string]string{&observePlantRetire: dispatchTestSessionID[:8], &observePlantReason: "planted before the fix", &observePlantClass: ""}, false)
	if err != nil || !strings.Contains(out, "retired the planted case of "+dispatchTestSessionID) {
		t.Fatalf("retire: %q, %v", out, err)
	}
	out, err = runObserveCmd(t, observeSummaryCmd, nil, nil, false)
	if err != nil || !strings.Contains(out, "retired cases, not scored:") || !strings.Contains(out, `retired: "planted before the fix"`) || !strings.Contains(out, "planted cases: none") || !strings.Contains(out, "pass every planted case classed as planted") {
		t.Fatalf("summary: %q, %v", out, err)
	}
	out, err = runObserveCmd(t, observeSummaryCmd, nil, nil, true)
	var s struct {
		Retired []struct{ Session, Want, Reason string } `json:"retired"`
	}
	if err != nil || json.Unmarshal([]byte(out), &s) != nil || len(s.Retired) != 1 || s.Retired[0].Session != dispatchTestSessionID || s.Retired[0].Want != "process died" || s.Retired[0].Reason != "planted before the fix" {
		t.Fatalf("summary --json: %s, %v", out, err)
	}
	if _, err := runObserveCmd(t, observePlantCmd, nil, map[*string]string{&observePlantRetire: dispatchTestSessionID, &observePlantReason: "again", &observePlantClass: ""}, false); err == nil || !strings.Contains(err.Error(), "already retired") {
		t.Fatalf("retired twice: %v", err)
	}
}

// TestObserveArmAndDisarm arms through the commands as a person at a
// terminal: refused on an empty record and without the flag, armed on a
// record of 200 finished stops with it once the code is typed, and disarmed
// twice without error.
func TestObserveArmAndDisarm(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := hostdir.EnsureObserverTree(home); err != nil {
		t.Fatal(err)
	}
	armAsPerson(t)
	tty := armTerminal(t, testArmCode+"\n")
	guard := func(on bool) {
		prev := observeArmGuard
		observeArmGuard = on
		t.Cleanup(func() { observeArmGuard = prev })
	}
	guard(true)
	if _, err := runObserveCmd(t, observeArmCmd, nil, nil, false); err == nil || !strings.Contains(err.Error(), "at least 200 stops") {
		t.Fatalf("arm on an empty record: %v", err)
	}
	seedPassingRecord(t, home)
	guard(false)
	if _, err := runObserveCmd(t, observeArmCmd, nil, nil, false); err == nil || !strings.Contains(err.Error(), "--guard-reads-wake-record") {
		t.Fatalf("arm without the flag: %v", err)
	}
	if _, err := os.Lstat(observe.ArmedPath(home)); err == nil {
		t.Fatal("a refused arm wrote the marker")
	}
	if tty.shown.Len() != 0 {
		t.Fatalf("arms the record or the flag refused showed a code: %q", tty.shown.String())
	}
	guard(true)
	if out, err := runObserveCmd(t, observeArmCmd, nil, nil, false); err != nil || !strings.Contains(out, "armed at") {
		t.Fatalf("arm: %q, %v", out, err)
	}
	if !strings.Contains(tty.shown.String(), "type "+testArmCode+" to arm the session watcher") {
		t.Errorf("the terminal showed %q, want the code to type", tty.shown.String())
	}
	a, err := observe.ReadArmed(home)
	if err != nil {
		t.Fatalf("the marker arm wrote doesn't read: %v", err)
	}
	if a.ArmedBy.Attribution != testPerson {
		t.Errorf("armed_by.attribution = %+v, want the person placement %+v", a.ArmedBy.Attribution, testPerson)
	}
	for range 2 {
		if out, err := runObserveCmd(t, observeDisarmCmd, nil, nil, false); err != nil || !strings.Contains(out, "disarmed") {
			t.Fatalf("disarm: %q, %v", out, err)
		}
	}
	if _, err := os.Lstat(observe.ArmedPath(home)); err == nil {
		t.Fatal("disarm left the marker")
	}
}

func TestObserveLogRefusesAWideRecord(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := hostdir.EnsureObserverTree(home); err != nil {
		t.Fatal(err)
	}
	if out, err := runObserveLog(t, ""); err != nil || out != "" {
		t.Fatalf("an empty record: %q, %v", out, err)
	}
	if err := os.Chmod(hostdir.ObserverRecordDir(home), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := runObserveLog(t, ""); err == nil {
		t.Fatal("observe log read a record directory others can read")
	}
}
