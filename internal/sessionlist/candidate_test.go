package sessionlist

import (
	"testing"

	"github.com/tsukumogami/niwa/internal/workspace"
)

// Two sessions held in one instance, one after the other, have one dispatch and
// one launch record, which names the later. It goes to that session, whichever
// session record comes first.
func TestJoinCandidatesGivesTheRecordToTheSessionItNames(t *testing.T) {
	const dispatch = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	earlier := workspace.SessionMapping{SessionID: "11111111-1111-4111-8111-111111111111", DispatchID: dispatch}
	later := workspace.SessionMapping{SessionID: "22222222-2222-4222-8222-222222222222", DispatchID: dispatch}
	launch := workspace.LaunchRecord{SessionID: later.SessionID, DispatchID: dispatch}
	for _, mappings := range [][]workspace.SessionMapping{{earlier, later}, {later, earlier}} {
		got := JoinCandidates("/ws", mappings, []workspace.LaunchRecord{launch})
		if len(got) != 2 {
			t.Fatalf("there are %d candidates: %+v", len(got), got)
		}
		for _, c := range got {
			if has := c.Launch != nil; has != (c.Mapping.SessionID == later.SessionID) {
				t.Errorf("session %s has the launch record: %v", c.Mapping.SessionID, has)
			}
		}
	}
}

// A session a program registered again in another instance has a launch record
// of each dispatch. The session record says which is its own.
func TestJoinCandidatesTakesTheRecordTheMappingNames(t *testing.T) {
	const session = "11111111-1111-4111-8111-111111111111"
	first := workspace.LaunchRecord{SessionID: session, DispatchID: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", InstanceName: "ws+a-aaaaaaaa"}
	later := workspace.LaunchRecord{SessionID: session, DispatchID: "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb", InstanceName: "ws+b-bbbbbbbb"}
	for name, tc := range map[string]struct {
		mapped, want string
	}{
		"the later one":      {later.DispatchID, later.DispatchID},
		"the first one":      {first.DispatchID, first.DispatchID},
		"a dispatch of none": {"cccccccc-cccc-4ccc-8ccc-cccccccccccc", first.DispatchID},
		"a mapping without":  {"", first.DispatchID},
	} {
		got := JoinCandidates("/ws", []workspace.SessionMapping{{SessionID: session, DispatchID: tc.mapped}}, []workspace.LaunchRecord{first, later})
		if len(got) != 2 || got[0].Launch == nil || got[0].Launch.DispatchID != tc.want || got[1].Mapping != nil {
			t.Errorf("%s: %+v", name, got)
		}
	}
}
