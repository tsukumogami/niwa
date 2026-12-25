package removal

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const rootMount = "22 1 8:2 / / rw,relatime shared:1 - ext4 /dev/sda2 rw\n"

// useMountInfo makes content the list of mounts for this test.
func useMountInfo(t *testing.T, content string) {
	t.Helper()
	old := mountInfoPath
	t.Cleanup(func() { mountInfoPath = old })
	mountInfoPath = filepath.Join(t.TempDir(), "mountinfo")
	writeFile(t, mountInfoPath, content)
}

func mountLine(point string) string {
	return "99 22 8:2 /elsewhere " + strings.ReplaceAll(point, " ", `\040`) + " rw,relatime shared:1 - ext4 /dev/sda2 rw\n"
}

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
	for name, content := range map[string]string{
		"empty":         "",
		"cut line":      rootMount + "99 22 8:2",
		"no path":       rootMount + "99 22 8:2 / nowhere rw - ext4 x rw\n",
		"broken escape": rootMount + `99 22 8:2 / /a\04 rw - ext4 x rw` + "\n",
		"missing file":  "",
	} {
		t.Run(name, func(t *testing.T) {
			f := newVetFixture(t)
			useMountInfo(t, content)
			if name == "missing file" {
				mountInfoPath += "-missing"
			}
			began, err := f.removeJobDir(context.Background(), passJudge)
			if err == nil || VetClass(err) != KeepCouldNotCheck || !strings.Contains(err.Error(), "is mounted in it is unknown") || began {
				t.Fatalf("began %v, %v; want a keep that couldn't check and nothing removed", began, err)
			}
			assertThere(t, filepath.Join(f.jobDir, "state.json"), filepath.Join(f.jobDir, "scratch", "out"))
		})
	}
}
