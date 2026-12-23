package cli

import (
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
)

// When the share that leaves out dispatching is the one recorded for the
// instance the dispatch runs in or names, not the calling session's own, the
// refusal says so, so the reader looks at the instance's record. Every such
// refusal still carries "share leaves out dispatching".
func TestDispatchShare_InstanceWithholdingNamesTheInstance(t *testing.T) {
	const callerDispatchID = "22222222-2222-4222-8222-222222222222"
	const sessionShare = "the dispatching session's share"
	const instanceShare = "the share recorded for the instance this dispatch runs in or names"
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, root, withheld string)
	}{
		{"a mapped caller whose own share allows, --parent-from naming the withheld instance", func(t *testing.T, root, withheld string) {
			plainTerminalEnv(t)
			own := strings.Replace(dispatcherRecord(t, true, authority.LayerRootShare), parentDispatchID, callerDispatchID, 1)
			inst := installedInstance(t, root, "test-ws-caller", own)
			checkMapping(t, root, callerSessionID, inst, "dispatch", callerDispatchID)
			t.Setenv("CLAUDE_CODE_SESSION_ID", callerSessionID)
			dispatchParentFrom, dispatchParentFromSet = withheld, true
		}},
		{"a caller that can't be identified, anchored with --parent-from", func(t *testing.T, _, withheld string) {
			agentSessionEnv(t, "")
			dispatchParentFrom, dispatchParentFromSet = withheld, true
		}},
		{"a caller that can't be identified, inside the instance", func(t *testing.T, _, withheld string) {
			agentSessionEnv(t, "")
			levelCapRoutes[0].setup(t, "", withheld)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resetParentFrom(t)
			root, f := authorityWorkspace(t, autonomousWorkspace, "")
			withheld := installedInstance(t, root, "test-ws-parent", dispatcherRecord(t, false, authority.LayerFlag))
			tc.setup(t, root, withheld)
			_, stderr, err := runDispatchCmd(t, "do a thing")
			if err == nil {
				t.Fatalf("dispatch launched under an instance whose share leaves out dispatching\n%s", stderr)
			}
			msg := err.Error()
			if strings.Contains(msg, sessionShare) || !strings.Contains(msg, instanceShare) {
				t.Errorf("the refusal names the wrong share: want %q, got:\n%s", instanceShare, msg)
			}
			for _, want := range []string{"share leaves out dispatching", "dispatch " + parentDispatchID} {
				if !strings.Contains(msg, want) {
					t.Errorf("refusal %q does not name %q", msg, want)
				}
			}
			if f.provisionCalled != 0 || f.launchCalled != 0 {
				t.Errorf("provisioned %d, launched %d times", f.provisionCalled, f.launchCalled)
			}
		})
	}
	// The calling session's own share still names the session.
	t.Run("the mapped caller's own share withholds", func(t *testing.T) {
		f := dispatcherWith(t, dispatcherRecord(t, false, authority.LayerFlag), levelCapRoutes[1])
		_, _, err := runDispatchCmd(t, "do a thing")
		if err == nil || !strings.Contains(err.Error(), sessionShare) {
			t.Errorf("err = %v, want a refusal naming %q", err, sessionShare)
		}
		if f.launchCalled != 0 {
			t.Errorf("launched %d times", f.launchCalled)
		}
	})
}

// A dispatcher record whose dispatch word this build doesn't know, such as
// the typo "witheld", withholds dispatching as a stored withheld does: the
// dispatch is refused, whichever share carries the word, and the refusal
// names the stored word.
func TestDispatchShare_UnknownDispatchWordRefuses(t *testing.T) {
	unknown := func(t *testing.T) string {
		rec := dispatcherRecord(t, false, authority.LayerFlag)
		if !strings.Contains(rec, `"withheld"`) {
			t.Fatalf("dispatcher record has no withheld dispatch word:\n%s", rec)
		}
		return strings.Replace(rec, `"withheld"`, `"witheld"`, 1)
	}
	for _, tc := range []struct {
		name  string
		route int
		share string
	}{
		{"inside the instance", 0, "the share recorded for the instance this dispatch runs in or names"},
		{"the mapped caller's own share", 1, "the dispatching session's share"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := dispatcherWith(t, unknown(t), levelCapRoutes[tc.route])
			_, stderr, err := runDispatchCmd(t, "do a thing")
			if err == nil {
				t.Fatalf("dispatch launched under a share whose dispatch word is unknown\n%s", stderr)
			}
			for _, want := range []string{"share leaves out dispatching", tc.share, `"witheld"`} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("refusal %q does not name %q", err.Error(), want)
				}
			}
			if f.provisionCalled != 0 || f.launchCalled != 0 {
				t.Errorf("provisioned %d, launched %d times", f.provisionCalled, f.launchCalled)
			}
		})
	}
}
