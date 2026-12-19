package removal

import (
	"context"
	"testing"
	"time"
)

const kotoKeepSession = "01a40000-0000-7000-8000-00000000c0de"

// kotoKeepChecks evaluates an otherwise empty, gone unit whose one session has
// the koto wait w, and returns its checks.
func kotoKeepChecks(t *testing.T, w KotoWait, keep time.Duration, now time.Time) Verdict {
	t.Helper()
	u := Unit{InstancePath: t.TempDir(), Liveness: LivenessGone, Sessions: []SessionFacts{{ID: kotoKeepSession, KotoWait: w}}}
	return Evaluate(context.Background(), u, Policy{Processes: &Listing{}, Now: now, WaitKeep: keep})
}

// One keep, checked whole: its class, evidence, review and due.
func wantOneKeep(t *testing.T, v Verdict, class KeepClass, evidence string, review time.Time, due bool) {
	t.Helper()
	first, _ := v.First()
	if v.Kind != Keep || len(v.Checks) != 1 || first.Name != CheckHold {
		t.Fatalf("verdict %s %+v; want keep with one hold check", v.Kind, v.Checks)
	}
	if first.Class != class || first.Evidence != evidence || !first.Review.Equal(review) || first.Due != due {
		t.Fatalf("keep %v %q review %v due %v;\nwant %v %q review %v due %v", first.Class, first.Evidence, first.Review, first.Due, class, evidence, review, due)
	}
}

func TestKotoWaitInEffectKeepsUntilItsTimeItem(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	at := now.Add(72 * time.Hour)
	w := KotoWait{State: KotoWaitInEffect, WaitID: "w-0123456789ab", HasTime: true, TimeAt: at, RecordedAt: now.Add(-time.Hour)}
	held := "held by session " + kotoKeepSession + ": waits on koto (w-0123456789ab)"

	// A time item in the future is the date, trusted as given.
	wantOneKeep(t, kotoKeepChecks(t, w, 0, now), KeepHeld, held+"; look again 2026-12-21T12:00:00Z", at, false)
	// Past it the keep still keeps, and says it's due.
	wantOneKeep(t, kotoKeepChecks(t, w, 0, at.Add(time.Minute)), KeepHeld, held+"; look again 2026-12-21T12:00:00Z, due", at, true)
	// A time item whose time didn't parse gives no date.
	w.TimeBad = true
	wantOneKeep(t, kotoKeepChecks(t, w, 0, now), KeepHeld, held+"; no date to look again, due", time.Time{}, true)
}

func TestKotoWaitInEffectWithNoTimeItemKeepsFromItsRecordedTime(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	rec := now.Add(-24 * time.Hour)
	w := KotoWait{State: KotoWaitInEffect, WaitID: "w-0123456789ab", RecordedAt: rec}
	held := "held by session " + kotoKeepSession + ": waits on koto (w-0123456789ab)"

	// No wait_keep: KeepReview, 14 days.
	review := rec.Add(KeepReview)
	wantOneKeep(t, kotoKeepChecks(t, w, 0, now), KeepHeld, held+"; look again "+review.Format(time.RFC3339), review, false)
	// A wait_keep of 12 hours: past it, due and still kept.
	short := rec.Add(12 * time.Hour)
	wantOneKeep(t, kotoKeepChecks(t, w, 12*time.Hour, now), KeepHeld, held+"; look again "+short.Format(time.RFC3339)+", due", short, true)
	// A missing recorded time gives no date.
	w.RecordedAt = time.Time{}
	wantOneKeep(t, kotoKeepChecks(t, w, 0, now), KeepHeld, held+"; no date to look again, due", time.Time{}, true)
}

func TestKotoWaitCantTellKeepsAsCouldNotCheck(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	w := KotoWait{State: KotoWaitCantTell, Reason: "the waits command timed out", AskedAt: now}
	review := now.Add(AnswerReview)
	wantOneKeep(t, kotoKeepChecks(t, w, 0, now), KeepCouldNotCheck,
		"session "+kotoKeepSession+": its koto wait can't be read (the waits command timed out); look again "+review.Format(time.RFC3339), review, false)
}

func TestKotoWaitNoneOrDeletedKeepsNothing(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	if v := kotoKeepChecks(t, KotoWait{}, 0, now); v.Kind != Reap {
		t.Fatalf("no wait: verdict %s %+v; want reap", v.Kind, v.Checks)
	}
	u := Unit{InstancePath: t.TempDir(), Liveness: LivenessGone, Sessions: []SessionFacts{{
		ID: kotoKeepSession, Deleted: true, KotoWait: KotoWait{State: KotoWaitInEffect, WaitID: "w-0123456789ab"},
	}}}
	if v := Evaluate(context.Background(), u, Policy{Processes: &Listing{}, Now: now}); v.Kind != Reap {
		t.Fatalf("deleted session: verdict %s %+v; want reap", v.Kind, v.Checks)
	}
}

// The koto wait keep composes with the other session keeps: each prints its
// own line, and either alone keeps the unit.
func TestKotoWaitKeepsBesideAWaitRecord(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	u := Unit{InstancePath: t.TempDir(), Liveness: LivenessGone, Sessions: []SessionFacts{{
		ID:       kotoKeepSession,
		Wait:     SessionWait{Present: true, Reason: "needs the token", SetAt: now.Add(-time.Hour)},
		KotoWait: KotoWait{State: KotoWaitInEffect, WaitID: "w-0123456789ab", HasTime: true, TimeAt: now.Add(time.Hour)},
	}}}
	v := Evaluate(context.Background(), u, Policy{Processes: &Listing{}, Now: now})
	if v.Kind != Keep || len(v.Checks) != 2 {
		t.Fatalf("verdict %s %+v; want keep with two checks", v.Kind, v.Checks)
	}
}
