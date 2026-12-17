package cli

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// A change that only gives or takes away the pass-on right is a change on
// its own: it is written to both copies with one history entry, the session
// is told, and taking away a right the session no longer carries is no
// change.
func TestAuthorityChange_GivesAndTakesAwayThePassOnRight(t *testing.T) {
	f := newChangeFixture(t)
	out, _, err := runChangeCommand(t, "--session", modeTestSession, "--add-pass-on", "close-issue", "-w", f.root)
	if err != nil {
		t.Fatalf("give: %v", err)
	}
	if out != "pass-on added close-issue\nnotice delivered\n" {
		t.Errorf("output = %q", out)
	}
	cp, inst := f.recordFiles(t)
	if cp != inst {
		t.Errorf("the two copies differ:\n%s\n%s", cp, inst)
	}
	rec, err := authority.ParseRecord([]byte(cp))
	if err != nil {
		t.Fatal(err)
	}
	if got := authority.PassOnAuthorities(rec.PassOn); !reflect.DeepEqual(got, []authority.Authority{authority.CloseIssue}) {
		t.Errorf("pass_on = %v, want close-issue", got)
	}
	if rec.Change == nil || len(rec.Change.History) != 1 || !reflect.DeepEqual(rec.Change.History[0].PassOnAdded, []authority.Authority{authority.CloseIssue}) {
		t.Fatalf("change = %+v", rec.Change)
	}

	out, _, err = runChangeCommand(t, "--session", modeTestSession, "--remove-pass-on", "close-issue", "-w", f.root, "--json")
	if err != nil {
		t.Fatalf("take away: %v", err)
	}
	if !strings.Contains(out, `"changed":{"added":[],"removed":[],"pass_on_removed":["close-issue"]}`) {
		t.Errorf("document = %s", out)
	}
	cp, _ = f.recordFiles(t)
	rec, _ = authority.ParseRecord([]byte(cp))
	if rec.PassOn == nil || len(rec.PassOn) != 0 || len(rec.Change.History) != 2 {
		t.Errorf("pass_on = %#v, history %d, want an empty member and two entries", rec.PassOn, len(rec.Change.History))
	}

	cp0, inst0 := f.recordFiles(t)
	wakes := f.wakes
	out, _, err = runChangeCommand(t, "--session", modeTestSession, "--remove-pass-on", "close-issue", "-w", f.root)
	if err != nil || out != "no change\n" {
		t.Errorf("repeat removal output = %q, err = %v", out, err)
	}
	if cp, inst := f.recordFiles(t); cp != cp0 || inst != inst0 || f.wakes != wakes {
		t.Error("a repeat removal wrote the record or woke the session")
	}
}

func TestAuthorityChange_PassOnUsage(t *testing.T) {
	f := newChangeFixture(t)
	for name, args := range map[string][]string{
		"unknown":          {"--session", modeTestSession, "--add-pass-on", "rewrite-history"},
		"empty entry":      {"--session", modeTestSession, "--remove-pass-on", "merge-pr,"},
		"given and taken":  {"--session", modeTestSession, "--add-pass-on", "merge-pr", "--remove-pass-on", "close-issue,merge-pr"},
		"no session given": {"--add-pass-on", "merge-pr"},
	} {
		t.Run(name, func(t *testing.T) {
			_, _, err := runChangeCommand(t, append(args, "-w", f.root)...)
			var ec *exitCodeError
			if !errors.As(err, &ec) || ec.code != 2 {
				t.Errorf("err = %v, want a usage error (exit 2)", err)
			}
		})
	}
	if f.wakes != 0 {
		t.Error("a usage error woke the session")
	}
}

// A session asking to give the pass-on right is refused with person-only,
// after self-change and not-dispatcher, which still win for its own session
// or one it didn't dispatch; an agent niwa can't identify gets
// caller-unplaced. None of them writes or wakes anything.
func TestAuthorityChange_OnlyAPersonGivesThePassOnRight(t *testing.T) {
	f := newDispatcherFixture(t, dispatcherSetup{policy: ceilingAll,
		parentGrant: []authority.Authority{authority.MergePR}, childGrant: []authority.Authority{}})
	as(t, asParent)
	f.refused(t, clidoc.ReasonPersonOnly, "--add-pass-on", "merge-pr")
	// Asked beside a change the session may make, the right still refuses
	// the whole request.
	f.refused(t, clidoc.ReasonPersonOnly, "--add", "merge-pr", "--add-pass-on", "merge-pr")
	as(t, asChild)
	f.refused(t, clidoc.ReasonSelfChange, "--add-pass-on", "merge-pr")
	as(t, attribution.Attribution{Kind: attribution.Agent, Session: "ffffffff-1111-4222-8333-444444444444"})
	f.refused(t, clidoc.ReasonNotDispatcher, "--add-pass-on", "merge-pr")
	as(t, attribution.Attribution{Kind: attribution.Agent})
	f.refused(t, clidoc.ReasonCallerUnplaced, "--add-pass-on", "merge-pr")
	as(t, attribution.Attribution{Kind: attribution.Unknown})
	f.refused(t, clidoc.ReasonCallerUnplaced, "--add-pass-on", "merge-pr")

	// A person may give it: the dispatcher holds merge-pr.
	as(t, asPerson)
	out, _, err := runChangeCommand(t, "--session", modeTestSession, "-w", f.root, "--add-pass-on", "merge-pr")
	if err != nil || out != "pass-on added merge-pr\nnotice delivered\n" {
		t.Fatalf("person: %q, %v", out, err)
	}
}

// The target's direct dispatcher may take the right away; a session that
// isn't its dispatcher may not.
func TestAuthorityChange_TheDispatcherTakesTheRightAway(t *testing.T) {
	f := newDispatcherFixture(t, dispatcherSetup{policy: ceilingAll,
		parentGrant: []authority.Authority{authority.MergePR}, childGrant: []authority.Authority{}})
	as(t, asPerson)
	if _, _, err := runChangeCommand(t, "--session", modeTestSession, "-w", f.root, "--add-pass-on", "merge-pr"); err != nil {
		t.Fatal(err)
	}
	f.wakes = 0
	as(t, attribution.Attribution{Kind: attribution.Agent, Session: "ffffffff-1111-4222-8333-444444444444"})
	f.refused(t, clidoc.ReasonNotDispatcher, "--remove-pass-on", "merge-pr")
	as(t, asParent)
	out, _, err := runChangeCommand(t, "--session", modeTestSession, "-w", f.root, "--remove-pass-on", "merge-pr")
	if err != nil || out != "pass-on removed merge-pr\nnotice delivered\n" {
		t.Fatalf("dispatcher removal: %q, %v", out, err)
	}
}

// A person's right is held to the grant ceiling (past-ceiling) and to what
// the target's dispatcher holds (past-dispatcher, naming its session).
func TestAuthorityChange_APersonsRightIsBounded(t *testing.T) {
	f := newDispatcherFixture(t, dispatcherSetup{policy: "[authority]\nceiling = [\"merge-pr\", \"close-issue\"]\n",
		parentGrant: []authority.Authority{authority.MergePR}, childGrant: []authority.Authority{}})
	as(t, asPerson)
	if d := f.refused(t, clidoc.ReasonPastCeiling, "--add-pass-on", "cut-release"); !strings.Contains(d, "the right to pass on cut-release is outside the grant ceiling (merge-pr, close-issue, from workspace)") {
		t.Errorf("past-ceiling detail = %q", d)
	}
	d := f.refused(t, clidoc.ReasonPastDispatcher, "--add-pass-on", "close-issue")
	if !strings.Contains(d, "the right to pass on close-issue is past what the target's dispatcher session "+changeParentSession) {
		t.Errorf("past-dispatcher detail = %q", d)
	}
	// Refused in the documented order: the ceiling before the dispatcher.
	f.refused(t, clidoc.ReasonPastCeiling, "--add-pass-on", "close-issue,cut-release")
	// A grant and a right together: each is held to its own bound, and
	// the refusal names the one that failed.
	if d := f.refused(t, clidoc.ReasonPastDispatcher, "--add", "merge-pr", "--add-pass-on", "close-issue"); !strings.Contains(d, "the right to pass on close-issue") || strings.Contains(d, "authority merge-pr") {
		t.Errorf("right detail = %q", d)
	}
	if d := f.refused(t, clidoc.ReasonPastDispatcher, "--add", "close-issue", "--add-pass-on", "merge-pr"); !strings.Contains(d, "authority close-issue is past") || strings.Contains(d, "the right to pass on") {
		t.Errorf("grant detail = %q", d)
	}
}

// The right stays one hop: a dispatcher that carries the right to pass
// merge-pr on, but doesn't hold it, bounds a right given to its child to
// nothing.
func TestAuthorityChange_TheRightStaysOneHop(t *testing.T) {
	f := newDispatcherFixture(t, dispatcherSetup{policy: ceilingAll,
		parentGrant: []authority.Authority{}, childGrant: []authority.Authority{}})
	parent := showRecord(changeParentDispatch, authority.Autonomous, authority.LayerWorkspace)
	parent.PassOn = []authority.PassOnEntry{{Authority: authority.MergePR, Since: "2026-12-16T00:00:00Z"}}
	if err := workspace.WriteAuthorityCopy(f.root, parent); err != nil {
		t.Fatal(err)
	}
	as(t, asPerson)
	if d := f.refused(t, clidoc.ReasonPastDispatcher, "--add-pass-on", "merge-pr"); !strings.Contains(d, "holds (none)") {
		t.Errorf("detail = %q", d)
	}
}
