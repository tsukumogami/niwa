package cli

import (
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/gate"
)

// parallel's config written with a leading ~ is the same file as by its full
// path: every command that writes, moves or removes it, a bare cd to home
// and each edit tool get the refusal naming parallel's configuration.
func TestGateParallelConfigTilde(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	const names = "GNU parallel's configuration"
	for _, f := range []string{"~/.parallel/config", "~/.parallelrc"} {
		for _, c := range []string{
			"cp x " + f,
			"mv x " + f,
			"mv " + f + " x",
			"echo x | tee " + f,
			"rm " + f,
			"rm -f " + f,
			"ln -s x " + f,
			"echo x > " + f,
		} {
			wantVerdict(t, c, bash(t, inst, showSessionA, c, "bypassPermissions"), gate.VerdictDeny, names)
		}
	}
	for _, c := range []string{"cd && echo x > .parallelrc", "cd ~ && echo x > .parallel/config", "rm -rf ~/.parallel"} {
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "bypassPermissions"), gate.VerdictDeny, names)
	}
	for tool := range gateEditTools {
		for _, f := range []string{"~/.parallel/config", "~/.parallelrc"} {
			key := "file_path"
			if tool == "NotebookEdit" {
				key = "notebook_path"
			}
			doc := hookDoc(t, inst, gatePayloadJSON(t, showSessionA, tool, map[string]any{key: f}, "bypassPermissions", inst))
			wantVerdict(t, tool+" "+f, doc, gate.VerdictDeny, names)
		}
	}
}

// parallel's own working directories under ~/.parallel get no verdict, from
// Bash or an edit tool, and a path that climbs out of one is refused.
func TestGateParallelWorkDirs(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	for _, c := range []string{
		"rm -rf ~/.parallel/tmp",
		"rm -rf ~/.parallel/tmp ~/.parallel/semaphores",
		"rm ~/.parallel/semaphores/id-x/1",
		"echo x > ~/.parallel/tmp/x",
	} {
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "bypassPermissions"), gate.VerdictNone)
	}
	write := func(p string) gate.HookDoc {
		return hookDoc(t, inst, gatePayloadJSON(t, showSessionA, "Write", map[string]any{"file_path": p, "content": "x"}, "bypassPermissions", inst))
	}
	wantVerdict(t, "Write tmp/x", write("~/.parallel/tmp/x"), gate.VerdictNone)
	wantVerdict(t, "Write tmp/../config", write("~/.parallel/tmp/../config"), gate.VerdictDeny)
	c := "rm ~/.parallel/tmp/../config"
	wantVerdict(t, c, bash(t, inst, showSessionA, c, "bypassPermissions"), gate.VerdictDeny)
}

// A relative path the gate can't place is refused by name alone, so the
// refusal says what gets an unrelated file through: its full path.
func TestGateParallelConfigNamesTheWayOut(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	c := `cd "$D" && echo x > .parallel/config`
	wantVerdict(t, c, bash(t, inst, showSessionA, c, "bypassPermissions"), gate.VerdictDeny,
		"if this isn't parallel's configuration, write the target's full path")
}
