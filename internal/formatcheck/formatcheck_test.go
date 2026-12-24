package formatcheck

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/formatdef"
	"github.com/tsukumogami/niwa/internal/testutil/fixturews"
	"github.com/tsukumogami/niwa/internal/workspace"
)

const sessionState = "session-state"

// writeSessionState has niwa's writer produce a dispatched session's file of
// the given version: the ledger entry a retask leaves and a change of mode,
// which for version 2 says who made it.
func writeSessionState(t *testing.T, version int) []byte {
	t.Helper()
	s := fixturews.New(t).Stopped
	mode := &workspace.ModeFact{
		Value: "interactive", SetBy: workspace.ModeSetByPerson, Via: workspace.ModeViaOutside,
		SetAt: fixturews.Created.Add(2 * time.Hour),
	}
	if version == 2 {
		mode.Attribution = &attribution.Attribution{Kind: attribution.Person, Evidence: "a controlling terminal"}
	}
	if _, err := workspace.UpdateSessionState(t.Context(), s.Root, s.ID, "formatcheck", func(st *workspace.SessionState) error {
		st.Mode = mode
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	file, err := os.ReadFile(fixturews.SessionStatePath(s))
	if err != nil {
		t.Fatal(err)
	}
	return file
}

func readIndex(t *testing.T) *formatdef.Index {
	t.Helper()
	x, err := formatdef.ReadIndex(os.DirFS("../../formats"))
	if err != nil {
		t.Fatal(err)
	}
	return x
}

// The session-state file niwa writes passes against the published definition
// of the version it states, and that version is listed as one niwa writes.
func TestSessionStateMatchesItsDefinition(t *testing.T) {
	x := readIndex(t)
	for _, version := range []int{1, 2} {
		file := writeSessionState(t, version)
		e, err := x.Check(sessionState, file)
		if err != nil {
			t.Errorf("the file niwa wrote doesn't match its definition: %v\n%s", err, file)
			continue
		}
		if e.Version != version || e.Status != formatdef.Written {
			t.Errorf("the file niwa wrote is of %s version %d, listed as %s; want version %d, listed as %s", e.Format, e.Version, e.Status, version, formatdef.Written)
			continue
		}
		t.Logf("the session-state file niwa wrote passes against version %d, listed as %s", e.Version, e.Status)
	}
}

// A copy with a required member removed fails, naming the format, the version
// and the member.
func TestSessionStateWithoutARequiredMemberFails(t *testing.T) {
	x := readIndex(t)
	for version, want := range map[int]string{
		1: "session-state version 1: the member mode.set_by is required and missing",
		2: "session-state version 2: the member mode.attribution.evidence is required and missing",
	} {
		var doc map[string]any
		if err := json.Unmarshal(writeSessionState(t, version), &doc); err != nil {
			t.Fatal(err)
		}
		mode := doc["mode"].(map[string]any)
		if version == 1 {
			delete(mode, "set_by")
		} else {
			delete(mode["attribution"].(map[string]any), "evidence")
		}
		file, err := json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		_, err = x.Check(sessionState, file)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("the copy with a member removed gave %v, want %q", err, want)
			continue
		}
		t.Logf("rejected: %v", err)
	}
}
