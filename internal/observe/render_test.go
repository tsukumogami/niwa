package observe

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// guidePath is the session watcher guide, which holds the class table and the
// reason table between marker comments.
var guidePath = filepath.Join("..", "..", "docs", "guides", "session-watcher.md")

// between returns the text of doc between the begin and end marker comments
// named name.
func between(t *testing.T, doc, name string) string {
	t.Helper()
	begin := "<!-- " + name + ":begin -->\n"
	end := "<!-- " + name + ":end -->"
	i := strings.Index(doc, begin)
	j := strings.Index(doc, end)
	if i < 0 || j < i {
		t.Fatalf("the guide has no %q block between its markers", name)
	}
	return doc[i+len(begin) : j]
}

// TestGuideTablesMatchTheCode fails when the guide's copy of the class table
// or the reason table differs from the rendering of the code's tables.
func TestGuideTablesMatchTheCode(t *testing.T) {
	data, err := os.ReadFile(guidePath)
	if err != nil {
		t.Fatal(err)
	}
	doc := string(data)
	for name, want := range map[string]string{
		"class-table":           RenderClassMarkdown(),
		"reason-table":          RenderReasonMarkdown(),
		"decision-table":        RenderDecisionMarkdown(),
		"cause-table":           RenderCauseMarkdown(),
		"decision-reason-table": RenderDecisionReasonMarkdown(),
	} {
		if got := between(t, doc, name); got != want {
			t.Errorf("the guide's %s differs from the code's; replace the block with:\n%s", name, want)
		}
	}
}

// TestRenderClassTableNamesEveryClass holds the help rendering to the table:
// one line per class, in the table's order, after the header.
func TestRenderClassTableNamesEveryClass(t *testing.T) {
	lines := strings.Split(strings.TrimSuffix(RenderClassTable(), "\n"), "\n")
	if len(lines) != len(Classes())+1 {
		t.Fatalf("%d lines for %d classes", len(lines), len(Classes()))
	}
	for i, c := range Classes() {
		l := lines[i+1]
		if !strings.HasPrefix(l, "  "+string(c)+" ") || !strings.Contains(l, " "+c.State().String()+" ") || !strings.HasSuffix(l, " "+string(c.Would())) {
			t.Errorf("line %q doesn't carry %q, %q and %q", l, c, c.State(), c.Would())
		}
	}
}

// TestReasonTableCoversEveryClass keeps the reason table naming only classes
// the class table holds, and naming each of them.
func TestReasonTableCoversEveryClass(t *testing.T) {
	named := map[Class]bool{}
	seen := map[string]bool{}
	for _, r := range reasonTable {
		if seen[r.reason] {
			t.Errorf("reason %q is listed twice", r.reason)
		}
		seen[r.reason] = true
		if r.meaning == "" {
			t.Errorf("reason %q has no meaning", r.reason)
		}
		named[r.class] = true
	}
	for _, c := range Classes() {
		if !named[c] {
			t.Errorf("no reason gives %q", c)
		}
		delete(named, c)
	}
	for c := range named {
		t.Errorf("the reason table names %q, which the class table doesn't hold", c)
	}
}
