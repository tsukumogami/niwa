package removal

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/mounts"
)

const rootMount = "/\n"

// useMountInfo makes the lines of content the mount points for this test.
func useMountInfo(t *testing.T, content string) {
	t.Helper()
	points := strings.FieldsFunc(content, func(r rune) bool { return r == '\n' })
	t.Cleanup(mounts.SetListForTest(func() ([]string, error) { return points, nil }))
}

func mountLine(point string) string { return point + "\n" }

func TestRemoveJobDirStopsAtAMountPoint(t *testing.T) {
	for _, at := range []string{"", "scratch", "tmp/with space"} {
		t.Run("at "+at, func(t *testing.T) {
			f := newVetFixture(t)
			point := filepath.Join(f.jobDir, at)
			if err := os.MkdirAll(point, 0o700); err != nil {
				t.Fatal(err)
			}
			file := filepath.Join(point, "theirs")
			writeFile(t, file, "x")
			useMountInfo(t, rootMount+mountLine(point))

			began, err := f.removeJobDir(context.Background(), passJudge)
			if err == nil || began || WalkChanged(err) || !strings.Contains(err.Error(), "unmount "+point+" first") {
				t.Fatalf("began %v, %v; want a stop that says to unmount %s", began, err, point)
			}
			assertThere(t, file, filepath.Join(f.jobDir, "state.json"), filepath.Join(f.jobDir, "scratch", "out"))

			useMountInfo(t, rootMount)
			if began, err := f.removeJobDir(context.Background(), passJudge); err != nil || !began {
				t.Fatalf("once unmounted: began %v, %v", began, err)
			}
			assertJobDirGone(t, f.jobDir)
		})
	}
}

func TestRemoveJobDirIgnoresMountsElsewhere(t *testing.T) {
	f := newVetFixture(t)
	useMountInfo(t, rootMount+mountLine(f.jobs)+mountLine(f.jobDir+"-other"))
	if began, err := f.removeJobDir(context.Background(), passJudge); err != nil || !began {
		t.Fatalf("RemoveJobDir: began %v, %v", began, err)
	}
	assertJobDirGone(t, f.jobDir)
}

func TestRemoveJobDirKeepsWhenMountsCantBeRead(t *testing.T) {
	for name, unreadable := range map[string]error{"empty": nil, "missing": fs.ErrNotExist} {
		t.Run(name, func(t *testing.T) {
			f := newVetFixture(t)
			t.Cleanup(mounts.SetListForTest(func() ([]string, error) { return nil, unreadable }))
			began, err := f.removeJobDir(context.Background(), passJudge)
			if err == nil || VetClass(err) != KeepCouldNotCheck || !strings.Contains(err.Error(), "is mounted in it is unknown") || began {
				t.Fatalf("began %v, %v; want a keep that couldn't check and nothing removed", began, err)
			}
			assertThere(t, filepath.Join(f.jobDir, "state.json"), filepath.Join(f.jobDir, "scratch", "out"))
		})
	}
}
