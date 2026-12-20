package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/gate"
)

// TestGateParallelCopyTargets: a target made with only the input's name
// after a directory (out/{/}) is a file in that directory, not the input
// itself, so copying protected files somewhere else only reads them.
func TestGateParallelCopyTargets(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	// The gate expands a glob over the files there are.
	if err := os.MkdirAll(filepath.Join(inst, ".claude", "skills"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(inst, ".claude", "settings.json"), []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// forms returns the line for cmd in each way the names can come.
	forms := func(cmd string) []string {
		return []string{
			"parallel " + cmd + " ::: .niwa/*",
			"parallel -q " + cmd + " ::: .niwa/*",
			"parallel '" + cmd + "' ::: .niwa/*",
			"parallel " + cmd + " ::: a .niwa/*",
			"find .niwa | parallel " + cmd,
			"find .niwa | parallel -q " + cmd,
			"find .niwa | parallel '" + cmd + "'",
		}
	}
	// The stems a glob gives are known. One a find prints may be a protected
	// name (.git.bak gives .git), so it is the input.
	for _, c := range forms("cp {} out/{/.}")[:4] {
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "bypassPermissions"), gate.VerdictNone)
	}
	wantGateWrite(t, inst, forms("cp {} out/{/.}")[4:]...)
	// So may a name a find prints that the command writes other than by
	// copying the input under it.
	// find's filters aren't read, and a copy counts as one under the input's
	// own name only when it copies {} to a path ending in /{/}.
	wantGateWrite(t, inst,
		"find . -name '*.json' | parallel 'jq . {} > out/{/}'",
		"find .niwa | parallel 'grep x {} > out/{/}'",
		"find . -name '*.md' | parallel 'jq . {} > out/{/}'",
		"find .niwa -name '*.go' | parallel 'grep x {} > out/{/}'",
		"find .niwa | parallel --bnr ,, cp {} out/,,",
		// A copy is one under the input's own name only where cp is the
		// whole command; a glob's names, judged one by one, may be .claude.
		"parallel 'mkdir -p out && cp {} out/{/}' ::: *",
	)
	wantGateWrite(t, inst, forms("cp {1} out/{1/}")[4:]...)
	for _, c := range forms("cp {1} out/{1/}")[:4] {
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "bypassPermissions"), gate.VerdictNone)
	}
	for _, cmd := range []string{
		"cp {} out/{/}",
		"cp {} out/{/.}.bak",
		"cp {} ./out/{/}",
		"cp {} /backup/v1.2/{/}",
	} {
		for _, c := range forms(cmd) {
			wantVerdict(t, c, bash(t, inst, showSessionA, c, "bypassPermissions"), gate.VerdictNone)
		}
	}
	for _, c := range []string{
		"parallel 'cp {} out/{/}' ::: *",
		"parallel 'make -C {} > logs/{/}.log' ::: */",
		"parallel 'go test ./{} > logs/{/}.log' ::: */",
		"mkdir -p out && parallel cp {} out/{/} ::: *",
		"find .claude/skills -name '*.md' | parallel 'cp {} out/{/}'",
		"find .claude -name settings.json | parallel cp {} out/{/}",
		"find .niwa -name '*.go' | parallel 'grep x {} > out/{/}.txt'",
		"find src | parallel cp {} {/}",
		"find src | parallel cp {} ./{/}",
		"find src | parallel cp {} src/{/}",
		"find src | parallel cp {} ../{/}",
		// The names a glob gives are known.
		"parallel cp {} ../{/} ::: .niwa/*",
		"parallel 'cp {} ../{/}' ::: .niwa/*",
		"find . | parallel 'cp {} out/{/}'",
		"parallel cp {} ./{/} ::: src/*",
		"parallel 'cp {} ./{/}' ::: */x.go",
		"parallel cp {} {/} ::: src/*",
		"parallel 'gunzip -c {} > {/.}' ::: *.gz",
		"parallel convert {} {/.}.jpg ::: *.png",
	} {
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "bypassPermissions"), gate.VerdictNone)
	}
	// The whole path, the path without its extension and its directory all
	// lead to the input's own directory, and mv and rm remove the input.
	for _, cmd := range []string{
		"rm {}",
		"rm {//}/{/}",
		"cp x {}",
		"cp x {.}",
		"cp x {.}.bak",
		"cp x {//}/y",
		"cp {} {//}/{/.}.bak",
		"cp x .niwa/{/}",
		"cp {} .niwa/{/.}.bak",
		"cp x out/../.niwa/{/}",
		"mv {} out/{/}",
		// A link to a protected file is a way to write it.
		"ln -s {} out/{/}",
	} {
		wantGateWrite(t, inst, forms(cmd)...)
	}
	wantGateWrite(t, inst,
		// The directory holds a protected path, and the names a find prints
		// aren't known, so one can be that path's.
		"find .niwa | parallel cp {} ../{/}",
		"find .niwa | parallel -q cp {} ../{/}",
		"find . | parallel cp {} ../{/}",
		"find .niwa | parallel 'cp {} ../{/}'",
		"find .niwa | parallel 'cd {//} && rm {/}'",
		"find .niwa | parallel 'cd {//} && rm ./{/}'",
		"parallel 'cd {//} && rm {/}' ::: .niwa/*",
		"parallel 'cd {//} && rm ./{/}' ::: .niwa/*",
		// In a protected directory a bare name lands there.
		"cd .niwa && find . | parallel cp ../x {/}",
		"cd .niwa && find . | parallel 'rm {/}'",
		"cd .niwa && find ../src | parallel cp {} {/}",
		"cd .niwa && find ../src | parallel cp {} ./{/}",
		"cd .niwa && parallel cp ../x {/} ::: *",
		"cd .niwa && parallel 'rm {/}' ::: *",
		"cd .niwa && parallel 'cp {} sub/{/}' ::: ../src/*",
		"find .niwa | parallel 'cd .niwa && cp ../x {/}'",
		"parallel 'cd .niwa && cp ../x {/}' ::: src/*",
		"parallel 'cd .niwa && rm {/}' ::: src/*",
		// The name can be a protected file's.
		"find .claude -name settings.json | parallel cp x .claude/{/}",
		"parallel cp x .claude/{/} ::: .claude/*",
		"parallel 'cp x .claude/{/}' ::: .claude/*",
		"cd .claude && parallel cp ../x {/} ::: *",
		// It can be a protected directory's own.
		"find . -maxdepth 1 | parallel rm -r {/}",
		"parallel rm -r {/} ::: .*",
		// In the directory the input starts in, the name is the input.
		"find . -maxdepth 1 | parallel rm -r ./{/}",
		"find . -maxdepth 1 | parallel -q rm -r ./{/}",
		"find . -maxdepth 1 | parallel 'rm -r ./{/}'",
		"find ./ -maxdepth 1 | parallel rm -r ././{/}",
		"find -maxdepth 1 | parallel rm -r ./{/}",
		"find . -maxdepth 1 | sort | parallel rm -r ./{/}",
		"cd sub && find .. -maxdepth 1 | parallel rm -r ../{/}",
		"find . -maxdepth 1 | parallel 'cd sub && rm -r ../{/}'",
		"find ~ -maxdepth 1 | parallel rm -r ~/{/}",
		"find src . -maxdepth 1 | parallel rm -r ./{/}",
		"parallel rm -r ./{/} ::: .*",
		"parallel 'rm -r ./{/}' ::: .*",
		"parallel rm -r ./{/} ::: ./.*/",
		// find prints the path it starts at too.
		"find .niwa -maxdepth 0 | parallel rm -r ./{/}",
		"find ./.niwa/ -maxdepth 0 | parallel 'rm -r ./{/}'",
		// xargs puts the whole path in, whatever is before it.
		"find .niwa | xargs -I{} cp {} out/{}",
	)
}
