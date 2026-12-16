package cli

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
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
