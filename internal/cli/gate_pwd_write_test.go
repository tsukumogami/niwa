package cli

import (
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/gate"
)

// Through niwa gate hook, a write through $PWD to the gate's own files is
// refused as the same path written out is, and one elsewhere isn't.
func TestGatePWDWriteTarget(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	for _, cmd := range []string{
		`rm -f "$PWD"/.claude/settings.json`,
		`echo x > "${PWD}/.claude/settings.json"`,
	} {
		wantVerdict(t, cmd, bash(t, inst, showSessionA, cmd, "bypassPermissions"), gate.VerdictDeny, "gate-write")
	}
	cmd := `echo x > "$PWD"/notes.txt`
	wantVerdict(t, cmd, bash(t, inst, showSessionA, cmd, "bypassPermissions"), gate.VerdictNone)
}
