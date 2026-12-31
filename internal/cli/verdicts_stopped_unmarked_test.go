package cli

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
)

// niwa reap --verdict-only gives a stopped session with no retire mark a reason
// of its own. The verdict, the removal answer and that check's evidence are
// what they were, and what else holds the instance is listed beside it, in the
// document and in the text form.
func TestReapVerdictOnlyNamesAStoppedUnmarkedSession(t *testing.T) {
	const unmarked = "liveness|stopped-unmarked|held|its session is stopped and it carries no retire mark"
	cases := map[string]struct {
		procs    func(inst string) *removal.Listing
		unpushed bool
		want     []string // each check|reason|answer|evidence
	}{
		"nothing else": {
			procs: func(string) *removal.Listing { return &removal.Listing{} },
			want:  []string{unmarked},
		},
		"a process inside": {
			procs: func(inst string) *removal.Listing {
				return &removal.Listing{Procs: []removal.Process{{PID: 4242, Cwd: filepath.Join(inst, "tools")}}}
			},
			want: []string{unmarked, "liveness||held|a live process has its working directory in the instance: pid 4242 in tools"},
		},
		"an unreadable process list": {
			procs: func(string) *removal.Listing { return &removal.Listing{Err: errors.New("no ps")} },
			// The session's job directory is looked at apart from the instance,
			// and its words name a temporary directory.
			want: []string{unmarked, "liveness||could-not-check|the process listing failed: no ps", "liveness||could-not-check|job directory"},
		},
		"an unpushed commit": {
			procs:    func(string) *removal.Listing { return &removal.Listing{} },
			unpushed: true,
			want:     []string{unmarked, "repository||held|"},
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			f := newPassFixture(t)
			_, cfg := configDirHome(t)
			writeJobEntry(t, filepath.Join(cfg, "jobs"), passSessionID)
			if c.unpushed {
				f.commitUnpushed(t, "never-pushed")
			}
			prev := removalpass.ListProcessesFunc
			removalpass.ListProcessesFunc = func(context.Context, *removal.Env) *removal.Listing { return c.procs(f.inst) }
			t.Cleanup(func() { removalpass.ListProcessesFunc = prev })

			out, _, err := runReapCommand(t, f.root, "--verdict-only", "--json")
			if err != nil {
				t.Fatal(err)
			}
			doc := decodeVerdictsStrictly(t, strings.NewReader(out))
			if len(doc.Units) != 1 {
				t.Fatalf("%d units, want 1:\n%s", len(doc.Units), out)
			}
			u := doc.Units[0]
			if u.Verdict != "keep" || u.Answer != "held" {
				t.Errorf("verdict %q, removal answer %q; want keep and held", u.Verdict, u.Answer)
			}
			var got []string
			for i, ch := range u.Checks {
				line := ch.Check + "|" + ch.Reason + "|" + ch.Answer + "|"
				// The repository check's own words aren't this test's.
				switch {
				case ch.Check == "liveness" && len(ch.Paths) == 1 && ch.Paths[0] == "job:":
					line += "job directory"
				case ch.Check == "liveness":
					line += ch.Evidence
				}
				// Checks the preview's own look at the repositories adds
				// come after the rule's.
				if i < len(c.want) {
					got = append(got, line)
				} else if ch.Check == "liveness" || ch.Reason != "" {
					t.Errorf("one more check than expected: %s", line)
				}
			}
			if !reflect.DeepEqual(got, c.want) {
				t.Errorf("checks %q\nwant   %q", got, c.want)
			}
			if !c.unpushed && len(u.Checks) != len(c.want) {
				t.Errorf("%d checks, want %d:\n%s", len(u.Checks), len(c.want), out)
			}
			if n := strings.Count(out, `"reason": "stopped-unmarked"`); n != 1 {
				t.Errorf("the document has the reason %d times, want once:\n%s", n, out)
			}

			text, _, err := runReapCommand(t, f.root, "--verdict-only")
			if err != nil {
				t.Fatal(err)
			}
			liveness := 0
			for _, w := range c.want {
				if strings.HasPrefix(w, "liveness|") {
					liveness++
				}
			}
			if n := strings.Count(text, "  liveness check: "); n != liveness {
				t.Errorf("the text form has %d liveness lines, want %d:\n%s", n, liveness, text)
			}
		})
	}
}

// Stopped is what the session's job entry says, so an open session that is idle
// has the reason too. When Claude Code lists it as running, a session check that
// names it stands beside the liveness check.
func TestReapVerdictOnlyShowsAnIdleRunningSessionBesideStoppedUnmarked(t *testing.T) {
	f := newPassFixture(t)
	_, cfg := configDirHome(t)
	writeTestFile(t, filepath.Join(cfg, "jobs", passSessionID, "state.json"),
		fmt.Sprintf(`{"sessionId":%q,"template":"bg","state":"done","tempo":"idle"}`, passSessionID))
	row := runningRow(passSessionID)
	row.Status = "idle"
	installFakeClaudeSessions(t, &fakeClaudeSessions{rows: []removalpass.ClaudeSessionRow{row}})
	prev := removalpass.ListProcessesFunc
	removalpass.ListProcessesFunc = func(context.Context, *removal.Env) *removal.Listing { return &removal.Listing{} }
	t.Cleanup(func() { removalpass.ListProcessesFunc = prev })

	out, _, err := runReapCommand(t, f.root, "--verdict-only", "--json")
	if err != nil {
		t.Fatal(err)
	}
	doc := decodeVerdictsStrictly(t, strings.NewReader(out))
	if len(doc.Units) != 1 {
		t.Fatalf("%d units, want 1:\n%s", len(doc.Units), out)
	}
	u := doc.Units[0]
	if u.Verdict != "keep" || u.Answer != "held" {
		t.Errorf("verdict %q, removal answer %q; want keep and held", u.Verdict, u.Answer)
	}
	var got []string
	for _, ch := range u.Checks {
		got = append(got, ch.Check+"|"+ch.Reason+"|"+ch.Answer+"|"+strings.Join(ch.Sessions, ","))
	}
	want := []string{"liveness|stopped-unmarked|held|", "session||held|" + passSessionID}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("checks %q\nwant   %q", got, want)
	}
}
