package removal

import (
	"context"
	"crypto/rand"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// A repository over the copy cap is never read through a copy that is
// missing objects: the call is refused, and the scan keeps the unit.
func TestReadOnlyScan_ACopyOverTheCapRefusesTheCall(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(base, "ws", "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"init", "-q", "-b", "main"},
		{"-c", "user.email=a@b", "-c", "user.name=a", "commit", "-q", "--allow-empty", "-m", "one"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	prev := storeCap
	storeCap = 1
	t.Cleanup(func() { storeCap = prev })

	e := NewEnv(filepath.Join(base, "ws"), t.TempDir(), os.Getenv("PATH"))
	defer e.Close()
	e.EnableReadOnlyScan()
	_, err = e.ScanCommand(context.Background(), repo, nil, "merge-tree", "--write-tree", "HEAD", "HEAD")
	if err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("merge-tree over the cap: err = %v, want a refusal naming the size", err)
	}
	// Not read-only: the same call is built as before.
	e2 := NewEnv(filepath.Join(base, "ws"), t.TempDir(), os.Getenv("PATH"))
	defer e2.Close()
	if _, err := e2.ScanCommand(context.Background(), repo, nil, "merge-tree", "--write-tree", "HEAD", "HEAD"); err != nil {
		t.Fatalf("destroy's merge-tree call: %v", err)
	}
}

// A quoted alternate line is read the way git reads a C-style string; an
// escape git doesn't accept makes git skip the line.
func TestUnquoteC(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want string
		ok   bool
	}{
		{`"/a/b"`, "/a/b", true},
		{`"/a b\t\"c\"\\"`, "/a b\t\"c\"\\", true},
		{`"/caf\303\251"`, "/caf\u00e9", true},
		{`"/a\u00e9"`, "", false},
		{`"/a\U000000e9"`, "", false},
		{`"/a\x41"`, "", false},
		{`"/a\4"`, "", false},
		{`"/a\30"`, "", false},
		{`"/a`, "", false},
		{`"/a" trailing`, "", false},
		{`"/a"b"`, "", false},
	} {
		got, ok := unquoteC(tc.in)
		if ok != tc.ok || got != tc.want {
			t.Errorf("unquoteC(%s) = %q, %v; want %q, %v", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

// The copy holds exactly the objects git sees from the repository: a chain
// of stores is followed to git's depth limit (the repository's own store is
// depth 0, and the store at depth 7 is ignored), no further, whether the
// copy borrows the stores or copies them.
func TestReadOnlyScan_TheCopySeesWhatGitSeesAtTheDepthLimit(t *testing.T) {
	runGit := func(t *testing.T, env []string, dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.email=a@b", "-c", "user.name=a"}, args...)...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), env...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	for _, tc := range []struct {
		name         string
		stores       int
		firstInside  bool
		wantVisible  bool
		wantBorrowed bool
	}{
		{"five stores, all outside the root", 5, false, true, true},
		{"five stores, the first inside the root", 5, true, true, true},
		{"six stores, all outside the root", 6, false, true, true},
		{"seven stores, all outside the root", 7, false, false, false},
		{"six stores, the first inside the root", 6, true, true, true},
		{"seven stores, the first inside the root", 7, true, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			ws := filepath.Join(base, "ws")
			outside := filepath.Join(base, "outside")
			repo := filepath.Join(ws, "repo")
			for _, d := range []string{repo, outside} {
				if err := os.MkdirAll(d, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			runGit(t, nil, repo, "init", "-q", "-b", "main")
			stores := make([]string, tc.stores+1)
			for k := 1; k <= tc.stores; k++ {
				dir := filepath.Join(outside, "s"+strconv.Itoa(k)+".git")
				if k == 1 && tc.firstInside {
					dir = filepath.Join(ws, "s1.git")
				}
				runGit(t, nil, base, "init", "-q", "--bare", dir)
				stores[k] = dir
			}
			// One blob, only in the last store.
			id := runGit(t, []string{"GIT_DIR=" + filepath.Join(repo, ".git"), "GIT_OBJECT_DIRECTORY=" + filepath.Join(stores[tc.stores], "objects")}, repo,
				"hash-object", "-w", "--stdin")
			link := func(from, to string) {
				alt := filepath.Join(from, "objects", "info", "alternates")
				if err := os.MkdirAll(filepath.Dir(alt), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(alt, []byte(filepath.Join(to, "objects")+"\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			for k := 1; k < tc.stores; k++ {
				link(stores[k], stores[k+1])
			}
			link(filepath.Join(repo, ".git"), stores[1])

			visible := func(env ...string) bool {
				c := exec.Command("git", "cat-file", "-e", id)
				c.Dir = repo
				c.Env = append(os.Environ(), env...)
				return c.Run() == nil
			}
			if got := visible(); got != tc.wantVisible {
				t.Fatalf("git sees the object from the repository: %v, want %v (the fixture is wrong)", got, tc.wantVisible)
			}

			e := NewEnv(ws, t.TempDir(), os.Getenv("PATH"))
			defer e.Close()
			e.EnableReadOnlyScan()
			dst, err := e.scanObjectsCopy(context.Background(), scanDirs(repo), repo)
			if err != nil {
				t.Fatal(err)
			}
			if got := visible("GIT_OBJECT_DIRECTORY=" + dst); got != tc.wantVisible {
				t.Errorf("the copy sees the object: %v, want %v, as git does from the repository", got, tc.wantVisible)
			}
			data, _ := os.ReadFile(filepath.Join(dst, "info", "alternates"))
			if borrowed := len(data) > 0; borrowed != tc.wantBorrowed {
				t.Errorf("the copy borrows stores: %v (%q), want %v", borrowed, data, tc.wantBorrowed)
			}
		})
	}
}

// readOnlyChain builds a repository inside a workspace whose alternates run
// through the stores, each linked to the next, and puts one blob of 4 KiB of
// noise in each store. inside says which stores lie inside the workspace
// root. It returns the workspace root, the repository and the stores.
func readOnlyChain(t *testing.T, inside []bool) (ws, repo string, stores []string) {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ws = filepath.Join(base, "ws")
	repo = filepath.Join(ws, "repo")
	for _, d := range []string{repo, filepath.Join(base, "outside")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	git := func(env []string, dir string, in string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), env...)
		cmd.Stdin = strings.NewReader(in)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	git(nil, repo, "", "init", "-q", "-b", "main")
	for k, in := range inside {
		dir := filepath.Join(base, "outside", "s"+strconv.Itoa(k)+".git")
		if in {
			dir = filepath.Join(ws, "s"+strconv.Itoa(k)+".git")
		}
		git(nil, base, "", "init", "-q", "--bare", dir)
		noise := make([]byte, 4096)
		if _, err := rand.Read(noise); err != nil {
			t.Fatal(err)
		}
		git([]string{"GIT_DIR=" + filepath.Join(repo, ".git"), "GIT_OBJECT_DIRECTORY=" + filepath.Join(dir, "objects")},
			repo, string(noise), "hash-object", "-w", "--stdin")
		stores = append(stores, dir)
	}
	link := func(from, to string) {
		alt := filepath.Join(from, "objects", "info", "alternates")
		if err := os.MkdirAll(filepath.Dir(alt), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(alt, []byte(filepath.Join(to, "objects")+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for k := 0; k+1 < len(stores); k++ {
		link(stores[k], stores[k+1])
	}
	link(filepath.Join(repo, ".git"), stores[0])
	return ws, repo, stores
}

// The cap is one counter for a repository's whole chain: three stores that
// are each far under it but together over it refuse the call.
func TestReadOnlyScan_TheCapCountsTheWholeChain(t *testing.T) {
	ws, repo, stores := readOnlyChain(t, []bool{true, true, true})
	size := func(dir string) int64 {
		var n int64
		filepath.WalkDir(filepath.Join(dir, "objects"), func(p string, d os.DirEntry, err error) error {
			if err == nil && d.Type().IsRegular() && !strings.HasSuffix(p, "alternates") {
				if fi, err := d.Info(); err == nil {
					n += fi.Size()
				}
			}
			return nil
		})
		return n
	}
	var sum, biggest int64
	for _, st := range stores {
		sum += size(st)
		if n := size(st); n > biggest {
			biggest = n
		}
	}
	prev := storeCap
	t.Cleanup(func() { storeCap = prev })
	run := func() error {
		e := NewEnv(ws, t.TempDir(), os.Getenv("PATH"))
		defer e.Close()
		e.EnableReadOnlyScan()
		_, err := e.scanObjectsCopy(context.Background(), scanDirs(repo), repo)
		return err
	}
	storeCap = sum - 1
	if biggest >= storeCap {
		t.Fatalf("the fixture's biggest store (%d) isn't under the cap (%d)", biggest, storeCap)
	}
	if err := run(); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("a chain over the cap: err = %v, want a refusal naming the size", err)
	}
	storeCap = sum + 1024
	if err := run(); err != nil {
		t.Fatalf("a chain under the cap: %v", err)
	}
}

// A host mirror whose own chain leads back into the workspace is copied
// with that chain, so git never reads a store of the workspace in place.
func TestReadOnlyScan_AMirrorChainedBackInsideIsCopied(t *testing.T) {
	ws, repo, _ := readOnlyChain(t, []bool{false, true})
	e := NewEnv(ws, t.TempDir(), os.Getenv("PATH"))
	defer e.Close()
	e.EnableReadOnlyScan()
	dst, err := e.scanObjectsCopy(context.Background(), scanDirs(repo), repo)
	if err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(filepath.Join(dst, "info", "alternates")); len(data) != 0 {
		t.Errorf("the copy borrows %q, want no alternates", data)
	}
}
