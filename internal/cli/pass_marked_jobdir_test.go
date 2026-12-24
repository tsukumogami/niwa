package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
)

// A unit marked by an earlier pass is judged again in the pass that reaps
// it, with its session's job directory, before any claude rm: work put in
// that directory after the mark was made keeps the unit.
func TestPassMarked_WorkInTheJobDirectoryAfterTheMarkKeepsTheUnit(t *testing.T) {
	f := newMarkedPass(t, 0, true)
	deletingClaudeRm(t, f.jobsDir)
	gateStatus := filepath.Join(t.TempDir(), "status")
	writeTestFile(t, gateStatus, "1")
	f.appendConfig(t, fmt.Sprintf("\n[session.before_remove]\ncommand = %q\n", fmt.Sprintf(`exit "$(cat '%s')"`, gateStatus)))
	f.kept(t, f.run(t), "before_remove refused the reap on its mark")
	if st := f.mark(); st.Kind != removal.MarkValid {
		t.Fatalf("mark = %s %q; want it valid after the first pass", st.Kind, st.Reason)
	}

	jobDir := filepath.Join(f.jobsDir, passSessionID[:8])
	clone := f.jobDirClone(t, jobDir)
	writeTestFile(t, gateStatus, "0")
	f.stderr.Reset()
	var judged []string
	prev := removalpass.EvaluateFunc
	removalpass.EvaluateFunc = func(ctx context.Context, u removal.Unit, p removal.Policy) removal.Verdict {
		if u.Marked {
			judged = append(judged, u.JobDir)
		}
		return prev(ctx, u, p)
	}
	t.Cleanup(func() { removalpass.EvaluateFunc = prev })

	res := f.run(t)
	assertJobDirWorkKept(t, clone, nil)
	f.kept(t, res, "branch never-pushed")
	if len(judged) != 1 || judged[0] != jobDir {
		t.Fatalf("judged the marked unit with job directories %q; want once with %s", judged, jobDir)
	}
}

// jobDirClone clones the fixture's remote into jobDir with a commit on
// never-pushed that the remote doesn't hold.
func (f markedPass) jobDirClone(t *testing.T, jobDir string) string {
	t.Helper()
	remote := filepath.Join(filepath.Dir(f.root), "remote", "app.git")
	clone := filepath.Join(jobDir, "app")
	passGit(t, jobDir, "clone", "-q", "file://"+remote, clone)
	passGit(t, clone, "checkout", "-q", "-b", "never-pushed")
	writeTestFile(t, filepath.Join(clone, "work.txt"), "work\n")
	passGit(t, clone, "add", "work.txt")
	passGit(t, clone, "commit", "-q", "-m", "work")
	return clone
}

// Two stopped sessions are mapped to the marked unit, and the work is in one
// session's job directory, each in turn.
func TestPassMarked_WorkInEitherSessionsJobDirectoryKeepsTheUnit(t *testing.T) {
	const second = "77777777-7777-4777-8777-777777777777"
	for _, withWork := range []string{passSessionID, second} {
		t.Run(withWork[:8], func(t *testing.T) {
			f := newMarkedPass(t, 0, true)
			deletingClaudeRm(t, f.jobsDir)
			mapEphemeral(t, f.root, second, f.inst, true)
			dir := filepath.Join(f.jobsDir, second[:8])
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			state := filepath.Join(dir, "state.json")
			writeTestFile(t, state, fmt.Sprintf(`{"sessionId":%q,"template":"bg","state":"done","tempo":"idle"}`, second))
			old := time.Now().Add(-time.Hour)
			if err := os.Chtimes(state, old, old); err != nil {
				t.Fatal(err)
			}
			f.fake.rows = append(f.fake.rows, removalpass.ClaudeSessionRow{ID: second[:8], SessionID: second})
			clone := f.jobDirClone(t, filepath.Join(f.jobsDir, withWork[:8]))

			res := f.run(t)
			t.Logf("reaped %d, claude rm %v, stderr:\n%s", res.Reaped, f.fake.removed, strings.TrimSpace(f.stderr.String()))
			assertJobDirWorkKept(t, clone, nil)
			f.kept(t, res, "branch never-pushed")
		})
	}
}
