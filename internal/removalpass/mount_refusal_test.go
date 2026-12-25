package removalpass

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/mounts"
	"github.com/tsukumogami/niwa/internal/removal"
)

func TestMountRefusalNamesTheWholeMountPoint(t *testing.T) {
	// t.TempDir's long name reads as a secret and would be hidden.
	base, err := os.MkdirTemp("", "m")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(base) })
	if base, err = filepath.EvalSymlinks(base); err != nil {
		t.Fatal(err)
	}
	inst := filepath.Join(base, "alpha")
	point := filepath.Join(inst, strings.Repeat("deep/", 120)+"disk")
	if err := os.Mkdir(inst, 0o755); err != nil {
		t.Fatal(err)
	}
	var points []string
	var unread error
	t.Cleanup(mounts.SetListForTest(func() ([]string, error) { return points, unread }))

	points = []string{"/", filepath.Join(base, "alpha-2"), base}
	if err := MountRefusal(inst); err != nil {
		t.Fatalf("mounts beside and above the instance: %v", err)
	}
	points = []string{"/", point}
	if err := MountRefusal(inst); err == nil || !strings.Contains(err.Error(), "unmount "+point+" first") || RefusalAnswerOf(err) != clidoc.AnswerHeld {
		t.Errorf("got %v, answer %q; want it held, naming %s", err, RefusalAnswerOf(err), point)
	}
	unread = errors.New("no such list")
	if err := MountRefusal(inst); err == nil || !strings.Contains(err.Error(), "no such list") || RefusalAnswerOf(err) != clidoc.AnswerCouldNotCheck {
		t.Errorf("got %v, answer %q; want could-not-check", err, RefusalAnswerOf(err))
	}
}

// Running the same command again is only worth saying when it gets further.
func TestJobDirKeptErrorOffersAnotherRunOnlyWhenItHelps(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want bool
	}{
		{&removal.WalkStop{Path: "tmp/a", Reason: "couldn't be removed: tmp/a"}, true},
		{&removal.WalkStop{Path: "tmp/a", Reason: "changed: tmp/a", Changed: true}, false},
	} {
		kept := (&JobDirFinisher{}).vetKept(ClaudeSessionRow{ID: "0a1b2c3d"}, "/jobs/0a1b2c3d", tc.err)
		kept.Began = true
		if got := strings.Contains(kept.Error(), "running the same command again"); got != tc.want || !strings.Contains(kept.Error(), "part of it is removed") {
			t.Errorf("%v; want another run offered: %v", kept, tc.want)
		}
	}
}

// Both the path to unmount and what follows a long one have to reach the
// person who reads why a job directory stays.
func TestJobDirKeptErrorKeepsALongReasonWhole(t *testing.T) {
	reason := "/w/" + strings.Repeat("deep/", 120) + "disk is a mount point; the next run may not know about it"
	f := &JobDirFinisher{}
	err := f.vetKept(ClaudeSessionRow{ID: "0a1b2c3d"}, "/jobs/0a1b2c3d", errors.New(reason))
	if !strings.Contains(err.Error(), reason) {
		t.Errorf("the reason was cut: %v", err)
	}
}
