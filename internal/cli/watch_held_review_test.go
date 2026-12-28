package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/github"
	"github.com/tsukumogami/niwa/internal/launchreg"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/testutil/claudestub"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// holdInstance makes a program hold the instance under sessionID, with the
// dispatch id of the instance's own authority record when it has one, which is
// what ties a hold to an instance.
func holdInstance(t *testing.T, root, instance, sessionID string) {
	t.Helper()
	holdSession(t, root, instance, sessionID)
	rec, found, err := workspace.ReadAuthorityRecord(instance)
	if err != nil {
		t.Fatal(err)
	}
	if !found {
		return
	}
	h, err := launchreg.ReadHolder(root, sessionID)
	if err != nil {
		t.Fatal(err)
	}
	h.DispatchID = rec.DispatchID
	data, err := json.Marshal(h)
	if err != nil {
		t.Fatal(err)
	}
	holderRecord(t, root, sessionID, string(data))
}

// seedMappingAndTrust gives rec's session a mapping and its instance a review's
// trust, and has a destroy withdraw that trust as the real one does.
func seedMappingAndTrust(t *testing.T, root string, rec watch.StagedRecord) {
	t.Helper()
	if err := workspace.WriteSessionMapping(root, reviewMapping(rec)); err != nil {
		t.Fatal(err)
	}
	if !seedReviewInstanceTrust(io.Discard, rec.InstancePath, true) {
		t.Fatal("no trust was seeded for the instance")
	}
	stub := destroyInstanceFunc
	destroyInstanceFunc = func(path string) error {
		return errors.Join(stub(path), realDestroyInstance(path))
	}
	t.Cleanup(func() { destroyInstanceFunc = stub })
}

// assertOpenKeeps runs watch open on a staged record whose job entry is gone
// while a program holds it: open says what it kept and what holds it, and
// changes neither the session's mapping, the instance's trust nor any file under
// dirs.
func assertOpenKeeps(t *testing.T, root string, rec watch.StagedRecord, kind, holds string, dirs ...string) {
	t.Helper()
	handle, config := rec.Handle, claudeUserConfig(t)
	mapping, err := workspace.ReadSessionMapping(root, rec.SessionID)
	if err != nil {
		t.Fatalf("the fixture's session has no mapping: %v", err)
	}
	if !trustHolds(t, config, resolvedKey(t, rec.InstancePath)) {
		t.Fatal("the fixture's instance isn't trusted")
	}
	trust, err := os.ReadFile(config)
	if err != nil {
		t.Fatal(err)
	}
	var before []map[string]string
	for _, dir := range dirs {
		before = append(before, retryFolderTree(t, dir))
	}
	var out bytes.Buffer
	err = openStagedReview(t.Context(), &out, root, handle, &fakeWatchOpenClient{})
	if err == nil {
		t.Fatal("open went ahead")
	}
	for _, want := range []string{"Claude Code no longer lists the ", "; nothing to open. The " + kind + " (handle " + handle + ") was kept: ", holds} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("open says %q, which lacks %q", err, want)
		}
	}
	for _, not := range []string{"is gone; nothing", "next niwa watch pass removes"} {
		if strings.Contains(err.Error(), not) {
			t.Errorf("open says %q of what is held: %v", not, err)
		}
	}
	if got, merr := workspace.ReadSessionMapping(root, rec.SessionID); merr != nil || !reflect.DeepEqual(got, mapping) {
		t.Errorf("the session's mapping reads %+v, %v; want it unchanged, %+v", got, merr, mapping)
	}
	if got, terr := os.ReadFile(config); terr != nil || !bytes.Equal(got, trust) {
		t.Errorf("the trust entry's file reads %s, %v; want it unchanged, %s", got, terr, trust)
	}
	for i, dir := range dirs {
		sameHashes(t, before[i], retryFolderTree(t, dir))
	}
}

// Watch open of a held review whose session is gone removes nothing, whatever
// the review and whichever hold, and discards it once the hold is over.
func TestProgramHold_KeepsAReviewFromWatchOpen(t *testing.T) {
	const program = "a program that hosts Claude Code"
	for _, c := range []struct {
		name  string
		older bool
	}{{"a review", false}, {"a review with an older list", true}} {
		t.Run(c.name, func(t *testing.T) {
			d := newDiscardEnv(t, threeStagedPRs())
			rec := d.recordFor(t, 2)
			if c.older {
				rec.ReadPlaces = &watch.ReadPlaces{}
				if err := watch.SaveStagedRecord(d.root, rec); err != nil {
					t.Fatal(err)
				}
				if !hasOlderList(rec) {
					t.Fatal("the fixture's review has no older list")
				}
			}
			if err := os.RemoveAll(filepath.Join(d.jobsDir, rec.ShortID)); err != nil {
				t.Fatal(err)
			}
			seedMappingAndTrust(t, d.root, rec)
			key := resolvedKey(t, rec.InstancePath)
			for _, h := range []struct {
				id, says string
				write    func()
			}{
				{rec.SessionID, program + " holds session " + rec.SessionID, func() { holdSession(t, d.root, rec.InstancePath, rec.SessionID) }},
				{retaskTestOtherSID, program + " holds session " + retaskTestOtherSID, func() { holdInstance(t, d.root, rec.InstancePath, retaskTestOtherSID) }},
				{rec.SessionID, "can't", func() { holderRecord(t, d.root, rec.SessionID, "{") }},
			} {
				h.write()
				assertOpenKeeps(t, d.root, rec, "review", h.says, d.root)
				dropHold(t, d.root, h.id)
			}
			if len(*d.destroyed) != 0 {
				t.Errorf("destroyed %v", *d.destroyed)
			}

			var out bytes.Buffer
			err := openStagedReview(t.Context(), &out, d.root, rec.Handle, &fakeWatchOpenClient{})
			if err == nil || strings.Contains(err.Error(), "was kept") {
				t.Errorf("with no hold open says %v", err)
			}
			if _, lerr := watch.LoadStagedRecord(d.root, rec.Handle); (lerr == nil) != c.older {
				t.Errorf("with no hold the record reads %v; only one with an older list is left to the pass", lerr)
			}
			if _, merr := workspace.ReadSessionMapping(d.root, rec.SessionID); (merr == nil) != c.older {
				t.Errorf("with no hold the mapping reads %v; it goes with the record", merr)
			}
			if trusted := trustHolds(t, claudeUserConfig(t), key); trusted != c.older {
				t.Errorf("with no hold the instance is trusted: %v; its trust goes with it", trusted)
			}
		})
	}
}

// A held document whose session is gone keeps its record, its instance and its
// koto store from watch open.
func TestProgramHold_KeepsADocumentFromWatchOpen(t *testing.T) {
	f := setupDecide(t)
	f.rec.SessionID, f.rec.ShortID = resumeTestSessionID, resumeTestSessionID[:8]
	if err := watch.SaveStagedRecord(f.root, f.rec); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(defaultJobsDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	destroyed := stubDestroyAll(t)
	prev := stagedInstanceLiveFunc
	stagedInstanceLiveFunc = func(string, string) bool { return false }
	t.Cleanup(func() { stagedInstanceLiveFunc = prev })
	seedMappingAndTrust(t, f.root, f.rec)
	holdInstance(t, f.root, f.inst, retaskTestOtherSID)
	assertOpenKeeps(t, f.root, f.rec, "document", retaskTestOtherSID, f.root, f.inst, f.store.Dir())
	if len(*destroyed) != 0 {
		t.Errorf("destroyed %v", *destroyed)
	}
	dropHold(t, f.root, retaskTestOtherSID)
	// Without the files the removal rule would keep the instance for.
	if err := os.RemoveAll(filepath.Join(f.inst, "public")); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := openStagedReview(t.Context(), &out, f.root, decideTestHandle, &fakeWatchOpenClient{}); err == nil || strings.Contains(err.Error(), "was kept") {
		t.Errorf("with no hold open says %v", err)
	}
	if _, err := watch.LoadStagedRecord(f.root, decideTestHandle); err == nil {
		t.Errorf("with no hold the document is kept: %s", out.String())
	}
}

// recordMembers is the staged record of handle as its file has it.
func recordMembers(t *testing.T, root, handle string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, ".niwa", "watch", handle+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	return doc
}

// assertOnlyHeadChanged checks that after is before with its newest commit now
// head, and nothing else changed.
func assertOnlyHeadChanged(t *testing.T, before, after map[string]any, head string) {
	t.Helper()
	if after["head_commit"] != head {
		t.Errorf("the record's newest commit is %v, want %s", after["head_commit"], head)
	}
	delete(before, "head_commit")
	delete(after, "head_commit")
	if !reflect.DeepEqual(before, after) {
		t.Errorf("more of the record changed:\n before %v\n after  %v", before, after)
	}
}

// The pass writes the newest commit of a held, live review's pull request and
// nothing else, and nothing at all where it wouldn't write one without a hold.
func TestProgramHold_ThePassKeepsAHeldReviewsNewestCommit(t *testing.T) {
	const moved = "ffff999"
	for _, c := range []struct {
		name         string
		head         func(rec watch.StagedRecord) (sha string, err error)
		notRequested bool
		pollFailed   bool
		halted       bool
		dead         bool
		writes       bool
	}{
		{name: "head moved", writes: true},
		{name: "same head", head: func(rec watch.StagedRecord) (string, error) { return watch.RecordHeadCommit(rec), nil }},
		{name: "head not read", head: func(watch.StagedRecord) (string, error) { return "", errors.New("no answer") }},
		{name: "head empty", head: func(watch.StagedRecord) (string, error) { return "", nil }},
		{name: "poll failed", pollFailed: true},
		{name: "not requested", notRequested: true},
		{name: "halted", halted: true},
		{name: "session gone", dead: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			d := newDiscardEnv(t, threeStagedPRs())
			rec := d.recordFor(t, 2)
			if c.halted {
				rec.ContinuationHalted = retaskCopyLeft
				if err := watch.SaveStagedRecord(d.root, rec); err != nil {
					t.Fatal(err)
				}
			}
			if c.dead {
				if err := os.RemoveAll(filepath.Join(d.jobsDir, rec.ShortID)); err != nil {
					t.Fatal(err)
				}
			}
			holdSession(t, d.root, rec.InstancePath, rec.SessionID)

			sha, herr := moved, error(nil)
			if c.head != nil {
				sha, herr = c.head(rec)
			}
			client := &fakeFreshnessClient{headByNum: map[int]github.PullHead{2: {SHA: sha}}, headErrNum: map[int]error{2: herr}}
			id := watch.HandledIdentity(rec.Owner, rec.Repo, rec.Number)
			requested := map[string]bool{id: !c.notRequested}
			if c.pollFailed {
				requested = nil
			}
			tree, before := retryFolderTree(t, d.root), recordMembers(t, d.root, rec.Handle)
			prune := func() string {
				var out bytes.Buffer
				pruneStagedRecord(t.Context(), &out, d.root, rec.Handle, d.recordFor(t, 2), client, requested,
					map[string]github.PRRef{id: {Owner: rec.Owner, Repo: rec.Repo, Number: 2, Draft: !rec.Draft}}, d.jobsDir,
					removalpass.NewOnReapStep(d.root, &out), removalpass.NewRemovalGate(d.root, removeStepWatchDiscard, &out), nil)
				return out.String()
			}
			if out := prune(); strings.Count(out, "\n") != 1 || !strings.HasPrefix(out, "niwa watch: kept ") {
				t.Errorf("the pass said %q, want one line", out)
			}
			if !c.writes {
				sameHashes(t, tree, retryFolderTree(t, d.root))
				return
			}
			assertOnlyHeadChanged(t, before, recordMembers(t, d.root, rec.Handle), moved)

			// A write that fails is a warning, and a later pass writes it.
			client.headByNum[2] = github.PullHead{SHA: "eeee888"}
			prev := saveStagedRecordFunc
			t.Cleanup(func() { saveStagedRecordFunc = prev })
			saveStagedRecordFunc = func(string, watch.StagedRecord) error { return errors.New("disk full") }
			if out := prune(); !strings.Contains(out, "warning: could not update staged record "+rec.Handle+": disk full") {
				t.Errorf("of a failed write the pass said %q", out)
			}
			saveStagedRecordFunc = prev
			prune()
			if got := watch.RecordHeadCommit(d.recordFor(t, 2)); got != "eeee888" {
				t.Errorf("the next pass left the newest commit at %s", got)
			}
		})
	}
}

// A whole pass over a held review whose pull request moved on doesn't continue
// it, stages no second one, records no launch options digest and says one line.
// Once the hold is over the pass continues it.
func TestProgramHold_ThePassDoesNotContinueAHeldReview(t *testing.T) {
	p := newWatchPassFixture(t, func(_ *watchContinueFixture, s *watchContinueSetup) { s.OmitLaunchDigest = true })
	before := recordMembers(t, p.root, watchContinueHandle)
	id := watch.HandledIdentity("acme", "widget", 7)
	holdSession(t, p.root, p.inst, watchCharSessionID)

	live, continuable, err := liveStagedSessions(t.Context(), p.root, p.plan.sandbox)
	if _, ok := continuable[id]; err != nil || !live[id] || ok {
		t.Errorf("live %v, continuable %v, %v; want the review live and not continuable", live, ok, err)
	}
	for range 2 {
		out, err := p.pass(t)
		if err != nil {
			t.Fatalf("pass: %v\n%s", err, out)
		}
		if n := strings.Count(out, "acme/widget#7"); n != 1 || !strings.Contains(out, "niwa watch: kept ") {
			t.Errorf("the pass names the review %d times, want once:\n%s", n, out)
		}
	}
	if stops, wakes := p.counts(t); stops+wakes+p.provisions != 0 {
		t.Errorf("%d stops, %d wakes, %d new instances; want none", stops, wakes, p.provisions)
	}
	if got := p.handledHead(t); got != watchCharOldSHA {
		t.Errorf("handled head = %q, want the old one", got)
	}
	assertOnlyHeadChanged(t, before, recordMembers(t, p.root, watchContinueHandle), watchCharHeadSHA)

	dropHold(t, p.root, watchCharSessionID)
	if out, err := p.pass(t); err != nil {
		t.Fatalf("with no hold: %v\n%s", err, out)
	}
	if stops, wakes := p.counts(t); stops != 1 || wakes != 1 {
		t.Errorf("with no hold %d stops and %d wakes, want one of each", stops, wakes)
	}
}

// addSecondReview stages another review of the fixture's pull request that could
// be continued as well, and returns its record.
func addSecondReview(t *testing.T, f *watchContinueFixture) watch.StagedRecord {
	t.Helper()
	const handle, short = "watch_acme_widget_7-cdcdcdcd", "cdcdcdcd"
	rec := f.loadRecord(t)
	rec.Handle, rec.ShortID, rec.SessionID = handle, short, short+"-1111-4111-8111-111111111111"
	rec.InstancePath = filepath.Join(f.root, "test-ws+"+handle)
	if err := writeMinimalInstanceState(rec.InstancePath); err != nil {
		t.Fatal(err)
	}
	rec.ReadPlaces = testPlaces(rec.InstancePath, true)
	if err := watch.ApplyReviewSettings(rec.InstancePath, true, rec.ReadPlaces); err != nil {
		t.Fatal(err)
	}
	var err error
	if rec.SettingsDigest, err = watch.ReviewSettingsDigest(rec.InstancePath); err != nil {
		t.Fatal(err)
	}
	respawn := testReviewLaunch(rec.InstancePath, handle, "p", "", true, rec.ReadPlaces, watchLaunchEnv(f.root, rec.ReapKey)).Passthrough
	if rec.LaunchOptionsDigest, err = watch.LaunchOptionsDigest(respawn); err != nil {
		t.Fatal(err)
	}
	if err := f.stub.AddSession(claudestub.Session{Short: short, SessionID: rec.SessionID, Cwd: rec.InstancePath, Alive: true, Status: "idle", Respawn: respawn}); err != nil {
		t.Fatal(err)
	}
	if err := watch.SaveStagedRecord(f.root, rec); err != nil {
		t.Fatal(err)
	}
	return rec
}

// A held review that could be continued but for the hold keeps another review of
// its pull request from being continued, whichever of the two is read first. One
// that is halted as well doesn't.
func TestProgramHold_AHeldReviewKeepsAnotherOfItsPullRequestFromContinuing(t *testing.T) {
	f := newWatchContinueFixture(t, true, nil)
	pair := []watch.StagedRecord{f.loadRecord(t), addSecondReview(t, f)}
	id := watch.HandledIdentity("acme", "widget", 7)
	continued := func(t *testing.T) string {
		t.Helper()
		live, continuable, err := liveStagedSessions(t.Context(), f.root, true)
		if err != nil || !live[id] {
			t.Fatalf("live %v, %v", live, err)
		}
		return continuable[id].Handle
	}
	for i, held := range pair {
		other := pair[1-i]
		t.Run(held.Handle, func(t *testing.T) {
			holdSession(t, f.root, held.InstancePath, held.SessionID)
			if got := continued(t); got != "" {
				t.Errorf("review %s is continuable beside a held one", got)
			}
			halted := held
			halted.ContinuationHalted = "a wake wasn't confirmed"
			if err := watch.SaveStagedRecord(f.root, halted); err != nil {
				t.Fatal(err)
			}
			if got := continued(t); got != other.Handle {
				t.Errorf("beside a held review that is halted, %q is continuable, want %s", got, other.Handle)
			}
			dropHold(t, f.root, held.SessionID)
			// With the hold over and the other review's record gone, the held
			// one is continuable by itself.
			if err := watch.SaveStagedRecord(f.root, held); err != nil {
				t.Fatal(err)
			}
			if err := watch.DeleteStagedRecord(f.root, other.Handle); err != nil {
				t.Fatal(err)
			}
			if got := continued(t); got != held.Handle {
				t.Errorf("by itself with no hold, %q is continuable, want %s", got, held.Handle)
			}
			if err := watch.SaveStagedRecord(f.root, other); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// The digest is asked for under the instance's lock, where a hold may be newer
// than the pass's own look.
func TestProgramHold_NoLaunchOptionsDigestForAHeldReview(t *testing.T) {
	f := newFollowupFixture(t, false, func(_ *watchContinueFixture, s *watchContinueSetup) { s.OmitLaunchDigest = true })
	holdSession(t, f.root, f.inst, watchCharSessionID)
	before := f.recordBytes(t)
	if got := backfillLaunchOptionsDigest(f.root, defaultJobsDir(), f.loadRecord(t), false); got.LaunchOptionsDigest != "" || !bytes.Equal(f.recordBytes(t), before) {
		t.Error("a held review got a digest")
	}
	dropHold(t, f.root, watchCharSessionID)
	if got := backfillLaunchOptionsDigest(f.root, defaultJobsDir(), f.loadRecord(t), false); got.LaunchOptionsDigest == "" {
		t.Error("with no hold the review got no digest")
	}
}

// A review held after the pass chose to continue it is deferred by the core,
// with watch's own text, and changed in nothing.
func TestProgramHold_AContinuationIsDeferred(t *testing.T) {
	f := newWatchContinueFixture(t, false, nil)
	before := f.recordBytes(t)
	holdSession(t, f.root, f.inst, watchCharSessionID)
	out, _, err := f.run(t)
	line := f.assertGateRefused(t, out, err, clidoc.ReasonHeldByProgram, before)
	if text := watchCoreDeferReasons[clidoc.ReasonHeldByProgram]; text == "" || !strings.HasSuffix(line, text) {
		t.Errorf("the line %q doesn't have watch's text %q", line, text)
	}
	f.assertNothingDone(t, before)
	if got := f.loadRecord(t).ContinuationHalted; got != "" {
		t.Errorf("the continuation is halted: %s", got)
	}
	if watchHaltStates[clidoc.ReasonHeldByProgram] || slices.Contains(retaskStateWords, clidoc.ReasonHeldByProgram) {
		t.Error("held-by-program is listed as a word of a started session, or of retask alone")
	}
}

// A follow-up of a held review through niwa retask is refused, --interrupt or
// not, and leaves the review as it was.
func TestProgramHold_AFollowupIsRefused(t *testing.T) {
	f := newFollowupFixture(t, false, nil)
	before := f.recordBytes(t)
	holdSession(t, f.root, f.inst, watchCharSessionID)
	out, _, err := f.followup(t, true, false)
	f.assertFollowupRefused(t, err, clidoc.ReasonHeldByProgram, before)
	if doc := decodeRefusal(t, []byte(out)); doc.Reason != clidoc.ReasonHeldByProgram {
		t.Errorf("the document %+v", doc)
	}
	if _, _, err := f.followup(t, false, true); err == nil {
		t.Error("--interrupt sent the follow-up")
	}
	f.assertNothingDone(t, before)
}
