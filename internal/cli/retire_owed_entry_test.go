package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/claudeconfig"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/removalpass"
)

// While niwa owes a session of the instance a wake, or can't tell, retire says to
// leave the other session and its job entry as they are, and how the work goes on.
// Once no wake is owed it names the way to clear the entry again.
func TestRetire_LeavesTheJobEntryWhileAWakeIsOwed(t *testing.T) {
	repair := "repair or make readable what is named above, and then run the same command again"
	for _, tc := range []struct {
		name   string
		listed bool
		target bool // the target works too
		owe    func(t *testing.T, dir string)
		want   []string
		never  string
	}{
		{name: "owed", owe: func(t *testing.T, dir string) { oweWake(t, dir, passSessionID) },
			want: []string{owedText, "a person can resume the session"}, never: repair},
		{name: "owed, the target working", target: true, owe: func(t *testing.T, dir string) { oweWake(t, dir, passSessionID) },
			want: []string{owedText, "a person can resume the session", "its own session is working too, stop that one with niwa stop"}, never: repair},
		{name: "given up on", owe: func(t *testing.T, dir string) { dropWake(t, dir, passSessionID) },
			want: []string{gaveUpText, "a person can resume the session"}, never: repair},
		{name: "under another id", owe: func(t *testing.T, dir string) { oweWake(t, dir, laterSID) },
			want: []string{owedText, laterSID, "a person can resume the session"}, never: repair},
		{name: "can't be told", owe: func(t *testing.T, dir string) {
			oweLost(t, dir)
			if err := os.RemoveAll(filepath.Join(claudeconfig.Dir(enginebase.HomeDir(), os.Getenv), "sessions")); err != nil {
				t.Fatal(err)
			}
		}, want: []string{"which instance it worked in can't be told"}},
		{name: "owed, the other listed", listed: true, owe: func(t *testing.T, dir string) { oweWake(t, dir, passSessionID) },
			want: []string{owedText, "session " + besideID + " also uses this instance", "a person can resume the session"}, never: repair},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newRetireFixture(t, true)
			installListingFake(t, &listingFake{}) // puts the listing back at the end
			var rows []removalpass.ClaudeSessionRow
			if tc.listed {
				rows = []removalpass.ClaudeSessionRow{{ID: besideID[:8], SessionID: besideID}}
			}
			removalpass.ListClaudeSessionsFunc = func(context.Context) ([]removalpass.ClaudeSessionRow, error) { return rows, nil }
			holderJob(t, f.jobsDir, besideID[:8], besideID, filepath.Join(f.inst, "app"), false)
			if tc.target {
				holderJob(t, f.jobsDir, passSessionID[:8], passSessionID, f.inst, true)
			}
			tc.owe(t, f.inst)

			doc, err := f.refusal(t, passSessionID)
			if doc.Reason != cleanupInstanceShared {
				t.Errorf("the reason is %q", doc.Reason)
			}
			said := err.Error()
			leave, clear := "leave its job entry as it is", "clear its job entry"
			if tc.listed {
				leave, clear = "leave that session as it is", "stops and removes"
			}
			if at := strings.Index(said, leave); at < 0 || at+len(leave) > 200 {
				t.Errorf("the first 200 characters don't say %q: %s", leave, said)
			}
			for _, w := range append(tc.want, "no mark was written") {
				if !strings.Contains(said, w) {
					t.Errorf("the refusal doesn't say %q: %s", w, said)
				}
			}
			for _, n := range []string{clear, "--force", tc.never} {
				if n != "" && strings.Contains(said, n) {
					t.Errorf("the refusal says %q: %s", n, said)
				}
			}
			f.unmarked(t)

			settleWake(t, passSessionID)
			settleWake(t, laterSID)
			if _, err := f.refusal(t, passSessionID); !strings.Contains(err.Error(), clear) || strings.Contains(err.Error(), leave) {
				t.Errorf("with no wake owed the refusal doesn't name the way on: %v", err)
			}
		})
	}
}
