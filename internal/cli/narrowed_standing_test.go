package cli

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/testutil/fixturews"
)

// No standing a claim narrowed is let through as a person by the key that lets
// a caller with no terminal through, though that key takes the same caller's
// standing as niwa placed it.
func TestANarrowedStandingIsNeverAnUnattendedPerson(t *testing.T) {
	w := fixturews.New(t)
	w.Use(t)
	w.RecordCallerKey(t, w.Stopped)
	home := unattendedMachine(t, unattendedKey)
	const pid = 4211
	records := filepath.Join(home, ".claude", "sessions")
	if err := os.MkdirAll(records, 0o700); err != nil {
		t.Fatal(err)
	}
	record := func(start string) {
		body := fmt.Appendf(nil, `{"pid":%d,"sessionId":%q,"procStart":%q}`, pid, w.Running.ID, start)
		if err := os.WriteFile(filepath.Join(records, fmt.Sprintf("%d.json", pid)), body, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(callerplace.StubSessionRecord(pid, records))
	above := func(v callerplace.Verdict, detail string) {
		t.Cleanup(callerplace.StubAncestry(func() callerplace.AncestryVerdict {
			return callerplace.AncestryVerdict{Verdict: v, Detail: detail}
		}))
	}
	placed := map[string]attribution.Attribution{
		// These two depend on the terminal of whoever runs the test.
		"a person":    {Kind: attribution.Person, Evidence: callerplace.EvidenceTerminalNoAgent},
		"no terminal": destroyCron,
	}
	// Each case is set up on top of the ones before it.
	for _, c := range []struct {
		name    string
		setUp   func()
		kind    attribution.Kind
		session string
	}{
		{"an ancestor that can't be read", func() { above(callerplace.AncestryUnknown, "process 5 couldn't be read") }, attribution.Unknown, ""},
		{"an agent above, with no record", func() { above(callerplace.AncestryAgent, "process 4211 is claude") }, attribution.Agent, ""},
		{"an agent above, whose record has no start", func() { record("") }, attribution.Agent, ""},
		{"an agent above, whose record names its session", func() { record(callerplace.StubRecordProcStart()) }, attribution.Agent, w.Running.ID},
		{"an agent's variable", func() {
			if err := os.RemoveAll(records); err != nil {
				t.Fatal(err)
			}
			above(callerplace.AncestryNone, "")
			t.Setenv("CLAUDECODE", "1")
		}, attribution.Agent, ""},
		{"a caller key of no session", func() { t.Setenv(config.CallerKeyEnv, "nope") }, attribution.Agent, ""},
		{"a session's caller key", func() { t.Setenv(config.CallerKeyEnv, w.Stopped.CallerKey) }, attribution.Agent, w.Stopped.ID},
	} {
		c.setUp()
		a := callerplace.PlaceWithSessionRecord(w.Root)
		if a.Kind != c.kind || a.Session != c.session {
			t.Fatalf("%s: placed as %+v, want the kind %s and the session %q", c.name, a, c.kind, c.session)
		}
		placed[c.name] = a
	}

	let := map[string]int{}
	for name, a := range placed {
		for _, claim := range []attribution.Kind{"", attribution.Person, attribution.Agent, attribution.Unknown, "operator"} {
			narrowed := callerplace.Narrow(a, claim)
			var stderr bytes.Buffer
			got := unattendedPerson(&stderr, "destroy", w.Root, narrowed)
			if narrowed.Kind == a.Kind {
				if narrowed != a {
					t.Errorf("%s: the claim %q changed no kind and left %+v of %+v", name, claim, narrowed, a)
				}
				if got != a {
					let[name]++
				}
				continue
			}
			if narrowed.IsPerson() || narrowed.Session != "" || narrowed.Evidence != callerplace.EvidenceNarrowedByClaim {
				t.Errorf("%s: the claim %q left %+v", name, claim, narrowed)
			}
			if got != narrowed || stderr.Len() != 0 {
				t.Errorf("%s: with the claim %q, the unattended key made it %+v and printed %q", name, claim, got, stderr.String())
			}
		}
	}
	// Every claim leaves this caller as niwa placed it.
	if len(let) != 1 || let["no terminal"] != 5 {
		t.Errorf("the unattended key let through %v, want only the caller with no terminal, five times", let)
	}
}
