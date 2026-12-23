package shellops

import (
	"reflect"
	"testing"
)

// Command.Globbed marks every word the shell may expand to file names,
// including one behind a run-time part, which Patterns leaves empty (#1603).
// A command found more than once keeps the mark any copy of it had: here the
// same cd with and without its glob, in two groups, which the walk finds as
// one command.
func TestCommandGlobbed(t *testing.T) {
	for _, c := range []struct {
		line string
		want []bool // the cd's
	}{
		{`cd "$D"/*`, []bool{false, true}},
		{`cd "$D"*`, []bool{false, true}},
		{`cd x*`, []bool{false, true}},
		{`cd "$D"x`, nil},
		{`cd "$D/*"`, nil},
		{`{ cd "$D"x; } || { cd "$D"*; }`, []bool{false, true}},
		{`{ cd "$D"*; } || { cd "$D"x; }`, []bool{false, true}},
	} {
		var cds [][]bool
		for _, cmd := range Classify(c.line, Options{}).Commands {
			if len(cmd.Argv) > 0 && cmd.Argv[0] == "cd" {
				cds = append(cds, cmd.Globbed)
			}
		}
		if len(cds) != 1 || !reflect.DeepEqual(cds[0], c.want) {
			t.Errorf("%s: cd Globbed %v, want one cd with %v", c.line, cds, c.want)
		}
	}
	// Patterns stays empty for the run-time glob: no rule can match it.
	for _, cmd := range Classify(`cd "$D"/*`, Options{}).Commands {
		if cmd.Patterns != nil {
			t.Errorf("cd \"$D\"/*: Patterns %q, want none", cmd.Patterns)
		}
	}
}
