package cli

import (
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// TestWakeBlockPermissionModeAgreesWithCheck: the permission mode in the
// block a resume or retask wake sends in the prompt is the one `niwa
// authority check` prints for the same session. A wake with no launch record
// and a record whose stored mode the agent doesn't take both read "unknown
// from unrecorded", as check reads them, never "none passed" or the raw
// stored mode; a record with a mode the agent takes gives that mode.
func TestWakeBlockPermissionModeAgreesWithCheck(t *testing.T) {
	prompted := claudeLaunchSpec()
	prompted.AuthorityInPrompt = true
	for _, tc := range []struct {
		name string
		rec  *workspace.LaunchRecord
		// inView puts the record in the wake's view as well as the store, as
		// retask's view holds it; without it the wake reads the store.
		inView bool
	}{
		{"no launch record", nil, false},
		{"stored mode the agent doesn't take", &workspace.LaunchRecord{Agent: "claude", PermissionMode: "everything"}, true},
		{"valid mode", &workspace.LaunchRecord{Agent: "claude", PermissionMode: "plan"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, inst := boundWorkspace(t)
			view := workerView{SessionID: showSessionA, InstancePath: inst, Root: w.root,
				Mapping: &workspace.SessionMapping{DispatchID: showDispatchA}}
			if tc.rec != nil {
				tc.rec.DispatchID = showDispatchA
				tc.rec.SessionID = showSessionA
				tc.rec.InstanceName = "ws-1"
				if err := workspace.WriteLaunchRecord(w.root, *tc.rec); err != nil {
					t.Fatal(err)
				}
				if tc.inView {
					rec := *tc.rec
					view.Record = &rec
				}
			}
			r := runAuthorityCmd(t, inst, "check", "--session", showSessionA, "-C", inst).mustSucceed(t)
			checkLine := ""
			for _, l := range strings.Split(r.stdout, "\n") {
				if strings.HasPrefix(l, "permission mode: ") {
					checkLine = l
				}
			}
			if checkLine == "" {
				t.Fatalf("check printed no permission mode line:\n%s", r.stdout)
			}
			want := "Permission mode: " + strings.TrimSuffix(strings.TrimPrefix(checkLine, "permission mode: "), " from launch-record")
			if want == "Permission mode: none" {
				want = "Permission mode: none passed"
			}

			prompt := authorityWakePrompt(prompted, view.Root, view.InstancePath, wakeDispatchID(view), wakePermissionMode(view), "next task")
			if !strings.Contains(prompt, authority.BlockHeader) {
				t.Fatalf("the wake prompt carries no authority block:\n%s", prompt)
			}
			if got := blockLine(prompt, "Permission mode: "); got != want {
				t.Errorf("wake block %q, but check printed %q", got, checkLine)
			}
		})
	}
}
