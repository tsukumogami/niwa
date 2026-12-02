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
	var out bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	err := observeLogCmd.RunE(cmd, nil)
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
