package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/launchplan"
	"github.com/tsukumogami/niwa/internal/watch"
)

// Issue 2149: go test failed in a review, since Go's build cache was a folder
// the session may not write to. A session niwa watch stages has a build cache
// of its own, and discarding the session lets that folder go. Some of these
// tests replace package globals, so none of them runs in parallel.

// buildCacheName is the folder's name written out: a staged session's settings
// hold it, so a niwa that renames it has to think of the sessions staged before.
const buildCacheName = "go-build-cache"

// cacheEntryRel is a file in the cache folder, named as Go names one.
const cacheEntryRel = buildCacheName + "/c9/c901b1af-d"

// launchFile is the part of a session's launch settings these tests read.
type launchFile struct {
	Env     map[string]string `json:"env"`
	Sandbox struct {
		Filesystem struct {
			AllowRead  []string `json:"allowRead"`
			AllowWrite []string `json:"allowWrite"`
		} `json:"filesystem"`
	} `json:"sandbox"`
}

func readLaunchFile(t *testing.T, path string) launchFile {
	t.Helper()
	var doc launchFile
	if err := json.Unmarshal(settingsText(t, path), &doc); err != nil {
		t.Fatal(err)
	}
	return doc
}

// fillWithGoTest runs go test on a small module with its build cache at dir, so
// the folder holds what Go really leaves there. It needs no network: the module
// imports nothing but the standard library.
func fillWithGoTest(t *testing.T, dir string) {
	t.Helper()
	mod := t.TempDir()
	writeTestFile(t, filepath.Join(mod, "go.mod"), "module example.com/small\n")
	writeTestFile(t, filepath.Join(mod, "small.go"), "package small\n\nfunc One() int { return 1 }\n")
	writeTestFile(t, filepath.Join(mod, "small_test.go"), "package small\n\nimport \"testing\"\n\nfunc TestOne(t *testing.T) {\n\tif One() != 1 {\n\t\tt.Fatal()\n\t}\n}\n")
	cmd := exec.Command("go", "test", "-vet=off", "./...")
	cmd.Dir = mod
	cmd.Env = append(os.Environ(), "GOCACHE="+dir, "GOFLAGS=", "GOWORK=off", "GOPROXY=off", "GOTOOLCHAIN=local", "TMPDIR="+t.TempDir())
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go test: %v\n%s", err, out)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) < 10 {
		t.Fatalf("go test left %d entries in its cache (%v), so this shows nothing", len(entries), err)
	}
}

// The settings a session is launched with name a build cache inside its
// instance, whatever the person's shell or the workspace says about GOCACHE.
func TestWatchBuildCache_TheLaunchNamesOneInTheInstance(t *testing.T) {
	for name, tc := range map[string]struct {
		own string
		env launchplan.EnvShape
	}{
		"nothing set":               {},
		"set in the person's own":   {own: "/home/pat/.cache/go-build"},
		"passed by the workspace":   {own: "/home/pat/.cache/go-build", env: launchplan.EnvShape{Passthrough: []string{"GOCACHE"}}},
		"left out by the workspace": {own: "/home/pat/.cache/go-build", env: launchplan.EnvShape{Unset: []string{"GOCACHE"}}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("GOCACHE", tc.own)
			inst := canonicalTempDir(t)
			store := watch.KotoStore{Live: filepath.Join(inst, "s"), StoresRoot: inst, KotoHome: inst}
			if err := os.Mkdir(store.Live, 0o755); err != nil {
				t.Fatal(err)
			}
			want := filepath.Join(inst, buildCacheName)
			// Both launches write the same settings file here, so each is read
			// before the next is made.
			for kind, launch := range map[string]func() launchRequest{
				"review": func() launchRequest { return testReviewLaunch(inst, "s", "p", "", true, testReadPlaces(inst), tc.env) },
				"document": func() launchRequest {
					return testDocumentLaunch(inst, "s", "p", "", inst, store, testDocumentPlaces(inst, store), tc.env)
				},
			} {
				var doc launchFile
				if err := json.Unmarshal([]byte(launchedSettings(t, launch().Passthrough)), &doc); err != nil {
					t.Fatal(err)
				}
				if got := doc.Env["GOCACHE"]; got != want {
					t.Errorf("%s: the launch settings don't name a build cache inside its instance: GOCACHE = %q, want %q", kind, got, want)
				}
			}
		})
	}
}

// The person's own build cache can be read by a session and is never on the
// list of places it may write to.
func TestWatchBuildCache_ThePersonsOwnIsNeverWritable(t *testing.T) {
	_, home := setupWatchCharEnv(t)
	prevHome := reviewHomeDir
	reviewHomeDir = func() (string, error) { return home, nil }
	t.Cleanup(func() { reviewHomeDir = prevHome })
	own := filepath.Join(home, ".cache", "go-build")
	writeTestFile(t, filepath.Join(own, "README"), "a build cache\n")
	t.Setenv("GOCACHE", own)
	goBuildDirsFunc = func(context.Context) []string { return []string{own} } // setupWatchCharEnv restores the original

	inst := canonicalTempDir(t)
	places, err := newSessionPlaces(t.Context(), filepath.Dir(inst), inst, true, nil, "", "")
	if err != nil {
		t.Fatal(err)
	}
	store := watch.KotoStore{Live: filepath.Join(inst, "s"), StoresRoot: inst, KotoHome: inst}
	for kind, tc := range map[string]struct {
		launch func() launchRequest
		writes []string
	}{
		"review": {func() launchRequest { return testReviewLaunch(inst, "s", "p", "", true, places, launchplan.EnvShape{}) }, nil},
		"document": {func() launchRequest {
			return testDocumentLaunch(inst, "s", "p", "", inst, store, places, launchplan.EnvShape{})
		}, []string{store.Live}},
	} {
		tc.launch()
		files := readLaunchFile(t, places.Settings).Sandbox.Filesystem
		if !slices.Contains(files.AllowRead, own) {
			t.Errorf("%s: the person's build cache %s isn't on the read list %q", kind, own, files.AllowRead)
		}
		if !slices.Equal(files.AllowWrite, tc.writes) {
			t.Errorf("%s: writes = %q, want %q", kind, files.AllowWrite, tc.writes)
		}
	}
}

// A staged session's instance holds the folder before the session starts.
func TestWatchBuildCache_StagingMakesTheFolder(t *testing.T) {
	_, rec := prewarmedReview(t)
	doc := newDocDraftEnv(t)
	for kind, inst := range map[string]string{"review": rec.InstancePath, "document": doc.rec.InstancePath} {
		if fi, err := os.Lstat(filepath.Join(inst, buildCacheName)); err != nil || !fi.IsDir() {
			t.Errorf("%s: no folder %s in the staged instance (%v)", kind, buildCacheName, err)
		}
	}
}

// An empty folder already at the path stops the stage, which names it and leaves
// no instance, no record and no session.
func TestWatchBuildCache_StagingStopsAtATakenPath(t *testing.T) {
	root, home := setupWatchCharEnv(t)
	fakes := installWatchCharFakes(t)
	stubWatchTrust(t, home, false)
	destroyInstanceFunc = realDestroyInstance // installWatchCharFakes restores the original
	prev := provisionInstanceFunc
	provisionInstanceFunc = func(ctx context.Context, root, cwd, namePrefix, sep string, workers int) (provisionResult, error) {
		res, err := prev(ctx, root, cwd, namePrefix, sep, workers)
		if err == nil {
			err = os.Mkdir(filepath.Join(res.Path, buildCacheName), 0o755)
		}
		return res, err
	}
	t.Cleanup(func() { provisionInstanceFunc = prev })

	cmd, _, _ := newWatchCharCmd()
	err := stageReview(cmd, root, root, "", newPullHeadServer(t), watchCharPR, reviewPlan{sandbox: true})
	if err == nil {
		t.Fatal("the stage went on past a path that was taken")
	}
	inst := fakes.provisioned.path
	if want := filepath.Join(inst, buildCacheName); !strings.Contains(err.Error(), want) {
		t.Errorf("the error doesn't name %s: %v", want, err)
	}
	handles, listErr := watch.ListStagedHandles(root)
	if listErr != nil || len(handles) != 0 || len(fakes.launches) != 0 || !pathGone(inst) {
		t.Errorf("records %v (%v), %d launches, instance gone %v; want nothing left", handles, listErr, len(fakes.launches), pathGone(inst))
	}
}

// Discarding a review takes the cache folder along with everything a go test
// left in it.
func TestWatchBuildCache_DiscardLetsAFilledCacheGo(t *testing.T) {
	d, rec := prewarmedReview(t)
	d.destroyForReal()
	fillWithGoTest(t, filepath.Join(rec.InstancePath, buildCacheName))

	out, err := runDiscard(t, "github", true, "")
	if err != nil {
		t.Fatalf("discard kept the review: %v\n%s", err, out)
	}
	if !pathGone(rec.InstancePath) || len(d.stagedNumbers(t)) != 0 {
		t.Errorf("instance gone %v, staged %v; want both gone\n%s", pathGone(rec.InstancePath), d.stagedNumbers(t), out)
	}
}

// A document session's cache folder goes with a discard too, and its draft
// still keeps it.
func TestWatchBuildCache_DiscardOfADocumentSession(t *testing.T) {
	f := newDocDraftEnv(t)
	writeTestFile(t, filepath.Join(f.rec.InstancePath, cacheEntryRel), "x")
	writeTestFile(t, f.draft, docDraftText)
	out, err := runDiscard(t, "documents", true, "")
	if inst, rec, store := f.left(t); err == nil || !inst || !rec || !store {
		t.Fatalf("err %v, instance %v, record %v, store %v; want the session kept for its draft\n%s", err, inst, rec, store, out)
	}
	if strings.Contains(out, buildCacheName) || !strings.Contains(out, "PRD-alpha.md") {
		t.Errorf("the kept line should name the draft and not the cache:\n%s", out)
	}
	if err := os.Remove(f.draft); err != nil {
		t.Fatal(err)
	}
	out, err = runDiscard(t, "documents", true, "")
	if inst, rec, store := f.left(t); err != nil || inst || rec || store {
		t.Errorf("err %v, instance %v, record %v, store %v; want all gone\n%s", err, inst, rec, store, out)
	}
}

// Another file nobody saved keeps the review, and is the only one named.
func TestWatchBuildCache_AnotherFileStillKeeps(t *testing.T) {
	for _, other := range []string{"agent-notes.txt", buildCacheName + "2/a", "sub/" + buildCacheName + "/a"} {
		t.Run(other, func(t *testing.T) {
			d, rec := prewarmedReview(t)
			writeTestFile(t, filepath.Join(rec.InstancePath, cacheEntryRel), "x")
			writeTestFile(t, filepath.Join(rec.InstancePath, other), "a note\n")
			if out := assertDiscardKept(t, d, rec, other); strings.Contains(out, cacheEntryRel) {
				t.Errorf("the kept line names the cache too:\n%s", out)
			}
		})
	}
}

// Only a real folder at the exact path counts: a link or a file there keeps the
// review, and so does a repository with unpushed work inside the folder.
func TestWatchBuildCache_OnlyARealFolderIsLetGo(t *testing.T) {
	for name, put := range map[string]func(t *testing.T, path string){
		"a link to a folder": func(t *testing.T, path string) {
			target := t.TempDir()
			writeTestFile(t, filepath.Join(target, "a"), "x")
			if err := os.Symlink(target, path); err != nil {
				t.Fatal(err)
			}
		},
		"a file": func(t *testing.T, path string) { writeTestFile(t, path, "a note\n") },
		"a repository inside it": func(t *testing.T, path string) {
			if err := os.Mkdir(path, 0o755); err != nil {
				t.Fatal(err)
			}
			unpushedRepo(t, filepath.Join(path, "work"))
		},
	} {
		t.Run(name, func(t *testing.T) {
			d, rec := prewarmedReview(t)
			path := filepath.Join(rec.InstancePath, buildCacheName)
			mustRemoveAll(t, path)
			put(t, path)
			assertDiscardKept(t, d, rec, buildCacheName)
		})
	}
}

// A process still running in the cache folder keeps the instance, as one
// anywhere else in it does.
func TestWatchBuildCache_ARunningProcessInItKeeps(t *testing.T) {
	setHookWait(t, 300*time.Millisecond)
	d, rec := stagedReview(t)
	writeTestFile(t, filepath.Join(rec.InstancePath, cacheEntryRel), "x")
	pid := hookIn(t, filepath.Join(rec.InstancePath, buildCacheName), time.Minute)

	out, err := runDiscard(t, "github", true, "")
	if err == nil || !strings.Contains(out, "the removal rule kept its instance") || !strings.Contains(out, fmt.Sprintf("pid %d", pid)) {
		t.Errorf("discard: %v; want the instance kept for pid %d\n%s", err, pid, out)
	}
	if slices.Contains(*d.destroyed, rec.InstancePath) || !slices.Equal(d.stagedNumbers(t), []int{1}) {
		t.Errorf("destroyed %v, staged %v; want the review kept", *d.destroyed, d.stagedNumbers(t))
	}
}

// A pass that finds a review's session gone removes a review that holds only
// the cache folder, and keeps the instance for anything else.
func TestWatchBuildCache_APassOnAReviewWhoseSessionIsGone(t *testing.T) {
	for name, tc := range map[string]struct {
		put  func(t *testing.T, inst string) (named string)
		kept bool
	}{
		"only the cache": {put: func(*testing.T, string) string { return "" }},
		"another file": {kept: true, put: func(t *testing.T, inst string) string {
			writeTestFile(t, filepath.Join(inst, "agent-notes.txt"), "a note\n")
			return "agent-notes.txt"
		}},
		"a process in the cache": {kept: true, put: func(t *testing.T, inst string) string {
			return fmt.Sprintf("pid %d", hookIn(t, filepath.Join(inst, buildCacheName), time.Minute))
		}},
	} {
		t.Run(name, func(t *testing.T) {
			d, rec := stagedReview(t)
			d.destroyForReal()
			writeTestFile(t, filepath.Join(rec.InstancePath, cacheEntryRel), "x")
			named := tc.put(t, rec.InstancePath)
			mustRemoveAll(t, filepath.Join(d.jobsDir, rec.ShortID))

			var out string
			stderr := captureOSStderr(t, func() { out = d.pass(t) })
			if gone := pathGone(rec.InstancePath); gone == tc.kept {
				t.Errorf("instance gone = %v, want %v\n%s%s", gone, !tc.kept, out, stderr)
			}
			if !strings.Contains(out+stderr, named) || strings.Contains(out+stderr, cacheEntryRel) {
				t.Errorf("the output should name %q and not the cache:\n%s%s", named, out, stderr)
			}
		})
	}
}

// Opening a review whose session is gone removes one that holds only the cache
// folder, as a pass does.
func TestWatchBuildCache_OpenOfAReviewWhoseSessionIsGone(t *testing.T) {
	d, rec := stagedReview(t)
	d.destroyForReal()
	writeTestFile(t, filepath.Join(rec.InstancePath, cacheEntryRel), "x")
	mustRemoveAll(t, filepath.Join(d.jobsDir, rec.ShortID))

	var out bytes.Buffer
	err := openStagedReview(context.Background(), &out, d.root, rec.Handle, &fakeWatchOpenClient{})
	if err == nil || !strings.Contains(err.Error(), "is gone") {
		t.Fatalf("open: %v; want it to say the session is gone", err)
	}
	if !pathGone(rec.InstancePath) || len(d.stagedNumbers(t)) != 0 {
		t.Errorf("instance gone %v, staged %v; want both gone\n%s", pathGone(rec.InstancePath), d.stagedNumbers(t), out.String())
	}
}

// A review that holds only the cache folder stays whole while another program
// has its session open or niwa can't tell, and the next pass after that takes it.
func TestWatchBuildCache_AReviewOpenElsewhereStays(t *testing.T) {
	for state, word := range openStates {
		t.Run(state, func(t *testing.T) {
			p := newOpenReviews(t)
			writeTestFile(t, filepath.Join(p.held.InstancePath, cacheEntryRel), "x")
			holder := openedBy(t, state, p.jobsDir, p.held.SessionID)
			said := p.prune(t, p.held)
			p.assertWhole(t, p.held, said)
			assertKeptOpen(t, said, word)
			if !exists(filepath.Join(p.held.InstancePath, cacheEntryRel)) {
				t.Errorf("the cache of a session in use was emptied\n%s", said)
			}
			holder.End()
			p.assertCleared(t, p.held, p.prune(t, p.held))
		})
	}
}

// The same pass keeps a document session whole for its draft, and takes one
// that holds only the cache folder.
func TestWatchBuildCache_APassOnADocumentSessionThatIsGone(t *testing.T) {
	f := newDocDraftEnv(t)
	writeTestFile(t, filepath.Join(f.rec.InstancePath, cacheEntryRel), "x")
	writeTestFile(t, f.draft, docDraftText)
	f.dropSession(t)
	out := f.docs.mustRun(t)
	if inst, rec, store := f.left(t); !inst || !rec || !store {
		t.Fatalf("instance %v, record %v, store %v left; want all kept\n%s", inst, rec, store, out)
	}
	if strings.Contains(out, buildCacheName) || !strings.Contains(out, "PRD-alpha.md") {
		t.Errorf("the kept line should name the draft and not the cache:\n%s", out)
	}
	if err := os.Remove(f.draft); err != nil {
		t.Fatal(err)
	}
	out = f.docs.mustRun(t)
	if inst, rec, store := f.left(t); inst || rec || store {
		t.Errorf("with the draft gone, instance %v, record %v, store %v left; want all gone\n%s", inst, rec, store, out)
	}
}

// stagedWithoutACache makes f's review one an earlier niwa staged: no build
// cache in its launch settings and no folder in its instance.
func stagedWithoutACache(t *testing.T, f *watchContinueFixture) {
	t.Helper()
	rec := f.loadRecord(t)
	var doc map[string]any
	if err := json.Unmarshal(settingsText(t, rec.ReadPlaces.Settings), &doc); err != nil {
		t.Fatal(err)
	}
	delete(doc["env"].(map[string]any), "GOCACHE")
	if err := rec.ReadPlaces.WriteLaunchSettings(doc); err != nil {
		t.Fatal(err)
	}
	mustRemoveAll(t, filepath.Join(f.inst, buildCacheName))
	if err := watch.SaveStagedRecord(f.root, rec); err != nil {
		t.Fatal(err)
	}
}

// A review staged before the setting existed is still woken, opened and
// discarded, and keeps the settings it was launched with.
func TestWatchBuildCache_AReviewStagedBefore(t *testing.T) {
	t.Run("woken", func(t *testing.T) {
		f := newReviewWakeFixture(t, true, nil)
		stagedWithoutACache(t, f.watchContinueFixture)
		f.turnOn(t)
		f.pass(t)
		f.assertDelivered(t)
		if got, ok := readLaunchFile(t, f.loadRecord(t).ReadPlaces.Settings).Env["GOCACHE"]; ok {
			t.Errorf("the wake set GOCACHE to %q", got)
		}
	})
	t.Run("opened", func(t *testing.T) {
		f := newFollowupFixture(t, true, nil)
		stagedWithoutACache(t, f)
		if attached, err := openReviewForReal(t, f); err != nil || len(attached) != 1 {
			t.Errorf("attached %v, %v; want the review opened", attached, err)
		}
	})
	t.Run("discarded", func(t *testing.T) {
		d, rec := prewarmedReview(t)
		d.destroyForReal()
		mustRemoveAll(t, filepath.Join(rec.InstancePath, buildCacheName))
		if out, err := runDiscard(t, "github", true, ""); err != nil || !pathGone(rec.InstancePath) {
			t.Errorf("discard: %v, instance gone %v\n%s", err, pathGone(rec.InstancePath), out)
		}
	})
}
