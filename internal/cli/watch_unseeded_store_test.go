package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/launchplan"
	"github.com/tsukumogami/niwa/internal/watch"
)

// A document session's koto store staged by a niwa older than the config
// seed has no live/config.toml. Its koto fails at the first call once the
// session runs again, and decide refuses the session as store-tampered, so
// the one thing that helps is discarding it. These tests stage such a store
// on decide's fixture by removing the seed Create wrote.

const discardDocumentsCommand = "niwa watch discard " + decideTestHandle

// removeStoreSeed turns the fixture's store into one staged before the seed.
func (f *watchDecideFixture) removeStoreSeed(t *testing.T) {
	t.Helper()
	if err := os.Remove(filepath.Join(f.store.Live, watch.KotoStoreSeedName)); err != nil {
		t.Fatal(err)
	}
}

// openDocument runs watch open on the fixture's document record with its
// session live, and returns what it printed, its error and the short ids it
// attached to.
func (f *watchDecideFixture) openDocument(t *testing.T) (string, []string, error) {
	t.Helper()
	f.rec.ShortID = "ab12cd34"
	if err := watch.SaveStagedRecord(f.root, f.rec); err != nil {
		t.Fatal(err)
	}
	origLive, origLock, origAttach := stagedInstanceLiveFunc, instancelock.TryFunc, watchOpenAttachFunc
	t.Cleanup(func() {
		stagedInstanceLiveFunc, instancelock.TryFunc, watchOpenAttachFunc = origLive, origLock, origAttach
	})
	stagedInstanceLiveFunc = func(_, p string) bool { return p == f.inst }
	instancelock.TryFunc = func(string, string) (func(), error) { return func() {}, nil }
	var attached []string
	watchOpenAttachFunc = func(_ context.Context, id string) error {
		attached = append(attached, id)
		return nil
	}
	var out bytes.Buffer
	err := openStagedReview(context.Background(), &out, f.root, decideTestHandle, &fakeWatchOpenClient{})
	return out.String(), attached, err
}

// watch open refuses to attach to a document session whose store has no
// seed, and says why and what to run instead.
func TestWatchOpen_UnseededDocumentStoreRefused(t *testing.T) {
	f := setupDecide(t)
	f.removeStoreSeed(t)
	out, attached, err := f.openDocument(t)
	if len(attached) != 0 || err == nil || !strings.Contains(err.Error(), discardDocumentsCommand) {
		t.Fatalf("watch open attached %v to a session whose koto store has no config seed; nothing tells the developer that the store predates the fix (err %v, out %q)", attached, err, out)
	}
	for _, want := range []string{decideTestHandle, "config seed", f.store.Live} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal doesn't name %q: %v", want, err)
		}
	}
	if !f.hasRecord(t) || pathGone(f.inst) || pathGone(f.store.Live) {
		t.Errorf("the refusal removed something")
	}
}

// A seeded store, the kind every current niwa stages, still attaches.
func TestWatchOpen_SeededDocumentStoreAttaches(t *testing.T) {
	f := setupDecide(t)
	prev := readSavedOptionsFunc
	readSavedOptionsFunc = func(string, string) ([]string, error) {
		return testDocumentLaunch(f.inst, decideTestHandle, "p", "", "/p", f.store, testDocumentPlaces(f.inst, f.store), launchplan.EnvShape{ReapKey: "k"}).Passthrough, nil
	}
	t.Cleanup(func() { readSavedOptionsFunc = prev })
	_, attached, err := f.openDocument(t)
	if err != nil || len(attached) != 1 || attached[0] != "ab12cd34" {
		t.Fatalf("watch open didn't attach to a seeded document session: attached %v, err %v", attached, err)
	}
}

// The watcher pass keeps a live document session whose store has no seed,
// as it keeps any live one, but its line says the session can't go on and
// names the discard command.
func TestPruneDocument_UnseededLiveSessionNamesDiscard(t *testing.T) {
	f := setupDecide(t)
	destroyed := stubDestroyAll(t)
	f.removeStoreSeed(t)
	out := f.prunePass(t, true)
	if !f.hasRecord(t) || pathGone(f.inst) || pathGone(f.store.Live) || len(*destroyed) != 0 {
		t.Fatalf("a live session was touched (destroyed %v):\n%s", *destroyed, out)
	}
	want := "niwa watch: kept " + pruneDocLabel + " (handle " + decideTestHandle + "): its koto store " + f.store.Live +
		" has no config seed, so it was staged by a niwa older than the seed and its session can't run koto or be decided; have a person run " +
		discardDocumentsCommand + " from a terminal to clear it"
	if !strings.Contains(out, want) {
		t.Fatalf("the pass didn't say the store predates the fix; nothing tells the developer that the store predates the fix. Got:\n%s\nwant a line:\n%s", out, want)
	}
}
