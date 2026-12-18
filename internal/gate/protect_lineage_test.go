package gate

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
)

const lineageEntryDispatch = "3c2b1a09-8f7e-4d6c-9b5a-4e3f2a1b0c9d"

// TestProtectedLineageStore: the workspace root's lineage store,
// .niwa-lineage/, holds the parent link of every dispatch, and the dispatch
// subtree niwa stop, cleanup and retire act on is walked from it, ended
// dispatches included. A write to an entry, or the removal or renaming of
// the store, is gate-write, so a session can't rewrite an entry to move
// another dispatch's sessions into its own subtree. niwa writes entries
// itself, never through an agent tool call.
func TestProtectedLineageStore(t *testing.T) {
	env, inst := protectFixture(t)
	root := env.WorkspaceRoot
	store := filepath.Join(root, ".niwa-lineage")
	entry := filepath.Join(store, lineageEntryDispatch+".json")
	writeFile(t, entry, "{}\n")
	for _, p := range []string{
		entry,
		store,
		filepath.Join(store, "."+lineageEntryDispatch+".tmp"),
		filepath.Join(root, ".NIWA-Lineage", lineageEntryDispatch+".json"),
	} {
		if !ProtectedWrite(p, env) {
			t.Errorf("ProtectedWrite(%s) = false, want true", p)
		}
	}
	holder := bound(authority.Autonomous, "", allAuthorities...)
	for _, tc := range []struct{ cmd, dir string }{
		{"echo x > .niwa-lineage/" + lineageEntryDispatch + ".json", root},
		{"echo x > ../.niwa-lineage/" + lineageEntryDispatch + ".json", inst},
		{"cp payload.json ../.niwa-lineage/" + lineageEntryDispatch + ".json", inst},
		{"tee .niwa-lineage/" + lineageEntryDispatch + ".json < payload.json", root},
		{"mv .niwa-lineage /tmp/elsewhere", root},
		{"mv ../.niwa-lineage/" + lineageEntryDispatch + ".json x.json", inst},
		{"rm -rf .niwa-lineage", root},
		{"rm -rf ../.niwa-lineage", inst},
		{"cp -l ../.niwa-lineage/" + lineageEntryDispatch + ".json h.json", inst},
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

// TestLineageStoreHardLink: an existing hard link to a lineage entry is the
// entry under another name, so writing through it is gate-write.
func TestLineageStoreHardLink(t *testing.T) {
	env, inst := protectFixture(t)
	entry := filepath.Join(env.WorkspaceRoot, ".niwa-lineage", lineageEntryDispatch+".json")
	writeFile(t, entry, "{}\n")
	linked := filepath.Join(inst, "repo", "linked-entry.json")
	if err := os.Link(entry, linked); err != nil {
		t.Skipf("hard links unavailable: %v", err)
	}
	if !ProtectedWrite(linked, env) {
		t.Error("an existing hard link to a lineage entry isn't protected")
	}
}

// TestHoldsProtectedLineageStore: a directory whose only protected content
// is a lineage store holds a protected path, so removing or renaming it
// takes the store along and is gate-write.
func TestHoldsProtectedLineageStore(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, ".niwa-lineage", lineageEntryDispatch+".json"), "{}\n")
	if !holdsProtected(dir) {
		t.Errorf("holdsProtected(%s) = false for a directory holding .niwa-lineage", dir)
	}
}
