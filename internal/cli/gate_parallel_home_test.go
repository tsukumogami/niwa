package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/gate"
)

// TestGateParallelHomeVariable: the shell parallel starts expands $HOME in a
// quoted command, so there it's a variable the gate doesn't know, as in the
// text of a bash -c. A path on the line itself is still read.
func TestGateParallelHomeVariable(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	for _, c := range []string{
		`bash -c 'cp x $HOME/.claude/settings.json'`,
		`parallel 'cp x $HOME/.claude/{}' ::: settings.json`,
		`parallel 'cp x "$HOME"/.claude/{}' ::: settings.json`,
		`parallel 'cp x ${HOME}/.claude/{}' ::: settings.json`,
		`parallel 'cp x $HOME/.claude/{/}' ::: a/settings.json`,
		`parallel 'echo x > $HOME/.claude/{}' ::: settings.json`,
		`parallel 'cd $HOME/.claude && cp /tmp/x {}' ::: settings.json`,
		`echo settings.json | parallel 'cp x $HOME/.claude/{}'`,
	} {
		doc := bash(t, inst, showSessionA, c, "bypassPermissions")
		wantVerdict(t, c, doc, gate.VerdictNone)
		if strings.Contains(strings.Join(doc.Operations, " "), "gate-write") {
			t.Errorf("%s: operations %v, want no gate-write", c, doc.Operations)
		}
	}
	wantGateWrite(t, inst,
		`parallel 'cp x ~/.claude/{}' ::: settings.json`,
		`parallel echo ::: a > $HOME/.claude/settings.json`,
		`parallel 'cp {} out/{/}' ::: a > "$HOME/.claude/settings.json"`,
		`parallel 'cp {} out/{/}' ::: a && cp x $HOME/.claude/settings.json`,
		`cd $HOME/.claude && cp /tmp/x settings.json && parallel echo ::: a`,
		// With a target the gate can't read, every operand of a cp counts
		// as written, on a line without parallel too.
		`cp .niwa/workspace.toml $X/y`,
		`find .niwa | parallel 'cp {} $HOME/out/{/}'`,
		`parallel 'cp {} $HOME/out/{/}' ::: .niwa/*`,
	)
}

// TestGateParallelManyInputsWithHomeGlobs: lines with many inputs are still
// read soon enough with globs under $HOME on them. The bound is loose, as in
// TestGateParallelManyInputs.
func TestGateParallelManyInputsWithHomeGlobs(t *testing.T) {
	gateTestEnv(t)
	prev := gateWatchdog
	gateWatchdog = time.Minute
	t.Cleanup(func() { gateWatchdog = prev })
	_, inst := gateWorkspace(t, authority.Autonomous)
	dir := filepath.Join(os.Getenv("HOME"), "cache")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := range gate.MaxGlobMatches - 1 {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("f%d.o", i)), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	inputs := " ::: " + strings.Join(parallelNames(512), " ")
	at := time.Now()
	for _, c := range []string{
		"rm -f $HOME/cache/*.o",
		"parallel gofmt -l" + inputs + " && rm -f $HOME/cache/*.o",
		"parallel cp {} out/{/}" + inputs + " && rm -f $HOME/cache/*.o",
		"parallel -q cp {} out/{/}" + inputs + ` && rm -f "$HOME"/cache/*.o`,
		"parallel 'cp {} out/{/}'" + inputs + " && rm -f $HOME/cache/*.o",
		"cd $HOME/cache && rm -f *.o && parallel cp {} out/{/}" + inputs,
		"find src | parallel 'cp {} out/{/}' && rm -f $HOME/cache/*.o",
		"parallel 'rm -f $HOME/cache/*.o {}'" + inputs,
	} {
		start := time.Now()
		wantVerdict(t, c, bash(t, inst, showSessionA, c, "bypassPermissions"), gate.VerdictNone)
		t.Logf("%.40s ... %s: %v", c, c[max(0, len(c)-30):], time.Since(start))
	}
	if took := time.Since(at); took > 30*time.Second {
		t.Errorf("reading the lines took %v", took)
	}
}
