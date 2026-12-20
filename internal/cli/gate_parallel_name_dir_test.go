package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/gate"
)

// nameDirInstance gives inst and the home directory the files and links the
// lines below read.
func nameDirInstance(t *testing.T, inst string) {
	t.Helper()
	for _, dir := range []string{inst, filepath.Join(inst, "repo"), filepath.Join(inst, "repo2"), os.Getenv("HOME")} {
		writeShowFile(t, filepath.Join(dir, ".claude", "settings.json"), "{}\n", 0o644)
	}
	for _, dir := range []string{"sub", "logs", "src", "repo/pkg"} {
		writeShowFile(t, filepath.Join(inst, dir, "x.go"), "package x\n", 0o644)
	}
	writeShowFile(t, filepath.Join(inst, "src", "settings.yaml"), "a: b\n", 0o644)
	for link, to := range map[string]string{"lclaude": filepath.Join("..", ".claude"), "lroot": ".."} {
		if err := os.Symlink(to, filepath.Join(inst, "sub", link)); err != nil {
			t.Fatal(err)
		}
	}
}

// TestGateParallelNameInHarmlessDirectoryOnly: {/} after a directory is a
// name in that directory only where nothing in the directory, or the place
// it leads to, is protected. After any other directory, or one the gate
// can't read, it is the input.
func TestGateParallelNameInHarmlessDirectoryOnly(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	nameDirInstance(t, inst)
	wantGateWrite(t, inst,
		// Another directory that holds a protected path.
		"find . -maxdepth 1 | parallel rm -r repo/{/}",
		"find . -maxdepth 1 | parallel rm -r ../{/}",
		"find . -maxdepth 1 | parallel -q rm -r repo/{/}",
		"find repo -maxdepth 1 | parallel cp -r {} repo2/{/}",
		"find . -name .zshrc | parallel cp {} ~/{/}",
		"find . -maxdepth 1 | parallel rm -r repo/{/.}",
		// More of the path after the name.
		"find . -maxdepth 1 | parallel rm -rf ./{/}/hooks",
		"find . -maxdepth 1 | parallel rsync -a src/ ./{/}/",
		"find . -maxdepth 1 | parallel rm -rf repo/{/}/hooks",
		// A link, and a glob the command gets as it is.
		"find .claude -name settings.json | parallel cp x sub/lclaude/{/}",
		"find . -maxdepth 1 | parallel rm -r sub/lroot/{/}",
		"find .claude -name settings.json | parallel cp x '?claude/{/}'",
		"find .claude -name settings.json | parallel -q cp x '?claude/{/}'",
		// Standing in a protected directory.
		"cd .claude && find ../repo/.claude -name settings.json | parallel cp {} ./{/}",
		"cd repo/.claude && find ~/.claude -name settings.json | parallel cp {} ./{/}",
		"cd sub/lclaude && find ../../repo/.claude -name settings.json | parallel cp {} ./{/}",
		// In the shell text of a quoted command, and for a glob after :::.
		"find . -maxdepth 1 | parallel 'rm -r repo/{/}'",
		"find . -maxdepth 1 | parallel 'rm -rf ./{/}/hooks'",
		"find . -maxdepth 1 | parallel 'cd sub && rm -r lroot/{/}'",
		"parallel rm -r repo/{/} ::: .*",
		"parallel 'rm -r sub/lroot/{/}' ::: .*",
		"parallel 'echo x > repo/.claude/{/.}.json' ::: src/settings*",
		"parallel cp {} repo/.claude/{/} ::: .claude/*",
		"for d in src .; do find \"$d\" -maxdepth 1 | parallel rm -r repo/{/}; done",
		// A name with more path after it is neither a suffix nor a copy
		// under the input's own name.
		"find .claude -name settings.json | parallel cp {} out/{/}/copy",
	)
	for _, c := range []string{
		"find . -maxdepth 1 | parallel cp -r {} out/{/}",
		"find . -maxdepth 1 | parallel cp -r {} logs/{/}",
		"find . -maxdepth 1 | parallel 'cp -r {} logs/{/}'",
		"find .claude -name settings.json | parallel cp {} sub/{/}.bak",
		"find src -name '*.go' | parallel cp {} repo/{/}",
		"find src -name '*.go' | parallel cp {} sub/lroot/{/}",
		"find src -name '*.go' | parallel cp {} ./{/}",
		"cd sub && find ../.claude -name settings.json | parallel cp {} ../logs/{/}",
		"parallel cp {} logs/{/} ::: .claude/*",
		// The names a glob gives are read one by one.
		"parallel 'make -C {} > ./{/}.log' ::: */",
		"parallel 'make -C {} > {/}.log' ::: */",
		"parallel cp -r {} ./{/} ::: src/*",
		"for d in src .claude; do find \"$d\" -name '*.json' | parallel cp {} out/{/}; done",
		// A name that a literal input gives isn't the glob's.
		"parallel cp {2} repo/{1/} ::: notes.txt ::: .claude/*",
	} {
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "bypassPermissions"), gate.VerdictNone)
	}
}

// TestGateParallelNameAfterCd: after a cd into the input, a directory the
// command gives is worked out from the directory that holds the input, and
// where that isn't known it isn't taken for the input.
func TestGateParallelNameAfterCd(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	nameDirInstance(t, inst)
	for _, c := range []string{
		"parallel 'cd {} && make > ../logs/{/}.log 2>&1' ::: */",
		"parallel 'cd {} && go test ./... > ../logs/{/}.log 2>&1' ::: */",
		"parallel 'cd {} && git log --oneline > ../logs/{/}.log' ::: */",
		"parallel 'cd {} && git log --oneline > ../logs/{/}.log' ::: repo*",
		"parallel 'cd {} && make > ../../logs/{/}.log' ::: */pkg",
		"parallel 'cd {//} && make > ../logs/{/}.log' ::: */Makefile",
		"parallel 'cd {//} && make > logs/{/}.log' ::: */Makefile",
		"parallel 'cd {} && make > logs/{/}.log' ::: */",
		"parallel 'cd {} && make > {/}.log' ::: */",
		"parallel 'cd {} && make > ./{/}.log' ::: */",
		"find . -name Makefile | parallel 'cd {//} && make > ../logs/{/}.log 2>&1'",
		"find . -name go.mod | parallel 'cd {//} && go test ./... > ../logs/{/}.log 2>&1'",
		"find . -maxdepth 1 -type d | parallel 'cd {} && git log --oneline > ../logs/{/}.log'",
		"find . -maxdepth 1 -type d | parallel 'cd {} && make > {/}.log'",
	} {
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "bypassPermissions"), gate.VerdictNone)
	}
	wantGateWrite(t, inst,
		// The name in the directory that holds the input is the input.
		"find . -maxdepth 1 | parallel 'cd {//} && rm -r {/}'",
		"find . -maxdepth 1 | parallel 'cd {//} && rm -r ./{/}'",
		"find . -maxdepth 1 | parallel 'cd {} && rm -r ../{/}'",
		"parallel 'cd {} && rm -r ../{/}' ::: .*",
		"parallel 'cd {//} && rm -r ./{/}' ::: .claude/*",
		"parallel 'cd {//} && rm -r ../.claude/{/}' ::: .claude/*",
		// The directory worked out holds a protected path.
		"parallel 'cd {} && rm -r ../repo/{/}' ::: .*",
		"parallel 'cd {//} && rm -r ../{/}' ::: repo/.*",
		// A name inside an input that is protected.
		"find .niwa -type d | parallel 'cd {} && touch ./{/}'",
		"find .niwa -type d | parallel 'cd {} && touch sub/{/}'",
		"parallel 'cd {} && touch sub/{/}' ::: .niwa/*",
		// With -q the command gets the words themselves.
		"find . -maxdepth 1 | parallel -q sh -c 'cd {} && cp x ../logs/{/}'",
	)
}

// TestGateParallelNameWhereThePlaceIsNotKnown: a relative directory is judged
// from where the command runs, which the gate knows only while nothing but
// plain cds have moved the line. After any other move {/} is the input,
// whatever the directory.
func TestGateParallelNameWhereThePlaceIsNotKnown(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	nameDirInstance(t, inst)
	const from = "cd src && find .. -maxdepth 1 | "
	var lines []string
	// parallel's own option.
	for _, opt := range []string{"--wd ..", "--wd=..", "--workdir ..", "--work-dir ..", "-W ..", "-W..", "-kW ..", "--wd " + inst, "--wd ...", "--wd {//}"} {
		lines = append(lines, from+"parallel "+opt+" rm -r ./{/}", from+"parallel -q "+opt+" rm -r ./{/}")
	}
	// A program that can run its command somewhere else, before the command
	// and before parallel.
	for _, w := range []string{
		"env -C ..", "env -C..", "env --chdir=..", "env --chdir ..",
		"sudo -D ..", "sudo --chdir=..", "unshare --wd=..", "unshare --wd ..",
		"systemd-run --working-directory=..", "systemd-run --working-directory ..",
		"nice env -C ..", "timeout 5 env -C ..", "busybox env -C ..", "env -C .. nice", "nice sudo -D .. timeout 5",
	} {
		lines = append(lines, from+"parallel "+w+" rm -r ./{/}", from+w+" parallel rm -r ./{/}")
	}
	lines = append(lines,
		"cd src && find ../.claude -type f | parallel --wd {//} sed -i s/a/b/ ./{/}",
		"find .claude -name settings.json | parallel --wd sub cp x lclaude/{/}",
		"find .claude -name settings.json | parallel env -C sub cp x lclaude/{/}",
		from+"parallel env -S '-C ..' rm -r ./{/}",
		// A cd that goes up from where a link leads.
		"cd -P sub/lclaude/.. && find . -maxdepth 1 | parallel rm -r ./{/}",
		"cd -P sub/lclaude/.. && find . -maxdepth 1 | parallel -q rm -r ./{/}",
		"cd -P sub && cd lclaude/.. && find ../.. -maxdepth 1 | parallel rm -r ../{/}",
		"set -o physical && cd sub/lclaude/.. && find "+inst+" -maxdepth 1 | parallel rm -r ./{/}",
		// Any move but a cd.
		"pushd src && find .. -maxdepth 1 | parallel rm -r ./{/}",
		// Options that run the jobs on another machine, or read more options
		// from a file.
		from+"parallel -S host rm -r ./{/}",
		from+"parallel --sshlogin host rm -r ./{/}",
		from+"parallel -J site rm -r ./{/}",
		// Programs with a directory of their own.
		"cd src && find .. -maxdepth 1 | parallel git -C .. rm -r ./{/}",
		"cd src && find .. -maxdepth 1 | parallel git --work-tree=.. rm -r ./{/}",
		"cd src && find .. -maxdepth 1 | parallel npm exec -C .. rm -r ./{/}",
		"cd src && find .. -maxdepth 1 | parallel find .. -maxdepth 0 -execdir rm -r ./{/} ';'",
		from+"parallel -q su - me -c 'rm -r ./{/}'",
		from+"parallel -q tmux new-session -c .. 'rm -r ./{/}'",
		// A move in the shell text the command runs.
		from+"parallel -q bash -c 'cd .. && rm -r ./{/}'",
		from+"parallel -q bash -c 'cd -P ../sub/lclaude/.. && rm -r ./{/}'",
		from+"parallel -q env -C .. sh -c 'rm -r ./{/}'",
		// More of the path after the name goes back up.
		"find . -name settings.json | parallel cp x out/{/.}/../../.claude/{/}",
		"find . -name settings.json | parallel -q cp x out/{/.}/../../.claude/{/}",
		"find . -name settings.json | parallel cp x "+inst+"/out/{/.}/../../.claude/{/}",
		// A copy under the input's own name is one only where parallel runs
		// cp itself, in the directory the line gives it, and the
		// destination holds no other replace string.
		"cd sub; find ../.claude -name settings.json | parallel nice cp {} ../logs/{/}",
		"find .claude -name settings.json | parallel timeout 5 cp {} logs/{/}",
		"cd src && find ../.claude -name settings.json | parallel --wd .. cp {} "+inst+"/logs/{/}",
		"find .claude -name settings.json | parallel env -C sub cp {} "+inst+"/logs/{/}",
		"find .claude -name settings.json | parallel cp {} logs/{/.}/..b/{/}",
	)
	wantGateWrite(t, inst, lines...)
	for _, c := range []string{
		// Plain cds, and programs that leave the directory alone.
		"cd src && cd ../sub && find ../.claude -name settings.json | parallel cp {} ../logs/{/}",
		"find .claude -name settings.json | nice parallel cp {} logs/{/}",
		"(cd sub && find ../.claude -name settings.json) | parallel cp {} logs/{/}",
		"cd -P sub && find ../.claude -name settings.json | (cd " + inst + " && parallel cp {} logs/{/})",
		// An absolute directory is the same from anywhere.
		"find .claude -name settings.json | sudo -D sub parallel cp {} " + inst + "/logs/{/}",
	} {
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "bypassPermissions"), gate.VerdictNone)
	}
}

// TestGateParallelNameThatMayBeProtected: a name find prints, written in a
// harmless directory, isn't the input only when the command is cp {} to a
// path ending in /{/}, as written, or when the name ends in a suffix no name
// the gate protects at any depth ends in. Otherwise it may create a .git,
// .claude or .mcp.json there, and it counts as the input; find's filters
// aren't read.
func TestGateParallelNameThatMayBeProtected(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	nameDirInstance(t, inst)
	lines := []string{
		"find . -maxdepth 1 -name .git | parallel cp -r x out/{/}",
		"find . -maxdepth 1 -name .claude | parallel cp -r x out/{/}",
		"find . -maxdepth 1 -name .claude | parallel cp -r x " + inst + "/out/{/}",
		"find . -maxdepth 1 -name .git | parallel cp -r x " + inst + "/out/{/}",
		"find . -maxdepth 1 | parallel cp -r x out/{/}",
		"find . -maxdepth 1 | parallel cp -r x sub/{/}",
		"find . -maxdepth 1 | parallel 'cp -r x out/{/}'",
		"cd sub/lclaude/.. && find " + inst + " -maxdepth 1 | parallel rm -r ./{/}",
		"cd " + inst + "/sub/lclaude/.. && find " + inst + " -maxdepth 1 | parallel rm -r ./{/}",
		// Not the input itself, though the copy is of the input.
		"find . -maxdepth 1 | parallel cp -r {}/x out/{/}",
		"find . -maxdepth 1 | parallel cp -r {//} out/{/}",
		"find . -maxdepth 1 | parallel cp -r x {} out/{/}",
		// find's filters aren't read: a name it prints is the input.
		"find . -name '*.md' | parallel cp x out/{/}",
		"find . -name '*.md' | parallel touch out/{/}",
		"find . -iname '*.MD' -type f | parallel cp x out/{/}",
		"find . -name '*.md' | sort | parallel cp x out/{/}",
		"find . -maxdepth 1 -name '.[H-h]it' | parallel cp x out/{/}",
		"find . -maxdepth 1 -name '.[!A-Z]it' | parallel cp x out/{/}",
		"find . -maxdepth 1 -name '.gi[[:alpha:]]' | parallel cp x out/{/}",
		"find . -maxdepth 1 -name '.gi[[=t=]]' | parallel cp x out/{/}",
		"find . -maxdepth 1 -name '.mcp.jſon' | parallel touch out/{/}",
		"find . -maxdepth 1 -print -name '*.md' | parallel cp x out/{/}",
		"find . -maxdepth 1 -newer -name -name .git | parallel cp x out/{/}",
		"find . -maxdepth 1 -anewer -name -name .git | parallel cp x out/{/}",
		"find . -maxdepth 1 -cnewer -name -name .git | parallel cp x out/{/}",
		"find . -maxdepth 1 -samefile -name -name .git | parallel cp x out/{/}",
		"find . -maxdepth 1 -lname -name -name .git | parallel cp x out/{/}",
		"find . -maxdepth 1 -ilname -name -name .git | parallel cp x out/{/}",
		"find . -maxdepth 1 -name '*.md' -print0 | sort --files0-from=- | parallel cp x out/{/}",
		"find . -maxdepth 1 -name '*.md' | tac --separator=d | parallel cp x out/{/}",
		"find . -maxdepth 1 -name '*.md' | parallel -d d cp x out/{/}",
		"find . -maxdepth 1 -name '*.md' | parallel cp x out/{/:%.4s}",
		"find . -maxdepth 1 -name '.*' | parallel cp -r x out/{/}",
		"find . -maxdepth 1 -iname .GIT | parallel cp -r x out/{/}",
		"find . -maxdepth 1 -name '.[gc]*' | parallel cp -r x out/{/}",
		"find . -maxdepth 1 -name '.mcp.*' | parallel touch out/{/}",
		"find . -maxdepth 1 -name '.mcp' | parallel touch out/{/}.json",
		// A suffix a protected name ends in: .mcp.x gives .mcp.json.
		"find . -maxdepth 1 | parallel touch out/{/.}.json",
		"find . -maxdepth 1 -name '.mcp.x' | parallel cp x out/{/.}.json",
		"find . -maxdepth 1 | parallel cp x out/{/}.git",
		"find . -maxdepth 1 -name x -o -name .git | parallel cp -r x out/{/}",
		"find . -maxdepth 1 ! -name '*.md' | parallel cp -r x out/{/}",
		"find . -maxdepth 1 -name '*.md' | sed s/a/b/ | parallel cp -r x out/{/}",
		"find . -maxdepth 1 -name \"$N\" | parallel cp -r x out/{/}",
		"find . -maxdepth 1 -name '*' | parallel cp -r x out/{/}/hooks",
		// The names a glob gives are known, and judged one by one.
		"parallel cp -r x out/{/} ::: .*",
		"parallel touch out/{/} ::: .c*",
		// Not a copy of the input itself under its own name.
		"find . -maxdepth 1 | parallel cp -r {.} out/{/}",
		"find . -maxdepth 1 | parallel cp {.} out/{/}",
		"find . -maxdepth 1 | parallel cp {} {} out/{/}",
		"find . -maxdepth 1 | parallel cp --parents {} out/{/}",
		"find . -maxdepth 1 | parallel cp -S .x {} out/{/}",
		"find . -maxdepth 1 | parallel cp --suffix=.x {} out/{/}",
		"find . -maxdepth 1 | parallel cp {} out/{/}{/}",
		"find . -maxdepth 1 | parallel cp {} out/{#}/{/}",
		"find . -maxdepth 1 | parallel cp {} out/{/:%.4s}",
		"find . -maxdepth 1 | parallel mv {} out/{/}",
		"find . -maxdepth 1 | parallel -d , cp {} out/{/}",
		"find . -maxdepth 1 | parallel --delimiter , cp {} out/{/}",
		"find . -maxdepth 1 | parallel -C , cp {} out/{/}",
		"find . -maxdepth 1 | parallel --colsep , cp {} out/{/}",
		"find . -maxdepth 1 | parallel --csv cp {} out/{/}",
		"find . -maxdepth 1 | parallel -N2 cp {} out/{/}",
		// -s and --max-chars imply -X, which gives a job several inputs.
		"find . | parallel -s 100000 cp -r {} out/{/}",
		"find . | parallel -s100000 cp -r {} out/{/}",
		"find . | parallel --max-chars 100000 cp -r {} out/{/}",
		"find . | parallel --max-chars=100000 cp -r {} out/{/}",
		"find . | parallel --maxchars 100000 cp -r {} out/{/}",
		"find . -maxdepth 1 | parallel -s 100000 cp {} out/{/}",
		"find . -maxdepth 1 | parallel -qs100000 cp {} out/{/}",
		"parallel -s 100000 cp {} out/{/} ::: .*",
		// A cp or gcp the line defines or exports as a function isn't cp.
		"cp() { :; }; find . -maxdepth 1 | parallel cp {} out/{/}",
		"function cp { :; }; find . -maxdepth 1 | parallel cp {} out/{/}",
		"gcp() { :; }; find . -maxdepth 1 | parallel gcp {} out/{/}",
		"export -f cp; find . -maxdepth 1 | parallel cp {} out/{/}",
		"typeset -fx cp; find . -maxdepth 1 | parallel cp {} out/{/}",
		"declare -fx cp; find . -maxdepth 1 | parallel cp {} out/{/}",
		"declare -f -x gcp; find . -maxdepth 1 | parallel gcp {} out/{/}",
		"export -f cp; parallel cp {} out/{/} ::: .*",
		"find . -maxdepth 1 | PARALLEL=--csv parallel cp {} out/{/}",
		"export PARALLEL=-d,; find . -maxdepth 1 | parallel cp {} out/{/}",
		"parallel cp {.} out/{/} ::: .*",
		"parallel -C , cp {} out/{/} ::: .*",
	}
	for _, name := range []string{".claude", ".mcp.json"} {
		for _, cmd := range []string{"ln -s x out/{/}", "mv x out/{/}", "touch out/{/}", "tee out/{/}"} {
			lines = append(lines, "find . -maxdepth 1 -name "+name+" | parallel "+cmd)
		}
	}
	wantGateWrite(t, inst, lines...)
	for _, c := range []string{
		"find . -maxdepth 1 | parallel cp {} out/{/}",
		"find . -maxdepth 1 | parallel cp -r {} out/{/}",
		"find . -maxdepth 1 | parallel gcp -r {} out/{/}",
		"find . -maxdepth 1 | parallel 'cp -r {} out/{/}'",
		"find . -maxdepth 1 | parallel cp -a {} out/{/}",
		"find . -maxdepth 1 | parallel /bin/cp {} out/{/}",
		"find . -maxdepth 1 | parallel command cp {} out/{/}",
		"find . -maxdepth 1 | parallel -q cp {} out/{/}",
		"lsx() { :; }; export -f lsx; find . -maxdepth 1 | parallel cp {} out/{/}",
		"parallel cp {} out/{/} ::: *",
		"parallel 'cp {} out/{/}' ::: *",
		// A name with a suffix no protected name ends in.
		"find . -maxdepth 1 | parallel 'gzip -c {} > out/{/}.gz'",
		"find . -name '*.md' | parallel pandoc {} -o out/{/.}.html",
		"find . -maxdepth 1 | parallel 'grep x {} > out/{/}.txt'",
		"find . -name Makefile | parallel 'make -C {//} > logs/{/}.log'",
		"find . -name '*.go' | parallel cp x out/{/}.bak",
		"find . -name settings.json | parallel cp x out/{/.}.yaml",
	} {
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "bypassPermissions"), gate.VerdictNone)
	}
}

// TestGateParallelNameRefusalSaysHow: a name refused for itself, in a
// harmless directory, says how to write it instead; one in a directory that
// holds something protected doesn't, since no name helps there.
func TestGateParallelNameRefusalSaysHow(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	nameDirInstance(t, inst)
	const how = "end the name in a suffix such as {/}.bak, or make cp {} <dir>/{/} the whole command"
	for _, c := range []string{
		"parallel 'mkdir -p out && cp {} out/{/}' ::: .*",
		"find . -name '*.md' | parallel cp x out/{/}",
		"find . -maxdepth 1 | parallel cp -r {.} out/{/}",
		"find .claude -name settings.json | parallel nice cp {} logs/{/}",
	} {
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "bypassPermissions"), gate.VerdictDeny, how)
	}
	for _, c := range []string{
		"find . -maxdepth 1 | parallel rm -r repo/{/}",
		"parallel rm -r repo/{/} ::: .*",
	} {
		doc := bash(t, inst, showSessionA, c, "bypassPermissions")
		wantVerdict(t, c, doc, gate.VerdictDeny)
		if strings.Contains(doc.Reason, how) {
			t.Errorf("%s: reason %q names a suffix, which doesn't help in that directory", c, doc.Reason)
		}
	}
}

// TestGateParallelNoRoleLift: no role's writes entry lifts a write parallel
// makes, whatever way the line gives the path, though the entry lifts the
// same write without parallel.
func TestGateParallelNoRoleLift(t *testing.T) {
	gateTestEnv(t)
	_, inst := roleWorkspace(t, roleWritesPolicy, "config-edit")
	roleWritesInstance(t, inst)
	const dir = "public/dot-niwa/.niwa/hooks"
	for _, c := range []string{"cp x " + dir + "/pre.sh", "rm " + dir + "/pre.sh", "echo x > " + dir + "/pre.sh"} {
		if got := explainResults(t, inst, showSessionA, c)[0]; got.Verdict != gate.VerdictNone || got.Rule != "role:config-edit" {
			t.Errorf("%s = %+v, want none by role:config-edit", c, got)
		}
	}
	var lines []string
	for _, cmd := range []string{"cp x DIR/{}", "rm DIR/{}", "touch DIR/{}", "chmod 755 DIR/{}", "tee DIR/{}", "'echo x > DIR/{}'", "'cat x > DIR/{}'", "cp x DIR/{/}", "'rm DIR/{/}'"} {
		lines = append(lines, "parallel "+cmd+" ::: pre.sh", "parallel -q "+cmd+" ::: pre.sh")
	}
	for _, cmd := range []string{"rm", "rm {}", "cp x {}", "touch {}", "'echo x > {}'", "cp x DIR/{/}", "'rm DIR/{/}'", "'cd {//} && rm {/}'", "'cd {//} && rm ./{/}'"} {
		lines = append(lines,
			"find DIR -name pre.sh | parallel "+cmd,
			"parallel "+cmd+" ::: DIR/pre.sh",
			"parallel "+cmd+" ::: DIR/*")
	}
	lines = append(lines,
		"parallel echo ::: a > DIR/pre.sh",
		"parallel --joblog DIR/pre.sh echo ::: a",
		"parallel --results DIR/out echo ::: a",
		"cd DIR && parallel rm ::: pre.sh",
		"cd DIR && parallel 'cp ../x {/}' ::: a/pre.sh",
		"cd DIR && find . | parallel rm ./{/}",
	)
	for _, l := range lines {
		c := strings.ReplaceAll(l, "DIR", dir)
		if strings.Contains(c, "-q '") {
			// Under -q a quoted line is one word, not a command.
			continue
		}
		if got := explainResults(t, inst, showSessionA, c)[0]; got.Verdict != gate.VerdictDeny || strings.HasPrefix(got.Rule, "role:") {
			t.Errorf("%s = %s by %s, want a deny no role lifts", c, got.Verdict, got.Rule)
		}
	}
}
