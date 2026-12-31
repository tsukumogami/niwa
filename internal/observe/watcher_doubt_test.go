package observe

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"
)

// A session left alone over a turn in doubt says so on its decision line's
// detail. These tests are about when a stop's line is written for it.

// doubtful has the rig read the person's activity as unknown because of d.
func (r *stopRig) doubtful(d Doubt) {
	r.facts.LastPersonActivity, r.facts.PersonDoubt = Fact[time.Time]{}, d
}

// details are the details of the stop lines so far.
func (r *stopRig) details() []string {
	r.t.Helper()
	_, stops := splitStopLines(decisionLines(r.t, r.home, sessA))
	out := []string{}
	for _, l := range stops {
		if l["reason"] != string(WhyActivityUnreadable) {
			r.t.Fatalf("line = %v, want activity-unreadable", l)
		}
		d, _ := l["detail"].(string)
		out = append(out, d)
	}
	return out
}

func (r *stopRig) wantDetails(want ...string) {
	r.t.Helper()
	if got := r.details(); !reflect.DeepEqual(got, want) {
		r.t.Fatalf("details = %q, want %q", got, want)
	}
}

// The reason stays activity-unreadable all along. A line is written when what
// is behind it changes, and none while that stays.
func TestAStopsLineFollowsTheTurnInDoubt(t *testing.T) {
	const first, second = string(DoubtTurn), string(DoubtOldID)
	r := newStopRig(t)
	at := limitAt
	twice := func() {
		t.Helper()
		for range 2 {
			at = at.Add(2 * time.Minute)
			r.at(at)
		}
	}
	r.doubtful("")
	twice()
	r.wantDetails("")
	r.doubtful(DoubtTurn)
	twice()
	r.wantDetails("", first)
	r.doubtful(DoubtOldID)
	twice()
	r.wantDetails("", first, second)
	r.doubtful("")
	twice()
	r.wantDetails("", first, second, "")
}

// The last text isn't in the kept state, so a watcher that starts writes the
// line once more and then none. That moves nothing the summary counts. A line
// with a reason no turn in doubt can be behind isn't written again.
func TestARestartWritesTheTurnInDoubtOnce(t *testing.T) {
	for _, d := range []Doubt{"", DoubtTurn, DoubtOldID} {
		t.Run(string(d), func(t *testing.T) {
			r := newStopRig(t)
			r.doubtful(d)
			r.at(limitAt.Add(2 * time.Minute))
			before, removed := withoutDecisions(t, r.home)
			if removed != 1 {
				t.Fatalf("%d decision lines before the restart, want 1", removed)
			}
			state, err := json.Marshal(r.kept())
			if err != nil {
				t.Fatal(err)
			}
			r.restart()
			for i := range 3 {
				r.at(limitAt.Add(time.Duration(4+2*i) * time.Minute))
			}
			r.wantDetails(string(d), string(d))
			bare, _ := withoutDecisions(t, r.home)
			with, err := ReadSummary(r.home)
			if err != nil {
				t.Fatal(err)
			}
			without, err := ReadSummary(bare)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(with, without) {
				t.Errorf("the lines moved the summary: %+v, without them %+v", with, without)
			}
			was, err := ReadSummary(before)
			if err != nil {
				t.Fatal(err)
			}
			if with.Stops != was.Stops {
				t.Errorf("%d stops after the restart, %d before", with.Stops, was.Stops)
			}
			if now, err := json.Marshal(r.kept()); err != nil || string(now) != string(state) {
				t.Errorf("the kept state is %s (%v), want %s", now, err, state)
			}
		})
	}
	r := newStopRig(t)
	r.at(limitAt.Add(2 * time.Minute))
	r.restart()
	r.at(limitAt.Add(4 * time.Minute))
	r.want(beforeReset)
}

// What the workspace's mode command said stays on the line, after the text.
func TestTheTurnInDoubtComesBeforeTheCommandsReason(t *testing.T) {
	r := newStopRig(t)
	r.doubtful(DoubtTurn)
	r.mode = func(bool, time.Time) ModeAnswer {
		return ModeAnswer{Configured: true, FinalSay: true, Mode: ModeAuto, Command: "/opt/mode", Detail: "the desk is empty"}
	}
	r.at(limitAt.Add(2 * time.Minute))
	r.wantDetails(string(DoubtTurn) + "; the desk is empty")
	if l := r.last(); l["question"] != QuestionMode || l["command"] != "/opt/mode" {
		t.Errorf("line = %v, want the command still named", l)
	}
}

// The text goes with the fact the reason is about, and only while that fact is
// what couldn't be read.
func TestTheTextGoesWithTheFactThatDecided(t *testing.T) {
	f := readFacts()
	f.PersonDoubt, f.UnattributedDoubt = DoubtTurn, DoubtOldID
	for _, reason := range []DecisionReason{WhyActivityUnreadable, WhyUnattributedUnreadable, WhyTurnInDoubt, WhyPersonActive} {
		if d := f.DoubtFor(reason); d != "" {
			t.Errorf("%s with both facts read gives %q, want nothing", reason, d)
		}
	}
	f.LastUnattributedActivity = Fact[time.Time]{}
	in := DecideInput{Class: ClassPermissionPrompt, Facts: f, StateOK: true, HostOK: true, Now: limitAt, FirstSeen: limitAt.Add(-DialogWait)}
	if _, why := Decide(in); f.DoubtFor(why) != DoubtOldID {
		t.Errorf("%s gives %q, want the unattributed turn's", why, f.DoubtFor(why))
	}
	f.LastPersonActivity = Fact[time.Time]{}
	in.Facts = f
	if _, why := Decide(in); f.DoubtFor(why) != DoubtTurn {
		t.Errorf("%s gives %q, want the person's", why, f.DoubtFor(why))
	}
	f.PersonDoubt = ""
	in.Facts = f
	if _, why := Decide(in); f.DoubtFor(why) != "" {
		t.Errorf("%s gives %q, want nothing: the person's activity couldn't be read", why, f.DoubtFor(why))
	}
	in.Facts.Mode = Fact[string]{}
	if _, why := Decide(in); in.Facts.DoubtFor(why) != "" {
		t.Errorf("%s gives %q, want nothing", why, in.Facts.DoubtFor(why))
	}
}
