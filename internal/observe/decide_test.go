package observe

import (
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// readFacts are the facts of an auto session with no hold, no person
// activity and no unattributed turn.
func readFacts() SessionFacts {
	return SessionFacts{
		Mode:                     Fact[string]{Value: ModeAuto, OK: true},
		Wait:                     Fact[bool]{OK: true},
		LastPersonActivity:       Fact[time.Time]{OK: true},
		LastUnattributedActivity: Fact[time.Time]{OK: true},
	}
}

func TestDecideTakesTheFirstRowThatApplies(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	old := now.Add(-DialogWait)
	base := DecideInput{Class: ClassPermissionPrompt, Facts: readFacts(), StateOK: true, HostOK: true, FirstSeen: old, Now: now}
	cases := []struct {
		name     string
		edit     func(in *DecideInput)
		decision Decision
		reason   DecisionReason
	}{
		{"a prompt another owner holds, before every other row", func(in *DecideInput) {
			in.PromptOwner = PromptOwnerOther
			in.Facts = SessionFacts{}
			in.StateOK = false
			in.CanAct = true
		}, DecisionLeave, WhyPromptOwned},
		{"a prompt whose owner can't be read, before every other row", func(in *DecideInput) {
			in.PromptOwner = PromptOwnerUnreadable
			in.Facts = SessionFacts{}
			in.CanAct = true
		}, DecisionCantTell, WhyPromptOwnerUnreadable},
		{"an owned session on a question dialog is left", func(in *DecideInput) {
			in.Class = ClassQuestionDialog
			in.PromptOwner = PromptOwnerOther
			in.CanAct = true
		}, DecisionLeave, WhyPromptOwned},
		{"an unreadable owner on a question dialog can't tell", func(in *DecideInput) {
			in.Class = ClassQuestionDialog
			in.PromptOwner = PromptOwnerUnreadable
			in.CanAct = true
		}, DecisionCantTell, WhyPromptOwnerUnreadable},
		{"mode unreadable before every other fact", func(in *DecideInput) {
			in.Facts = SessionFacts{}
			in.StateOK = false
		}, DecisionCantTell, WhyModeUnreadable},
		{"hold unreadable", func(in *DecideInput) { in.Facts.Wait.OK = false; in.StateOK = false }, DecisionCantTell, WhyHoldUnreadable},
		{"state unreadable", func(in *DecideInput) {
			in.StateOK = false
			in.Facts.LastPersonActivity.OK = false
		}, DecisionCantTell, WhyAttemptsUnreadable},
		{"activity unreadable", func(in *DecideInput) { in.Facts.LastPersonActivity.OK = false }, DecisionCantTell, WhyActivityUnreadable},
		{"activity and unattributed unreadable gives activity-unreadable", func(in *DecideInput) {
			in.Facts.LastPersonActivity.OK = false
			in.Facts.LastUnattributedActivity.OK = false
		}, DecisionCantTell, WhyActivityUnreadable},
		{"unattributed unreadable", func(in *DecideInput) { in.Facts.LastUnattributedActivity.OK = false }, DecisionCantTell, WhyUnattributedUnreadable},
		{"an owed wake and a turn in doubt", func(in *DecideInput) {
			in.Facts.LastUnattributedActivity.OK, in.Facts.TurnInDoubt = false, true
		}, DecisionCantTell, WhyTurnInDoubt},
		{"unattributed unreadable on a host that can act", func(in *DecideInput) {
			in.Facts.LastUnattributedActivity.OK = false
			in.CanAct = true
		}, DecisionCantTell, WhyUnattributedUnreadable},
		{"no first-seen time", func(in *DecideInput) { in.FirstSeen = time.Time{} }, DecisionCantTell, WhyAgeUnknown},
		{"interactive", func(in *DecideInput) { in.Facts.Mode.Value = ModeInteractive }, DecisionLeave, WhyInteractive},
		{"held question dialog", func(in *DecideInput) {
			in.Class = ClassQuestionDialog
			in.Facts.Wait.Value = true
		}, DecisionLeave, WhyHeld},
		{"held prompt with a question pending", func(in *DecideInput) {
			in.Facts.Wait.Value = true
			in.QuestionPending = true
		}, DecisionLeave, WhyHeld},
		{"held prompt with no question goes on", func(in *DecideInput) { in.Facts.Wait.Value = true }, DecisionWouldAct, WhyNobodyThere},
		{"host history unreadable", func(in *DecideInput) {
			in.HostOK = false
			in.Facts.LastPersonActivity.OK = false
		}, DecisionCantTell, WhyAttemptsUnreadable},
		{"held and attempts used gives held", func(in *DecideInput) {
			in.Class = ClassQuestionDialog
			in.Facts.Wait.Value = true
			in.Attempts = MaxAttempts
		}, DecisionLeave, WhyHeld},
		{"needs unreadable", func(in *DecideInput) {
			in.NeedsConnected, in.Case = true, CaseUnreadable
		}, DecisionCantTell, WhyNeedsUnreadable},
		{"interactive comes before needs unreadable", func(in *DecideInput) {
			in.Facts.Mode.Value = ModeInteractive
			in.NeedsConnected, in.Case = true, CaseUnreadable
		}, DecisionLeave, WhyInteractive},
		{"a blocking need stands", func(in *DecideInput) {
			in.Class = ClassQuestionDialog
			in.NeedsConnected, in.Case = true, CaseBlocking
		}, DecisionLeave, WhyBlockingNeed},
		{"a blocking need with attempts used gives blocking-need", func(in *DecideInput) {
			in.NeedsConnected, in.Case = true, CaseBlocking
			in.Attempts = MaxAttempts
		}, DecisionLeave, WhyBlockingNeed},
		{"with needs connected a held untagged dialog moves", func(in *DecideInput) {
			in.Class = ClassQuestionDialog
			in.Facts.Wait.Value = true
			in.NeedsConnected, in.Case = true, CaseUntagged
		}, DecisionWouldAct, WhyNobodyThere},
		{"with needs connected a held non-blocking dialog moves", func(in *DecideInput) {
			in.Class = ClassQuestionDialog
			in.Facts.Wait.Value = true
			in.NeedsConnected, in.Case = true, CaseNonBlocking
		}, DecisionWouldAct, WhyNobodyThere},
		{"the prompt's look says " + string(WhyQuestionOpen), func(in *DecideInput) { in.PromptRefusal = WhyQuestionOpen }, DecisionLeave, WhyQuestionOpen},
		{"the prompt's look says " + string(WhyQuestionRecorded), func(in *DecideInput) { in.PromptRefusal = WhyQuestionRecorded }, DecisionLeave, WhyQuestionRecorded},
		{"the prompt's look says " + string(WhySandboxRequest), func(in *DecideInput) { in.PromptRefusal = WhySandboxRequest }, DecisionLeave, WhySandboxRequest},
		{"the prompt's look says " + string(WhyJobStateUnreadable), func(in *DecideInput) { in.PromptRefusal = WhyJobStateUnreadable }, DecisionCantTell, WhyJobStateUnreadable},
		{"the prompt's look says " + string(WhyOpenCallsUnreadable), func(in *DecideInput) { in.PromptRefusal = WhyOpenCallsUnreadable }, DecisionCantTell, WhyOpenCallsUnreadable},
		{"the prompt's look says " + string(WhySubagentBesideCall), func(in *DecideInput) { in.PromptRefusal = WhySubagentBesideCall }, DecisionLeave, WhySubagentBesideCall},
		{"the prompt's look says " + string(WhyNoOpenCall), func(in *DecideInput) { in.PromptRefusal = WhyNoOpenCall }, DecisionLeave, WhyNoOpenCall},
		{"the prompt's look says " + string(WhyStatusRecordUndecided), func(in *DecideInput) { in.PromptRefusal = WhyStatusRecordUndecided }, DecisionCantTell, WhyStatusRecordUndecided},
		{"the prompt's look says " + string(WhyTerminalAttached), func(in *DecideInput) { in.PromptRefusal = WhyTerminalAttached }, DecisionLeave, WhyTerminalAttached},
		{"a blocking need before the prompt's look", func(in *DecideInput) {
			in.NeedsConnected, in.Case = true, CaseBlocking
			in.PromptRefusal = WhyQuestionOpen
		}, DecisionLeave, WhyBlockingNeed},
		{"the prompt's look before the rows that wait", func(in *DecideInput) {
			in.PromptRefusal = WhyNoOpenCall
			in.Attempts = MaxAttempts
			in.FirstSeen = now
			in.CanAct = true
		}, DecisionLeave, WhyNoOpenCall},
		{"two attempts go on", func(in *DecideInput) { in.Attempts = MaxAttempts - 1 }, DecisionWouldAct, WhyNobodyThere},
		{"three attempts", func(in *DecideInput) { in.Attempts = MaxAttempts }, DecisionLeave, WhyAttemptsUsed},
		{"attempts used and daily limit gives attempts-used", func(in *DecideInput) {
			in.Attempts = MaxAttempts
			in.Wakes = times(now, DailyWakes, time.Hour)
		}, DecisionLeave, WhyAttemptsUsed},
		{"six wakes in a day with the count reset", func(in *DecideInput) {
			in.Wakes = times(now, DailyWakes, time.Hour)
		}, DecisionLeave, WhyDailyLimit},
		{"five wakes and an act in flight", func(in *DecideInput) {
			in.Wakes = times(now, DailyWakes-1, time.Hour)
			in.InFlight = now.Add(-time.Minute)
		}, DecisionLeave, WhyDailyLimit},
		{"five wakes in a day and one 25 hours old", func(in *DecideInput) {
			in.Wakes = append(times(now, DailyWakes-1, time.Hour), now.Add(-25*time.Hour))
		}, DecisionWouldAct, WhyNobodyThere},
		{"daily limit and host limit gives daily-limit", func(in *DecideInput) {
			in.Wakes = times(now, DailyWakes, time.Hour)
			in.HostActs = times(now, HostActs, time.Minute)
		}, DecisionLeave, WhyDailyLimit},
		{"twelve host acts in the last hour", func(in *DecideInput) {
			in.HostActs = times(now, HostActs, time.Minute)
		}, DecisionLeave, WhyHostLimit},
		{"eleven host acts and one 61 minutes old", func(in *DecideInput) {
			in.HostActs = append(times(now, HostActs-1, time.Minute), now.Add(-61*time.Minute))
		}, DecisionWouldAct, WhyNobodyThere},
		{"host limit and person active gives host-limit", func(in *DecideInput) {
			in.HostActs = times(now, HostActs, time.Minute)
			in.Facts.LastPersonActivity.Value = now.Add(-time.Minute)
		}, DecisionLeave, WhyHostLimit},
		{"person active 29 minutes ago", func(in *DecideInput) {
			in.Facts.LastPersonActivity.Value = now.Add(-29 * time.Minute)
		}, DecisionLeave, WhyPersonActive},
		{"person active 30 minutes ago", func(in *DecideInput) {
			in.Facts.LastPersonActivity.Value = now.Add(-PersonWindow)
		}, DecisionWouldAct, WhyNobodyThere},
		{"person active and too soon gives person-active", func(in *DecideInput) {
			in.Facts.LastPersonActivity.Value = now.Add(-time.Minute)
			in.FirstSeen = now
		}, DecisionLeave, WhyPersonActive},
		{"person and unattributed active gives person-active", func(in *DecideInput) {
			in.Facts.LastPersonActivity.Value = now.Add(-time.Minute)
			in.Facts.LastUnattributedActivity.Value = now.Add(-time.Minute)
		}, DecisionLeave, WhyPersonActive},
		{"host limit and unattributed active gives host-limit", func(in *DecideInput) {
			in.HostActs = times(now, HostActs, time.Minute)
			in.Facts.LastUnattributedActivity.Value = now.Add(-time.Minute)
		}, DecisionLeave, WhyHostLimit},
		{"unattributed turn 29 minutes ago", func(in *DecideInput) {
			in.Facts.LastUnattributedActivity.Value = now.Add(-29 * time.Minute)
		}, DecisionLeave, WhyUnattributedActive},
		{"unattributed turn on a host that can act", func(in *DecideInput) {
			in.Facts.LastUnattributedActivity.Value = now.Add(-time.Minute)
			in.CanAct = true
		}, DecisionLeave, WhyUnattributedActive},
		{"unattributed turn with an old person turn", func(in *DecideInput) {
			in.Facts.LastPersonActivity.Value = now.Add(-2 * time.Hour)
			in.Facts.LastUnattributedActivity.Value = now.Add(-time.Minute)
		}, DecisionLeave, WhyUnattributedActive},
		{"unattributed turn 30 minutes ago", func(in *DecideInput) {
			in.Facts.LastUnattributedActivity.Value = now.Add(-PersonWindow)
		}, DecisionWouldAct, WhyNobodyThere},
		{"unattributed active and too soon gives unattributed-active", func(in *DecideInput) {
			in.Facts.LastUnattributedActivity.Value = now.Add(-time.Minute)
			in.FirstSeen = now
		}, DecisionLeave, WhyUnattributedActive},
		{"first pass on the dialog", func(in *DecideInput) { in.FirstSeen = now }, DecisionLeave, WhyTooSoon},
		{"nine minutes", func(in *DecideInput) { in.FirstSeen = now.Add(-9 * time.Minute) }, DecisionLeave, WhyTooSoon},
		{"ten minutes", func(*DecideInput) {}, DecisionWouldAct, WhyNobodyThere},
		{"a host that can act", func(in *DecideInput) { in.CanAct = true }, DecisionAct, WhyNobodyThere},
	}
	reached := map[DecisionReason]bool{}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in := base
			c.edit(&in)
			d, r := Decide(in)
			if d != c.decision || r != c.reason {
				t.Fatalf("Decide = %s, %s; want %s, %s", d, r, c.decision, c.reason)
			}
		})
		reached[c.reason] = true
	}
	// Every reason the table gives has a case: the listed reasons up to
	// nobody-there, the table's last row.
	for _, r := range decisionReasons {
		if !reached[r.reason] {
			t.Errorf("no case reaches %q", r.reason)
		}
		if r.reason == WhyNobodyThere {
			break
		}
	}
}

// times is n times before now, step apart, the first one step before now.
func times(now time.Time, n int, step time.Duration) []time.Time {
	ts := make([]time.Time, n)
	for i := range ts {
		ts[i] = now.Add(-time.Duration(i+1) * step)
	}
	return ts
}

// typedConstants reads the package's non-test source and returns the value of
// every string constant declared with the type named typ.
func typedConstants(t *testing.T, typ string) map[string]bool {
	t.Helper()
	fset := token.NewFileSet()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]bool{}
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range f.Decls {
			gd, ok := decl.(*ast.GenDecl)
			if !ok || gd.Tok != token.CONST {
				continue
			}
			for _, spec := range gd.Specs {
				vs := spec.(*ast.ValueSpec)
				id, ok := vs.Type.(*ast.Ident)
				if !ok || id.Name != typ {
					continue
				}
				for _, v := range vs.Values {
					lit, ok := v.(*ast.BasicLit)
					if !ok || lit.Kind != token.STRING {
						t.Fatalf("a %s constant in %s isn't a string literal", typ, name)
					}
					s, _ := strconv.Unquote(lit.Value)
					out[s] = true
				}
			}
		}
	}
	return out
}

// TestDecisionTablesNameEveryConstant holds the decision and reason tables the
// guide prints to the code: every Decision and DecisionReason constant
// declared in the package is listed once, and nothing else is.
func TestDecisionTablesNameEveryConstant(t *testing.T) {
	listed := map[string]bool{}
	for _, r := range decisionWords {
		if listed[string(r.decision)] || r.meaning == "" {
			t.Errorf("decision %q is listed twice or has no meaning", r.decision)
		}
		listed[string(r.decision)] = true
	}
	if want := typedConstants(t, "Decision"); !maps.Equal(listed, want) {
		t.Errorf("the decision table lists %v, the code declares %v", slices.Sorted(maps.Keys(listed)), slices.Sorted(maps.Keys(want)))
	}
	listed = map[string]bool{}
	for _, r := range decisionReasons {
		if listed[string(r.reason)] || r.meaning == "" {
			t.Errorf("reason %q is listed twice or has no meaning", r.reason)
		}
		listed[string(r.reason)] = true
	}
	if want := typedConstants(t, "DecisionReason"); !maps.Equal(listed, want) {
		t.Errorf("the reason table lists %v, the code declares %v", slices.Sorted(maps.Keys(listed)), slices.Sorted(maps.Keys(want)))
	}
	if !strings.Contains(RenderDecisionReasonMarkdown(), "`"+ConditionLedgerMissing+"`") {
		t.Errorf("the reason table doesn't name the %s condition", ConditionLedgerMissing)
	}
}
