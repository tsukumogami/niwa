package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The workspace's mode command answers in the removal rule's one mode keep
// check, through the facts a pass reads (unitSessionFacts). These run the
// real pass over a stopped dispatched unit the over command marks over, so
// the only thing that can keep it is the session's mode.

// modeAnswerPass is the marked pass fixture with its workspace registered,
// so the gate reads its [session.answers], and its launch record holding
// dispatchMode ("" for none).
func modeAnswerPass(t *testing.T, dispatchMode string) markedPass {
	t.Helper()
	f := newMarkedPass(t, 0, false)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(f.home, "xdg-config"))
	registerAnswerWorkspace(t, f.home, "wsp", workspace.CanonicalPath(f.root))
	if err := workspace.WriteLaunchRecord(f.root, workspace.LaunchRecord{
		DispatchID:   markedDispatchID,
		SessionID:    passSessionID,
		Agent:        "claude",
		InstanceName: filepath.Base(f.inst),
		DispatchMode: dispatchMode,
		WrittenAt:    time.Now().Add(-time.Minute).UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	return f
}

// setModeCommand configures [session.answers.mode] with a command that logs
// each run to a file beside the fixture and runs body. It returns the log.
func setModeCommand(t *testing.T, f markedPass, body string) string {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, "mode.log")
	script := filepath.Join(dir, "mode.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\ncat >/dev/null\necho run >> '"+log+"'\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	f.appendConfig(t, fmt.Sprintf("\n[session.answers.mode]\ncommand = %q\n", script))
	return log
}

// modeAnswerBody answers mode with fields for the fixture's session.
func modeAnswerBody(fields string) string {
	return `printf '%s\n' '{"schema":"niwa.session.answer/v1","question":"mode","session_id":"` + passSessionID + `","call_id":"",` + fields + `}'` + "\n"
}

// runs is how many times the command that logs to log ran.
func runs(log string) int {
	b, _ := os.ReadFile(log)
	return strings.Count(string(b), "run\n")
}

// No mode command: niwa's own record decides, exactly as before. A dispatch
// interactive keeps the unit for 14 days, and no answer reaches the facts.
func TestRemovalModeNoCommandUsesNiwasRecord(t *testing.T) {
	f := modeAnswerPass(t, "interactive")
	facts, read := unitSessionFacts(context.Background(), f.root, f.inst, f.jobsDir, time.Now())
	if !read || len(facts) != 1 || facts[0].Mode.Answer != nil || facts[0].Mode.Value != "interactive" {
		t.Fatalf("facts %+v; want niwa's own interactive and no answer", facts)
	}
	f.kept(t, f.run(t), "held by session "+passSessionID+": mode interactive, set by dispatch")
}

// A command that can't answer keeps the unit: the keep says can't tell and
// names the session, and the rule's listing carries a date to look again.
func TestRemovalModeCantTellKeepsWithADate(t *testing.T) {
	f := modeAnswerPass(t, "auto")
	log := setModeCommand(t, f, "echo 'koto: store unreadable' >&2\nexit 3\n")
	before := time.Now()
	res := f.run(t)
	f.kept(t, res, "session "+passSessionID+": can't tell its mode")
	if runs(log) == 0 {
		t.Fatal("the mode command never ran")
	}
	if len(res.Kept) != 1 {
		t.Fatalf("kept %+v; want one keep", res.Kept)
	}
	c := res.Kept[0].Check
	if c.Class != removal.KeepCouldNotCheck || c.Due || c.Review.Before(before.Add(removal.AnswerReview).Add(-time.Second)) ||
		!strings.Contains(c.Evidence, "mode-answer-failed: koto: store unreadable") || !strings.Contains(c.Evidence, "; look again "+c.Review.Format(time.RFC3339)) {
		t.Fatalf("keep %+v; want a could-not-check keep looked at again %s after the ask", c, removal.AnswerReview)
	}
}

// A missing mode (no-record) alone keeps nothing: the unit goes.
func TestRemovalModeNoRecordKeepsNothing(t *testing.T) {
	f := modeAnswerPass(t, "")
	log := setModeCommand(t, f, modeAnswerBody(`"answer":"interactive","basis":"no-record"`))
	if res := f.run(t); res.Reaped != 1 {
		t.Fatalf("reaped %d; want the unit reaped\nstderr:\n%s", res.Reaped, f.stderr.String())
	}
	if runs(log) == 0 {
		t.Fatal("the mode command never ran")
	}
}

// A dispatch lease that has lapsed is no keep: niwa's own launch record still
// says interactive, but the command answers from the record that remains, and
// the unit goes. While the lease is live, it keeps.
func TestRemovalModeLapsedDispatchLeaseIsNoKeep(t *testing.T) {
	f := modeAnswerPass(t, "interactive")
	setModeCommand(t, f, modeAnswerBody(`"answer":"interactive","basis":"lease","holder":"dispatch"`))
	f.kept(t, f.run(t), "held by session "+passSessionID+": mode interactive, answered by the mode command")

	f2 := modeAnswerPass(t, "interactive")
	setModeCommand(t, f2, modeAnswerBody(`"answer":"auto","basis":"record"`))
	if res := f2.run(t); res.Reaped != 1 {
		t.Fatalf("reaped %d; want the unit reaped once the lease lapsed\nstderr:\n%s", res.Reaped, f2.stderr.String())
	}
}
