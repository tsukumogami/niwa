package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The workspace's mode command answers in the removal rule's one mode keep
// check, through the facts a pass reads (removalpass.UnitSessionFacts). These run the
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
	return setModeCommandWith(t, f, body, "")
}

// setModeCommandWith is setModeCommand with extra keys for the table.
func setModeCommandWith(t *testing.T, f markedPass, body, extra string) string {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, "mode.log")
	script := filepath.Join(dir, "mode.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\ncat >/dev/null\necho run >> '"+log+"'\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	f.appendConfig(t, fmt.Sprintf("\n[session.answers.mode]\ncommand = %q\n%s", script, extra))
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
	facts, read := removalpass.UnitSessionFacts(context.Background(), f.root, f.inst, f.jobsDir, time.Now(), io.Discard)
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
		!strings.Contains(c.Evidence, "answer-failed: koto: store unreadable") || !strings.Contains(c.Evidence, "; look again "+c.Review.Format(time.RFC3339)) {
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

// A live lease keeps; an auto answer from the record over niwa's dispatch
// interactive doesn't. The lease lives in the command's backend, not in niwa,
// so a dispatch lease that has lapsed reaches niwa only as such an answer.
func TestRemovalModeLiveLeaseKeepsAndAutoFromTheRecordDoesNot(t *testing.T) {
	f := modeAnswerPass(t, "interactive")
	setModeCommand(t, f, modeAnswerBody(`"answer":"interactive","basis":"lease","holder":"dispatch"`))
	f.kept(t, f.run(t), "held by session "+passSessionID+": mode interactive, answered by the mode command")

	f2 := modeAnswerPass(t, "interactive")
	setModeCommand(t, f2, modeAnswerBody(`"answer":"auto","basis":"record"`))
	if res := f2.run(t); res.Reaped != 1 {
		t.Fatalf("reaped %d; want the unit reaped once the lease lapsed\nstderr:\n%s", res.Reaped, f2.stderr.String())
	}
}

// Every other way the command can fail to answer keeps the unit the same
// way: a run past its timeout, output niwa can't read, and an answer about
// another session. Each keep says can't tell, names the session and the
// reason, and has a date to look again.
func TestRemovalModeCantTellForEachFailure(t *testing.T) {
	cases := []struct{ name, body, extra, reason string }{
		{"timeout", "sleep 5\n", "timeout = \"1s\"\n", "answer-timeout"},
		{"bad output", "echo 'not json'\n", "", "answer-unreadable: the answer is not a JSON object"},
		{"another session", `printf '%s\n' '{"schema":"niwa.session.answer/v1","question":"mode","session_id":"0b000000-0000-4000-8000-00000000000b","call_id":"","answer":"auto"}'` + "\n", "", "answer-unreadable"},
		{"empty basis", modeAnswerBody(`"answer":"auto","basis":""`), "", "answer-unreadable: a mode answer's basis or holder is given but isn't 1 to 64 characters"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := modeAnswerPass(t, "auto")
			log := setModeCommandWith(t, f, c.body, c.extra)
			res := f.run(t)
			if runs(log) == 0 {
				t.Fatal("the mode command never ran")
			}
			f.kept(t, res, "session "+passSessionID+": can't tell its mode")
			ch := res.Kept[0].Check
			if ch.Class != removal.KeepCouldNotCheck || !strings.Contains(ch.Evidence, c.reason) || !strings.Contains(ch.Evidence, "; look again ") {
				t.Fatalf("keep %+v; want a could-not-check keep for %q with a look-again date", ch, c.reason)
			}
		})
	}
}

// A workspace configuration niwa can't read may configure a mode command, so
// the gate answers can't tell, which a removal keeps as could-not-check, not
// a quiet fall back to niwa's own record.
func TestModeAnswerConfigUnreadableCantTell(t *testing.T) {
	f := newAnswerFixture(t, "")
	f.writeConfig(t, "[session.answers.mode\ncommand = \"x\"\n")
	m := observe.Marker{SessionID: answerTestSession, WorkspaceRoot: f.root, Instance: f.inst}
	a := newAnswerGate(f.home, removalpass.AnswerActBudget).Mode(m, nil, func() (clidoc.ModeFact, clidoc.Activity) {
		t.Fatal("niwa's own facts were read for a configuration that can't be read")
		return clidoc.ModeFact{}, clidoc.Activity{}
	})
	if !a.Configured || a.Fail != observe.WhyAnswersConfigUnreadable {
		t.Fatalf("answer %+v; want a can't tell answers-config-unreadable", a)
	}
	r := removalpass.RemovalModeAnswer(a, time.Now())
	if r == nil || !strings.HasPrefix(r.CantTell, "answers-config-unreadable") {
		t.Fatalf("removal answer %+v; want can't tell", r)
	}
}
