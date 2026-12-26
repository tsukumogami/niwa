package removalpass

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/removal"
)

// The last look for a process finds the job directory again. When it can't
// tell where that is any more, a process may still use it, so the session
// stays; a directory that's gone has no process to look for.
func TestVetProcessesJobDir_KeepsWhenTheDirectoryCannotBeTold(t *testing.T) {
	prev := ListProcessesFunc
	ListProcessesFunc = func(context.Context, *removal.Env) *removal.Listing { return &removal.Listing{} }
	t.Cleanup(func() { ListProcessesFunc = prev })
	const id = "11111111-2222-4333-8444-555555555555"

	root := filepath.Join(t.TempDir(), "jobs")
	err := (&ClaudeCalls{JobsRoot: root}).vetProcesses(context.Background(), id)
	if err == nil {
		t.Fatal("a jobs root that can't be listed let the session go")
	}
	if !removal.VetInUse(err) || removal.VetClass(err) != removal.KeepCouldNotCheck {
		t.Errorf("the refusal isn't a process check that couldn't run: %v", err)
	}
	if !strings.Contains(err.Error(), root) || !strings.Contains(err.Error(), "whether a process uses it is unknown") {
		t.Errorf("the refusal doesn't say what couldn't be told: %v", err)
	}

	if err := (&ClaudeCalls{JobsRoot: t.TempDir()}).vetProcesses(context.Background(), id); err != nil {
		t.Errorf("a session with no job directory was refused: %v", err)
	}
}
