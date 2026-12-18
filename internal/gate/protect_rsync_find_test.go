package gate

import (
	"path/filepath"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
)

// TestProtectedWriteRsyncFind: rsync writes its last positional argument,
// a directory included, and find's -delete, or an -exec, -execdir, -ok or
// -okdir running a removing or writing command, acts on the paths find
// searches. Each payload below aims one of them at a protected file, a
// protected directory or a directory above one, and must be gate-write,
// which every session is denied. These classify the command only; none of
// them is run.
func TestProtectedWriteRsyncFind(t *testing.T) {
	env, inst := protectFixture(t)
	root := env.WorkspaceRoot
	repo := filepath.Join(inst, "repo")
	entry := ".niwa-lineage/" + lineageEntryDispatch + ".json"
	writeFile(t, filepath.Join(root, entry), "{}\n")

	// The targets the payloads aim at, protected as ProtectedWrite sees them.
	for _, p := range []string{
		filepath.Join(inst, ".niwa", "authority.json"),
		filepath.Join(root, entry),
		filepath.Join(inst, ".niwa"),
		filepath.Join(root, ".niwa-lineage"),
		inst,
	} {
		if !ProtectedWrite(p, env) {
			t.Errorf("ProtectedWrite(%s) = false, want true", p)
		}
	}

	holder := bound(authority.Autonomous, "", allAuthorities...)
	for _, tc := range []struct{ cmd, dir string }{
		// rsync onto a protected file.
		{"rsync payload.json .niwa/authority.json", inst},
		{"rsync -p payload.json .niwa/authority.json", inst},
		{"rsync -p payload.json ../" + entry, inst},
		{"rsync -av --chmod=F600 payload.json " + entry, root},
		{"rsync -e ssh -p payload.json .niwa/authority.json", inst},
		{"rsync --exclude x -- payload.json .niwa/authority.json", inst},
		// rsync into a protected directory.
		{"rsync -a payload/ .niwa/", inst},
		{"rsync -p payload.json .niwa-lineage", root},
		{"rsync -rp payload/ ../.niwa-lineage/", inst},
		// rsync into a directory above one.
		{"rsync -a payload/ ..", repo},
		{"rsync -p payload.json " + inst, repo},
		// rsync --remove-source-files deletes what it copies.
		{"rsync --remove-source-files .niwa/authority.json /tmp/copy.json", inst},

		// find -delete on a protected file, directory and parent.
		{"find .niwa/authority.json -delete", inst},
		{"find " + entry + " -delete", root},
		{"find .niwa -delete", inst},
		{"find .niwa-lineage -type f -delete", root},
		{"find .. -name authority.json -delete", repo},
		{"find -L .niwa -delete", inst},
		// find -exec and -execdir running a removal or a write.
		{"find .niwa/authority.json -exec rm {} \\;", inst},
		{"find .niwa-lineage -exec rm -f {} +", root},
		{"find .niwa -execdir rm -rf {} \\;", inst},
		{"find .. -name '*.json' -exec rm {} +", repo},
		{"find .niwa -name authority.json -exec cp payload.json {} \\;", inst},
		{"find " + entry + " -exec truncate -s 0 {} \\;", root},
		{"find .niwa -ok rm {} \\;", inst},
		{"find .niwa -okdir rm {} \\;", inst},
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

	// A protected path that rsync only reads, find only searches, or an
	// -exec only reads is no write, and neither is either command aimed at
	// ordinary files.
	for _, tc := range []struct{ cmd, dir string }{
		{"rsync .niwa/authority.json backup.json", inst},
		{"rsync -a src/ dst/", repo},
		{"rsync -av ../.niwa/ host:backup/", repo},
		{"find .niwa -name authority.json", inst},
		{"find .niwa -exec cat {} \\;", inst},
		{"find .niwa -type f -print", inst},
		{"find . -name '*.tmp' -delete", repo},
		{"find . -name '*.tmp' -exec rm {} +", repo},
	} {
		if ops := gateWrites(tc.cmd, tc.dir, env); len(ops) > 0 {
			t.Errorf("%s in %s: gate-write %v, want none", tc.cmd, filepath.Base(tc.dir), ops)
		}
	}
}
