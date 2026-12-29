package removalpass

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/sessionhold"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/testutil/holderstub"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The passes niwa runs by itself leave an instance alone while a program has its
// session open, or may have. In each test the free twin shows that the same step
// takes an instance nobody has open.

// deleteJobs deletes both sessions' job entries, as when a person deleted the
// sessions in Claude Code. A pass then takes their instances without a mark.
func (p *openPair) deleteJobs(t *testing.T) {
	t.Helper()
	p.deleteJob(t, heldSession)
	p.deleteJob(t, otherSession)
}

func (f *heldFixture) jobEntryPath(session string) string {
	return filepath.Join(f.jobsDir(), session[:8])
}

func (f *heldFixture) deleteJob(t *testing.T, session string) {
	t.Helper()
	must(t, os.RemoveAll(f.jobEntryPath(session)))
}

func (f *heldFixture) mapping(session string) string {
	return filepath.Join(workspace.SessionsDir(f.root), session+".json")
}

// wantOnlyKept checks that the kept instance and its records are as they were,
// and that the free one is gone with its session record.
func (p *openPair) wantOnlyKept(t *testing.T, before map[string]string, out string) {
	t.Helper()
	if p.there(t, p.free) || p.there(t, p.mapping(otherSession)) {
		t.Errorf("the free twin or its session record stayed, so this shows nothing\n%s", out)
	}
	if !p.there(t, p.kept) {
		t.Fatalf("the instance whose session is open went\n%s", out)
	}
	if !p.there(t, p.mapping(heldSession)) {
		t.Errorf("its session record went\n%s", out)
	}
	// A removal that turned back wrote the marker twice. Its state is read here.
	if state, err := workspace.LoadState(p.kept); err != nil || !state.IsReady() {
		t.Errorf("its marker isn't as it was: %+v, %v", state, err)
	}
	marker := filepath.Join(p.kept, workspace.StateDir, workspace.StateFile)
	if c := changed(before, contents(t, p.kept)); len(c) != 0 && !slices.Equal(c, []string{marker}) {
		t.Errorf("the pass changed %v\n%s", c, out)
	}
}

// keptReason is the reason the pass gave for keeping the instance.
func keptReason(t *testing.T, res PassResult, instance string) string {
	t.Helper()
	for _, k := range res.Kept {
		if k.Name == filepath.Base(instance) {
			return k.Reason
		}
	}
	t.Errorf("the pass gave no kept line for %s: %+v", filepath.Base(instance), res.Kept)
	return ""
}

func wantWord(t *testing.T, reason, word string) {
	t.Helper()
	if !strings.HasPrefix(reason, word+": ") {
		t.Errorf("the reason %q doesn't start with %q", reason, word)
	}
}

// overYes makes every stopped session's work over, so a pass marks and removes
// its instance.
const overYes = "[session.over]\ncommand = \"exit 0\"\n"

func TestOpenPass_AnActingPassKeepsIt(t *testing.T) {
	for state, word := range openStates {
		for _, entry := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, job entry there %v", state, entry), func(t *testing.T) {
				p := newOpenPair(t, state)
				p.configure(t, overYes)
				if !entry {
					p.deleteJob(t, heldSession)
				}
				before := contents(t, p.kept)
				res, out := p.pass(t, PassActAll, time.Now())
				p.wantOnlyKept(t, before, out)
				if p.there(t, p.jobEntryPath(heldSession)) != entry {
					t.Errorf("the pass changed its job entry\n%s", out)
				}
				if entry {
					// A stopped session's instance is kept by not being marked.
					i := slices.IndexFunc(res.Over, func(o UnitOver) bool { return o.InstancePath == p.kept })
					if i < 0 || res.Over[i].Asked {
						t.Fatalf("the over question: %+v", res.Over)
					}
					wantWord(t, res.Over[i].Skipped, word)
				} else {
					wantWord(t, keptReason(t, res, p.kept), word)
				}

				p.holder.End()
				if _, out := p.pass(t, PassActAll, time.Now()); p.there(t, p.kept) || p.there(t, p.mapping(heldSession)) {
					t.Errorf("the instance or its session record stayed after the session was closed\n%s", out)
				}
			})
		}
	}
}

// A pass that only judges is what a verdict, the list a refused launch prints
// and the question about one instance run.
func TestOpenPass_AVerdictKeepsIt(t *testing.T) {
	for state, word := range openStates {
		t.Run(state, func(t *testing.T) {
			p := newOpenPair(t, state)
			p.deleteJobs(t)
			want := func(verdicts []UnitVerdict, instance string, kind removal.Kind) {
				t.Helper()
				i := slices.IndexFunc(verdicts, func(v UnitVerdict) bool { return v.Name == filepath.Base(instance) })
				if i < 0 || !verdicts[i].Reached || verdicts[i].Verdict.Kind != kind {
					t.Fatalf("the verdicts are %+v; want %v for %s", verdicts, kind, instance)
				}
				if kind == removal.Keep {
					c, _ := verdicts[i].Verdict.First()
					if c.Name != removal.CheckHold {
						t.Errorf("the check is %+v", c)
					}
					wantWord(t, c.Evidence, word)
				}
			}
			res, _ := p.pass(t, PassVerdictOnly, time.Now())
			want(res.Verdicts, p.kept, removal.Keep)
			want(res.Verdicts, p.free, removal.Reap)
			for instance, kind := range map[string]removal.Kind{p.kept: removal.Keep, p.free: removal.Reap} {
				one, _, err := Verdicts(t.Context(), p.root, PassScope{JobsDir: p.jobsDir(), Instance: filepath.Base(instance),
					NoPullLookups: true, Out: io.Discard, Grace: &sessionlist.GraceWarning{Out: io.Discard}})
				must(t, err)
				want(one, instance, kind)
			}
		})
	}
}

// An instance whose session mapping is gone falls to the backstop. Its launch
// record still names the session.
func TestOpenPass_TheBackstopKeepsIt(t *testing.T) {
	for state, word := range openStates {
		t.Run(state, func(t *testing.T) {
			p := newOpenPair(t, state)
			p.deleteJobs(t)
			must(t, workspace.DeleteSessionMapping(p.root, heldSession))
			must(t, workspace.DeleteSessionMapping(p.root, otherSession))
			res, out := p.pass(t, PassActAll, p.pastTheWait())
			if !p.there(t, p.kept) || p.there(t, p.free) {
				t.Fatalf("kept there %v, free there %v\n%s", p.there(t, p.kept), p.there(t, p.free), out)
			}
			wantWord(t, keptReason(t, res, p.kept), word)
		})
	}
}

// A command that takes one unit by name goes through the same pass.
func TestOpenPass_ANamedUnitIsKept(t *testing.T) {
	for state, word := range openStates {
		t.Run(state, func(t *testing.T) {
			p := newOpenPair(t, state)
			p.deleteJobs(t)
			a := &PassActor{Ctx: t.Context(), Root: p.root, JobsDir: p.jobsDir(), Now: time.Now(), LockHolder: "test", Out: io.Discard, Grace: &sessionlist.GraceWarning{Out: io.Discard}}
			a.Setup(t.Context(), []string{p.kept, p.free})
			defer a.Close()
			for instance, session := range map[string]string{p.kept: heldSession, p.free: otherSession} {
				mapping, err := workspace.ReadSessionMapping(p.root, session)
				must(t, err)
				take := a.TakeUnit(PassUnit{ReapTarget: ReapTarget{SessionID: session, InstancePath: instance, Agent: "claude", Mapping: mapping}},
					UnitSteps{Gate: NewRemovalGate(p.root, RemoveStepReap, io.Discard), ByName: true})
				if free := instance == p.free; take.Reaped != free || p.there(t, instance) == free {
					t.Errorf("%s: %+v", filepath.Base(instance), take.Outcome)
				} else if !free {
					wantWord(t, take.Outcome.Reason, word)
				}
			}
		})
	}
}

func TestOpenPass_ALeftoverIsKept(t *testing.T) {
	for state, word := range openStates {
		t.Run(state, func(t *testing.T) {
			p := newOpenPair(t, state)
			for _, dir := range []string{p.kept, p.free} {
				must(t, os.RemoveAll(filepath.Join(dir, workspace.StateDir)))
				must(t, os.Mkdir(filepath.Join(dir, workspace.StateDir), 0o755))
			}
			res, out := p.pass(t, PassActAll, time.Now())
			if !p.there(t, p.kept) || p.there(t, p.free) {
				t.Fatalf("kept there %v, free there %v\n%s", p.there(t, p.kept), p.there(t, p.free), out)
			}
			wantWord(t, keptReason(t, res, p.kept), word)
		})
	}
}

// trims makes the rule name one idle build tree in every unit it judges, and
// returns the instances a tree was removed from.
func trims(t *testing.T) *[]string {
	t.Helper()
	var from []string
	swap(t, &EvaluateFunc, func(context.Context, removal.Unit, removal.Policy) removal.Verdict {
		return removal.Verdict{Kind: removal.KeepAndTrim, Trim: []string{"repo/target/"}}
	})
	swap(t, &TrimTreeFunc, func(instance, _ string) error { from = append(from, instance); return nil })
	return &from
}

func TestOpenPass_KeepsItsBuildTreesAndIsNotAsked(t *testing.T) {
	for state, word := range openStates {
		t.Run(state, func(t *testing.T) {
			p := newOpenPair(t, state)
			asked := filepath.Join(t.TempDir(), "asked")
			p.configure(t, fmt.Sprintf("[session.over]\ncommand = %q\n", "echo \"$NIWA_REMOVE_PATH\" >> '"+asked+"'; exit 1"))
			trimmed := trims(t)
			res, out := p.pass(t, PassActAll, time.Now())
			if !slices.Equal(*trimmed, []string{p.free}) {
				t.Errorf("build trees went from %v, want the free twin's alone\n%s", *trimmed, out)
			}
			data, err := os.ReadFile(asked)
			must(t, err)
			if got := strings.TrimSpace(string(data)); got != p.free {
				t.Errorf("the over question was asked about %q, want the free twin alone", got)
			}
			for _, o := range res.Over {
				if o.InstancePath == p.kept {
					wantWord(t, o.Skipped, word)
				}
			}
		})
	}
}

// openAtSecondRead ends the pair's holder and opens the session again right
// before the second read of Claude Code's records.
func (p *openPair) openAtSecondRead(t *testing.T, state string) *int {
	t.Helper()
	p.holder.End()
	must(t, os.Remove(p.holder.Record))
	reads := 0
	real := ReadOpenRecordsFunc
	swap(t, &ReadOpenRecordsFunc, func(c sessionhold.Config) *sessionhold.Snapshot {
		if reads++; reads == 2 {
			p.holder = p.open(t, state, heldSession)
		}
		return real(c)
	})
	return &reads
}

func TestOpenPass_OpenedBeforeATrim(t *testing.T) {
	for state, word := range openStates {
		t.Run(state, func(t *testing.T) {
			p := newOpenPair(t, state)
			trimmed := trims(t)
			p.openAtSecondRead(t, state)
			_, out := p.pass(t, PassActAll, time.Now())
			if !slices.Equal(*trimmed, []string{p.free}) {
				t.Errorf("build trees went from %v, want the free twin's alone\n%s", *trimmed, out)
			}
			if !strings.Contains(out, "niwa: kept build tree repo/target/ in "+filepath.Base(p.kept)) || !strings.Contains(out, word+": ") {
				t.Errorf("the pass said %q", out)
			}
		})
	}
}

func TestOpenPass_OpenedBeforeTheDelete(t *testing.T) {
	for state, word := range openStates {
		t.Run(state, func(t *testing.T) {
			p := newOpenPair(t, state)
			p.deleteJobs(t)
			p.openAtSecondRead(t, state)
			before := contents(t, p.kept)
			res, out := p.pass(t, PassActAll, time.Now())
			p.wantOnlyKept(t, before, out)
			wantWord(t, keptReason(t, res, p.kept), word)
		})
	}
}

// The workspace's own command can take a while, and a person can open the
// session meanwhile. The command here puts the record of a running holder in
// place, the first time it runs.
func TestOpenPass_OpenedWhileTheGateRuns(t *testing.T) {
	p := newOpenPair(t, "held")
	p.deleteJobs(t)
	p.holder.End()
	must(t, os.Remove(p.holder.Record))
	aside := t.TempDir()
	h, err := holderstub.Start(holderstub.Holder{SessionsDir: aside, Session: heldSession, Kind: "interactive", Dir: t.TempDir()})
	must(t, err)
	t.Cleanup(h.End)
	p.configure(t, fmt.Sprintf("[session.before_remove]\ncommand = %q\n",
		"if [ -e '"+h.Record+"' ]; then mv '"+h.Record+"' '"+p.sessionsDir()+"/'; fi; exit 0"))
	before := contents(t, p.kept)
	res, out := p.pass(t, PassActAll, time.Now())
	p.wantOnlyKept(t, before, out)
	wantWord(t, keptReason(t, res, p.kept), sessionhold.ReasonOpenElsewhere)
}

func TestOpenPass_InJudgeByRule(t *testing.T) {
	judge := func(t *testing.T, p *openPair, u RollbackUnit) removal.Verdict {
		t.Helper()
		u.Liveness = removal.LivenessGone
		v, unasked := JudgeByRule(t.Context(), p.root, u, func() (string, error) { return p.jobsDir(), nil }, io.Discard)
		if unasked != "" {
			t.Fatalf("the rule wasn't asked: %s", unasked)
		}
		return v
	}
	wantKept := func(t *testing.T, v removal.Verdict, word string) {
		t.Helper()
		if v.Kind != removal.Keep || len(v.Checks) != 1 || v.Checks[0].Name != removal.CheckHold {
			t.Fatalf("the verdict is %+v; want a keep on the open session", v)
		}
		wantWord(t, v.Checks[0].Evidence, word)
	}
	for state, word := range openStates {
		t.Run(state, func(t *testing.T) {
			p := newOpenPair(t, state)
			wantKept(t, judge(t, p, RollbackUnit{InstancePath: p.kept}), word)
			for name, u := range map[string]RollbackUnit{
				"the free twin":   {InstancePath: p.free},
				"registered only": {InstancePath: p.kept, RegisteredOnly: true},
				"just created":    {InstancePath: p.kept, JustCreated: true},
			} {
				if v := judge(t, p, u); v.Kind != removal.Reap {
					t.Errorf("%s: %+v", name, v)
				}
			}
			reads := p.openAtSecondRead(t, state)
			wantKept(t, judge(t, p, RollbackUnit{InstancePath: p.kept}), word)
			if *reads != 2 {
				t.Errorf("the rule's caller read Claude Code's records %d times, want before and after", *reads)
			}
		})
	}
	t.Run("a registered hold", func(t *testing.T) {
		p := newOpenPair(t, "held")
		p.write(t, p.hold())
		for _, registeredOnly := range []bool{false, true} {
			v := judge(t, p, RollbackUnit{InstancePath: p.kept, RegisteredOnly: registeredOnly})
			if v.Kind != removal.Keep || !strings.Contains(v.Checks[0].Evidence, "holds session "+heldSession) {
				t.Errorf("registered only %v: %+v", registeredOnly, v)
			}
		}
	})
	t.Run("no jobs root", func(t *testing.T) {
		p := newOpenPair(t, "held")
		none := func() (string, error) { return "", errors.New("no home") }
		v, unasked := JudgeByRule(t.Context(), p.root, RollbackUnit{InstancePath: p.free, Liveness: removal.LivenessGone}, none, io.Discard)
		if unasked != "" {
			t.Fatalf("the rule wasn't asked: %s", unasked)
		}
		wantKept(t, v, sessionhold.ReasonOpenElsewhereUnknown)
		_, unasked = JudgeByRule(t.Context(), p.root, RollbackUnit{InstancePath: p.free, Liveness: removal.LivenessGone,
			SessionID: otherSession, RegisteredOnly: true}, none, io.Discard)
		if unasked != JobsRootReason(errors.New("no home")) {
			t.Errorf("unasked is %q", unasked)
		}
	})
}

// What the rule finds wrong with an instance isn't lost when niwa can't tell
// whether its session is open: the verdict gives both.
func TestOpenPass_JudgeByRuleGivesItsOwnReasonToo(t *testing.T) {
	p := newOpenPair(t, "can't tell")
	for instance, want := range map[string][]removal.CheckName{
		p.kept: {removal.CheckOutside, removal.CheckHold},
		p.free: {removal.CheckOutside},
	} {
		must(t, os.WriteFile(filepath.Join(instance, "notes.txt"), []byte("notes\n"), 0o644))
		v, unasked := JudgeByRule(t.Context(), p.root, RollbackUnit{InstancePath: instance, Liveness: removal.LivenessGone},
			func() (string, error) { return p.jobsDir(), nil }, io.Discard)
		var got []removal.CheckName
		for _, c := range v.Checks {
			got = append(got, c.Name)
		}
		if unasked != "" || v.Kind != removal.Keep || !slices.Equal(got, want) {
			t.Fatalf("%s: %+v, unasked %q; want a keep on %v", filepath.Base(instance), v, unasked, want)
		}
		if instance == p.kept {
			wantWord(t, v.Checks[1].Evidence, sessionhold.ReasonOpenElsewhereUnknown)
		}
	}
}

// With no jobs root a pass takes nothing of an instance with a recorded session,
// neither the instance nor a build tree in it, whether the session is open or
// not. With the root back it takes the free twin's.
func TestOpenPass_NoJobsRootTakesNothing(t *testing.T) {
	noRoot := func(t *testing.T, p *openPair) string {
		t.Helper()
		var out bytes.Buffer
		_, err := Run(t.Context(), p.root, PassActAll, PassScope{
			JobsErr: errors.New("no home"), Now: p.pastTheWait(), Out: &out, Grace: &sessionlist.GraceWarning{Out: &out},
		})
		must(t, err)
		if !p.there(t, p.kept) || !p.there(t, p.free) || !p.there(t, p.mapping(heldSession)) || !p.there(t, p.mapping(otherSession)) {
			t.Errorf("a pass with no jobs root removed something\n%s", &out)
		}
		return out.String()
	}
	t.Run("the instance", func(t *testing.T) {
		p := newOpenPair(t, "held")
		p.deleteJobs(t)
		noRoot(t, p)
		before := contents(t, p.kept)
		_, out := p.pass(t, PassActAll, time.Now())
		p.wantOnlyKept(t, before, out)
	})
	t.Run("a build tree", func(t *testing.T) {
		p := newOpenPair(t, "held")
		trimmed := trims(t)
		if out := noRoot(t, p); len(*trimmed) != 0 {
			t.Errorf("build trees went from %v with no jobs root\n%s", *trimmed, out)
		}
		if _, out := p.pass(t, PassActAll, time.Now()); !slices.Equal(*trimmed, []string{p.free}) {
			t.Errorf("build trees went from %v, want the free twin's alone\n%s", *trimmed, out)
		}
	})
	// The pass above stops before it judges. A unit judged with no jobs root
	// keeps on its liveness, and its build trees on the question asked right
	// before the trim.
	for _, trim := range []bool{false, true} {
		t.Run(fmt.Sprintf("one unit, trim %v", trim), func(t *testing.T) {
			p := newOpenPair(t, "held")
			p.deleteJobs(t)
			var trimmed *[]string
			if trim {
				trimmed = trims(t)
			}
			mapping, err := workspace.ReadSessionMapping(p.root, otherSession)
			must(t, err)
			for _, jobsDir := range []string{"", p.jobsDir()} {
				var out bytes.Buffer
				a := &PassActor{Ctx: t.Context(), Root: p.root, JobsDir: jobsDir, Now: time.Now(), LockHolder: "test", Out: &out, Grace: &sessionlist.GraceWarning{Out: &out}}
				a.Setup(t.Context(), []string{p.free})
				if trim {
					a.trim = a.newTrimStep(time.Time{})
				}
				take := a.TakeUnit(PassUnit{ReapTarget: ReapTarget{SessionID: otherSession, InstancePath: p.free, Agent: "claude", Mapping: mapping}},
					UnitSteps{Gate: NewRemovalGate(p.root, RemoveStepReap, &out), ByName: true})
				a.Close()
				if !trim && jobsDir == "" && !slices.ContainsFunc(take.Outcome.Checks, func(c removal.Check) bool { return c.Name == removal.CheckLiveness }) {
					t.Errorf("the outcome is %+v, want a keep on its liveness", take.Outcome)
				}
				took := !p.there(t, p.free)
				if trim {
					took = len(*trimmed) != 0
				}
				if took != (jobsDir != "") {
					t.Errorf("with the jobs root %q something was taken: %v\n%s", jobsDir, took, &out)
				}
			}
		})
	}
}

// The records spell the instance's path through the link or without it. Without
// it no mapping has the pass's spelling, and the instance goes by the backstop.
func TestOpenPass_ThroughALinkedRoot(t *testing.T) {
	for _, c := range []struct {
		state   string
		through bool
	}{{"held", true}, {"can't tell", true}, {"held", false}, {"can't tell", false}} {
		t.Run(fmt.Sprintf("%s, recorded through the link %v", c.state, c.through), func(t *testing.T) {
			state, word := c.state, openStates[c.state]
			p := newOpenPair(t, state)
			p.deleteJobs(t)
			link := filepath.Join(t.TempDir(), "elsewhere")
			must(t, os.Symlink(p.root, link))
			p.root = link
			p.kept, p.free = filepath.Join(link, filepath.Base(p.kept)), filepath.Join(link, filepath.Base(p.free))
			if c.through {
				p.mapSession(t, p.kept, heldSession, heldDispatch)
				p.mapSession(t, p.free, otherSession, otherDispatch)
			}
			before := contents(t, p.kept)
			res, out := p.pass(t, PassActAll, p.pastTheWait())
			p.wantOnlyKept(t, before, out)
			wantWord(t, keptReason(t, res, p.kept), word)
		})
	}
}

// What no record names a session for still goes, whoever has other sessions
// open: a leftover folder, and an instance whose dispatch was cut short.
func TestOpenPass_WithoutASessionItGoes(t *testing.T) {
	p := newOpenPair(t, "held")
	leftover := p.addInstance(t, "ws-2", thirdDispatch)
	must(t, os.RemoveAll(filepath.Join(leftover, workspace.StateDir)))
	must(t, os.Mkdir(filepath.Join(leftover, workspace.StateDir), 0o755))
	interrupted := p.addInstance(t, "ws+c-cccccccc", thirdDispatch)
	_, out := p.pass(t, PassActAll, p.pastTheWait())
	for _, dir := range []string{leftover, interrupted} {
		if p.there(t, dir) {
			t.Errorf("%s stayed\n%s", filepath.Base(dir), out)
		}
	}
	if !p.there(t, p.kept) {
		t.Errorf("the instance whose session is open went\n%s", out)
	}
}

// A pass reads Claude Code's records once for all its units, and once more right
// before each removal.
func TestOpenPass_ReadsOncePerPassAndRemoval(t *testing.T) {
	const units = 50
	// A slow machine mustn't end the pass before its last unit.
	swap(t, &PassDeadline, 5*time.Minute)
	f := newHeldFixture(t)
	must(t, os.MkdirAll(f.sessionsDir(), 0o700))
	f.mapSession(t, f.instance, heldSession, heldDispatch)
	for i := 1; i < units; i++ {
		id := fmt.Sprintf("%08x-0000-4000-8000-000000000000", i)
		f.mapSession(t, f.addInstance(t, fmt.Sprintf("ws+n-%08x", i), id), id, id)
	}
	reads := countOpenReads(t)
	f.configure(t, "[session.before_remove]\ncommand = \"exit 1\"\n")
	if res, out := f.pass(t, PassActAll, time.Now()); len(res.Kept) != units || *reads != 1 {
		t.Errorf("a pass that kept %d of %d read the records %d times, want once\n%s", len(res.Kept), units, *reads, out)
	}
	*reads = 0
	f.configure(t, "")
	if res, out := f.pass(t, PassActAll, time.Now()); res.Reaped != units || *reads != units+1 {
		t.Errorf("a pass that removed %d of %d read the records %d times, want %d\n%s", res.Reaped, units, *reads, units+1, out)
	}
}

// An instance whose folder is gone leaves its session's record, which a pass
// settles. The record stays while somebody has the session open, whether it was
// open from the start or was opened after the first question, and goes once
// nobody has. The first question takes the pass's one read.
func TestOpenPass_KeepsTheRecordOfAMissingFolder(t *testing.T) {
	for state, word := range openStates {
		for _, late := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/late %v", state, late), func(t *testing.T) {
				p := newOpenPair(t, state)
				p.deleteJobs(t)
				for _, instance := range []string{p.kept, p.free} {
					must(t, os.RemoveAll(instance))
				}
				there := func(session string) bool {
					_, err := os.Stat(p.mapping(session))
					return err == nil
				}
				var reads *int
				want := 2 // the pass's own, and one before the free record goes
				if late {
					reads, want = p.openAtSecondRead(t, state), 3
				} else {
					reads = countOpenReads(t)
				}
				_, out := p.pass(t, PassActAll, time.Now())
				if !there(heldSession) || there(otherSession) {
					t.Fatalf("the open session's record is there: %v, the free one's: %v\n%s", there(heldSession), there(otherSession), out)
				}
				if !strings.Contains(out, "niwa: kept the session record of "+filepath.Base(p.kept)+": ") || !strings.Contains(out, word+": ") {
					t.Errorf("no line says why it was kept (%s):\n%s", word, out)
				}
				if *reads != want {
					t.Errorf("the pass read the records %d times, want %d", *reads, want)
				}
				p.holder.End()
				if _, out = p.pass(t, PassActAll, time.Now()); there(heldSession) {
					t.Errorf("the record is still there with nobody in the session:\n%s", out)
				}
			})
		}
	}
}
