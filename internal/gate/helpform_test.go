package gate

import (
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
)

// testFlags is a niwa flag table shaped like the real one: apply takes an
// --instance value, watch schedule install has a dry run marked as writing
// nothing, reset has an unmarked one, raw parses no flags and other defines
// its own -h.
func testFlags() FlagTable {
	help := map[string]bool{"--help": true, "-h": true}
	values := func(kv ...any) map[string]bool {
		m := map[string]bool{"--help": false, "-h": false}
		for i := 0; i < len(kv); i += 2 {
			m[kv[i].(string)] = kv[i+1].(bool)
		}
		return m
	}
	return FlagTable{
		"":                       {TakesValue: values(), Help: help},
		"apply":                  {TakesValue: values("--instance", true, "-i", true, "--json", false), Help: help},
		"watch":                  {TakesValue: values("-x", false), Help: help},
		"watch schedule":         {TakesValue: values(), Help: help},
		"watch schedule install": {TakesValue: values("--dry-run", false, "--every", true, "-x", true), Help: help, DryRun: true},
		"reset":                  {TakesValue: values("--dry-run", false), Help: help},
		"raw":                    {TakesValue: values(), Help: help, RawArgs: true},
		"other":                  {TakesValue: map[string]bool{"--help": false, "-h": true}, Help: map[string]bool{"--help": true}},
	}
}

// helpTable asks for claude, niwa and the gh run family, denies curl, and
// ties make to an authority.
func helpTable() map[string]any {
	return table("commands", table(
		"ask", list("claude", "niwa", "gh"),
		"deny", list("curl"),
		"authority", table("make", "merge-pr"),
	))
}

func decideHelp(t *testing.T, line string, b Binding) Verdict {
	t.Helper()
	p, _ := mustPolicy(t, helpTable(), nil)
	in := classify(line, p)
	in.NiwaFlags = testFlags()
	return Decide(in, p, binder(b), ModeUnknown)
}

// Help forms aren't asked, for any session and with no roles at all; every
// near miss is decided as before (PRD help-form criteria).
func TestHelpFormsAreNotAsked(t *testing.T) {
	for _, b := range []struct {
		name string
		b    Binding
	}{
		{"not dispatched", notDispatched(false)},
		{"bound", bound(authority.Autonomous, "default")},
	} {
		for _, line := range []string{
			"niwa apply --help",
			"niwa apply -h",
			"niwa --help",
			"niwa -h",
			"niwa apply --json --help",
			"niwa apply --instance x --help",
			"niwa apply --instance=x --help",
			"niwa apply some-arg --help",
			"niwa watch schedule install --help",
			"niwa watch schedule install --dry-run",
			"niwa watch schedule install --every 5m --dry-run",
			"niwa other --help",
			"claude --help",
			"make --help",
			"niwa apply --help | head",
		} {
			v := decideHelp(t, line, b.b)
			wantRule(t, b.name+": "+line, v, VerdictNone, RuleHelpForm)
		}

		for _, line := range []string{
			"niwa apply --instance --help",
			"niwa apply -i --help",
			"niwa apply -- --help",
			"niwa apply --help=x",
			"niwa apply --help --help=false",
			"niwa apply -h --help=false",
			"niwa apply --help=false --help",
			"niwa apply -h=true",
			"niwa apply --help --help",
			"niwa apply -h --help",
			"niwa watch schedule install --dry-run --dry-run=false",
			"niwa watch schedule install --dry-run=false --dry-run",
			"niwa watch schedule install --dry-run=true",
			"niwa watch schedule install --dry-run --dry-run",
			"niwa watch schedule install --dry-run --help=false",
			"niwa apply --unknown --help",
			"niwa apply -ji --help",
			"niwa Apply --help",
			"NIWA apply --help",
			"./niwa apply --help",
			"/usr/local/bin/niwa apply --help",
			"X=1 niwa apply --help",
			"env niwa apply --help",
			"sh -c 'niwa apply --help'",
			"cd /tmp && niwa apply --help",
			"niwa apply $H",
			"niwa $C --help",
			"niwa watch -x --help schedule install",
			"niwa watch --help schedule install",
			"niwa watch schedule install -x --help",
			"niwa watch --dry-run schedule install",
			"niwa watch schedule install --dry-run=false",
			"niwa watch schedule install --dry-run=true",
			"niwa watch --dry-run",
			"niwa reset --dry-run",
			"niwa raw --help",
			"niwa other -h",
			"claude plugin --help",
			"claude -h",
			"claude $H",
			"claude --model x --help",
			"claude --help=x",
			"claude --help --help",
			"claude plugin install x --dry-run",
			"make target --help",
			"/usr/bin/claude --help",
		} {
			v := decideHelp(t, line, b.b)
			if v.Rule == RuleHelpForm || v.Verdict == VerdictNone {
				t.Errorf("%s: %q = %s rule %q, want it decided as without the help word", b.name, line, v.Verdict, v.Rule)
			}
		}

		// A deny rule and an operation are never lifted by a help word.
		if v := decideHelp(t, "curl --help", b.b); v.Verdict != VerdictDeny {
			t.Errorf("%s: curl --help = %s, want deny", b.name, v.Verdict)
		}
		// gh run rerun 1 --help is no operation to the classifier (gh
		// prints the help and reruns nothing), which predates the help
		// rule; the help rule adds nothing to it, so the gh ask rule still
		// asks.
		if v := decideHelp(t, "gh run rerun 1 --help", b.b); v.Rule == RuleHelpForm || v.Verdict != VerdictAsk {
			t.Errorf("%s: gh run rerun 1 --help = %s %q, want asked by the gh rule", b.name, v.Verdict, v.Rule)
		}
	}
}

// Without a flag table (a gate built outside niwa's command tree), no niwa
// help form is trusted; another tool's bare --help still is.
func TestHelpFormWithoutFlagTable(t *testing.T) {
	p, _ := mustPolicy(t, helpTable(), nil)
	v := Decide(classify("niwa apply --help", p), p, binder(notDispatched(false)), ModeUnknown)
	if v.Verdict == VerdictNone {
		t.Errorf("niwa apply --help with no flag table = %s, want asked", v.Verdict)
	}
	v = Decide(classify("claude --help", p), p, binder(notDispatched(false)), ModeUnknown)
	wantRule(t, "claude --help", v, VerdictNone, RuleHelpForm)
}

// A help form is decided before any binding is read: a line of help forms
// alone never calls bind.
func TestHelpFormNeedsNoBinding(t *testing.T) {
	p, _ := mustPolicy(t, helpTable(), nil)
	in := classify("niwa apply --help", p)
	in.NiwaFlags = testFlags()
	called := false
	v := Decide(in, p, func() (Binding, error) { called = true; return notDispatched(false), nil }, ModeUnknown)
	if called {
		t.Error("a help form read the binding")
	}
	wantRule(t, "niwa apply --help", v, VerdictNone, RuleHelpForm)
}

// A help form beside a command that's asked leaves the line asked.
func TestHelpFormOnCompoundLine(t *testing.T) {
	v := decideHelp(t, "niwa apply --help; claude plugin list", notDispatched(false))
	if v.Verdict != VerdictAsk {
		t.Errorf("verdict %s, want ask", v.Verdict)
	}
}
