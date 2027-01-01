package shellops

import (
	"slices"
	"testing"
)

// awk's own rules say which word is its program and which are its operands,
// whatever letters an option's value holds. Each path is recorded once.
// readAwk's comment says where a new rule's row goes.
func TestAwkOptions(t *testing.T) {
	const p = ` '{print > "out/p"}' data`
	program, operand := []string{"out/p"}, []string{"out/a"}
	for _, tc := range []struct {
		name, cmd string
		want      []string
	}{
		{"value attached to -v", "awk -vname=blue -F:" + p, program},
		{"value attached to -F", "awk -Fe -vn=1" + p, program},
		{"value of -v in the next word", "awk -vname=blue -v n=1" + p, program},
		{"value of -F in the next word", "awk -vname=blue -F :" + p, program},
		{"-- ends the options", `awk -vname=blue -- '-1 {print > "out/p"}' data`, program},
		{"-safe is one word", "awk -safe -F:" + p, program},
		{"program attached to -e", `gawk -e'{print > "out/p"}' data`, program},
		{"every -e is program text", `gawk -e '{print > "out/p"}' -e'{print > "out/q"}' data`, []string{"out/p", "out/q"}},
		{"value of -l", "gawk -vname=blue -l time" + p, program},
		{"value of -i", "gawk -vname=blue -i lib" + p, program},
		{"-d takes the rest of its word", "gawk -vname=blue -dv" + p, program},
		{"-D takes the rest of its word", "gawk -vname=blue -Dv" + p, program},
		{"-L takes the rest of its word", "gawk -vname=blue -Lv" + p, program},
		{"-o takes the rest of its word", "gawk -vname=blue -ov" + p, program},
		{"-p takes the rest of its word", "gawk -vname=blue -pv" + p, program},
		{"-W's value is a long option", "gawk -W posix" + p, program},
		{"a long name cut short", "gawk --ass n=1" + p, program},
		{"--field-separator cut short", "gawk --field :" + p, program},
		{"--load cut short", "gawk --lo time" + p, program},
		{"--source cut short", `gawk --sou 1 --sou '{print > "out/p"}' data`, program},
		{"a long name's empty value", "gawk -vname=blue --assign=" + p, program},
		{"program file after a value", "awk -vname=blue -f prog.awk out/a out/b", []string{"out/a", "out/b"}},
		{"program file after a flag", "gawk -bf prog.awk out/a", operand},
		{"program file by a name cut short", "gawk --fil prog.awk out/a", operand},
		{"-E is a program file", "gawk -E prog.awk out/a", operand},
		{"-E ends the options", "gawk -E prog.awk -v out/a", operand},
		{"--exec is a program file", "gawk --exec prog.awk out/a", operand},
		{"-W exec is a program file", "mawk -W exec prog.awk out/a", operand},
		{"inplace attached to -i", "gawk -iinplace 1 out/a", operand},
		{"inplace after =", "gawk --include=inplace 1 out/a", operand},
		{"both readings find the operand", "awk -f prog.awk out/a", operand},
		{"both readings find the edited file", "gawk -i inplace 1 out/a", operand},
		{"the shared reading's finding comes first", "gawk -Fe -vf=out/a" + p, []string{"out/a", "out/p"}},
		{"a separator", "awk -F: '{print $1}' out/a", nil},
		{"a value in the next word", "awk -v n=1 '{print n}' out/a", nil},
		{"an attached value", "awk -vname=blue '{print name}' out/a", nil},
	} {
		var got []string
		for _, w := range Classify(tc.cmd, testOpts()).Writes {
			got = append(got, w.Path)
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s: %s: writes %q, want %q", tc.name, tc.cmd, got, tc.want)
		}
	}
}
