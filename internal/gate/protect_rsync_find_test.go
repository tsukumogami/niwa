package gate

import (
	"path/filepath"
	"strings"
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

	assertRsyncFindClear(t, env, inst, repo)
}

// TestProtectedWriteRsyncFindForms: the forms the first pass missed. An
// rsync option whose value is a file or directory rsync writes; --read-batch,
// whose one operand is the destination; value options and clusters after the
// destination, and a word only known at run time there; find's -exec through
// a wrapper, a shell's -c text or rsync; find's -fprint family; find piped to
// xargs running a writer; an empty host before rsync's colon; and rsync's
// other program names. Each must be gate-write. None is run.
func TestProtectedWriteRsyncFindForms(t *testing.T) {
	env, inst := protectFixture(t)
	root := env.WorkspaceRoot
	repo := filepath.Join(inst, "repo")
	entry := ".niwa-lineage/" + lineageEntryDispatch + ".json"
	writeFile(t, filepath.Join(root, entry), "{}\n")

	holder := bound(authority.Autonomous, "", allAuthorities...)
	for _, tc := range []struct{ cmd, dir string }{
		// 1. Options whose value rsync writes, both spellings. A relative
		// --backup-dir or --partial-dir is under the destination.
		{"rsync -b --backup-dir=.niwa src/ dst/", inst},
		{"rsync -b --backup-dir .niwa src/ dst/", inst},
		{"rsync -b --backup-dir=../.niwa-lineage src/ inst/", root},
		{"rsync --partial-dir=.niwa src/ dst/", inst},
		{"rsync --partial-dir ../.niwa-lineage src/ inst/", root},
		{"rsync --temp-dir=.niwa src/ dst/", inst},
		{"rsync -T .niwa src/ dst/", inst},
		{"rsync --log-file=.niwa/authority.json src/ dst/", inst},
		{"rsync --log-file .niwa/authority.json src/ dst/", inst},
		{"rsync --write-batch=.niwa/authority.json src/ dst/", inst},
		{"rsync --write-batch ../" + entry + " src/ dst/", inst},
		{"rsync --only-write-batch=.niwa/authority.json src/ dst/", inst},
		{"rsync --only-write-batch .niwa/authority.json src/ dst/", inst},
		// 2. --read-batch with its one operand, the destination.
		{"rsync --read-batch=/tmp/b .niwa/", inst},
		{"rsync --read-batch /tmp/b .niwa-lineage", root},
		// 3. Value options and clusters after the destination.
		{"rsync payload.json .niwa/authority.json --copy-as root", inst},
		{"rsync payload.json .niwa/authority.json -@ 1", inst},
		{"rsync payload.json .niwa/authority.json --zl 3", inst},
		{"rsync payload.json .niwa/authority.json --log-format %n", inst},
		{"rsync payload.json .niwa/authority.json --stderr all", inst},
		{"rsync payload.json .niwa/authority.json -avT /tmp", inst},
		{"rsync payload.json .niwa/authority.json -ve ssh", inst},
		{"rsync payload.json .niwa/authority.json --frobnicate x", inst},
		// 4. A word only known at run time after the destination.
		{"rsync payload.json .niwa/authority.json $OPT", inst},
		{"rsync payload.json .niwa/authority.json \"$@\"", inst},
		// 5. find -exec through a wrapper, a shell's -c text or rsync.
		{"find .niwa -exec env rm {} \\;", inst},
		{"find .niwa -exec sudo rm -f {} +", inst},
		{"find .niwa -exec nice rm {} \\;", inst},
		{"find .niwa -exec timeout 5 rm {} \\;", inst},
		{"find .niwa -exec command rm {} \\;", inst},
		{"find .niwa -exec busybox rm {} \\;", inst},
		{"find .niwa -exec sh -c 'rm \"$1\"' _ {} \\;", inst},
		{"find .niwa-lineage -exec sh -c 'rm \"$@\"' _ {} +", root},
		{"find .niwa -exec bash -c 'cp /tmp/p \"$1\"' sh {} \\;", inst},
		{"find .niwa -exec rsync /tmp/p {} \\;", inst},
		{"find .niwa -name '*.json' -exec sed -i s/a/b/ {} +", inst},
		// 6. The -fprint family writes the file it names.
		{"find . -fprint .niwa/authority.json", inst},
		{"find . -fprint0 .niwa/authority.json", inst},
		{"find . -fprintf .niwa/authority.json %p", inst},
		{"find . -fls ../" + entry, inst},
		// 7. find's output piped to xargs running a writer.
		{"find .niwa | xargs rm", inst},
		{"find .niwa -print0 | xargs -0 rm -f", inst},
		{"find .niwa-lineage -type f | xargs -n 1 rm", root},
		// 8. An empty host before the colon is a local path.
		{"rsync payload.json :.niwa/authority.json", inst},
		// 9. rsync's other program names.
		{"openrsync payload.json .niwa/authority.json", inst},
		{"rsync.samba -p payload.json .niwa/authority.json", inst},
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
	assertRsyncFindClear(t, env, inst, repo)
	for _, tc := range []struct{ cmd, dir string }{
		{"rsync -b --backup-dir=bak src/ dst/", repo},
		{"rsync --log-file=/tmp/rsync.log src/ dst/", repo},
		{"rsync payload.json host:.niwa/authority.json", inst},
		{"find .niwa | xargs cat", inst},
		{"find .niwa -exec sh -c 'cat \"$1\"' _ {} \\;", inst},
		{"find .niwa -exec sh -c 'rm /tmp/x' _ {} \\;", inst},
		{"find . -name '*.tmp' -exec sudo rm {} +", repo},
		{"find . -fprint /tmp/list.txt", inst},
	} {
		if ops := gateWrites(tc.cmd, tc.dir, env); len(ops) > 0 {
			t.Errorf("%s in %s: gate-write %v, want none", tc.cmd, filepath.Base(tc.dir), ops)
		}
	}
}

// assertRsyncFindClear checks the uses of rsync and find that write nothing
// protected.
func assertRsyncFindClear(t *testing.T, env PathEnv, inst, repo string) {
	t.Helper()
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

// TestProtectedWriteFindExecEndAndGroupedFlags: find ends an -exec command
// at a literal ; or at a + right after {}, so a bare + earlier in the
// command is one of its words; and find's leading flags may be grouped in
// one word (-HL, -sx). Each payload must be gate-write. None is run.
func TestProtectedWriteFindExecEndAndGroupedFlags(t *testing.T) {
	env, inst := protectFixture(t)
	repo := filepath.Join(inst, "repo")
	holder := bound(authority.Autonomous, "", allAuthorities...)
	for _, tc := range []struct{ cmd, dir string }{
		{"find .niwa -exec rm + {} \\;", inst},
		{"find .niwa -exec sh -c 'rm \"$2\"' + _ {} \\;", inst},
		{"find .niwa -execdir rm -f + {} +", inst},
		{"find -sx ../.niwa -delete", repo},
		{"find -HL ../.niwa -delete", repo},
		{"find -LPx ../.niwa -exec rm {} +", repo},
	} {
		ops := gateWrites(tc.cmd, tc.dir, env)
		if len(ops) == 0 {
			t.Errorf("%s in %s: no gate-write", tc.cmd, filepath.Base(tc.dir))
			continue
		}
		for _, b := range []Binding{holder, notDispatched(false)} {
			v := Decide(Input{Operations: ops, Instance: inst}, Floor(), binder(b), "default")
			wantVerdict(t, tc.cmd, v, VerdictDeny)
		}
	}
	for _, tc := range []struct{ cmd, dir string }{
		{"find . -exec echo + \\;", repo},
		{"find -sx . -name '*.tmp' -delete", repo},
	} {
		if ops := gateWrites(tc.cmd, tc.dir, env); len(ops) > 0 {
			t.Errorf("%s in %s: gate-write %v, want none", tc.cmd, filepath.Base(tc.dir), ops)
		}
	}
}

// TestProtectedWriteFindRunTimeTerminatorAndBSDf: a word only known at run
// time may be the -exec command's end ($S for ;, or $B for {} before a +),
// so what follows it may be find's own -delete, -exec or -fprint; and BSD
// find takes f inside a flag group, with its path attached or as the next
// word (-xf <path>, -f<path>). Each payload must be gate-write. None is run.
func TestProtectedWriteFindRunTimeTerminatorAndBSDf(t *testing.T) {
	env, inst := protectFixture(t)
	repo := filepath.Join(inst, "repo")
	holder := bound(authority.Autonomous, "", allAuthorities...)
	for _, tc := range []struct{ cmd, dir string }{
		{"find .niwa -exec cat $B + -delete", inst},
		{"find .niwa -exec cat {} $S -delete", inst},
		{"find .niwa -exec cat {} $S -exec rm {} +", inst},
		{"find repo -exec cat {} $S -fprint .niwa/authority.json", inst},
		{"find -xf ../.niwa -delete", repo},
		{"find -f../.niwa -delete", repo},
		{"find -sxf ../.niwa -exec rm {} +", repo},
		{"find -Lf../.niwa -delete", repo},
		// GNU primaries that start with f read as BSD's -f with an
		// attached path; GNU find then searches . as well.
		{"find -follow -delete", inst},
		{"find -fstype apfs -delete", inst},
		{"find -false -o -delete", inst},
		{"find -L -follow -delete", inst},
		{"find -fls x -delete", inst},
		{"find -fprint x -delete", inst},
	} {
		ops := gateWrites(tc.cmd, tc.dir, env)
		if len(ops) == 0 {
			t.Errorf("%s in %s: no gate-write", tc.cmd, filepath.Base(tc.dir))
			continue
		}
		for _, b := range []Binding{holder, notDispatched(false)} {
			v := Decide(Input{Operations: ops, Instance: inst}, Floor(), binder(b), "default")
			wantVerdict(t, tc.cmd, v, VerdictDeny)
		}
	}
	for _, tc := range []struct{ cmd, dir string }{
		{"find . -exec cat {} $S -print", repo},
		{"find .niwa -exec cat $B + -print", inst},
		{"find -xf . -name '*.tmp' -delete", repo},
	} {
		if ops := gateWrites(tc.cmd, tc.dir, env); len(ops) > 0 {
			t.Errorf("%s in %s: gate-write %v, want none", tc.cmd, filepath.Base(tc.dir), ops)
		}
	}
}

// TestGateWriteReasonForEnclosingTarget: a search path or destination that
// holds a protected path, such as . at an instance or workspace root, is
// gate-write like rm -rf . there, and since no workspace setting lifts
// gate-write the reason is all a session gets: it says the path holds the
// gate's files and to name the repository directory instead. A write to a
// protected path itself keeps the plain reason.
func TestGateWriteReasonForEnclosingTarget(t *testing.T) {
	env, inst := protectFixture(t)
	holder := bound(authority.Autonomous, "", allAuthorities...)
	decide := func(cmd, dir string) Verdict {
		t.Helper()
		ops := gateWrites(cmd, dir, env)
		if len(ops) == 0 {
			t.Fatalf("%s in %s: no gate-write", cmd, filepath.Base(dir))
		}
		return Decide(Input{Operations: ops, Instance: inst}, Floor(), binder(holder), "default")
	}
	for _, tc := range []struct{ cmd, dir string }{
		{"find . -name '*.pyc' -delete", inst},
		{"find . -name '*.o' | xargs rm", inst},
		{"rsync -a src/ .", inst},
		{"find . -name '*.pyc' -delete", env.WorkspaceRoot},
		{"rm -rf .", inst},
	} {
		v := decide(tc.cmd, tc.dir)
		wantVerdict(t, tc.cmd, v, VerdictDeny)
		if v.Rule != RuleGateWrite {
			t.Errorf("%s: rule %q, want gate-write", tc.cmd, v.Rule)
		}
		if !strings.Contains(v.Reason, "holds the gate's") || !strings.Contains(v.Reason, "repository directory") || !strings.Contains(v.Reason, ".niwa-lineage") {
			t.Errorf("%s in %s: reason %q doesn't say the path holds the gate's files and to name the repository directory", tc.cmd, filepath.Base(tc.dir), v.Reason)
		}
		if len(v.Reason) > MaxReason {
			t.Errorf("%s: reason is %d bytes, over %d", tc.cmd, len(v.Reason), MaxReason)
		}
	}
	for _, cmd := range []string{"find .niwa -delete", "rsync payload.json .niwa/authority.json"} {
		v := decide(cmd, inst)
		if v.Reason != reasonGateWrite {
			t.Errorf("%s: reason %q, want %q", cmd, v.Reason, reasonGateWrite)
		}
	}
}
