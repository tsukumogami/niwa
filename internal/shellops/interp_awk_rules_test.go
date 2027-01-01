package shellops

import (
	"slices"
	"testing"
)

// Where awk's options end: the words that aren't an option's value. readAwk's
// comment says where a new rule's row goes.
func TestAwkOptionEnds(t *testing.T) {
	const p = ` '{print > "out/p"}' data`
	program, operand := []string{"out/p"}, []string{"out/a"}
	for _, tc := range []struct {
		name, cmd string
		want      []string
	}{
		{"-d never takes the next word", "gawk -vname=blue -d" + p, program},
		{"-D never takes the next word", "gawk -vname=blue -D" + p, program},
		{"-L never takes the next word", "gawk -vname=blue -L" + p, program},
		{"-o never takes the next word", "gawk -vname=blue -o" + p, program},
		{"-p never takes the next word", "gawk -vname=blue -p" + p, program},
		{"a long name that could be two options", "gawk -vname=blue --fi" + p, program},
		{"- is an operand", "gawk -vname=blue -f prog.awk - -v out/a", operand},
		{"value attached to -W", "gawk -Wexec prog.awk out/a", operand},
		{"a pattern in the program's place", "gawk -iinplace *.json", []string{"*.json"}},
	} {
		r := Classify(tc.cmd, testOpts())
		var got []string
		for _, w := range append(slices.Clone(r.Writes), r.RedirectGlobs...) {
			got = append(got, w.Path)
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s: %s: writes %q, want %q", tc.name, tc.cmd, got, tc.want)
		}
	}
}
