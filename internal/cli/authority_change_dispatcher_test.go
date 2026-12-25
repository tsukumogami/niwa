package cli

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/lineage"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The dispatcher of the change fixture's session, and a session that is no
// dispatcher of it.
const (
	changeParentSession  = "cccccccc-1111-4222-8333-444444444444"
	changeParentDispatch = "dddddddd-1111-4222-8333-444444444444"
	changeOtherDispatch  = "eeeeeeee-1111-4222-8333-444444444444"
)

// dispatcherFixture is the change fixture's session C dispatched by a
// parent session P from inside P's instance. P holds parentGrant at
// parentLevel; C holds childGrant at childLevel; the workspace declares
// policy.
type dispatcherFixture struct {
	*changeFixture
	parent string
}

type dispatcherSetup struct {
	policy                  string
	parentGrant, childGrant []authority.Authority
	parentLevel, childLevel authority.Level
}

func newDispatcherFixture(t *testing.T, setup dispatcherSetup) *dispatcherFixture {
	t.Helper()
	f := &dispatcherFixture{changeFixture: newChangeFixture(t)}
	probeWriteFile(t, filepath.Join(f.root, ".niwa", "workspace.toml"), "[workspace]\nname = \"ws\"\n\n"+setup.policy)

	f.parent = filepath.Join(f.root, "inst-parent")
	if err := writeMinimalInstanceState(f.parent); err != nil {
		t.Fatal(err)
	}
	parent := showRecord(changeParentDispatch, setup.parentLevel, authority.LayerWorkspace, setup.parentGrant...)
	writeShowRecord(t, f.parent, parent)
	if err := workspace.WriteAuthorityCopy(f.root, parent); err != nil {
		t.Fatal(err)
	}
	checkMapping(t, f.root, changeParentSession, f.parent, workspace.MappingOriginDispatch, changeParentDispatch)
	writeEntry(t, f.root, changeParentDispatch, "inst-parent", noLink, noLink)

	child := showRecord(modeTestDispatch, setup.childLevel, authority.LayerWorkspace, setup.childGrant...)
	child.ParentSessionID, child.ParentDispatchID, child.ParentDispatchSource = changeParentSession, changeParentDispatch, authority.ParentSourceCwd
	f.writeChild(t, child, child)
	if err := workspace.RemoveLineageEntry(f.root, modeTestDispatch); err != nil {
		t.Fatal(err)
	}
	writeEntry(t, f.root, modeTestDispatch, "inst-mode",
		lineage.Link{ID: changeParentSession, Source: lineage.SourceObserved},
		lineage.Link{ID: changeParentDispatch, Source: lineage.SourceObserved})
	return f
}

// writeChild writes the child's record: root to the workspace root's copy,
// inst to the instance's.
func (f *dispatcherFixture) writeChild(t *testing.T, root, inst authority.Record) {
	t.Helper()
	if err := workspace.WriteAuthorityCopy(f.root, root); err != nil {
		t.Fatal(err)
	}
	writeInstanceCopy(t, f.instance, inst)
}

// as makes the change command place its caller as a.
func as(t *testing.T, a attribution.Attribution) {
	t.Helper()
	prev := authorityChangeCaller
	authorityChangeCaller = func(string) callerplace.Found {
		if a.Kind == attribution.Agent {
			return callerplace.Found{Agent: a}
		}
		return callerplace.Found{Terminal: true}
	}
	t.Cleanup(func() { authorityChangeCaller = prev })
}

var (
	asParent = attribution.Attribution{Kind: attribution.Agent, Session: changeParentSession}
	asChild  = attribution.Attribution{Kind: attribution.Agent, Session: modeTestSession}
	asPerson = attribution.Attribution{Kind: attribution.Person}
)

const ceilingAll = "[authority]\nceiling = [\"merge-pr\", \"close-issue\", \"cut-release\"]\n"

// refused runs the change and checks it was refused with word, wrote
// neither copy, woke nothing and printed the refusal document.
func (f *dispatcherFixture) refused(t *testing.T, word string, args ...string) string {
	t.Helper()
	cp0, inst0 := f.recordFiles(t)
	out, _, err := runChangeCommand(t, append([]string{"--session", modeTestSession, "-w", f.root, "--json"}, args...)...)
	var wr *waitRefusal
	if !errors.As(err, &wr) || wr.word != word {
		t.Fatalf("%v: err = %v, want %s", args, err, word)
	}
	if exitCodeOf(err) != 1 {
		t.Errorf("%v: exit code %d, want 1", args, exitCodeOf(err))
	}
	if !strings.Contains(out, `"reason":"`+word+`"`) {
		t.Errorf("%v: refusal document = %s", args, out)
	}
	if cp, inst := f.recordFiles(t); cp != cp0 || inst != inst0 {
		t.Errorf("%v: a refused change wrote the record", args)
	}
	if f.wakes != 0 {
		t.Errorf("%v: a refused change woke the session", args)
	}
	return wr.detail
}

func TestAuthorityChange_ADispatcherAddsWhatItHoldsToItsChild(t *testing.T) {
	f := newDispatcherFixture(t, dispatcherSetup{policy: ceilingAll,
		parentGrant: []authority.Authority{authority.MergePR, authority.CloseIssue}, childGrant: []authority.Authority{authority.MergePR}})
	as(t, asParent)
	out, _, err := runChangeCommand(t, "--session", modeTestSession, "--add", "close-issue", "-w", f.root)
	if err != nil || out != "added close-issue\nnotice delivered\n" {
		t.Fatalf("change: %q, %v", out, err)
	}
	cp, inst := f.recordFiles(t)
	if cp != inst {
		t.Errorf("the copies differ")
	}
	rec, err := authority.ParseRecord([]byte(cp))
	if err != nil {
		t.Fatal(err)
	}
	by := rec.Change.History[0].By
	if by.Kind != authority.ActorSession || by.SessionID != changeParentSession || by.DispatchID != changeParentDispatch || by.Via != authority.ViaCallerKey {
		t.Errorf("by = %+v, want the parent session by caller key", by)
	}
	// It narrows too: removing and moving to a narrower level are never
	// bounded.
	out, _, err = runChangeCommand(t, "--session", modeTestSession, "--remove", "merge-pr", "--level", "strict", "-w", f.root)
	if err != nil || !strings.Contains(out, "removed merge-pr") || !strings.Contains(out, "level autonomous -> strict") {
		t.Errorf("narrowing: %q, %v", out, err)
	}
}

func TestAuthorityChange_CallerChecks(t *testing.T) {
	setup := dispatcherSetup{policy: ceilingAll,
		parentGrant: []authority.Authority{authority.MergePR, authority.CloseIssue}, childGrant: []authority.Authority{authority.MergePR}}
	t.Run("a session changing itself, adding or removing", func(t *testing.T) {
		f := newDispatcherFixture(t, setup)
		as(t, asChild)
		f.refused(t, clidoc.ReasonSelfChange, "--add", "close-issue")
		f.refused(t, clidoc.ReasonSelfChange, "--remove", "merge-pr")
	})
	t.Run("a session that isn't the target's dispatcher", func(t *testing.T) {
		f := newDispatcherFixture(t, setup)
		as(t, attribution.Attribution{Kind: attribution.Agent, Session: showSessionA})
		checkMapping(t, f.root, showSessionA, f.parent, workspace.MappingOriginDispatch, changeOtherDispatch)
		f.refused(t, clidoc.ReasonNotDispatcher, "--add", "close-issue")
		f.refused(t, clidoc.ReasonNotDispatcher, "--remove", "merge-pr")
	})
	t.Run("the parent is read from the root copy, not the instance's", func(t *testing.T) {
		f := newDispatcherFixture(t, setup)
		root := showRecord(modeTestDispatch, authority.Autonomous, authority.LayerWorkspace, authority.MergePR)
		root.ParentDispatchID, root.ParentDispatchSource = changeOtherDispatch, authority.ParentSourceCwd
		inst := root
		inst.ParentDispatchID = changeParentDispatch
		f.writeChild(t, root, inst)
		as(t, asParent)
		f.refused(t, clidoc.ReasonNotDispatcher, "--add", "close-issue")
	})
	t.Run("a dispatcher's no-op still passes the caller checks first", func(t *testing.T) {
		f := newDispatcherFixture(t, setup)
		as(t, asChild)
		f.refused(t, clidoc.ReasonSelfChange, "--add", "merge-pr")
	})
}

func TestAuthorityChange_Bounds(t *testing.T) {
	both := []authority.Authority{authority.MergePR, authority.CloseIssue}
	merge := []authority.Authority{authority.MergePR}
	for _, tc := range []struct {
		name   string
		setup  dispatcherSetup
		caller attribution.Attribution
		args   []string
		word   string
		detail string
	}{
		{"an addition outside the grant ceiling, for a dispatcher",
			dispatcherSetup{policy: "[authority]\nceiling = [\"merge-pr\", \"close-issue\"]\n", parentGrant: both, childGrant: merge},
			asParent, []string{"--add", "cut-release"}, clidoc.ReasonPastCeiling, "cut-release is outside the grant ceiling (merge-pr, close-issue, from workspace)"},
		{"an addition outside the grant ceiling, for a person",
			dispatcherSetup{policy: "[authority]\nceiling = [\"merge-pr\", \"close-issue\"]\n", parentGrant: both, childGrant: merge},
			asPerson, []string{"--add", "cut-release"}, clidoc.ReasonPastCeiling, "from workspace"},
		{"a level wider than the level ceiling",
			dispatcherSetup{policy: "[authority]\nlevel = \"supervised\"\nceiling = [\"merge-pr\", \"close-issue\", \"cut-release\"]\n", parentGrant: both, childGrant: merge, parentLevel: authority.Supervised, childLevel: authority.Strict},
			asPerson, []string{"--level", "autonomous"}, clidoc.ReasonPastCeiling, "level autonomous is wider than the level ceiling (supervised, from workspace)"},
		{"a dispatcher adding what it doesn't hold",
			dispatcherSetup{policy: ceilingAll, parentGrant: both, childGrant: merge},
			asParent, []string{"--add", "cut-release"}, clidoc.ReasonPastChanger, "cut-release is past what the changing session " + changeParentSession},
		{"a dispatcher widening its child past its own level",
			dispatcherSetup{policy: ceilingAll, parentGrant: both, childGrant: merge, parentLevel: authority.Supervised, childLevel: authority.Strict},
			asParent, []string{"--level", "autonomous"}, clidoc.ReasonPastChanger, "level autonomous is wider than the changing session"},
		{"a person adding what the target's dispatcher doesn't hold",
			dispatcherSetup{policy: ceilingAll, parentGrant: both, childGrant: merge},
			asPerson, []string{"--add", "cut-release"}, clidoc.ReasonPastDispatcher, "session " + changeParentSession},
		{"a person widening past the target's dispatcher's level",
			dispatcherSetup{policy: ceilingAll, parentGrant: both, childGrant: merge, parentLevel: authority.Supervised, childLevel: authority.Strict},
			asPerson, []string{"--level", "autonomous"}, clidoc.ReasonPastDispatcher, "session " + changeParentSession},
		{"the ceiling is checked before the changer",
			dispatcherSetup{policy: "[authority]\nceiling = [\"merge-pr\", \"close-issue\"]\n", parentGrant: merge, childGrant: merge},
			asParent, []string{"--add", "close-issue,cut-release"}, clidoc.ReasonPastCeiling, "cut-release"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newDispatcherFixture(t, tc.setup)
			as(t, tc.caller)
			detail := f.refused(t, tc.word, tc.args...)
			if !strings.Contains(detail, tc.detail) {
				t.Errorf("detail %q lacks %q", detail, tc.detail)
			}
		})
	}
}

// A request that changes nothing exits 0 with no change before any bound is
// read: a level the session already holds, though the ceiling has narrowed
// past it since, and the removal of an authority the ceiling now excludes.
// Adding that authority back is bounded.
func TestAuthorityChange_NoOpBeforeBounds(t *testing.T) {
	f := newDispatcherFixture(t, dispatcherSetup{
		policy:      "[authority]\nlevel = \"supervised\"\nceiling = [\"merge-pr\", \"close-issue\"]\n",
		parentGrant: []authority.Authority{authority.MergePR, authority.CloseIssue, authority.CutRelease},
		childGrant:  []authority.Authority{authority.MergePR, authority.CutRelease},
	})
	for _, caller := range []attribution.Attribution{asPerson, asParent} {
		as(t, caller)
		for _, args := range [][]string{{"--level", "autonomous"}, {"--remove", "cut-release"}, {"--add", "merge-pr"}} {
			cp0, inst0 := f.recordFiles(t)
			out, _, err := runChangeCommand(t, append([]string{"--session", modeTestSession, "-w", f.root}, args...)...)
			if err != nil || out != "no change\n" {
				t.Errorf("%s %v: %q, %v, want no change", caller.Kind, args, out, err)
			}
			if cp, inst := f.recordFiles(t); cp != cp0 || inst != inst0 {
				t.Errorf("%s %v: a no-op wrote the record", caller.Kind, args)
			}
		}
		f.refused(t, clidoc.ReasonPastCeiling, "--add", "cut-release")
	}
	if f.wakes != 0 {
		t.Errorf("a no-op woke the session %d times", f.wakes)
	}
}

// A dispatcher past both what it holds and what the target's dispatcher
// holds gets past-changer, the earlier bound.
func TestCheckBoundsOrder(t *testing.T) {
	merge := []authority.Authority{authority.MergePR}
	all := []authority.Authority{authority.MergePR, authority.CloseIssue, authority.CutRelease}
	b := authority.ChangeBounds{
		Ceiling: all, CeilingSource: authority.LayerWorkspace, LevelCeiling: authority.Autonomous, LevelCeilingSource: authority.LayerBuiltIn,
		Changer:    &authority.ShareBound{Held: merge, Level: authority.Supervised, Who: "the changer"},
		Dispatcher: authority.ShareBound{Held: merge, Level: authority.Strict, Who: "the dispatcher"},
	}
	for _, tc := range []struct {
		name  string
		added []authority.Authority
		move  *authority.LevelMove
		bound string
	}{
		{"past both shares", []authority.Authority{authority.CloseIssue}, nil, authority.BoundChanger},
		{"a level past both", nil, &authority.LevelMove{From: authority.Strict, To: authority.Autonomous}, authority.BoundChanger},
		{"a level past the dispatcher only", nil, &authority.LevelMove{From: authority.Strict, To: authority.Supervised}, authority.BoundDispatcher},
		{"a narrower level is never bounded", nil, &authority.LevelMove{From: authority.Autonomous, To: authority.Supervised}, ""},
		{"nothing added", []authority.Authority{}, nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := authority.CheckBounds(tc.added, tc.move, nil, b)
			var be *authority.BoundError
			switch {
			case tc.bound == "" && err != nil:
				t.Errorf("err = %v, want none", err)
			case tc.bound != "" && (!errors.As(err, &be) || be.Bound != tc.bound):
				t.Errorf("err = %v, want bound %s", err, tc.bound)
			}
		})
	}
	// A person has no changer bound: the dispatcher's is next.
	b.Changer = nil
	var be *authority.BoundError
	if err := authority.CheckBounds([]authority.Authority{authority.CloseIssue}, nil, nil, b); !errors.As(err, &be) || be.Bound != authority.BoundDispatcher {
		t.Errorf("person: err = %v, want the dispatcher bound", err)
	}
}
