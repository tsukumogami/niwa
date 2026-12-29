package watch

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/github"
)

// Both review prompts give the go test command the guide gives, since a
// session reads its prompt and not the guide.
func TestReviewPrompts_GiveTheGuidesGoTestCommand(t *testing.T) {
	const command = `mkdir -p tmp && TMPDIR="$PWD/tmp" go test ./...`
	guide, err := os.ReadFile(filepath.Join("..", "..", "docs", "guides", "watch-reviews.md"))
	if err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{
		"guide":         string(guide),
		"review prompt": BuildReviewPrompt(github.PRRef{Owner: "acme", Repo: "api", Number: 7}, DefaultCloneRelDir, DefaultContextRelDir, "draft.md"),
		"resume prompt": BuildResumePrompt(DefaultCloneRelDir, DefaultContextRelDir, "draft.md"),
	} {
		if !strings.Contains(text, command) {
			t.Errorf("the %s doesn't give the command %s", name, command)
		}
	}
}
