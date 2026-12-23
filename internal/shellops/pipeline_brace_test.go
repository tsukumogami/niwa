package shellops

import "testing"

// TestEchoBraceWordsIntoShell covers an echo whose words hold a brace
// expansion, piped into a shell: the text it writes is the expanded words,
// so the shell runs what they name. Each line is checked on its own and run
// by bash -c and zsh -c.
func TestEchoBraceWordsIntoShell(t *testing.T) {
	type row struct {
		line  string
		write string
		kind  Kind
	}
	var rows []row
	for _, r := range []row{
		{line: "echo rm -f .claude/{settings,x}.json | sh", write: ".claude/settings.json"},
		{line: "echo rm -f .claude/{settings,x}.json | bash", write: ".claude/settings.json"},
		{line: "echo {rm,x} -f .claude/settings.json | sh", write: ".claude/settings.json"},
		{line: "echo {rm,x} -f .claude/settings.json | bash", write: ".claude/settings.json"},
		{line: "echo gh pr merge {1,2} | sh", kind: PRMerge},
		{line: "echo gh pr merge {1,2} | bash", kind: PRMerge},
		{line: `\echo rm -f .claude/{settings,x}.json | sh`, write: ".claude/settings.json"},
		{line: `e\cho rm -f .claude/{settings,x}.json | sh`, write: ".claude/settings.json"},
		{line: `/bin/ech\o rm -f .claude/{settings,x}.json | sh`, write: ".claude/settings.json"},
		{line: `\echo gh pr merge {1,2} | sh`, kind: PRMerge},
		{line: `\print gh pr merge {1,2} | zsh`, kind: PRMerge},
	} {
		rows = append(rows, r,
			row{"bash -c '" + r.line + "'", r.write, r.kind},
			row{"zsh -c '" + r.line + "'", r.write, r.kind})
	}
	for _, r := range rows {
		res := Classify(r.line, testOpts())
		if r.write != "" {
			found := false
			for _, w := range res.Writes {
				found = found || w.Path == r.write
			}
			if !found {
				t.Errorf("%s: no write to %s; writes %v", r.line, r.write, res.Writes)
			}
		}
		if r.kind != "" {
			found := false
			for _, op := range res.Operations {
				found = found || op.Kind == r.kind
			}
			if !found {
				t.Errorf("%s: no %s operation; operations %v", r.line, r.kind, res.Operations)
			}
		}
	}
}
