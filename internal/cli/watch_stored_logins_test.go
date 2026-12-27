package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/reviewhead"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// madeUpStoredLogin stands in every login these tests store. No output may
// hold it.
const madeUpStoredLogin = "made-up-login"

// storeLogin gives the repository at dir, made if it isn't there, an address
// with a login.
func storeLogin(t *testing.T, dir string) {
	t.Helper()
	passGit(t, t.TempDir(), "init", "-q", dir)
	passGit(t, dir, "config", "remote.origin.url", "https://user:"+madeUpStoredLogin+"@host.example/")
}

// refusedForLogin checks that text names the repository and the key, and holds
// no login.
func refusedForLogin(t *testing.T, name, text, repo string) {
	t.Helper()
	if !strings.Contains(text, repo+` holds a login under "remote.origin.url"`) {
		t.Errorf("%s: want a refusal naming %s and the key, got: %s", name, repo, text)
	}
	if !strings.Contains(text, "a user name alone in an https:// address counts too") {
		t.Errorf("%s: the refusal doesn't say that a user name alone counts: %s", name, text)
	}
	if strings.Contains(text, madeUpStoredLogin) {
		t.Errorf("%s: the refusal holds the login: %s", name, text)
	}
}

// A document session isn't started beside a clone that stores a login. Its
// instance holds no pull request's clone, so a folder named like one is judged
// in full.
func TestStageDocument_RefusesAStoredLogin(t *testing.T) {
	t.Run("a repository", func(t *testing.T) {
		stageDocumentBesideLogin(t, "public/lib", func(inst string) { storeLogin(t, filepath.Join(inst, "public", "lib")) })
	})
	t.Run("a folder named like a pull request's clone", func(t *testing.T) {
		bare := watch.DefaultCloneRelDir + "/testdata/bare"
		stageDocumentBesideLogin(t, bare, func(inst string) {
			dir := filepath.Join(inst, filepath.FromSlash(bare))
			passGit(t, inst, "init", "-q", "--bare", dir)
			passGit(t, dir, "config", "remote.origin.url", "https://user:"+madeUpStoredLogin+"@host.example/")
		})
	})
}

// stageDocumentBesideLogin stages a document in an instance store has added a
// login to, and checks that the stage is refused naming repo.
func stageDocumentBesideLogin(t *testing.T, repo string, store func(inst string)) {
	t.Helper()
	root, home := setupWatchCharEnv(t)
	fakes := installWatchCharFakes(t)
	stubWatchTrust(t, home, false)
	stubKotoVersion(t, "koto 0.49.0 (b37fa68 2026-12-13T19:20:57Z)")
	setReviewCallerEnv(t)
	provisionWithDocPlugin(t)
	prev := provisionInstanceFunc
	t.Cleanup(func() { provisionInstanceFunc = prev })
	provisionInstanceFunc = func(ctx context.Context, root, cwd, namePrefix, sep string, workers int) (provisionResult, error) {
		res, err := prev(ctx, root, cwd, namePrefix, sep, workers)
		if err == nil {
			store(res.Path)
		}
		return res, err
	}
	s, _ := newTestDocumentSource(t, root, true)
	_, err := stageOneDocument(t, s)
	if err == nil || len(fakes.launches) != 0 {
		t.Fatalf("err = %v with %d launches, want a refusal and none", err, len(fakes.launches))
	}
	refusedForLogin(t, "the stage", err.Error(), repo)
}

// A pass stops at the first review whose clone stores a login: the next one
// isn't fetched.
func TestRunWatchOnce_StopsAtAStoredLogin(t *testing.T) {
	e := newCapPassEnv(t, 2, "")
	fetches := 0
	fetchPRHeadFunc = func(_ context.Context, _, _, checkoutDir, _ string) error { // installWatchCharFakes restores the original
		fakePRClone(t, checkoutDir)
		if fetches++; fetches == 1 {
			storeLogin(t, checkoutDir)
		}
		return nil
	}
	cmd, out, errOut := newWatchCharCmd()
	err := runWatchOnce(cmd, nil)
	if err == nil {
		t.Fatal("the pass doesn't say that a review was refused")
	}
	refusedForLogin(t, "the pass", err.Error(), watch.DefaultCloneRelDir)
	if strings.Contains(out.String()+errOut.String(), madeUpStoredLogin) {
		t.Errorf("the pass printed the login:\n%s\n%s", out, errOut)
	}
	if got := e.stagedNumbers(t); fetches != 1 || e.launches != 0 || len(got) != 0 {
		t.Errorf("%d fetches, %d launches, staged %v, want 1 and nothing started", fetches, e.launches, got)
	}
}

// Among a pull request's files, a folder that only looks like a git directory
// is left out of the check, so its reviews are staged as usual.
func TestRunWatchOnce_StagesAReviewWithABareFixture(t *testing.T) {
	for name, config := range map[string]string{
		"a login":    "[remote \"origin\"]\n\turl = https://user:" + madeUpStoredLogin + "@host.example/\n",
		"unreadable": "[remote\n",
	} {
		t.Run(name, func(t *testing.T) {
			e := newCapPassEnv(t, 2, "")
			fetchPRHeadFunc = func(_ context.Context, _, _, checkoutDir, _ string) error { // installWatchCharFakes restores the original
				fakePRClone(t, checkoutDir)
				bare := filepath.Join(checkoutDir, "testdata", "bare")
				for file, text := range map[string]string{"HEAD": "ref: refs/heads/main\n", "config": config, "objects/.gitkeep": "", "refs/.gitkeep": ""} {
					writeTestFile(t, filepath.Join(bare, file), text)
				}
				return nil
			}
			e.pass(t)
			if got := e.stagedNumbers(t); !slices.Equal(got, []int{1, 2}) {
				t.Errorf("staged %v, want both reviews", got)
			}
		})
	}
}

// A review refused over a configuration git can't read leaves its instance and
// its head recorded, so the refusal says that this head won't be reviewed. The
// next pass goes on to the next review.
func TestRunWatchOnce_SaysAKeptHeadWontBeReviewed(t *testing.T) {
	e := newCapPassEnv(t, 2, "")
	prev := provisionInstanceFunc // newCapPassEnv restores the original
	provisionInstanceFunc = func(ctx context.Context, root, cwd, namePrefix, sep string, workers int) (provisionResult, error) {
		res, err := prev(ctx, root, cwd, namePrefix, sep, workers)
		if err == nil {
			lib := filepath.Join(res.Path, "public", "lib")
			passGit(t, t.TempDir(), "init", "-q", lib)
			writeTestFile(t, filepath.Join(lib, ".git", "config"), "[remote\n")
		}
		return res, err
	}
	for num := 1; num <= 2; num++ {
		cmd, _, _ := newWatchCharCmd()
		err := runWatchOnce(cmd, nil)
		if err == nil {
			t.Fatalf("pass %d doesn't say that a review was refused", num)
		}
		for _, want := range []string{
			fmt.Sprintf("staging acme/widget#%d: ", num),
			"the git configuration of public/lib can't be read",
			"this pull request's head " + capPassHead(num) + " won't be reviewed",
		} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("pass %d doesn't say %q: %v", num, want, err)
			}
		}
	}
	if e.launches != 0 {
		t.Errorf("%d launches, want none", e.launches)
	}
}

// slowGitOnce puts a git on PATH that does nothing but wait, once, when it is
// asked about the repository at the end of repo. With gone set the repository
// is removed first.
func slowGitOnce(t *testing.T, repo string, gone bool) {
	t.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	once := filepath.Join(t.TempDir(), "once")
	writeTestFile(t, once, "")
	remove := ":"
	if gone {
		remove = `rm -rf "${dir%/.git}"`
	}
	dir := canonicalTempDir(t)
	script := fmt.Sprintf(`#!/bin/sh
for arg in "$@"; do
	case "$arg" in
	--git-dir=*/%s/.git)
		dir=${arg#--git-dir=}
		if [ -e '%s' ]; then
			rm '%s'
			%s
			exec sleep 60
		fi
		;;
	esac
done
exec '%s' "$@"
`, repo, once, once, remove, git)
	writeTestFile(t, filepath.Join(dir, "git"), script)
	if err := os.Chmod(filepath.Join(dir, "git"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// shortLoginCheck gives the check for stored logins a limit a test can wait
// for.
func shortLoginCheck(t *testing.T) {
	t.Helper()
	prev := removal.StoredLoginsTimeout
	removal.StoredLoginsTimeout = 5 * time.Second
	t.Cleanup(func() { removal.StoredLoginsTimeout = prev })
}

// headWithFile makes a bare repository whose one commit holds only file, and
// returns its path and that commit.
func headWithFile(t *testing.T, file string) (src, head string) {
	t.Helper()
	src = filepath.Join(t.TempDir(), "src")
	passGit(t, t.TempDir(), "init", "-q", "--bare", src)
	cmd := exec.Command("git", "fast-import", "--quiet")
	cmd.Dir = src
	cmd.Stdin = strings.NewReader("commit refs/heads/main\ncommitter t <t@example.com> 0 +0000\ndata 3\none\nM 100644 inline " + file + "\ndata 2\nhi\n")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("fast-import: %v\n%s", err, out)
	}
	return src, strings.TrimSpace(passGitOut(t, src, "rev-parse", "refs/heads/main"))
}

// deepFetch fetches a pull request's head that has a file deep in folders into
// checkoutDir, as a pass does.
func deepFetch(t *testing.T, checkoutDir string) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("the length of a path is Linux's")
	}
	src, head := headWithFile(t, strings.Repeat(strings.Repeat("d", 200)+"/", 20)+strings.Repeat("e", 60)+"/f")
	if err := watch.FetchPRHead(context.Background(), src, head, checkoutDir, ""); err != nil {
		t.Fatal(err)
	}
	inst := filepath.Dir(checkoutDir)
	if err := recordReviewHead(filepath.Dir(inst), inst, head); err != nil {
		t.Fatal(err)
	}
}

// A review whose pull request's files can't all be searched is refused, and
// the next one still gets its turn. The refused head is recorded as handled,
// with the instance kept or removed, so the next pass leaves it alone.
func TestRunWatchOnce_GoesOnPastAReviewsFiles(t *testing.T) {
	// The second clone's commit is nowhere else, so it keeps the instance while
	// it is there.
	second := func(t *testing.T, checkoutDir string) {
		fakePRClone(t, checkoutDir)
		dir := filepath.Join(checkoutDir, "second")
		passGit(t, checkoutDir, "init", "-q", dir)
		passGit(t, dir, "commit", "-q", "--allow-empty", "-m", "one")
	}
	for name, c := range map[string]struct {
		setup func(t *testing.T)
		fetch func(t *testing.T, checkoutDir string)
		text  string
		kept  bool
	}{
		"a deep folder": {func(*testing.T) {}, deepFetch,
			"something among the files of the pull request's clone can't be read", true},
		"out of time": {func(t *testing.T) {
			shortLoginCheck(t)
			slowGitOnce(t, "second", false)
		}, second, "the check didn't finish within 5s, and the files", true},
		"out of time, the instance removed": {func(t *testing.T) {
			shortLoginCheck(t)
			slowGitOnce(t, "second", true)
		}, second, "the check didn't finish within 5s, and the files", false},
	} {
		t.Run(name, func(t *testing.T) {
			e := newCapPassEnv(t, 2, "")
			destroyInstanceFunc = realDestroyInstance // installWatchCharFakes restores the original
			c.setup(t)
			var clones []string
			fetchPRHeadFunc = func(_ context.Context, _, _, checkoutDir, _ string) error { // installWatchCharFakes restores the original
				if clones = append(clones, checkoutDir); len(clones) == 1 {
					c.fetch(t, checkoutDir)
				} else {
					fakePRClone(t, checkoutDir)
				}
				return nil
			}
			cmd, _, errOut := newWatchCharCmd()
			err := runWatchOnce(cmd, nil)
			if err == nil {
				t.Fatal("the pass doesn't say that a review was refused")
			}
			for _, want := range []string{
				"staging acme/widget#1: ", c.text, "The rest of the instance was checked and stores no login. A new commit whose files can all be checked can be reviewed. ",
				"This pull request's head " + capPassHead(1) + " won't be reviewed; its next commit will be tried",
			} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("the pass doesn't say %q: %v", want, err)
				}
			}
			if got := e.stagedNumbers(t); !slices.Equal(got, []int{2}) {
				t.Fatalf("staged %v, want the second review\n%v\n%s", got, err, errOut)
			}
			if _, err := os.Stat(filepath.Dir(clones[0])); (err == nil) != c.kept {
				t.Errorf("the first instance is there: %v, want %v\n%s", err == nil, c.kept, errOut)
			}
			handled, err := watch.LoadHandledSet(e.root)
			if err != nil {
				t.Fatal(err)
			}
			for num := 1; num <= 2; num++ {
				if got := handled[watch.HandledIdentity("acme", "widget", num)]; got != capPassHead(num) {
					t.Errorf("#%d is recorded at %q, want its head", num, got)
				}
			}
			e.pass(t)
			if len(clones) != 2 {
				t.Errorf("%d fetches after a second pass, want 2", len(clones))
			}
		})
	}
}

// twoReviewPasses is a pass fixture with a staged review of #7. Once second is
// set, GitHub lists #8 as well.
func twoReviewPasses(t *testing.T) (p *watchPassFixture, second *atomic.Bool) {
	t.Helper()
	p, second = newWatchPassFixture(t, nil), &atomic.Bool{}
	serve := p.serveGitHub(t)
	p.mu.Lock()
	defer p.mu.Unlock()
	p.github = func(w http.ResponseWriter, r *http.Request) {
		repoURL := p.ghURL + "/repos/acme/widget"
		switch {
		case r.URL.Path == "/search/issues" && second.Load():
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"total_count":2,"items":[{"number":7,"html_url":%q,"created_at":"2026-01-01T00:00:00Z","repository_url":%q,"pull_request":{"url":%q}},{"number":8,"html_url":"https://github.com/acme/widget/pull/8","created_at":"2026-01-02T00:00:00Z","repository_url":%q,"pull_request":{"url":%q}}]}`,
				watchCharPRURL, repoURL, repoURL+"/pulls/7", repoURL, repoURL+"/pulls/8")
		case r.URL.Path == "/repos/acme/widget/pulls/8":
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"state":"open","head":{"sha":%q,"repo":{"clone_url":%q}}}`, capPassHead(8), watchCharCloneURL)
		default:
			serve(w, r)
		}
	}
	return p, second
}

// A staged review isn't woken at a head whose files can't all be checked, and
// the next review still gets its turn. The head isn't recorded as handled. A
// fetch that fails with those files still there wakes nothing either. Once a
// fetch has replaced them, the review is continued.
func TestRunWatchOnce_ContinuesAReviewOnceItsFilesCanBeChecked(t *testing.T) {
	p, second := twoReviewPasses(t)
	clone := filepath.Join(p.inst, watch.DefaultCloneRelDir)
	fetches := 0
	fetch := func() error { deepFetch(t, clone); return nil }
	fetchPRHeadFunc = func(_ context.Context, _, _, checkoutDir, _ string) error { // installWatchCharFakes restores the original
		if checkoutDir != clone {
			fakePRClone(t, checkoutDir)
			return nil
		}
		fetches++
		return fetch()
	}
	// check is what a pass must leave: how often the staged review was
	// fetched, its one stop, its wakes and its handled head.
	check := func(pass string, wantFetches, wantWakes int, wantHead string) {
		t.Helper()
		stops, wakes := p.counts(t)
		if got := p.handledHead(t); fetches != wantFetches || stops != 1 || wakes != wantWakes || got != wantHead {
			t.Errorf("%s: %d fetches, %d stops, %d wakes, handled at %q, want %d, 1, %d and %q",
				pass, fetches, stops, wakes, got, wantFetches, wantWakes, wantHead)
		}
	}
	refused := func(pass string) string {
		t.Helper()
		out, err := p.pass(t)
		if err != nil {
			t.Fatalf("%s: %v\n%s", pass, err, out)
		}
		line := assertDeferLine(t, out, watchDeferReviewSettings)
		if want := "something among the files of the pull request's clone can't be read"; !strings.Contains(line, want) {
			t.Errorf("%s doesn't say %q: %s", pass, want, line)
		}
		return out
	}

	p.setHead(watchCharHeadSHA)
	refused("the first pass")
	check("the first pass", 1, 0, watchCharOldSHA)

	second.Store(true)
	out := refused("a pass at the same head")
	check("a pass at the same head", 2, 0, watchCharOldSHA)
	if p.provisions != 1 || len(p.fakes.launches) != 1 {
		t.Errorf("%d instances and %d launches, want the next review staged\n%s", p.provisions, len(p.fakes.launches), out)
	}

	p.setHead(watchPassHeadB)
	fetch = func() error { return errors.New("planted fetch failure") }
	if out, err := p.pass(t); err == nil || !strings.Contains(err.Error(), "planted fetch failure") {
		t.Errorf("a pass whose fetch fails: %v\n%s", err, out)
	}
	check("a pass whose fetch fails", 3, 0, watchCharOldSHA)

	src, head := headWithFile(t, "change.go")
	p.setHead(head)
	fetch = func() error { return watch.FetchPRHead(context.Background(), src, head, clone, "") }
	if out, err := p.pass(t); err != nil || !strings.Contains(out, "niwa watch: continued review for acme/widget#7") {
		t.Errorf("a pass at a head that can be checked: %v\n%s", err, out)
	}
	check("a pass at a head that can be checked", 4, 1, head)
}

// A staged review whose new head can't be fetched, or whose old files can't be
// removed, isn't woken, and neither its handled nor its dispatched head moves.
// The next review still gets its turn, and the pass ends as failed. Once the
// cause is gone, a later pass continues the review.
func TestRunWatchOnce_GoesOnPastAReviewItCantRefresh(t *testing.T) {
	for name, c := range map[string]struct {
		locked string // the folder that can't be deleted, in the instance
		mode   os.FileMode
		want   string
		// replaced says that the clone is already at the new head.
		replaced bool
	}{
		"a failed fetch":                        {want: "fetching PR head: fetch: git fetch "},
		"a read-only folder in the clone":       {locked: watch.DefaultCloneRelDir, mode: 0o500, want: "fetching PR head: fetch: clearing checkout dir: "},
		"a closed folder in the clone":          {locked: watch.DefaultCloneRelDir, mode: 0, want: "fetching PR head: fetch: clearing checkout dir: "},
		"a read-only .git in the clone":         {locked: filepath.Join(watch.DefaultCloneRelDir, ".git"), mode: 0o500, want: "fetching PR head: fetch: clearing checkout dir: "},
		"a read-only folder in the old context": {locked: watch.DefaultContextRelDir, mode: 0o500, want: "write PR context: removing the old pr-context: ", replaced: true},
	} {
		t.Run(name, func(t *testing.T) {
			if c.locked != "" && os.Geteuid() == 0 {
				t.Skip("root deletes a locked folder")
			}
			p, second := twoReviewPasses(t)
			second.Store(true)
			clone := filepath.Join(p.inst, watch.DefaultCloneRelDir)
			if err := os.RemoveAll(clone); err != nil {
				t.Fatal(err)
			}
			fakePRClone(t, clone)

			src, head := headWithFile(t, "new.go")
			from := src
			unlock := func() { from = src }
			if c.locked == "" {
				from = filepath.Join(t.TempDir(), "gone")
			} else {
				dir := filepath.Join(p.inst, c.locked, "locked")
				writeTestFile(t, filepath.Join(dir, "file"), "x\n")
				if err := os.Chmod(dir, c.mode); err != nil {
					t.Fatal(err)
				}
				unlock = func() {
					// What the error says to do.
					folder := filepath.Join(p.inst, strings.TrimSuffix(c.locked, "/.git"))
					if out, err := exec.Command("chmod", "-R", "u+rwX", folder).CombinedOutput(); err != nil {
						t.Errorf("chmod: %v\n%s", err, out)
					}
					if err := os.RemoveAll(folder); err != nil {
						t.Error(err)
					}
				}
				t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
			}
			fetchPRHeadFunc = func(ctx context.Context, _, sha, checkoutDir, _ string) error { // installWatchCharFakes restores the original
				if checkoutDir != clone {
					fakePRClone(t, checkoutDir)
					return nil
				}
				return watch.FetchPRHead(ctx, from, sha, checkoutDir, "")
			}
			dispatched := p.loadRecord(t).DispatchedSHA

			p.setHead(head)
			out, err := p.pass(t)
			if err == nil {
				t.Fatalf("the pass doesn't fail\n%s", out)
			}
			for _, want := range []string{
				"niwa watch: continuing acme/widget#7: " + c.want,
				"The review wasn't continued; a later pass tries again",
			} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("the pass doesn't say %q: %v", want, err)
				}
			}
			if p.provisions != 1 || len(p.fakes.launches) != 1 {
				t.Errorf("%d instances and %d launches, want the next review staged\n%s", p.provisions, len(p.fakes.launches), out)
			}
			if _, wakes := p.counts(t); wakes != 0 {
				t.Errorf("%d wakes, want none", wakes)
			}
			if got := p.handledHead(t); got != watchCharOldSHA {
				t.Errorf("handled at %q, want the reviewed head", got)
			}
			if got := p.loadRecord(t).DispatchedSHA; got != dispatched {
				t.Errorf("dispatched at %q, want %q", got, dispatched)
			}
			if c.replaced {
				if got := strings.TrimSpace(passGitOut(t, clone, "rev-parse", "HEAD")); got != head {
					t.Errorf("the clone is at %q, want the new head", got)
				}
			}

			unlock()
			out, err = p.pass(t)
			if err != nil || !strings.Contains(out, "niwa watch: continued review for acme/widget#7") {
				t.Errorf("the pass after that: %v\n%s", err, out)
			}
			if _, wakes := p.counts(t); wakes != 1 || p.handledHead(t) != head || p.loadRecord(t).DispatchedSHA != head {
				t.Errorf("%d wakes, handled at %q, dispatched at %q, want the review continued at %q", wakes, p.handledHead(t), p.loadRecord(t).DispatchedSHA, head)
			}
			if _, err := os.Stat(filepath.Join(clone, "new.go")); err != nil {
				t.Errorf("the clone doesn't hold the new files: %v", err)
			}
		})
	}
}

// The error is one clean line with the advice at its end, and still wraps its
// cause.
func TestReviewNotRefreshedError_IsOneLine(t *testing.T) {
	cause := fmt.Errorf("fetching PR head: unlinkat pr-clone/a\x1b[31mb\u202ec: %w\r\nfatal: second line.\n", os.ErrPermission)
	err := notRefreshed(context.Background(), cause)
	want := "fetching PR head: unlinkat pr-clone/a[31mbc: permission denied fatal: second line. The review wasn't continued; a later pass tries again. " +
		"If something in pr-clone or pr-context can't be deleted, look at that one of the two folders first. If it's a link, delete only the link. Otherwise run `chmod -R u+rwX` on it, then delete it. Don't use a path from this message"
	if err.Error() != want {
		t.Errorf("got  %q\nwant %q", err, want)
	}
	if got := watch.SanitizeErrorLine(err.Error()); got != want {
		t.Errorf("a scheduled pass keeps only %q", got)
	}
	if !errors.Is(err, os.ErrPermission) {
		t.Error("the error doesn't wrap its cause")
	}
}

// A pass cancelled during a staged review's fetch stops there.
func TestRunWatchOnce_StopsWhenCancelledDuringAFetch(t *testing.T) {
	p, second := twoReviewPasses(t)
	second.Store(true)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	fetchPRHeadFunc = func(context.Context, string, string, string, string) error { // installWatchCharFakes restores the original
		cancel()
		return errors.New("planted fetch failure")
	}
	p.setHead(watchCharHeadSHA)
	cmd, out, _ := newWatchCharCmd()
	cmd.SetContext(ctx)
	err := runWatchOnce(cmd, nil)
	if err == nil || !strings.Contains(err.Error(), "continuing acme/widget#7: fetching PR head: planted fetch failure") || strings.Contains(err.Error(), "a later pass tries again") {
		t.Errorf("want the plain fetch error: %v\n%s", err, out)
	}
	if _, wakes := p.counts(t); wakes != 0 || p.provisions != 0 {
		t.Errorf("%d wakes and %d instances, want none", wakes, p.provisions)
	}
}

// Files that can't be checked in a staged review's clone let nothing else
// through: a login in the clone's own .git, and a settings entry the session
// may not have, still refuse before the stop and the fetch. The next review
// gets its turn.
func TestRunWatchOnce_RefusesAStagedReviewBeforeTheFetch(t *testing.T) {
	for name, c := range map[string]struct {
		put  func(t *testing.T, inst string)
		want string
	}{
		"a login in the clone's own .git": {
			func(t *testing.T, inst string) { storeLogin(t, filepath.Join(inst, watch.DefaultCloneRelDir)) },
			watch.DefaultCloneRelDir + ` holds a login under "remote.origin.url"`,
		},
		"a settings entry": {
			func(t *testing.T, inst string) {
				writeTestFile(t, filepath.Join(inst, "public", "lib", ".claude", "settings.json"), `{"env":{"EXAMPLE_API_TOKEN":"made-up"}}`)
			},
			"settings env entries the review session may not have",
		},
	} {
		t.Run(name, func(t *testing.T) {
			p, second := twoReviewPasses(t)
			second.Store(true)
			clone := filepath.Join(p.inst, watch.DefaultCloneRelDir)
			deepFetch(t, clone)
			c.put(t, p.inst)
			fetches := 0
			fetchPRHeadFunc = func(_ context.Context, _, _, checkoutDir, _ string) error { // installWatchCharFakes restores the original
				if checkoutDir == clone {
					fetches++
					return nil
				}
				fakePRClone(t, checkoutDir)
				return nil
			}
			p.setHead(watchCharHeadSHA)
			out, err := p.pass(t)
			if err != nil {
				t.Fatalf("the pass: %v\n%s", err, out)
			}
			if line := assertDeferLine(t, out, watchDeferReviewSettings); !strings.Contains(line, c.want) || strings.Contains(line, madeUpStoredLogin) {
				t.Errorf("want a refusal saying %q and no login: %s", c.want, line)
			}
			if stops, wakes := p.counts(t); fetches != 0 || stops != 0 || wakes != 0 {
				t.Errorf("%d fetches, %d stops and %d wakes, want none", fetches, stops, wakes)
			}
			if p.provisions != 1 || len(p.fakes.launches) != 1 {
				t.Errorf("%d instances and %d launches, want the next review staged\n%s", p.provisions, len(p.fakes.launches), out)
			}
		})
	}
}

// Out of time before the instance's other repositories are judged, the pass
// stops: the next review isn't fetched.
func TestRunWatchOnce_StopsBeforeTheRestIsJudged(t *testing.T) {
	e := newCapPassEnv(t, 2, "")
	shortLoginCheck(t)
	slowGitOnce(t, "public/lib", false)
	fetches := 0
	fetchPRHeadFunc = func(_ context.Context, _, _, checkoutDir, _ string) error { // installWatchCharFakes restores the original
		fetches++
		fakePRClone(t, checkoutDir)
		passGit(t, checkoutDir, "init", "-q", filepath.Join(checkoutDir, "second"))
		passGit(t, checkoutDir, "init", "-q", filepath.Join(filepath.Dir(checkoutDir), "public", "lib"))
		return nil
	}
	cmd, _, _ := newWatchCharCmd()
	err := runWatchOnce(cmd, nil)
	if !errors.Is(err, removal.ErrStoredLogin) || errors.Is(err, removal.ErrReviewFiles) {
		t.Fatalf("want a refusal that isn't an ErrReviewFiles: %v", err)
	}
	if want := "the check didn't finish within 5s, so not every git configuration"; !strings.Contains(err.Error(), want) {
		t.Errorf("the pass doesn't say %q: %v", want, err)
	}
	if got := e.stagedNumbers(t); fetches != 1 || e.launches != 0 || len(got) != 0 {
		t.Errorf("%d fetches, %d launches, staged %v, want 1 and nothing started", fetches, e.launches, got)
	}
}

// Staged documents still get their turn after a review is refused for a stored
// login.
func TestDocumentPass_StoredLoginLeavesDocuments(t *testing.T) {
	e := newDocPassEnv(t, 5, "alpha", "beta")
	e.mustRun(t)
	e.gh.setPRs(2)
	e.accept("alpha", "beta")
	fetches := 0
	fetchPRHeadFunc = func(_ context.Context, _, _, checkoutDir, _ string) error { // installWatchCharFakes restores the original
		fetches++
		fakePRClone(t, checkoutDir)
		storeLogin(t, checkoutDir)
		return nil
	}
	out, _, err := e.run(t)
	if err == nil {
		t.Fatalf("the pass doesn't say that a review was refused:\n%s", out)
	}
	refusedForLogin(t, "the pass", err.Error(), watch.DefaultCloneRelDir)
	if got := stagedInPass(out); fetches != 1 || len(got) != 0 {
		t.Errorf("%d fetches, reviews staged %v, want 1 and none", fetches, got)
	}
	if staged, deferred := docTopicsIn(out); !slices.Equal(staged, []string{"alpha", "beta"}) || len(deferred) != 0 {
		t.Errorf("documents staged %v, deferred %v, want both staged\n%s", staged, deferred, out)
	}
}

// A wake refused for a stored login is held, and status says where the cause is
// printed: the hold keeps only a reason word.
func TestWakePass_HoldsAStoredLogin(t *testing.T) {
	f := newReviewWakeFixture(t, true, nil)
	f.turnOn(t)
	storeLogin(t, filepath.Join(f.inst, watch.DefaultCloneRelDir))
	if out := f.pass(t); strings.Contains(out, madeUpStoredLogin) {
		t.Errorf("the pass printed the login:\n%s", out)
	}
	f.assertHeld(t, retaskSettingsDrift)
	f.assertNothingSent(t)
	got := wakeReleaseText(f.root, watchCharSessionID, retaskSettingsDrift)
	for _, want := range []string{"one of niwa's checks refused", "niwa retask prints the cause"} {
		if !strings.Contains(got, want) {
			t.Errorf("status doesn't say %q: %s", want, got)
		}
	}
}

// The empty files a session's sandbox can leave in the instance's own folder
// don't hold its wake.
func TestWakePass_EmptyFilesInTheInstance(t *testing.T) {
	f := newReviewWakeFixture(t, true, nil)
	f.turnOn(t)
	names := []string{"HEAD", "objects", "refs", "config"}
	for _, name := range agentplan.SessionRootNames {
		if agentplan.SessionPlaceholderName(name) {
			names = append(names, name)
		}
	}
	for _, name := range names {
		writeTestFile(t, filepath.Join(f.inst, name), "")
	}
	f.pass(t)
	f.assertDelivered(t)
}

// Open says what comes next when files of the pull request can't be checked:
// another try if the time ran out, or else the pull request's next commit.
func TestWatchOpen_FilesThatCantBeChecked(t *testing.T) {
	f := newFollowupFixture(t, true, nil)
	// niwa's record of the fetched head is what names the pull request's clone.
	if err := recordReviewHead(f.root, f.inst, f.loadRecord(t).DispatchedSHA); err != nil {
		t.Fatal(err)
	}
	second := filepath.Join(f.inst, watch.DefaultCloneRelDir, "second")
	passGit(t, f.inst, "init", "-q", second)
	if err := os.WriteFile(filepath.Join(second, ".git", "config"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	attached, err := openReviewForReal(t, f)
	assertInOrder(t, err, "second can't be read: git took no setting from it",
		"If the check ran out of time, run niwa watch open "+f.loadRecord(t).Handle+" again",
		"Otherwise a pass continues this review once the pull request has a new commit whose files can all be checked",
		"If you don't want to wait: Read its draft in", dismissReviewHint(f.loadRecord(t)))
	if strings.Contains(err.Error(), "Put that right first") || len(attached) != 0 {
		t.Errorf("attached %v: %v", attached, err)
	}

	// No pass continues a review with an older list, whatever is pushed.
	rec := stagedByAnOlderNiwa(t, f)
	attached, err = openReviewForReal(t, f)
	assertInOrder(t, err, "second can't be read: git took no setting from it",
		"If the check ran out of time, run niwa watch open "+rec.Handle+" again",
		"A new commit alone doesn't help this review: an older niwa staged this review without CLAUDE_CODE_MESSAGING_TOKEN",
		"Have a person run niwa watch discard "+rec.Handle,
		"stages the pull request again at its current commit. niwa starts no review at a commit whose own files can't be checked, so if they are the cause, only a new commit helps then")
	if strings.Contains(err.Error(), "a pass continues this review once") || len(attached) != 0 {
		t.Errorf("attached %v: %v", attached, err)
	}
}

// stagedByAnOlderNiwa gives f's review an older niwa's list, in its settings
// as well as in its record.
func stagedByAnOlderNiwa(t *testing.T, f *watchContinueFixture) watch.StagedRecord {
	t.Helper()
	rec := listedByAnOlderNiwa(t, f.root, f.loadRecord(t))
	if err := watch.ApplyReviewSettings(f.inst, true, rec.ReadPlaces); err != nil {
		t.Fatal(err)
	}
	var err error
	if rec.SettingsDigest, err = watch.ReviewSettingsDigest(f.inst); err != nil {
		t.Fatal(err)
	}
	if err := watch.SaveStagedRecord(f.root, rec); err != nil {
		t.Fatal(err)
	}
	return rec
}

// Whatever open refuses a review with an older list and no draft for, it says
// that the pull request is staged again at its current commit after a discard,
// and names no draft to read. A stored login has to go first.
func TestWatchOpen_OlderListWithoutADraft(t *testing.T) {
	const again = "Once it's gone, a later pass stages the pull request again at its current commit"
	for name, c := range map[string]struct {
		put  func(*testing.T, *watchContinueFixture)
		want []string
	}{
		"a stored login": {func(t *testing.T, f *watchContinueFixture) {
			storeLogin(t, filepath.Join(f.inst, watch.DefaultCloneRelDir))
		},
			[]string{"holds a login", "Put that right first, where it comes from too, or the next review can be refused for it as well",
				"but no pass continues this review: an older niwa staged this review"}},
		"other saved options": {func(t *testing.T, _ *watchContinueFixture) {
			prev := readSavedOptionsFunc
			t.Cleanup(func() { readSavedOptionsFunc = prev })
			readSavedOptionsFunc = func(string, string) ([]string, error) { return []string{"--made-up"}, nil }
		}, []string{". An older niwa staged this review"}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFollowupFixture(t, true, nil)
			rec := stagedByAnOlderNiwa(t, f)
			c.put(t, f)
			attached, err := openReviewForReal(t, f)
			assertInOrder(t, err, append(c.want, "It has no draft. Have a person run niwa watch discard "+rec.Handle, again)...)
			for _, not := range []string{"Read its draft", freshReviewAfterDiscard, madeUpStoredLogin} {
				if strings.Contains(err.Error(), not) {
					t.Errorf("open says %q: %v", not, err)
				}
			}
			if len(attached) != 0 {
				t.Errorf("open attached %v", attached)
			}
		})
	}
}

// A login stored since the stage refuses the wake, before the session is
// stopped and in the gate after it, and an open. With the login gone, open
// goes on.
func TestWakeAndOpen_RefuseAStoredLogin(t *testing.T) {
	f := newFollowupFixture(t, true, nil)
	rec := f.loadRecord(t)
	opts, err := readSavedOptionsFunc(defaultJobsDir(), watchCharSessionID)
	if err != nil {
		t.Fatal(err)
	}
	clone := filepath.Join(f.inst, watch.DefaultCloneRelDir)
	storeLogin(t, clone)
	_, gate := runReviewWakeGate(io.Discard, f.inst, rec, true, opts, snapshotReviewSettings(f.inst))
	attached, open := openReviewForReal(t, f)
	for name, err := range map[string]error{"precheck": reviewWakePrecheck(f.inst, rec), "gate": gate, "open": open} {
		if err == nil {
			t.Errorf("%s: goes on, want a refusal", name)
			continue
		}
		refusedForLogin(t, name, err.Error(), watch.DefaultCloneRelDir)
	}
	if len(attached) != 0 {
		t.Errorf("open attached %v", attached)
	}
	if open != nil {
		assertInOrder(t, open, "holds a login", "then run niwa watch open "+rec.Handle+" again", "If that doesn't help")
	}
	passGit(t, clone, "config", "--unset", "remote.origin.url")
	if attached, err := openReviewForReal(t, f); err != nil || len(attached) != 1 {
		t.Errorf("open with the login gone: attached %v, err %v", attached, err)
	}
}

// An instance passes only when niwa's own records can be read and don't name a
// clone where no repository is found. A login that is found is reported first.
func TestCheckInstanceForSession_CloneRecords(t *testing.T) {
	const noList = "niwa's list of the clones in the instance, in .niwa/instance.json, is missing or can't be read"
	statePath := func(inst string) string { return filepath.Join(inst, ".niwa", "instance.json") }
	list := func(repos map[string]workspace.RepoState) func(*testing.T, string) {
		return func(t *testing.T, inst string) {
			t.Helper()
			st, err := workspace.LoadState(inst)
			if err != nil {
				t.Fatal(err)
			}
			st.Repos = repos
			if err := workspace.SaveState(inst, st); err != nil {
				t.Fatal(err)
			}
		}
	}
	review := func(t *testing.T, inst string) {
		t.Helper()
		if err := markReviewInstance(io.Discard, inst); err != nil {
			t.Fatal(err)
		}
		if err := recordReviewHead(filepath.Dir(inst), inst, watchCharHeadSHA); err != nil {
			t.Fatal(err)
		}
	}
	clone := func(t *testing.T, inst string) {
		t.Helper()
		passGit(t, inst, "init", "-q", filepath.Join(inst, "public", "lib"))
	}
	for _, c := range []struct {
		name  string
		put   func(t *testing.T, inst string)
		want  string // "" for an instance that passes
		files bool   // whether the refusal is an ErrReviewFiles
	}{
		{"no clones listed, none there", func(*testing.T, string) {}, "", false},
		{"a clone listed as not made", list(map[string]workspace.RepoState{"lib": {}}), "", false},
		{"a clone listed and there", func(t *testing.T, inst string) {
			list(map[string]workspace.RepoState{"lib": {Cloned: true}})(t, inst)
			clone(t, inst)
		}, "", false},
		{"a clone listed, none there", list(map[string]workspace.RepoState{"a": {}, "lib": {Cloned: true}}),
			"niwa cloned lib into the instance and finds no git repository there now", false},
		{"of two clones listed, one gone", func(t *testing.T, inst string) {
			list(map[string]workspace.RepoState{"gone": {Cloned: true}, "lib": {Cloned: true}})(t, inst)
			clone(t, inst)
		}, "", false},
		{"of two clones listed, one left without its HEAD", func(t *testing.T, inst string) {
			list(map[string]workspace.RepoState{"gone": {Cloned: true}, "lib": {Cloned: true}})(t, inst)
			clone(t, inst)
			gone := filepath.Join(inst, "public", "gone")
			passGit(t, inst, "init", "-q", "--bare", gone)
			passGit(t, gone, "config", "remote.origin.url", "https://user:"+madeUpStoredLogin+"@host.example/")
			if err := os.Remove(filepath.Join(gone, "HEAD")); err != nil {
				t.Fatal(err)
			}
		}, "public/gone is an incomplete git directory", false},
		{"no list", func(t *testing.T, inst string) {
			list(nil)(t, inst)
			clone(t, inst)
		}, noList, false},
		{"no instance.json", func(t *testing.T, inst string) {
			clone(t, inst)
			if err := os.Remove(statePath(inst)); err != nil {
				t.Fatal(err)
			}
		}, noList, false},
		{"an instance.json that can't be read", func(t *testing.T, inst string) {
			writeTestFile(t, statePath(inst), "{ not json")
		}, noList, false},
		{"a login and no list", func(t *testing.T, inst string) {
			list(nil)(t, inst)
			storeLogin(t, filepath.Join(inst, "public", "lib"))
		}, "public/lib holds a login", false},
		{"a pull request's head and its clone", func(t *testing.T, inst string) {
			review(t, inst)
			passGit(t, inst, "init", "-q", filepath.Join(inst, watch.DefaultCloneRelDir))
		}, "", false},
		{"a pull request's head and its files without a .git", func(t *testing.T, inst string) {
			review(t, inst)
			writeTestFile(t, filepath.Join(inst, watch.DefaultCloneRelDir, "README.md"), "text\n")
		}, "", false},
		{"a pull request's head, a file as its clone", func(t *testing.T, inst string) {
			review(t, inst)
			writeTestFile(t, filepath.Join(inst, watch.DefaultCloneRelDir), "text\n")
		}, "the pull request's clone, pr-clone, isn't in the instance", true},
		{"a pull request's head, no clone", review, "the pull request's clone, pr-clone, isn't in the instance", true},
		{"a pull request's head that can't be read", func(t *testing.T, inst string) {
			review(t, inst)
			clone(t, inst)
			writeTestFile(t, reviewhead.FilePath(os.Getenv("HOME"), filepath.Dir(inst), filepath.Base(inst)), "{ not json")
		}, "niwa's record of the pull request heads it fetched into the instance can't be read", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			inst := filepath.Join(t.TempDir(), "inst")
			if err := writeMinimalInstanceState(inst); err != nil {
				t.Fatal(err)
			}
			c.put(t, inst)
			err := checkInstanceForSession(context.Background(), inst)
			if c.want == "" {
				if err != nil {
					t.Errorf("refused: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), c.want) || strings.Contains(err.Error(), madeUpStoredLogin) {
				t.Fatalf("got %v, want a refusal saying %q", err, c.want)
			}
			if !errors.Is(err, removal.ErrStoredLogin) || errors.Is(err, removal.ErrReviewFiles) != c.files {
				t.Errorf("ErrReviewFiles is %v, want %v: %v", !c.files, c.files, err)
			}
		})
	}
}
