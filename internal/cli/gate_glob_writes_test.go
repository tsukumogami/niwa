package cli

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/gate"
)

// globWritesPolicy is a workspace config whose role deps carries one
// glob_writes entry and no authority.
const globWritesPolicy = "[authority]\nceiling = []\n\n" +
	"[authority.roles.deps]\nauthorities = []\nglob_writes = [\"public/*/node_modules\"]\n"

// A session holding deps removes through a glob past the expansion bounds
// under the entry, named in the verdict; a session without the role is
// refused with the entry that would lift it, and a write that isn't a
// removal is refused for both. niwa authority check and niwa authority
// policy show the entry.
func TestGateExplainGlobWrites(t *testing.T) {
	gateTestEnv(t)
	_, inst := roleWorkspace(t, globWritesPolicy, "deps")
	writeShowFile(t, filepath.Join(inst, "public", "niwa", ".git", "HEAD"), "ref: refs/heads/main\n", 0o644)
	nm := filepath.Join(inst, "public", "niwa", "node_modules")
	for i := 0; i < 110; i++ {
		for j := 0; j < 92; j++ {
			writeShowFile(t, filepath.Join(nm, fmt.Sprintf("d%03d", i), fmt.Sprintf("f%02d.x", j)), "", 0o644)
		}
	}

	rm := "cd public/niwa/node_modules && rm -rf **/cache"
	if got := explainResults(t, inst, showSessionA, rm)[0]; got.Verdict != gate.VerdictNone || got.Rule != "role:deps" || !strings.Contains(got.Reason, "public/*/node_modules") {
		t.Errorf("%s = %+v, want none by role:deps naming the entry", rm, got)
	}
	if got := explainResults(t, inst, showSessionB, rm)[0]; got.Verdict != gate.VerdictDeny || got.Rule != gate.RuleGateWrite ||
		!strings.Contains(got.Reason, `role deps's glob_writes entry "public/*/node_modules" lifts it`) {
		t.Errorf("session without the role = %+v, want deny naming deps's entry", got)
	}
	touch := "touch public/niwa/node_modules/*/*.x"
	for _, s := range []string{showSessionA, showSessionB} {
		if got := explainResults(t, inst, s, touch)[0]; got.Verdict != gate.VerdictDeny || got.Rule != gate.RuleGateWrite {
			t.Errorf("%s for %s = %+v, want gate-write deny", touch, s, got)
		}
	}

	r := runAuthorityCmd(t, inst, "check", "--json", "--session", showSessionA, "-C", inst).mustSucceed(t)
	if !strings.Contains(r.stdout, `"glob_writes": [`) || !strings.Contains(r.stdout, `"public/*/node_modules"`) {
		t.Errorf("authority check does not show deps's glob_writes:\n%s", r.stdout)
	}
	t.Chdir(inst)
	out, stderr, err := runPolicy(t, false)
	if err != nil || !strings.Contains(out, "glob_writes: public/*/node_modules") {
		t.Errorf("authority policy (%v) does not show deps's glob_writes:\n%s%s", err, out, stderr)
	}
}
