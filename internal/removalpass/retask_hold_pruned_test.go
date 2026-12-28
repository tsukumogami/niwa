package removalpass_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/activity"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The hook of a resumed session drops an older resume's entry once that
// resume's turn is further back than the ordinary read reaches. The read over
// the 72 hours finds the turn again, and with nothing left to say who sent it,
// it holds the instance unless a record accounts for it.
func TestRetaskAfterAnOlderWakeWhoseResumeEntryIsGone(t *testing.T) {
	const follow = "first follow-up"
	person := map[string]string{"kind": "person", "evidence": "a terminal"}
	for name, c := range map[string]struct {
		by   map[string]string // who ran the older retask, nil for no record
		more []line            // turns after the older one, their times from it
		held int
	}{
		"an agent's retask":               {agentCaller("a1111111-1111-4111-8111-111111111111"), nil, 0},
		"a person's retask":               {person, nil, 1},
		"a wake with no record":           {nil, nil, 1},
		"an agent's, and a person's turn": {agentCaller("a1111111-1111-4111-8111-111111111111"), []line{{text: "wait for me"}}, 1},
	} {
		t.Run(name, func(t *testing.T) {
			k := newWoken(t)
			first := k.at.Add(-20 * time.Hour)
			older := []line{{first.Add(4 * time.Second), follow}}
			for _, l := range c.more {
				older = append(older, line{first.Add(time.Minute), l.text})
			}
			if c.by != nil {
				k.sent = append([]sentTurn{{At: first, By: c.by, SHA256: sum(follow)}}, k.sent...)
			}
			k.facts(t)

			// The transcript as the newest retask found it: the older wake and
			// more than the ordinary read takes after it.
			const part = 512 << 10
			var body strings.Builder
			body.WriteString(transcriptLine(t, k.lines[0]))
			for _, l := range older {
				body.WriteString(transcriptLine(t, l))
			}
			for i := range activity.MaxRead/part + 2 {
				l := transcriptLine(t, line{first.Add(time.Hour + time.Duration(i)*time.Second), strings.Repeat("x", part)})
				body.WriteString(strings.ReplaceAll(l, `"human"`, `"peer"`))
			}
			path := k.w.TranscriptPath(k.w.Stopped)
			writeFile(t, path, body.String())

			// The entries in the order they were written, the newest resume's by
			// the hook's own rule for what it drops.
			if err := workspace.RemoveSessionState(k.w.Root, k.w.Stopped.ID); err != nil {
				t.Fatal(err)
			}
			hooked := first.Add(2 * time.Second)
			k.retask(t, first)
			k.hook(t, hooked)
			k.retask(t, k.at)
			res, err := activity.Scan(path, activity.MaxRead)
			if err != nil {
				t.Fatal(err)
			}
			now := k.at.Add(2 * time.Second)
			if err := workspace.AppendOutsideResume(t.Context(), k.w.Root, k.w.Stopped.ID, "test", now, func(st workspace.SessionState) []bool {
				return activity.Spent(res, now, sessionlist.ActivityLedger(st))
			}); err != nil {
				t.Fatal(err)
			}
			st, err := workspace.ReadSessionState(k.w.Root, k.w.Stopped.ID)
			if err != nil {
				t.Fatal(err)
			}
			if slices.ContainsFunc(st.Ledger, func(e workspace.LedgerEntry) bool { return e.At.Equal(hooked) }) {
				t.Fatal("the older resume's entry is still there")
			}

			writeFile(t, k.recordPath(), marshal(t, map[string]any{"session_id": k.w.Stopped.ID, "turns": k.sent}))
			writeFile(t, path, body.String()+transcriptLine(t, k.lines[1]))
			if held := removal.SessionKeeps(k.read(t, t.Context()), k.now); len(held) != c.held {
				t.Errorf("held by %+v, want %d", held, c.held)
			}
		})
	}
}

// The ledger keeps the newest 32 of niwa's own entries. A person's retask whose
// entry is gone for that still holds the instance by its turn, whether or not
// its resume entry is still there.
func TestRetaskAfterAPersonsWhoseEntryIsGone(t *testing.T) {
	for name, hooked := range map[string]bool{"resume entry kept": true, "resume entry gone": false} {
		t.Run(name, func(t *testing.T) {
			k := newWoken(t)
			if err := workspace.RemoveSessionState(k.w.Root, k.w.Stopped.ID); err != nil {
				t.Fatal(err)
			}
			first := k.at.Add(-20 * time.Hour)
			k.retask(t, first)
			if hooked {
				k.hook(t, first.Add(2*time.Second))
			}
			for i := range workspace.MaxLedgerEntries - 1 {
				k.retask(t, first.Add(time.Duration(i+1)*10*time.Minute))
			}
			k.retask(t, k.at)
			k.hook(t, k.at.Add(2*time.Second))
			st, err := workspace.ReadSessionState(k.w.Root, k.w.Stopped.ID)
			if err != nil {
				t.Fatal(err)
			}
			if slices.ContainsFunc(st.Ledger, func(e workspace.LedgerEntry) bool { return e.At.Equal(first) }) {
				t.Fatal("the person's retask is still in the ledger")
			}

			k.lines = []line{k.lines[0], {first.Add(4 * time.Second), "first follow-up"}, k.lines[1]}
			k.sent = append([]sentTurn{{At: first, By: map[string]string{"kind": "person", "evidence": "a terminal"}, SHA256: sum("first follow-up")}}, k.sent...)
			if held := k.holds(t); len(held) == 0 {
				t.Error("nothing holds the instance")
			}
		})
	}
}

// A person's turn holds the instance for its whole 72 hours, also when it shares
// a claim window with an older wake's turn that is past them.
func TestRetaskAtTheEdgeOfTheWindow(t *testing.T) {
	for name, c := range map[string]struct {
		typed time.Duration // the person's turn, before now
		held  int
	}{
		"just inside": {72*time.Hour - 2*time.Second, 1},
		"well past":   {72*time.Hour + 5*time.Minute, 0},
	} {
		t.Run(name, func(t *testing.T) {
			k := newWoken(t)
			if err := workspace.RemoveSessionState(k.w.Root, k.w.Stopped.ID); err != nil {
				t.Fatal(err)
			}
			typed := k.now.Add(-c.typed)
			older := typed.Add(-119 * time.Second)
			k.retask(t, older)
			k.retask(t, k.at)
			k.hook(t, k.at.Add(2*time.Second))
			k.lines = []line{k.lines[0], {older.Add(time.Second), "first follow-up"}, {typed, "wait for me"}, k.lines[1]}
			if held := k.holds(t); len(held) != c.held {
				t.Errorf("held by %+v, want %d", held, c.held)
			}
		})
	}
}

// Resume entries pair with wakes by time, so an agent's wake with no entry of
// its own can take the one of a person's wake right after it. The person's turn
// still holds the instance.
func TestRetaskThatTookTheNextResumesEntry(t *testing.T) {
	k := newWoken(t)
	if err := workspace.RemoveSessionState(k.w.Root, k.w.Stopped.ID); err != nil {
		t.Fatal(err)
	}
	next := k.at.Add(115 * time.Second)
	k.retask(t, k.at)
	k.retask(t, next)
	k.hook(t, next.Add(2*time.Second))
	k.lines = append(k.lines, line{next.Add(7 * time.Second), "one more thing"})
	if held := k.holds(t); len(held) != 1 {
		t.Errorf("held by %+v, want one keep", held)
	}
}

// A person who runs an agent's failed retask again within the claim window
// sends the same text. Their own record says so, and it holds the instance.
func TestRetaskAPersonRanAgain(t *testing.T) {
	k := newWoken(t)
	if err := workspace.RemoveSessionState(k.w.Root, k.w.Stopped.ID); err != nil {
		t.Fatal(err)
	}
	again := k.at.Add(time.Minute)
	k.retask(t, k.at)
	k.retask(t, again)
	k.hook(t, again.Add(2*time.Second))
	k.lines[1].at = again.Add(4 * time.Second)
	k.sent = append(k.sent, sentTurn{At: again, By: map[string]string{"kind": "person", "evidence": "a terminal"}, SHA256: sum(k.text)})
	if held := k.holds(t); len(held) != 1 {
		t.Errorf("held by %+v, want one keep", held)
	}
}

// A question the session asks between a pass's two looks holds the instance at
// the second one, though its transcript hasn't changed.
func TestRetaskQuestionBetweenTwoLooks(t *testing.T) {
	k := newWoken(t)
	k.facts(t)
	ctx := removalpass.WithRetaskReads(t.Context())
	if f := k.read(t, ctx)[0]; f.Apart == nil {
		t.Fatal("the first look lets nothing go")
	}
	k.job["needsAsk"] = map[string]any{"question": "which one?"}
	writeFile(t, k.w.JobPath(k.w.Stopped), marshal(t, k.job))
	if held := removal.SessionKeeps(k.read(t, ctx), k.now); len(held) != 1 {
		t.Errorf("held by %+v, want one keep", held)
	}
}
