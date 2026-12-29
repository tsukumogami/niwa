package cli

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/watch"
)

// What a person is told when a pass or a discard can't remove an instance, and
// that the commands the line names do remove it later. The mount is a made-up
// entry in the list niwa reads.

const settingsDeletedLine = "niwa watch: deleted the settings file for the session in "

// staysReview is a review whose session is gone, with a settings file and
// nothing in its instance that the removal rule keeps it for.
func staysReview(t *testing.T) (root string, rec watch.StagedRecord) {
	t.Helper()
	root, _, _ = watchFactsEnv(t)
	inst := makeReapInstance(t, root, "test-ws+watch_acme_widget_7-0a1b2c3d")
	if err := markReviewInstance(io.Discard, inst); err != nil {
		t.Fatal(err)
	}
	rec = watch.StagedRecord{
		Handle: "watch-acme-widget-7", Owner: watchCharPR.Owner, Repo: watchCharPR.Repo, Number: watchCharPR.Number,
		URL: watchCharPR.URL, InstancePath: inst, SessionID: rbSessionB,
		DraftPath: filepath.Join(inst, watch.DefaultDraftRelPath), DispatchedSHA: watchCharHeadSHA,
	}
	if err := watch.SaveStagedRecord(root, rec); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, launchSettingsOf(t, inst), `{}`)
	return root, rec
}

// prunePass runs a pass's look at the staged records and returns its output
// and what it wrote to stderr.
func prunePass(t *testing.T, root string) (out, stderr string) {
	t.Helper()
	var buf bytes.Buffer
	stderr = captureOSStderr(t, func() {
		pruneStagedRecords(context.Background(), &buf, root, &fakeFreshnessClient{}, map[string]bool{}, nil)
	})
	return buf.String(), stderr
}

// stuckAtAMount has a pass refused by a mount in rec's instance and checks
// what it tells and leaves.
func stuckAtAMount(t *testing.T, root string, rec watch.StagedRecord) {
	t.Helper()
	inst := rec.InstancePath
	at := filepath.Join(inst, "mnt")
	if err := os.MkdirAll(at, 0o755); err != nil {
		t.Fatal(err)
	}
	mountPoints(t, at)
	out, stderr := prunePass(t, root)
	for _, want := range []string{
		"niwa watch: the instance " + inst + " of staged review for acme/widget#7 (handle watch-acme-widget-7) couldn't be removed: ",
		"/mnt first: it is a mount point",
		". Once that is cleared, a later niwa reap tries again, or a person runs niwa destroy " + filepath.Base(inst) + " from a terminal, at the workspace root\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("the pass doesn't say %q:\n%s", want, out)
		}
	}
	if stderr != "" {
		t.Errorf("stderr is %q, want nothing", stderr)
	}
	assertInstanceListed(t, root, inst)
	if pathGone(launchSettingsOf(t, inst)) {
		t.Error("the settings file went before the instance")
	}
	if _, err := watch.LoadStagedRecord(root, rec.Handle); err == nil {
		t.Error("the staged record stayed")
	}
}

func TestReapRemovesAReviewAMountKept(t *testing.T) {
	remove := removalpass.RemoveInstanceFunc
	root, rec := staysReview(t)
	removalpass.RemoveInstanceFunc = remove // the reap's own removal, which staysReview's fakes stub and restore
	var said bytes.Buffer
	prevStderr := reapStderr
	reapStderr = &said
	t.Cleanup(func() { reapStderr = prevStderr })
	stuckAtAMount(t, root, rec)
	age := func() {
		t.Helper()
		old := time.Now().Add(-2 * removalpass.DispatchBackstopTTL)
		if err := os.Chtimes(rec.InstancePath, old, old); err != nil {
			t.Fatal(err)
		}
	}
	reap := func() string {
		t.Helper()
		said.Reset()
		_, errOut, err := runReapCommand(t, root)
		if err != nil {
			t.Fatalf("reap: %v\n%s", err, errOut)
		}
		return said.String() + errOut
	}

	age()
	if said := reap(); !strings.Contains(said, "/mnt first: it is a mount point") {
		t.Errorf("the reap doesn't name the mount:\n%s", said)
	}
	assertInstanceListed(t, root, rec.InstancePath)

	mountPoints(t)
	now := time.Now()
	if err := os.Chtimes(rec.InstancePath, now, now); err != nil {
		t.Fatal(err)
	}
	reap()
	assertInstanceListed(t, root, rec.InstancePath) // not old enough yet

	age()
	if last := reap(); !pathGone(rec.InstancePath) {
		t.Errorf("the reap left the instance:\n%s", last)
	}
	if !pathGone(launchSettingsOf(t, rec.InstancePath)) {
		t.Error("the reap left the settings file")
	}
}

func TestDestroyRemovesAReviewAMountKept(t *testing.T) {
	root, rec := staysReview(t)
	writePRClone(t, rec.InstancePath)
	recordPRCloneHead(t, root, rec.InstancePath)
	stuckAtAMount(t, root, rec)
	chdirTo(t, root)
	setDestroyFlags(t, false, false, "")
	name := filepath.Base(rec.InstancePath)
	if err, _ := runDestroyQuiet(t, []string{name}); err == nil || !strings.Contains(err.Error(), "it is a mount point") {
		t.Fatalf("destroy with the mount there: %v; want a refusal that names it", err)
	}
	assertInstanceListed(t, root, rec.InstancePath)
	mountPoints(t)
	if err, stderr := runDestroyQuiet(t, []string{name}); err != nil {
		t.Fatalf("destroy: %v\n%s", err, stderr)
	}
	if !pathGone(rec.InstancePath) {
		t.Error("the destroy left the instance")
	}
	if !pathGone(launchSettingsOf(t, rec.InstancePath)) {
		t.Error("the destroy left the settings file")
	}
}

// A pass that can't read whether a session is over leaves it, its record and
// its files, and says why. The next pass that can read it looks again.
func TestAPassLeavesASessionItCantRead(t *testing.T) {
	entry := func(id string) string { return filepath.Join(defaultJobsDir(), id[:8], "state.json") }
	faults := map[string]struct {
		make, clear func(t *testing.T, id string)
		says        string
	}{
		"its state doesn't parse": {
			func(t *testing.T, id string) { writeTestFile(t, entry(id), `{"cwd":`) },
			func(t *testing.T, id string) { mustRemoveAll(t, filepath.Dir(entry(id))) },
			"open-elsewhere-unknown: clear the job entry ",
		},
		"the jobs folder isn't there": {
			func(t *testing.T, _ string) { mustRemoveAll(t, defaultJobsDir()) },
			func(t *testing.T, _ string) { makeJobsDir(t) },
			"doesn't exist",
		},
	}
	for name, fault := range faults {
		t.Run("review, "+name, func(t *testing.T) {
			root, rec := staysReview(t)
			fault.make(t, rec.SessionID)
			out, _ := prunePass(t, root)
			for _, want := range []string{"niwa watch: kept staged review for acme/widget#7 (handle watch-acme-widget-7): ", fault.says} {
				if !strings.Contains(out, want) {
					t.Errorf("the pass doesn't say %q:\n%s", want, out)
				}
			}
			if _, err := watch.LoadStagedRecord(root, rec.Handle); err != nil {
				t.Errorf("the record went: %v", err)
			}
			assertInstanceListed(t, root, rec.InstancePath)
			if pathGone(launchSettingsOf(t, rec.InstancePath)) {
				t.Error("the settings file went")
			}

			fault.clear(t, rec.SessionID)
			out, _ = prunePass(t, root)
			if _, err := watch.LoadStagedRecord(root, rec.Handle); err == nil || !pathGone(rec.InstancePath) {
				t.Errorf("the next pass left the review:\n%s", out)
			}
		})
		t.Run("document, "+name, func(t *testing.T) {
			f := setupDecide(t)
			makeJobsDir(t)
			destroyed := stubDestroyAll(t)
			f.rec.SessionID = reapDeadSessionID
			if err := watch.SaveStagedRecord(f.root, f.rec); err != nil {
				t.Fatal(err)
			}
			mustRemoveAll(t, f.inst) // the fixture's is no real instance, which the removal rule would keep
			fault.make(t, f.rec.SessionID)
			out := f.prunePass(t, false)
			if !strings.Contains(out, "niwa watch: kept "+pruneDocLabel) || !strings.Contains(out, fault.says) {
				t.Errorf("the pass doesn't say why it kept the session:\n%s", out)
			}
			if !f.hasRecord(t) || pathGone(f.store.Dir()) || len(*destroyed) != 0 {
				t.Errorf("record there = %v, store gone = %v, destroyed %v; want all left", f.hasRecord(t), pathGone(f.store.Dir()), *destroyed)
			}

			fault.clear(t, f.rec.SessionID)
			if out := f.prunePass(t, false); f.hasRecord(t) {
				t.Errorf("the next pass left the session:\n%s", out)
			}
		})
	}
}

// A destroy that fails with the instance gone all the same tells of neither.
func TestAReviewWhoseInstanceIsGoneAnywayIsNotTold(t *testing.T) {
	root, _ := staysReview(t)
	destroyInstanceFunc = func(p string) error { // watchFactsEnv restores the original
		mustRemoveAll(t, p)
		return errDestroyStuck
	}
	out, stderr := prunePass(t, root)
	if strings.Contains(out, "couldn't be removed") || stderr != "" {
		t.Errorf("told of an instance that is gone:\n%s%s", out, stderr)
	}
}

// The settings file's line, for each way an instance can be found.
func TestDeletedLaunchSettingsAreTold(t *testing.T) {
	t.Run("niwa watch discard at a mount", func(t *testing.T) {
		_, rec, _ := judgeFirstReview(t)
		destroyInstanceFunc = realDestroyInstance // judgeFirstReview's fakes restore the original
		writeTestFile(t, launchSettingsOf(t, rec.InstancePath), `{}`)
		var err error
		said := captureOSStderr(t, func() {
			mountPoints(t, filepath.Join(rec.InstancePath, "mnt"))
			_, err = runDiscard(t, "github", true, "")
		})
		if err == nil {
			t.Error("the discard exited 0 with a mount in the instance")
		}
		assertPath(t, rec.InstancePath, true)
		if !pathGone(launchSettingsOf(t, rec.InstancePath)) {
			t.Error("the settings file stayed")
		}
		if !strings.Contains(said, settingsDeletedLine+rec.InstancePath) {
			t.Errorf("the file's line is missing:\n%s", said)
		}
	})
	t.Run("an instance the rule keeps", func(t *testing.T) {
		root, _, _ := watchFactsEnv(t)
		rec := stagedReviewInstance(t, root, "the review agent's draft\n")
		writeTestFile(t, launchSettingsOf(t, rec.InstancePath), `{}`)
		out, stderr := prunePass(t, root)
		if strings.Contains(stderr, settingsDeletedLine) || pathGone(launchSettingsOf(t, rec.InstancePath)) {
			t.Errorf("the file went, or is told as gone:\n%s", stderr)
		}
		if strings.Contains(out, "couldn't be removed") {
			t.Errorf("a kept instance is told as one that couldn't be removed:\n%s", out)
		}
	})
	t.Run("a recorded decision", func(t *testing.T) {
		for _, verb := range []string{"accept", "discard"} {
			f := setupDecide(t)
			writeTestFile(t, launchSettingsOf(t, f.inst), `{}`)
			said := captureOSStderr(t, func() {
				if _, _, err := runDecide(t, false, decideTestHandle, verb); err != nil {
					t.Error(err)
				}
			})
			if want := settingsDeletedLine + f.inst + "; the instance is still there, but niwa won't start a session in it again\n"; !strings.Contains(said, want) {
				t.Errorf("%s: %q lacks %q", verb, said, want)
			}
		}
	})
	t.Run("no instance", func(t *testing.T) {
		setupWatchCharEnv(t)
		inst := filepath.Join(canonicalTempDir(t), "ws+gone")
		writeTestFile(t, launchSettingsOf(t, inst), `{}`)
		if said := captureOSStderr(t, func() { removeLaunchSettings(inst) }); said != "" {
			t.Errorf("told of an instance that is gone: %s", said)
		}
		if !pathGone(launchSettingsOf(t, inst)) {
			t.Error("the file stayed")
		}
	})
	t.Run("no file, or one that stays", func(t *testing.T) {
		setupWatchCharEnv(t)
		inst := canonicalTempDir(t)
		if said := captureOSStderr(t, func() { removeLaunchSettings(inst) }); said != "" {
			t.Errorf("told of a file that wasn't there: %s", said)
		}
		writeTestFile(t, filepath.Join(launchSettingsOf(t, inst), "in the way"), "")
		said := captureOSStderr(t, func() { removeLaunchSettings(inst) })
		if !strings.Contains(said, "warning") || strings.Contains(said, settingsDeletedLine) {
			t.Errorf("a file that stays wants the warning alone: %s", said)
		}
	})
	t.Run("control characters", func(t *testing.T) {
		setupWatchCharEnv(t)
		inst := filepath.Join(canonicalTempDir(t), "ws+a\x1b[31mb")
		if err := os.MkdirAll(inst, 0o755); err != nil {
			t.Fatal(err)
		}
		writeTestFile(t, launchSettingsOf(t, inst), `{}`)
		said := captureOSStderr(t, func() { removeLaunchSettings(inst) })
		if !strings.Contains(said, settingsDeletedLine) || strings.Contains(said, "\x1b") {
			t.Errorf("the line is %q; want it without the escape", said)
		}
	})
}
