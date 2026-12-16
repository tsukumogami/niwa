package authority_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
)

// authorityGuide is the authority-grants guide, which quotes the block the
// renderer writes. A change to the renderer's text has to change the guide
// with it, or this test fails.
const authorityGuide = "../../docs/guides/authority-grants.md"

func readGuide(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(authorityGuide)
	if err != nil {
		t.Fatalf("reading the guide: %v", err)
	}
	return string(data)
}

func readBlockGolden(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "authority-block", name))
	if err != nil {
		t.Fatalf("reading %s: %v", name, err)
	}
	return string(data)
}

// TestGuideQuotesTheBlockAsRendered checks that the guide's example block is
// the bound-full golden line for line, that its can't-read example is the
// unreadable golden's opening, and that it quotes the not-dispatched line
// and the Codex read-back line as the renderer writes them.
func TestGuideQuotesTheBlockAsRendered(t *testing.T) {
	guide := readGuide(t)

	if full := readBlockGolden(t, "bound-full.golden"); !strings.Contains(guide, "```text\n"+full+"```") {
		t.Errorf("the guide's example block isn't bound-full.golden as rendered; copy the golden into the guide's block section")
	}

	unreadable := strings.SplitAfterN(readBlockGolden(t, "unreadable.golden"), "\n", 3)
	if len(unreadable) < 3 {
		t.Fatalf("unreadable.golden has fewer than three lines")
	}
	if opening := unreadable[0] + unreadable[1]; !strings.Contains(guide, "```text\n"+opening+"```") {
		t.Errorf("the guide's can't-read example isn't the opening of unreadable.golden:\n%s", opening)
	}

	notDispatched := strings.Split(readBlockGolden(t, "not-dispatched.golden"), "\n")
	if len(notDispatched) < 2 || !strings.Contains(guide, "`"+notDispatched[1]+"`") {
		t.Errorf("the guide doesn't quote the not-dispatched line of not-dispatched.golden")
	}

	if line := strings.TrimSuffix(authority.CodexReadBackLine, "\n"); !strings.Contains(guide, line) {
		t.Errorf("the guide doesn't quote CodexReadBackLine: %q", line)
	}
}
