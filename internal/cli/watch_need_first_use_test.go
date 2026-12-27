package cli

import (
	"context"
	"os"
	"path/filepath"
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

// launchNeedKoto has the pass start a process for each koto call the way
// niwa starts koto, and f answer the call once the process ran. The process
// is a stand-in that does nothing, so no koto has to be installed.
func launchNeedKoto(t *testing.T, f *needKoto) {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "koto")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	prevLook, prevNeed := lookKoto, reviewNeedKotoFunc
	t.Cleanup(func() { lookKoto, reviewNeedKotoFunc = prevLook, prevNeed })
	lookKoto = func() (string, error) { return bin, nil }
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
