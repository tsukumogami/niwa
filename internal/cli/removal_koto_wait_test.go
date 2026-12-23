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

	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/wake"
)

// setWaitsCommand configures [session.answers.waits] with a command that logs
// each run beside the fixture and prints body's document for the session it
// was asked about. It returns the log.
func setWaitsCommand(t *testing.T, f markedPass, wait string) string {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, "waits.log")
	script := filepath.Join(dir, "waits.sh")
	body := "#!/bin/sh\nreq=$(cat)\necho run >> '" + log + "'\n" +
		"sid=$(printf '%s' \"$req\" | sed -n 's/.*\"session_id\":\"\\([^\"]*\\)\".*/\\1/p')\n" +
		"printf '{\"v\":1,\"wait\":" + wait + "}\\n' \"$sid\"\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	f.appendConfig(t, fmt.Sprintf("\n[session.answers.waits]\ncommand = %q\n", script))
	return log
}

// A wait in effect keeps the unit, dated by its time item, whatever the
// item says; the waits command is asked by the pass's own judgment.
func TestRemovalKotoWaitInEffectKeeps(t *testing.T) {
	f := modeAnswerPass(t, "auto")
	log := setWaitsCommand(t, f, `{"id":"w-0123456789ab","recorded_at":"2026-01-01T00:00:00Z","harness_session":"%s","activity_hook":"seen","items":[{"kind":"time","at":"2999-01-01T00:00:00Z","met":false}],"ended_at":null}`)
	f.kept(t, f.run(t), "held by session "+passSessionID+": waits on koto (w-0123456789ab); look again 2999-01-01T00:00:00Z")
	if runs(log) == 0 {
		t.Fatal("the waits command never ran")
	}
}

// No wait in effect keeps nothing: the unit goes.
func TestRemovalKotoNoWaitKeepsNothing(t *testing.T) {
	f := modeAnswerPass(t, "auto")
	log := setWaitsCommand(t, f, `null`)
	if res := f.run(t); res.Reaped != 1 {
		t.Fatalf("reaped %d; want the unit reaped\nstderr:\n%s", res.Reaped, f.stderr.String())
	}
	if runs(log) == 0 {
		t.Fatal("the waits command never ran")
	}
}

// A read that settles nothing keeps the unit as could not check.
func TestRemovalKotoWaitCantTellKeeps(t *testing.T) {
	f := modeAnswerPass(t, "auto")
	setWaitsCommand(t, f, `{"id":"w-0123456789ab","harness_session":"someone-else","activity_hook":"seen","items":[],"ended_at":null}`)
	res := f.run(t)
	f.kept(t, res, "session "+passSessionID+": its koto wait can't be read (the wait names another session)")
	if c := res.Kept[0].Check; c.Class != removal.KeepCouldNotCheck || !strings.Contains(c.Evidence, "; look again ") {
		t.Fatalf("keep %+v; want a could-not-check keep with a look-again date", c)
	}
}

// With no waits table nothing is asked and no koto keep is added.
func TestRemovalKotoWaitUnconfiguredAsksNothing(t *testing.T) {
	f := modeAnswerPass(t, "auto")
	facts, read := removalpass.UnitSessionFacts(context.Background(), f.root, f.inst, f.jobsDir, time.Now(), io.Discard)
	if !read || len(facts) != 1 || facts[0].KotoWait != (removal.KotoWait{}) {
		t.Fatalf("facts %+v; want one session with no koto wait", facts)
	}
}

func TestKotoWaitFact(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	early := time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)
	rec := time.Date(2026, 12, 17, 8, 0, 0, 0, time.UTC)
	tests := []struct {
		name string
		in   wake.Answer
		want removal.KotoWait
	}{
		{name: "no wait", in: wake.Answer{Kind: wake.NoWait}, want: removal.KotoWait{}},
		{
			name: "can't tell",
			in:   wake.Answer{Kind: wake.CantTell, Reason: "the waits command timed out"},
			want: removal.KotoWait{State: removal.KotoWaitCantTell, Reason: "the waits command timed out", AskedAt: now},
		},
		{
			name: "earliest time item",
			in: wake.Answer{Kind: wake.InEffect, WaitID: "w-0123456789ab", RecordedAt: "2026-12-17T08:00:00Z", Items: []wake.Item{
				{Kind: "time", At: "2026-12-25T00:00:00Z"},
				{Kind: "need", Needs: []string{"n-1"}},
				{Kind: "time", At: "2026-12-20T09:00:00Z"},
			}},
			want: removal.KotoWait{State: removal.KotoWaitInEffect, WaitID: "w-0123456789ab", HasTime: true, TimeAt: early, RecordedAt: rec, AskedAt: now},
		},
		{
			name: "a time item that doesn't parse",
			in: wake.Answer{Kind: wake.InEffect, WaitID: "w-0123456789ab", Items: []wake.Item{
				{Kind: "time", At: "2026-12-20T09:00:00Z"},
				{Kind: "time", At: ""},
			}},
			want: removal.KotoWait{State: removal.KotoWaitInEffect, WaitID: "w-0123456789ab", HasTime: true, TimeAt: early, TimeBad: true, AskedAt: now},
		},
		{
			name: "no time item and a recorded time that doesn't parse",
			in:   wake.Answer{Kind: wake.InEffect, WaitID: "w-0123456789ab", RecordedAt: "yesterday", Items: []wake.Item{{Kind: "checks"}}},
			want: removal.KotoWait{State: removal.KotoWaitInEffect, WaitID: "w-0123456789ab", AskedAt: now},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := removalpass.KotoWaitFact(tc.in, now); got != tc.want {
				t.Fatalf("kotoWaitFact = %+v\nwant %+v", got, tc.want)
			}
		})
	}
}

// The question reaches a koto wait through the same session facts and
// policy a reap judges with: the unit is kept, the keeping check names the
// wait (or says it couldn't be read), and a wait the command can't settle is
// could-not-check, never removable. No wait leaves it removed.
func TestQuestionReachesTheKotoWaitKeep(t *testing.T) {
	cases := []struct {
		name, wait, want string
		answer           string
	}{
		{"in effect", `{"id":"w-0123456789ab","recorded_at":"2026-01-01T00:00:00Z","harness_session":"%s","activity_hook":"seen","items":[{"kind":"time","at":"2999-01-01T00:00:00Z","met":false}],"ended_at":null}`,
			"waits on koto (w-0123456789ab); look again 2999-01-01T00:00:00Z", "held"},
		{"can't tell", `{"id":"w-0123456789ab","harness_session":"someone-else","activity_hook":"seen","items":[],"ended_at":null}`,
			"its koto wait can't be read", "could-not-check"},
		{"no wait", `null`, "", "removed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := modeAnswerPass(t, "auto")
			setWaitsCommand(t, f, tc.wait)
			res := f.preview(t, "")
			u := verdictByName(t, res.Verdicts, filepath.Base(f.inst))
			if got := removalpass.VerdictAnswer(u.Verdict); got != tc.answer {
				t.Fatalf("answer %s, want %s; checks %s", got, tc.answer, describeItems(u.Verdict.Checks))
			}
			if tc.want == "" {
				return
			}
			found := false
			for _, c := range u.Verdict.Checks {
				if strings.Contains(c.Evidence, tc.want) {
					found = true
				}
			}
			if !found {
				t.Fatalf("no check names %q: %+v", tc.want, u.Verdict.Checks)
			}
		})
	}
}
