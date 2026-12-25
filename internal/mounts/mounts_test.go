package mounts

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// useList makes points the mounts for this test.
func useList(t *testing.T, points []string, err error) {
	t.Helper()
	t.Cleanup(SetListForTest(func() ([]string, error) { return points, err }))
}

// realTemp is a temporary directory by its own path. On macOS the usual one
// goes through a symbolic link.
func realTemp(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func mkdir(t *testing.T, path string) string {
	t.Helper()
	if err := os.MkdirAll(path, 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

func wantMounted(t *testing.T, err error, path string) {
	t.Helper()
	var mounted *MountedError
	if !errors.As(err, &mounted) || mounted.Path != path {
		t.Fatalf("got %v; want a mount at %s", err, path)
	}
}

func wantUnread(t *testing.T, err error) {
	t.Helper()
	var unread *UnreadError
	if !errors.As(err, &unread) {
		t.Fatalf("got %v; want mounts that couldn't be read", err)
	}
}

func TestUnderNamesAMountAtOrBelowTheDirectory(t *testing.T) {
	dir := realTemp(t)
	for _, point := range []string{dir, dir + "/a", dir + "/a/b c"} {
		useList(t, []string{"/", point}, nil)
		wantMounted(t, Under(dir), point)
	}
}

func TestUnderIgnoresMountsElsewhere(t *testing.T) {
	parent := realTemp(t)
	dir := mkdir(t, filepath.Join(parent, "unit"))
	useList(t, []string{"/", parent, dir + "-other", dir + "-other/a", filepath.Join(parent, "sibling")}, nil)
	if err := Under(dir); err != nil {
		t.Fatal(err)
	}
}

func TestUnderFollowsALinkToTheDirectory(t *testing.T) {
	parent := realTemp(t)
	dir := mkdir(t, filepath.Join(parent, "unit"))
	link := filepath.Join(parent, "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	useList(t, []string{"/", dir + "/a"}, nil)
	wantMounted(t, Under(link), dir+"/a")
}

func TestUnderTakesARelativePath(t *testing.T) {
	parent := realTemp(t)
	mkdir(t, filepath.Join(parent, "unit"))
	t.Chdir(parent)
	useList(t, []string{"/", parent + "/unit/a"}, nil)
	wantMounted(t, Under("unit"), parent+"/unit/a")
}

func TestUnderTheRootFindsEveryMount(t *testing.T) {
	useList(t, []string{"/some/point"}, nil)
	wantMounted(t, Under("/"), "/some/point")
}

func TestUnderCantTellWithoutAWholeList(t *testing.T) {
	dir := realTemp(t)
	useList(t, nil, fs.ErrNotExist)
	err := Under(dir)
	wantUnread(t, err)
	if !strings.Contains(err.Error(), fs.ErrNotExist.Error()) {
		t.Errorf("%v doesn't say why", err)
	}
	if errors.Is(err, fs.ErrNotExist) {
		t.Errorf("%v reads as a directory that is gone", err)
	}
	for name, points := range map[string][]string{
		"empty":         nil,
		"no path":       {"/", ""},
		"relative path": {"/", "a/b"},
	} {
		t.Run(name, func(t *testing.T) {
			useList(t, points, nil)
			wantUnread(t, Under(dir))
		})
	}
}

func TestUnderAMissingDirectorySaysItIsGone(t *testing.T) {
	useList(t, []string{"/"}, nil)
	if err := Under(filepath.Join(realTemp(t), "gone")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("got %v; want fs.ErrNotExist", err)
	}
}

// A symbolic link stands in for macOS's other spellings of one directory.
func TestUnderFindsAMountListedByAnotherSpelling(t *testing.T) {
	parent := realTemp(t)
	dir := mkdir(t, filepath.Join(parent, "unit"))
	mkdir(t, filepath.Join(dir, "a"))
	other := filepath.Join(parent, "other")
	if err := os.Symlink(dir, other); err != nil {
		t.Fatal(err)
	}
	old := mountOf
	t.Cleanup(func() { mountOf = old })
	mountOf = func(string) (string, error) { return "/", nil }

	useList(t, []string{"/", other + "/a/b"}, nil)
	wantMounted(t, Under(dir), other+"/a/b")

	useList(t, []string{"/", parent + "/elsewhere/a"}, nil)
	if err := Under(dir); err != nil {
		t.Fatalf("a mount elsewhere: %v", err)
	}

	mountOf = func(string) (string, error) { return other, nil }
	wantMounted(t, Under(dir), other)

	mountOf = func(string) (string, error) { return "", errors.New("refused") }
	wantUnread(t, Under(dir))
}

// The system's own list, read for real.
func TestUnderReadsTheSystemsList(t *testing.T) {
	if err := Under(realTemp(t)); err != nil {
		t.Fatalf("a fresh directory: %v", err)
	}
	var mounted *MountedError
	if err := Under("/"); !errors.As(err, &mounted) {
		t.Fatalf("the root: %v; want a mount", err)
	}
}

// The list a test prepares can't be reached from the program.
func TestOnlyTestsReplaceTheList(t *testing.T) {
	root := filepath.Join("..", "..")
	own := filepath.Join(root, "internal", "mounts", "mounts.go")
	seen := 0
	tops, err := filepath.Glob(filepath.Join(root, "*.go"))
	if err != nil || len(tops) == 0 {
		t.Fatalf("no Go files at the top of the repository: %v", err)
	}
	for _, top := range []string{"cmd", "compat", "internal", "test"} {
		tops = append(tops, filepath.Join(root, top))
	}
	for _, top := range tops {
		err := filepath.WalkDir(top, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") {
				return err
			}
			src, err := os.ReadFile(path)
			if err != nil || !strings.Contains(string(src), "SetListForTest") {
				return err
			}
			seen++
			if path != own && !strings.HasSuffix(path, "_test.go") {
				t.Errorf("%s replaces the list of mounts and isn't a test", path)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if seen < 2 {
		t.Fatalf("found %d files naming SetListForTest; the search looks in the wrong place", seen)
	}
}
