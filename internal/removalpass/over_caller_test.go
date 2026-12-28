package removalpass

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/config"
)

// An over command stopped because its caller gave up didn't reach its own time
// limit, and the note doesn't say it did. The answer is unknown either way.
func TestAnOverCommandItsCallerGaveUpOnDidNotTimeOut(t *testing.T) {
	root := t.TempDir()
	started := filepath.Join(root, "started")
	s := &OverSeam{WorkspaceRoot: root, Cfg: config.SessionOverConfig{Command: "touch started; sleep 30", Timeout: "20s"}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		for ctx.Err() == nil {
			if _, err := os.Lstat(started); err == nil {
				cancel()
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()
	r := s.question(withCaller(ctx), root, nil)
	if r.Answer != OverUnknown || r.Exit != -1 {
		t.Errorf("result = %+v, want an unknown answer with no exit status", r)
	}
	if want := "the over command was stopped because its caller gave up on the answer"; r.Note != want {
		t.Errorf("note = %q, want %q", r.Note, want)
	}
}
