package cli

import (
	"reflect"
	"sort"
	"testing"

	"github.com/spf13/cobra"
	"github.com/tsukumogami/niwa/internal/gate"
	"github.com/tsukumogami/niwa/internal/shellops"
)

// commandWordsOf is every name and alias of cmds, sorted.
func commandWordsOf(cmds []*cobra.Command) []string {
	var out []string
	for _, c := range cmds {
		out = append(out, c.Name())
		out = append(out, c.Aliases...)
	}
	sort.Strings(out)
	return out
}

// sortedCopy is words sorted, in a copy.
func sortedCopy(words []string) []string {
	out := append([]string{}, words...)
	sort.Strings(out)
	return out
}

// TestGateCommandWordsFollowTheCobraTree: the words the gate's bind-root
// check reads are the cobra tree's own, so a subcommand added to niwa can't
// be missing from them and a hand-kept list can't stand in for the tree.
func TestGateCommandWordsFollowTheCobraTree(t *testing.T) {
	if gate.NiwaCommandWords == nil {
		t.Fatal("gate.NiwaCommandWords is unset: the bind-root check knows no niwa subcommand")
	}
	got := gate.NiwaCommandWords()
	var top []*cobra.Command
	for _, c := range rootCmd.Commands() {
		if c != authorityCmd {
			top = append(top, c)
		}
	}
	for _, tc := range []struct {
		name      string
		got, want []string
	}{
		{"top-level", sortedCopy(got.Top), commandWordsOf(top)},
		{"authority", sortedCopy(got.Authority), commandWordsOf([]*cobra.Command{authorityCmd})},
		{"authority subcommands", sortedCopy(got.AuthoritySubs), commandWordsOf(authorityCmd.Commands())},
	} {
		if len(tc.want) == 0 {
			t.Fatalf("%s: the cobra tree has no words", tc.name)
		}
		if !reflect.DeepEqual(tc.got, tc.want) {
			t.Errorf("%s words %v, the cobra tree has %v", tc.name, tc.got, tc.want)
		}
	}
}

// TestGateBindRootPassesNiwaCommandsOnTheRealTree: with niwa's own tree, the
// lines the issue names pass the parsed check, and a run-time word after
// authority still doesn't.
func TestGateBindRootPassesNiwaCommandsOnTheRealTree(t *testing.T) {
	hit := func(line string) bool {
		for _, c := range shellops.Classify(line, gate.Floor().ShellopsOptions()).Commands {
			if gate.BindRootCommand(c) {
				return true
			}
		}
		return false
	}
	for _, line := range []string{
		`niwa authority check --session "$SID"`,
		"niwa authority check --session $(cat f)",
		`niwa gate explain --json -C $I --session x --command "$c"`,
		"niwa sessions $X",
	} {
		if hit(line) {
			t.Errorf("%s: the parsed check denies it", line)
		}
	}
	for _, line := range []string{"niwa authority $Y", "niwa --instance x authority $Y", "niwa $X $Y"} {
		if !hit(line) {
			t.Errorf("%s: the parsed check doesn't deny it", line)
		}
	}
}
