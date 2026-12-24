package workspace

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// retryStep is a content step a test adds to a retry: for the repository
// named in repo it runs do with the instance's root and returns what do
// returns.
type retryStep struct {
	repo string
	do   func(instanceRoot string) error
}

func (s *retryStep) Name() string { return "retry-step" }

func (s *retryStep) Materialize(ctx *MaterializeContext) ([]string, error) {
	if ctx.RepoName != s.repo {
		return nil, nil
	}
	return nil, s.do(filepath.Dir(filepath.Dir(ctx.RepoDir)))
}

var errRetryStep = errors.New("the content step failed on purpose")

// While a retry runs, something else adds one file at the instance's root and
// edits another. A later step then fails. Both files are as they were left.
func TestRetryRepo_AFailedRetryLeavesOutsideChangesAlone(t *testing.T) {
	h := newSetupVerdictHarness(t, []string{"alpha", "beta"}, nil)
	instanceRoot := keptRetryInstance(t, h, "beta")
	edited := filepath.Join(instanceRoot, "notes.md")
	added := filepath.Join(instanceRoot, "added.md")
	if err := os.WriteFile(edited, []byte("before\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var cloned []string
	cloneRetriedInto(h, &cloned)
	h.applier.Materializers = append(h.applier.Materializers,
		&retryStep{repo: "beta", do: func(string) error {
			if err := os.WriteFile(edited, []byte("before\nedited by a person\n"), 0o644); err != nil {
				return err
			}
			return os.WriteFile(added, []byte("added by a person\n"), 0o644)
		}},
		&retryStep{repo: "beta", do: func(string) error { return errRetryStep }},
	)

	_, err := h.applier.RetryRepo(context.Background(), h.cfg, h.niwaDir, instanceRoot, "beta", CreateOptions{})
	if !errors.Is(err, errRetryStep) {
		t.Fatalf("RetryRepo = %v, want the content step's failure\n%s", err, h.out.String())
	}

	if got, err := os.ReadFile(added); err != nil {
		t.Errorf("a file added to the instance's root folder during the retry is deleted: %v", err)
	} else if string(got) != "added by a person\n" {
		t.Errorf("the added file holds %q", got)
	}
	if got, err := os.ReadFile(edited); err != nil {
		t.Errorf("the edited file can't be read: %v", err)
	} else if !strings.Contains(string(got), "edited by a person") {
		t.Errorf("an edit made there is lost: notes.md holds %q", got)
	}
}
