package removal

import (
	"context"
	"strings"
	"testing"
	"time"
)

// A session made interactive at dispatch keeps an otherwise empty unit with a
// hold naming the session, dated 14 days after the mode was set and not due
// before then. The same unit with no session facts is let go.
func TestSessionModeKeepsAnIdleUnitWithALookAgainDate(t *testing.T) {
	set := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	now := set.Add(24 * time.Hour)
	p := Policy{Processes: &Listing{}, Now: now}
	bare := Unit{InstancePath: t.TempDir(), Liveness: LivenessGone}
	if v := Evaluate(context.Background(), bare, p); v.Kind != Reap {
		t.Fatalf("a unit with no session facts: verdict %s %+v; want reap", v.Kind, v.Checks)
	}

	held := Unit{InstancePath: t.TempDir(), Liveness: LivenessGone, Sessions: []SessionFacts{{
		ID:   "01a40000-0000-7000-8000-00000000dead",
		Mode: SessionMode{Value: "interactive", SetBy: "dispatch", SetAt: set},
	}}}
	v := Evaluate(context.Background(), held, p)
	first, _ := v.First()
	if v.Kind != Keep || len(v.Checks) != 1 || first.Name != CheckHold {
		t.Fatalf("verdict %s %+v; want one hold check", v.Kind, v.Checks)
	}
	if !strings.Contains(first.Evidence, "01a40000-0000-7000-8000-00000000dead") ||
		!strings.Contains(first.Evidence, "mode interactive, set by dispatch") {
		t.Errorf("evidence %q; want the session id and the mode", first.Evidence)
	}
	if want := set.Add(14 * 24 * time.Hour); !first.Review.Equal(want) || first.Due {
		t.Errorf("review %v, due %v; want %v, not due", first.Review, first.Due, want)
	}
	if strings.Contains(first.Evidence, "due") {
		t.Errorf("evidence %q says due before the review date", first.Evidence)
	}
}

// Only an interactive mode someone recorded keeps: auto, an unrecorded
// mode and an unreadable one (no value) don't.
func TestSessionModeThatDoesNotKeep(t *testing.T) {
	now := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	for _, m := range []SessionMode{
		{Value: "auto", SetBy: "dispatch", SetAt: now.Add(-time.Hour)},
		{Value: "interactive", SetBy: "not-recorded"},
		{},
	} {
		u := Unit{Sessions: []SessionFacts{{ID: "s", Mode: m}}}
		if keeps := sessionKeeps(u, Policy{Now: now}); len(keeps) != 0 {
			t.Errorf("mode %+v keeps: %+v", m, keeps)
		}
	}
}

// Keeps come in session id order, each with its own date, and a date past
// Now is shown due in the field and in words.
func TestSessionKeepsOrderAndDue(t *testing.T) {
	now := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	u := Unit{Sessions: []SessionFacts{
		{ID: "b", Mode: SessionMode{Value: "interactive", SetBy: "person", SetAt: now.Add(-time.Hour)}},
		{ID: "a", Mode: SessionMode{Value: "interactive", SetBy: "dispatch", SetAt: now.Add(-15 * 24 * time.Hour)}},
	}}
	keeps := sessionKeeps(u, Policy{Now: now})
	if len(keeps) != 2 || !strings.Contains(keeps[0].Evidence, "session a") || !strings.Contains(keeps[1].Evidence, "session b") {
		t.Fatalf("keeps %+v; want a then b", keeps)
	}
	if !keeps[0].Due || !strings.HasSuffix(keeps[0].Evidence, ", due") {
		t.Errorf("past its date: %+v; want due", keeps[0])
	}
	if keeps[1].Due {
		t.Errorf("inside its date: %+v; want not due", keeps[1])
	}
}

// keepNow is the fixed clock of the fact tables below.
var keepNow = time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

// An interactive mode set by a person and one set by an agent each keep the
// unit, the reason naming the setter, and a minute past the mode's set time
// plus 14 days the unit is still kept and the keep is due.
func TestSessionModeSetByAPersonOrAnAgentKeeps(t *testing.T) {
	set := keepNow.Add(-24 * time.Hour)
	review := set.Add(KeepReview)
	for _, setBy := range []string{"person", "agent"} {
		s := SessionFacts{ID: "01a50000-0000-7000-8000-0000000000m1", Mode: SessionMode{Value: "interactive", SetBy: setBy, SetAt: set}}
		for _, tc := range []struct {
			now time.Time
			due bool
		}{
			{keepNow, false},
			{review.Add(time.Minute), true},
		} {
			v := judge(t, tc.now, s)
			first, _ := v.First()
			if v.Kind != Keep || len(v.Checks) != 1 || first.Name != CheckHold {
				t.Fatalf("set by %s at %v: verdict %s %+v; want one hold check", setBy, tc.now, v.Kind, v.Checks)
			}
			if want := "mode interactive, set by " + setBy; !strings.Contains(first.Evidence, want) || !strings.Contains(first.Evidence, s.ID) {
				t.Errorf("set by %s: evidence %q; want the session id and %q", setBy, first.Evidence, want)
			}
			if !first.Review.Equal(review) || first.Due != tc.due {
				t.Errorf("set by %s at %v: review %v due %v; want %v due %v", setBy, tc.now, first.Review, first.Due, review, tc.due)
			}
		}
	}
}

// judge evaluates a unit holding sessions at now, with nothing else that
// keeps it, so the session facts alone decide the verdict.
func judge(t *testing.T, now time.Time, sessions ...SessionFacts) Verdict {
	t.Helper()
	u := Unit{InstancePath: t.TempDir(), Liveness: LivenessGone, Sessions: sessions}
	return Evaluate(context.Background(), u, Policy{Processes: &Listing{}, Now: now})
}

// baseline is the verdict of the same unit with no session facts at all.
func baseline(t *testing.T, now time.Time) Kind {
	t.Helper()
	return judge(t, now).Kind
}

// A wait record keeps the unit, naming the session and the reason, dated 14
// days after it was set; a minute past that it still keeps and is due.
func TestSessionWaitKeepsWithItsDate(t *testing.T) {
	set := keepNow.Add(-24 * time.Hour)
	review := set.Add(KeepReview)
	s := SessionFacts{ID: "01a50000-0000-7000-8000-0000000000w1", Wait: SessionWait{Present: true, Reason: "needs the release token", SetAt: set}}
	for _, tc := range []struct {
		now time.Time
		due bool
	}{
		{review.Add(-time.Minute), false},
		{review.Add(time.Minute), true},
	} {
		v := judge(t, tc.now, s)
		first, _ := v.First()
		if v.Kind != Keep || len(v.Checks) != 1 || first.Name != CheckHold {
			t.Fatalf("at %v: verdict %s %+v; want one hold check", tc.now, v.Kind, v.Checks)
		}
		if !strings.Contains(first.Evidence, s.ID) || !strings.Contains(first.Evidence, `"needs the release token"`) {
			t.Errorf("evidence %q; want the session id and the reason", first.Evidence)
		}
		if !first.Review.Equal(review) || first.Due != tc.due {
			t.Errorf("at %v: review %v due %v; want %v due %v", tc.now, first.Review, first.Due, review, tc.due)
		}
	}
}

// A person's turn keeps for 72 hours after it: a minute inside the window
// keeps, dated at its end and not due; a minute outside it is the baseline.
func TestSessionActivityWindow(t *testing.T) {
	inside := keepNow.Add(-ActivityWindow + time.Minute)
	v := judge(t, keepNow, SessionFacts{ID: "s", Activity: inside})
	first, _ := v.First()
	if v.Kind != Keep || len(v.Checks) != 1 {
		t.Fatalf("a minute inside: verdict %s %+v; want kept", v.Kind, v.Checks)
	}
	if !strings.Contains(first.Evidence, "session s") || !strings.Contains(first.Evidence, inside.Format(time.RFC3339)) {
		t.Errorf("evidence %q; want the session and the turn's time", first.Evidence)
	}
	if want := inside.Add(ActivityWindow); !first.Review.Equal(want) || first.Due {
		t.Errorf("review %v due %v; want %v, not due", first.Review, first.Due, want)
	}
	outside := keepNow.Add(-ActivityWindow - time.Minute)
	if got, want := judge(t, keepNow, SessionFacts{ID: "s", Activity: outside}).Kind, baseline(t, keepNow); got != want {
		t.Errorf("a minute outside: verdict %s; want the baseline %s", got, want)
	}
}

// An unattributed turn keeps for 72 hours after it, as a person's does, with
// its own line: a minute inside the window keeps, dated at its end and not
// due; a minute outside it is the baseline.
func TestSessionUnattributedWindow(t *testing.T) {
	inside := keepNow.Add(-ActivityWindow + time.Minute)
	v := judge(t, keepNow, SessionFacts{ID: "s", UnattributedActivity: inside})
	if v.Kind != Keep || len(v.Checks) != 1 {
		t.Fatalf("a minute inside: verdict %s %+v; want kept", v.Kind, v.Checks)
	}
	first, _ := v.First()
	want := "held by session s: an unattributed turn at " + inside.UTC().Format(time.RFC3339) +
		"; look again " + inside.Add(ActivityWindow).UTC().Format(time.RFC3339)
	if first.Evidence != want {
		t.Errorf("evidence %q; want %q", first.Evidence, want)
	}
	if strings.Contains(first.Evidence, "a person") {
		t.Errorf("evidence %q names a person for an unattributed turn", first.Evidence)
	}
	if !first.Review.Equal(inside.Add(ActivityWindow)) || first.Due {
		t.Errorf("review %v due %v; want %v, not due", first.Review, first.Due, inside.Add(ActivityWindow))
	}
	outside := keepNow.Add(-ActivityWindow - time.Minute)
	if got, want := judge(t, keepNow, SessionFacts{ID: "s", UnattributedActivity: outside}).Kind, baseline(t, keepNow); got != want {
		t.Errorf("a minute outside: verdict %s; want the baseline %s", got, want)
	}
	// A deleted session's unattributed turn keeps nothing, as its other
	// facts don't.
	if got, want := judge(t, keepNow, SessionFacts{ID: "s", Deleted: true, UnattributedActivity: inside}).Kind, baseline(t, keepNow); got != want {
		t.Errorf("deleted: verdict %s; want the baseline %s", got, want)
	}
}

// A person's turn and an unattributed turn each keep with their own line,
// the person's first; a future-dated unattributed turn keeps, due at once,
// as a future-dated person's turn does.
func TestSessionUnattributedBesideAPersonsTurn(t *testing.T) {
	person := keepNow.Add(-2 * time.Hour)
	unattributed := keepNow.Add(-time.Hour)
	keeps := SessionKeeps([]SessionFacts{{ID: "s", Activity: person, UnattributedActivity: unattributed}}, keepNow)
	if len(keeps) != 2 ||
		!strings.Contains(keeps[0].Evidence, "a person was active at "+person.UTC().Format(time.RFC3339)) ||
		!strings.Contains(keeps[1].Evidence, "an unattributed turn at "+unattributed.UTC().Format(time.RFC3339)) {
		t.Fatalf("keeps %+v; want the person's line, then the unattributed one", keeps)
	}
	future := keepNow.Add(time.Hour)
	keeps = SessionKeeps([]SessionFacts{{ID: "s", UnattributedActivity: future}}, keepNow)
	if len(keeps) != 1 || !keeps[0].Due || !keeps[0].Review.IsZero() {
		t.Fatalf("keeps %+v; want one undated keep, due", keeps)
	}
}

// An unattributed turn that can't be read keeps with an undated line, due at
// once, after the dated unattributed line; a deleted session's keeps nothing.
func TestSessionUnattributedUnreadableKeeps(t *testing.T) {
	v := judge(t, keepNow, SessionFacts{ID: "s", UnattributedUnreadable: true})
	if v.Kind != Keep || len(v.Checks) != 1 {
		t.Fatalf("verdict %s %+v; want kept", v.Kind, v.Checks)
	}
	first, _ := v.First()
	if want := "session s: its unattributed turn can't be read; no date to look again, due"; first.Evidence != want || !first.Due || !first.Review.IsZero() {
		t.Errorf("keep %+v; want %q, undated and due", first, want)
	}
	at := keepNow.Add(-time.Hour)
	keeps := SessionKeeps([]SessionFacts{{ID: "s", UnattributedActivity: at, UnattributedUnreadable: true}}, keepNow)
	if len(keeps) != 2 || !strings.Contains(keeps[0].Evidence, "an unattributed turn at") || !strings.Contains(keeps[1].Evidence, "can't be read") {
		t.Errorf("keeps %+v; want the dated line, then the unreadable one", keeps)
	}
	if got, want := judge(t, keepNow, SessionFacts{ID: "s", Deleted: true, UnattributedUnreadable: true}).Kind, baseline(t, keepNow); got != want {
		t.Errorf("deleted: verdict %s; want the baseline %s", got, want)
	}
}

// LatestActivity is the later of the person's and the unattributed turn when
// there is no uncounted entry, so either voids a mark.
func TestSessionLatestActivity(t *testing.T) {
	early, late := keepNow.Add(-2*time.Hour), keepNow.Add(-time.Hour)
	for name, c := range map[string]struct {
		s    SessionFacts
		want time.Time
	}{
		"neither":               {SessionFacts{}, time.Time{}},
		"person only":           {SessionFacts{Activity: early}, early},
		"unattributed only":     {SessionFacts{UnattributedActivity: early}, early},
		"unattributed is later": {SessionFacts{Activity: early, UnattributedActivity: late}, late},
		"person is later":       {SessionFacts{Activity: late, UnattributedActivity: early}, late},
	} {
		if got := c.s.LatestActivity(); !got.Equal(c.want) {
			t.Errorf("%s: %v; want %v", name, got, c.want)
		}
	}
}

// Facts that never keep leave the baseline verdict: activity that is none or
// unknown (zero), an interactive mode nobody recorded, and every fact of a
// deleted session.
func TestSessionFactsThatDoNotKeep(t *testing.T) {
	want := baseline(t, keepNow)
	for name, s := range map[string]SessionFacts{
		"no activity":  {ID: "s"},
		"not-recorded": {ID: "s", Mode: SessionMode{Value: "interactive", SetBy: "not-recorded"}},
		"deleted": {ID: "s", Deleted: true,
			Mode:     SessionMode{Value: "interactive", SetBy: "dispatch", SetAt: keepNow.Add(-time.Hour)},
			Wait:     SessionWait{Present: true, Reason: "r", SetAt: keepNow.Add(-time.Hour)},
			Activity: keepNow.Add(-time.Hour)},
	} {
		if got := judge(t, keepNow, s).Kind; got != want {
			t.Errorf("%s: verdict %s; want the baseline %s", name, got, want)
		}
	}
}

// A deleted session beside a stopped one holding a wait record: the unit is
// kept for the second session only.
func TestSessionDeletedBesideAWaitingSession(t *testing.T) {
	v := judge(t, keepNow,
		SessionFacts{ID: "a", Deleted: true, Mode: SessionMode{Value: "interactive", SetBy: "person", SetAt: keepNow.Add(-time.Hour)}, Activity: keepNow.Add(-time.Hour)},
		SessionFacts{ID: "b", Wait: SessionWait{Present: true, Reason: "r", SetAt: keepNow.Add(-time.Hour)}},
	)
	if v.Kind != Keep || len(v.Checks) != 1 || !strings.Contains(v.Checks[0].Evidence, "session b") || strings.Contains(v.Checks[0].Evidence, "session a") {
		t.Fatalf("verdict %s %+v; want one keep naming only session b", v.Kind, v.Checks)
	}
}

// A record that is there but can't be read keeps, names the record, has no
// date and is due.
func TestSessionUnreadableRecordsKeep(t *testing.T) {
	for name, tc := range map[string]struct {
		s    SessionFacts
		word string
	}{
		"mode": {SessionFacts{ID: "s", Mode: SessionMode{Unreadable: true}}, "mode record"},
		"wait": {SessionFacts{ID: "s", Wait: SessionWait{Unreadable: true}}, "wait record"},
	} {
		v := judge(t, keepNow, tc.s)
		first, _ := v.First()
		if v.Kind != Keep || len(v.Checks) != 1 {
			t.Fatalf("%s: verdict %s %+v; want kept", name, v.Kind, v.Checks)
		}
		if !strings.Contains(first.Evidence, tc.word) || !first.Review.IsZero() || !first.Due {
			t.Errorf("%s: %+v; want the %s named, no date, due", name, first, tc.word)
		}
	}
}

// A wait, mode or activity time more than five minutes after Now, and a zero
// set time, keep with no date and due; four minutes after Now is clock skew,
// not a future date.
func TestSessionUntrustworthyTimes(t *testing.T) {
	for _, d := range []time.Duration{6 * time.Minute} {
		at := keepNow.Add(d)
		for name, s := range map[string]SessionFacts{
			"wait":     {ID: "s", Wait: SessionWait{Present: true, Reason: "r", SetAt: at}},
			"mode":     {ID: "s", Mode: SessionMode{Value: "interactive", SetBy: "agent", SetAt: at}},
			"activity": {ID: "s", Activity: at},
		} {
			c := sessionKeeps(Unit{Sessions: []SessionFacts{s}}, Policy{Now: keepNow})
			if len(c) != 1 || !c[0].Review.IsZero() || !c[0].Due {
				t.Errorf("%s %v after Now: %+v; want one keep, no date, due", name, d, c)
			}
		}
	}
	skew := keepNow.Add(4 * time.Minute)
	for name, s := range map[string]SessionFacts{
		"wait":     {ID: "s", Wait: SessionWait{Present: true, Reason: "r", SetAt: skew}},
		"mode":     {ID: "s", Mode: SessionMode{Value: "interactive", SetBy: "agent", SetAt: skew}},
		"activity": {ID: "s", Activity: skew},
	} {
		c := sessionKeeps(Unit{Sessions: []SessionFacts{s}}, Policy{Now: keepNow})
		if len(c) != 1 || c[0].Review.IsZero() || c[0].Due {
			t.Errorf("%s 4m after Now: %+v; want a dated keep, not due", name, c)
		}
	}
	for name, s := range map[string]SessionFacts{
		"wait": {ID: "s", Wait: SessionWait{Present: true, Reason: "r"}},
		"mode": {ID: "s", Mode: SessionMode{Value: "interactive", SetBy: "dispatch"}},
	} {
		c := sessionKeeps(Unit{Sessions: []SessionFacts{s}}, Policy{Now: keepNow})
		if len(c) != 1 || !c[0].Review.IsZero() || !c[0].Due {
			t.Errorf("%s with a zero set time: %+v; want one keep, no date, due", name, c)
		}
	}
}

// With a zero Now every fact that would keep at some time keeps, each due:
// an old activity time included, since it kept once.
func TestSessionZeroNowKeepsEveryFactDue(t *testing.T) {
	long := keepNow.Add(-30 * 24 * time.Hour)
	s := SessionFacts{ID: "s",
		Mode:     SessionMode{Value: "interactive", SetBy: "dispatch", SetAt: long},
		Wait:     SessionWait{Present: true, Reason: "r", SetAt: long},
		Activity: long,
	}
	c := sessionKeeps(Unit{Sessions: []SessionFacts{s}}, Policy{})
	if len(c) != 3 {
		t.Fatalf("keeps %+v; want mode, wait and activity", c)
	}
	for _, k := range c {
		if !k.Due || !k.Review.IsZero() {
			t.Errorf("keep %+v; want due with no date", k)
		}
	}
}

// Two sessions list their keeps by session id, each with its own date; a
// session with no facts adds nothing. One session's keeps come in the order
// mode, wait, activity, unreadable records.
func TestSessionKeepsAcrossSessionsAndKinds(t *testing.T) {
	v := judge(t, keepNow,
		SessionFacts{ID: "a"},
		SessionFacts{ID: "b", Wait: SessionWait{Present: true, Reason: "r", SetAt: keepNow.Add(-time.Hour)}},
	)
	if v.Kind != Keep || len(v.Checks) != 1 || !strings.Contains(v.Checks[0].Evidence, "session b: waiting") {
		t.Fatalf("one session with no facts: %s %+v; want one wait keep for b", v.Kind, v.Checks)
	}

	modeSet, waitSet := keepNow.Add(-2*time.Hour), keepNow.Add(-3*time.Hour)
	v = judge(t, keepNow,
		SessionFacts{ID: "b", Wait: SessionWait{Present: true, Reason: "r", SetAt: waitSet}},
		SessionFacts{ID: "a", Mode: SessionMode{Value: "interactive", SetBy: "person", SetAt: modeSet}},
	)
	if len(v.Checks) != 2 || !strings.Contains(v.Checks[0].Evidence, "session a: mode") || !strings.Contains(v.Checks[1].Evidence, "session b: waiting") {
		t.Fatalf("checks %+v; want a's mode keep, then b's wait keep", v.Checks)
	}
	if !v.Checks[0].Review.Equal(modeSet.Add(KeepReview)) || !v.Checks[1].Review.Equal(waitSet.Add(KeepReview)) {
		t.Errorf("reviews %v, %v; want each session's own date", v.Checks[0].Review, v.Checks[1].Review)
	}

	all := sessionKeeps(Unit{Sessions: []SessionFacts{{ID: "s",
		Mode:     SessionMode{Value: "interactive", SetBy: "dispatch", SetAt: modeSet},
		Wait:     SessionWait{Present: true, Reason: "r", SetAt: waitSet, Unreadable: false},
		Activity: keepNow.Add(-time.Hour),
	}, {ID: "t", Mode: SessionMode{Unreadable: true}, Wait: SessionWait{Unreadable: true}}}}, Policy{Now: keepNow})
	words := []string{"session s: mode", "session s: waiting", "session s: a person was active", "session t: its mode record", "session t: its wait record"}
	// A wait record behind a launch store directory niwa refuses keeps the
	// unit the same way, and its keep names the directory and the way out.
	refusal := "/w/.niwa-launch/held is a symbolic link, and niwa won't read or write through it; remove the link"
	refused := sessionKeeps(Unit{Sessions: []SessionFacts{{ID: "u", Wait: SessionWait{Unreadable: true, Refused: refusal}}}}, Policy{Now: keepNow})
	if len(refused) != 1 || !refused[0].Due || !strings.Contains(refused[0].Evidence, "session u: its wait record can't be read: "+refusal) {
		t.Errorf("keeps %+v; want one due keep naming the refused directory", refused)
	}
	if len(all) != len(words) {
		t.Fatalf("keeps %+v; want %d", all, len(words))
	}
	for i, w := range words {
		if !strings.Contains(all[i].Evidence, w) {
			t.Errorf("keep %d %q; want %q", i, all[i].Evidence, w)
		}
	}
}
