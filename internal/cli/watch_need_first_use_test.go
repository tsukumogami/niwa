package cli

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/watch"
)

// unusedKotoHomes are the koto homes of a person who has never used koto,
// each under a home directory that holds nothing: the KOTO_HOME they set
// ("" for none) and the folder koto will use.
var unusedKotoHomes = map[string]func(home string) (set, folder string){
	"the default folder": func(home string) (string, string) {
		return "", filepath.Join(home, ".koto")
	},
	"a KOTO_HOME": func(home string) (string, string) {
		dir := filepath.Join(home, "tools", "koto")
		return dir, dir
	},
}

// unusedKotoHome gives the test an empty home directory with the KOTO_HOME
// named, and returns the koto folder, which doesn't exist.
func unusedKotoHome(t *testing.T, homes func(home string) (set, folder string)) string {
	t.Helper()
	home := t.TempDir()
	set, folder := homes(home)
	t.Setenv("HOME", home)
	t.Setenv("KOTO_HOME", set)
	return folder
}

// useKotoAt has niwa find koto at bin.
func useKotoAt(t *testing.T, bin string) {
	t.Helper()
	prev := lookKoto
	t.Cleanup(func() { lookKoto = prev })
	lookKoto = func() (string, error) { return bin, nil }
}

// launchNeedKoto has the pass start a process for each koto call the way
// niwa starts koto, and f answer the call once the process ran. The process
// is a stand-in that does nothing, so no koto has to be installed.
func launchNeedKoto(t *testing.T, f *needKoto) {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "koto")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	useKotoAt(t, bin)
	prev := reviewNeedKotoFunc
	t.Cleanup(func() { reviewNeedKotoFunc = prev })
	reviewNeedKotoFunc = func(ctx context.Context, root string) (watch.KotoRunner, string, func(), error) {
		launch, scratch, cleanup, err := defaultReviewNeedKoto(ctx, root)
		if err != nil {
			return nil, "", nil, err
		}
		return func(ctx context.Context, args ...string) ([]byte, int, error) {
			if out, code, err := launch(ctx, args...); err != nil || code != 0 {
				t.Logf("starting koto: exit %d, %v", code, err)
				return out, code, err
			}
			return f.run(ctx, args...)
		}, scratch, cleanup, nil
	}
}

// A finished draft's need is raised for a person whose koto folder doesn't
// exist yet.
func TestReviewNeedBeforeKotosFirstUse(t *testing.T) {
	for name, homes := range unusedKotoHomes {
		t.Run(name, func(t *testing.T) {
			unusedKotoHome(t, homes)
			np := newNeedPass(t)
			f := newFakeKoto(t)
			launchNeedKoto(t, f)

			np.draft("LGTM")
			np.pass()
			np.wantNeed(watch.NeedOpen, "")
			if n := f.count("escalate"); n != 1 {
				t.Fatalf("the need was raised %d times, want once", n)
			}
		})
	}
}

// sessionsText is what niwa sessions <name> prints for np's review.
func sessionsText(t *testing.T, np *needPass) string {
	t.Helper()
	var out bytes.Buffer
	if err := reviewFactsCommand(&out, false, false, reviewMatch{Root: np.root, Record: np.rec}, np.rec.Handle); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

// A review an earlier pass left with raise-failed gets its need from the next
// pass, once, and niwa sessions <name> stops saying it couldn't be raised.
func TestReviewNeedRaisedAfterAFailedPass(t *testing.T) {
	for name, homes := range unusedKotoHomes {
		t.Run(name, func(t *testing.T) {
			unusedKotoHome(t, homes)
			np := newNeedPass(t)
			f := newFakeKoto(t)
			launchNeedKoto(t, f)

			np.draft("LGTM")
			np.rec = reviewNeedFailed(np.rec, watch.NeedOutcomeRaiseFailed)
			np.wantNeed(watch.NeedUnavailable, watch.NeedOutcomeRaiseFailed)
			if text := sessionsText(t, np); !strings.Contains(text, "\n  need:     ") {
				t.Fatalf("a need that couldn't be raised isn't shown:\n%s", text)
			}

			for range 2 {
				np.pass()
				np.wantNeed(watch.NeedOpen, "")
			}
			if n := f.count("escalate"); n != 1 {
				t.Fatalf("two passes raised the need %d times, want once", n)
			}
			if text := sessionsText(t, np); strings.Contains(text, "need:") {
				t.Fatalf("an open need still reads as one that couldn't be raised:\n%s", text)
			}
		})
	}
}

// koto starts in the person's koto home when it exists, and in the pass's
// workflows directory when it doesn't. It gets the same three variables
// either way.
func TestReviewNeedKotoStartFolder(t *testing.T) {
	for _, exists := range []bool{false, true} {
		t.Run(fmt.Sprintf("koto home exists %t", exists), func(t *testing.T) {
			folder := unusedKotoHome(t, unusedKotoHomes["the default folder"])
			if exists {
				if err := os.Mkdir(folder, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			bin := filepath.Join(t.TempDir(), "koto")
			script := "#!/bin/sh\npwd -P\nprintf '%s\\n' \"$HOME\" \"$KOTO_HOME\" \"$KOTO_WORKFLOWS_DIR\"\n"
			if err := os.WriteFile(bin, []byte(script), 0o700); err != nil {
				t.Fatal(err)
			}
			useKotoAt(t, bin)

			run, _, cleanup, err := defaultReviewNeedKoto(context.Background(), t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer cleanup()
			out, code, err := run(context.Background())
			if err != nil || code != 0 {
				t.Fatalf("starting koto: exit %d, %v", code, err)
			}
			got := strings.Split(strings.TrimSpace(string(out)), "\n")
			if len(got) != 4 {
				t.Fatalf("koto saw %q", got)
			}
			workflows, err := filepath.EvalSymlinks(got[3])
			if err != nil {
				t.Fatal(err)
			}
			start := workflows
			if exists {
				if start, err = filepath.EvalSymlinks(folder); err != nil {
					t.Fatal(err)
				}
			}
			if got[0] != start {
				t.Errorf("koto started in %s, want %s", got[0], start)
			}
			if got[1] != os.Getenv("HOME") || got[2] != folder {
				t.Errorf("HOME, KOTO_HOME and KOTO_WORKFLOWS_DIR are %q", got[1:])
			}
		})
	}
}

// Without a start folder of its own, a koto run starts in the koto home it
// is given, as niwa watch decide's runs do.
func TestRunKotoFixedStartFolder(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "koto")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\npwd -P\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	store, other := t.TempDir(), t.TempDir()
	for _, tc := range []struct{ dir, want string }{{"", store}, {other, other}} {
		want, err := filepath.EvalSymlinks(tc.want)
		if err != nil {
			t.Fatal(err)
		}
		out, code, err := runKotoFixed(context.Background(), bin, kotoEnv{Home: store, KotoHome: store, WorkflowsDir: store, Dir: tc.dir})
		if got := strings.TrimSpace(string(out)); err != nil || code != 0 || got != want {
			t.Errorf("with the start folder %q koto started in %q (exit %d, %v), want %q", tc.dir, got, code, err, want)
		}
	}
}

// firstUseAgainstKoto raises a draft's need through the installed koto for a
// person whose koto folder doesn't exist: koto makes the folder, open to its
// owner alone, and a second pass raises nothing more.
func firstUseAgainstKoto(t *testing.T, homes func(home string) (set, folder string)) {
	bin, err := exec.LookPath("koto")
	if err != nil {
		t.Fatal(err)
	}
	useKotoAt(t, bin)
	folder := unusedKotoHome(t, homes)
	np := newNeedPass(t)
	np.draft("LGTM")
	np.rec = reviewNeedFailed(np.rec, watch.NeedOutcomeRaiseFailed)
	for range 2 {
		np.pass()
		np.wantNeed(watch.NeedOpen, "")
	}
	info, err := os.Lstat(folder)
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0o700 {
		t.Fatalf("koto's folder: %v, %v; want a directory with mode 0700", info, err)
	}
	run, _, cleanup, err := defaultReviewNeedKoto(context.Background(), np.root)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	c := watch.NeedClient{Run: run, Anchor: watch.ReviewAnchor(testConvID)}
	needs, err := c.Raised(context.Background())
	if err != nil || len(needs) != 1 || needs[0].State != watch.KotoNeedOpen {
		t.Fatalf("koto's needs = %+v, %v; want one, open", needs, err)
	}
}
