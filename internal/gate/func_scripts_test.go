package gate

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/shellops"
)

// TestFuncScriptsStayNone covers ordinary scripts of many functions that
// call and pipe into each other. Walking a called body again for its input
// must not make them unresolved: each reads none in every session, under
// both shell hints, plain and under bash -c and zsh -c, and is classified
// well within a second.
func TestFuncScriptsStayNone(t *testing.T) {
	var helpers, fan, chain, trims strings.Builder
	// Thirty helpers, each calling, piping into and redirecting the next
	// three, defined from the last one up, as a script defines what it
	// calls first.
	for i := 29; i >= 0; i-- {
		fmt.Fprintf(&helpers, "h%d() { local x=$1;", i)
		if i+3 < 30 {
			fmt.Fprintf(&helpers, ` h%d "$x"; echo "$x" | h%d; h%d >/dev/null;`, i+1, i+2, i+3)
		} else {
			helpers.WriteString(` echo "$x";`)
		}
		helpers.WriteString(" }; ")
	}
	helpers.WriteString(`h0 "$@"; echo x | h0`)
	// Fifty helpers, each piping into the next three times.
	for i := 0; i < 49; i++ {
		fmt.Fprintf(&fan, "g%d() { echo a | g%d; echo b | g%d; echo c | g%d; }; ", i, i+1, i+1, i+1)
	}
	fan.WriteString("g49() { cat; }; echo x | g0")
	// A chain of a hundred one-line filters.
	for i := 0; i < 100; i++ {
		fmt.Fprintf(&chain, "c%d() { grep x | c%d; }; ", i, i+1)
	}
	chain.WriteString("c100() { cat; }; echo x | c0")
	// Nine functions that each define a small trim helper and pipe on
	// twice.
	trims.WriteString("t9() { cat; }; ")
	for i := 8; i >= 0; i-- {
		fmt.Fprintf(&trims, `t%d() { trim() { sed "s/ //g"; }; echo "$1" | trim | t%d; echo "$2" | trim | t%d; }; `, i, i+1, i+1)
	}
	trims.WriteString("echo x | t0")

	scripts := map[string]string{
		"thirty helpers":       helpers.String(),
		"fifty-node fan":       fan.String(),
		"hundred-filter chain": chain.String(),
		"nine trims":           trims.String(),
	}
	sessions := []Binding{
		bound(authority.Autonomous, ""),
		notDispatched(false),
		unusable(authority.ReasonRecordMissing),
	}
	for _, shell := range []string{"/bin/bash", "/bin/zsh"} {
		p := Floor()
		for name, line := range scripts {
			for _, cmd := range []string{line, "bash -c '" + line + "'", "zsh -c '" + line + "'"} {
				o := p.ShellopsOptions()
				o.Cwd = testInstance
				o.Shell = shell
				start := time.Now()
				r := shellops.Classify(cmd, o)
				if d := time.Since(start); d > time.Second {
					t.Errorf("%s %s (%d bytes): took %v", shell, name, len(cmd), d)
				}
				ops := append([]shellops.Operation{}, r.Operations...)
				ops = append(ops, ResolveRefs(r.Refs)...)
				in := Input{Operations: ops, Commands: r.Commands, Instance: testInstance, Text: cmd}
				for i, b := range sessions {
					if v := Decide(in, p, binder(b), "default"); v.Verdict != VerdictNone {
						t.Errorf("%s session %d: %s (%d bytes) = %s/%s, want none", shell, i, name, len(cmd), v.Verdict, v.Rule)
					}
				}
			}
		}
	}
}
