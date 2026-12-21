package gate

import (
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
)

// TestFindPathsThroughBraceWords covers a find, or a filter it feeds, with a
// brace expansion in its words: the names find prints are still under its
// paths, so xargs rm or a while-read loop removing them writes there. Each
// line is checked on its own and run by bash -c and zsh -c.
func TestFindPathsThroughBraceWords(t *testing.T) {
	env, inst := protectFixture(t)
	var lines []string
	for _, src := range []string{
		"find {.claude,x}",
		"find .clau{de,}",
		"find .claude | grep -e{a,b}",
		"find .claude | sort {-u,}",
		"find .claude -name {a,b}",
		"find .claude | head -n{1,2}",
		"find .claude | sort -u | grep {x,y}",
		"find {.claude,x} | sort",
		`\find .clau{de,}`,
		`fin\d .clau{de,}`,
		`/usr/bin/fin\d .clau{de,}`,
		`\gfind {.claude,x}`,
		`find .claude | \grep -e{a,b}`,
		`find .claude | gre\p -e{a,b}`,
		`find .claude | \sort {-u,}`,
		`find .claude | \head -n{1,2}`,
		`find .claude | \cat {-u,}`,
		`find .claude | \uniq {-u,}`,
		`find .claude | \tee {a,b}`,
	} {
		for _, line := range []string{src + " | xargs rm", src + ` | while read f; do rm "$f"; done`} {
			lines = append(lines, line, "bash -c '"+line+"'", "zsh -c '"+line+"'")
		}
	}
	for _, cmd := range lines {
		ops := gateWrites(cmd, inst, env)
		if len(ops) == 0 {
			t.Errorf("%s: no gate-write", cmd)
			continue
		}
		for _, b := range []Binding{bound(authority.Autonomous, "", allAuthorities...), notDispatched(false)} {
			v := Decide(Input{Operations: ops, Instance: inst}, Floor(), binder(b), "default")
			wantVerdict(t, cmd, v, VerdictDeny)
		}
	}
}
