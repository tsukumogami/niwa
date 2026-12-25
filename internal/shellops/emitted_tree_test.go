package shellops

import (
	"testing"

	"mvdan.cc/sh/v3/syntax"
)

// TestEmittedKeepsTheTree: emitted prints a statement of redirects alone as
// its redirects, and leaves the tree it was given as it found it.
func TestEmittedKeepsTheTree(t *testing.T) {
	f, err := parse(`echo "$(> f)" "$(echo "$(< h)" 10<<<x)" > g`, syntax.LangZsh)
	if err != nil {
		t.Fatal(err)
	}
	c := newClassifier(testOpts())
	c.splitNumberWords(f)
	calls := func() (all []syntax.Command) {
		syntax.Walk(f, func(n syntax.Node) bool {
			if s, ok := n.(*syntax.Stmt); ok {
				all = append(all, s.Cmd)
			}
			return true
		})
		return all
	}
	before := calls()
	s := f.Stmts[0]
	const want = `"$(>f)" "$(echo "$(<h)" 10 <<<x)"`
	if got := c.emitted(s, s.Cmd.(*syntax.CallExpr), false); got != want {
		t.Errorf("emitted %q, want %q", got, want)
	}
	after := calls()
	if len(after) != len(before) {
		t.Fatalf("%d statements after the print, %d before", len(after), len(before))
	}
	empty := 0
	for i := range before {
		if after[i] != before[i] {
			t.Errorf("statement %d's command changed in the print", i)
		}
		if c, ok := before[i].(*syntax.CallExpr); ok && len(c.Args) == 0 {
			empty++
		}
	}
	if empty != 2 {
		t.Errorf("the tree held %d empty calls, want 2", empty)
	}
}
