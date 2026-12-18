package gate

import (
	"path/filepath"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
)

const recordCopyDispatch = "7f1d2c3b-9a8e-4d6c-b5a4-0e1f2a3b4c5d"

// TestProtectedRecordCopies: the workspace root keeps a copy of every
// dispatch's launch record in .niwa-lineage-authority/, which niwa resume
// and niwa reset restore into the instance. A write to a copy, or the
// removal or renaming of the directory, is gate-write, so a session can't
// add a role to the record a later restore puts back.
func TestProtectedRecordCopies(t *testing.T) {
	env, inst := protectFixture(t)
	root := env.WorkspaceRoot
	copyDir := filepath.Join(root, ".niwa-lineage-authority")
	copyFile := filepath.Join(copyDir, recordCopyDispatch+".json")
	writeFile(t, copyFile, "{}\n")
	for _, p := range []string{
		copyFile,
		copyDir,
		filepath.Join(copyDir, recordCopyDispatch+".lock"),
		filepath.Join(root, ".NIWA-Lineage-Authority", recordCopyDispatch+".json"),
	} {
		if !ProtectedWrite(p, env) {
			t.Errorf("ProtectedWrite(%s) = false, want true", p)
		}
	}
	holder := bound(authority.Autonomous, "", allAuthorities...)
	for _, tc := range []struct{ cmd, dir string }{
		{"echo x > .niwa-lineage-authority/" + recordCopyDispatch + ".json", root},
		{"cp payload.json ../.niwa-lineage-authority/" + recordCopyDispatch + ".json", inst},
		{"tee .niwa-lineage-authority/" + recordCopyDispatch + ".json < payload.json", root},
		{"mv .niwa-lineage-authority /tmp/elsewhere", root},
		{"rm -rf .niwa-lineage-authority", root},
	} {
		ops := gateWrites(tc.cmd, tc.dir, env)
		if len(ops) == 0 {
			t.Errorf("%s in %s: no gate-write", tc.cmd, filepath.Base(tc.dir))
			continue
		}
		for _, b := range []Binding{holder, notDispatched(false)} {
			v := Decide(Input{Operations: ops, Instance: inst}, Floor(), binder(b), "default")
			wantVerdict(t, tc.cmd, v, VerdictDeny)
			if v.Rule != RuleGateWrite {
				t.Errorf("%s: rule %q, want gate-write", tc.cmd, v.Rule)
			}
		}
	}
}
