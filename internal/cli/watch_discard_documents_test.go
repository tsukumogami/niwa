package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/watch"
)

// niwa watch discard --source documents, run per record on decide's fixture:
// a launched document record, its instance and its koto store. The fixture's
// instance isn't one of a real workspace's, so these call the per-record
// step the command runs once its path checks pass.

const discardDocShort = "d0c5e551"

// documentDiscarder returns a discarder for the documents source over the
// fixture, with Claude Code faked over an empty jobs directory (the session
// is already gone from its listing) and every instance removal stubbed.
func documentDiscarder(t *testing.T, f *watchDecideFixture) (*discarder, *bytes.Buffer, *[]string, *discardClaude) {
	t.Helper()
	destroyed := stubDestroyAll(t)
	c := &discardClaude{jobsDir: t.TempDir()}
	c.install(t)
	f.rec.SessionID, f.rec.ShortID = reapDeadSessionID, discardDocShort
	if err := watch.SaveStagedRecord(f.root, f.rec); err != nil {
		t.Fatal(err)
	}
	src, ok := watch.LookupSource(watch.SourceDocuments)
	if !ok {
		t.Fatal("the documents source isn't registered")
	}
	var out bytes.Buffer
	d := &discarder{
		ctx:    context.Background(),
		out:    &out,
		root:   f.root,
		src:    src,
		gate:   removalpass.NewRemovalGate(f.root, removeStepWatchDiscard, &out),
		onReap: removalpass.NewOnReapStep(f.root, &out),
	}
	return d, &out, destroyed, c
}

// discard is discardWhy's reason alone.
func (d *discarder) discard(row discardRow) string { return d.discardWhy(row).Reason }

func (f *watchDecideFixture) discardRow() discardRow {
	return discardRow{handle: decideTestHandle, rec: f.rec}
}

// An undecided document session goes with its record, its instance and its
// whole koto store, and the document stays staged in documents.json, so the
// next pass doesn't stage it again.
func TestWatchDiscardDocument_RemovesAnUndecidedSession(t *testing.T) {
	f := setupDecide(t)
	d, out, destroyed, _ := documentDiscarder(t, f)
	st := watch.NewDocState()
	key := watch.DocKey("acme/app", f.rec.Path)
	st.Documents[key] = &watch.DocEntry{Repo: "acme/app", Path: f.rec.Path, Status: "Accepted", Blob: "b1", State: watch.DocStaged, Commit: f.rec.Commit, Handle: decideTestHandle}
	if err := watch.SaveDocState(f.root, st); err != nil {
		t.Fatal(err)
	}
	// As in the prune tests, the instance is already gone, which is the
	// case the removal rule passes.
	if err := os.RemoveAll(f.inst); err != nil {
		t.Fatal(err)
	}

	if reason := d.discard(f.discardRow()); reason != "" {
		t.Fatalf("kept: %s\n%s", reason, out)
	}
	if f.hasRecord(t) {
		t.Errorf("the record is still there:\n%s", out)
	}
	// Nothing is left at the instance's path to destroy.
	if len(*destroyed) != 0 {
		t.Errorf("a destroy ran on an instance that is gone: %v", *destroyed)
	}
	if !pathGone(f.store.Dir()) {
		t.Errorf("the koto store is still there")
	}
	got, err := watch.LoadDocState(f.root)
	if err != nil || got == nil || got.Documents[key] == nil || got.Documents[key].State != watch.DocStaged {
		t.Errorf("the document isn't staged in documents.json any more: %+v, %v", got, err)
	}
}

// A decided record is left for the pass, which cleans it up by its outcome:
// discard removes nothing and stops no session.
func TestWatchDiscardDocument_KeepsADecidedRecord(t *testing.T) {
	f := setupDecide(t)
	d, out, destroyed, c := documentDiscarder(t, f)
	f.rec.Decided = &watch.DocumentDecision{Handle: decideTestHandle, Outcome: watch.DecisionAccepted}

	reason := d.discard(f.discardRow())
	if !strings.Contains(reason, "it was decided") {
		t.Fatalf("reason = %q, want the decided refusal\n%s", reason, out)
	}
	if !f.hasRecord(t) || pathGone(f.inst) || pathGone(f.store.Live) || len(*destroyed) != 0 || len(c.rms) != 0 || len(c.stops) != 0 {
		t.Errorf("a decided record was touched: destroyed %v, stops %v, rms %v", *destroyed, c.stops, c.rms)
	}
}

// A decision the session recorded before it stopped is kept for niwa watch
// decide to finish: the record, the instance and the store stay.
func TestWatchDiscardDocument_KeepsARecordedDecision(t *testing.T) {
	f := setupDecide(t)
	d, out, destroyed, _ := documentDiscarder(t, f)
	writeDecideFile(t, filepath.Join(f.store.Decided(), "stub-decision"), "0000000004 rejected")
	// The fixture's files would keep the instance before the decision is
	// read; with the instance gone the rule has nothing to keep.
	if err := os.RemoveAll(f.inst); err != nil {
		t.Fatal(err)
	}

	reason := d.discard(f.discardRow())
	if !strings.Contains(reason, "recorded decision 0000000004") || !strings.Contains(reason, "niwa watch decide "+decideTestHandle) {
		t.Fatalf("reason = %q, want the recorded-decision refusal\n%s", reason, out)
	}
	if !f.hasRecord(t) || pathGone(f.store.Decided()) || len(*destroyed) != 0 {
		t.Errorf("a recorded decision's session was cleaned up: destroyed %v", *destroyed)
	}
}

// A decision koto lists but can't read keeps the record and the store too, and
// the reason says which decision it is and why.
func TestWatchDiscardDocument_KeepsADecisionKotoCantRead(t *testing.T) {
	f := setupDecide(t)
	d, out, destroyed, _ := documentDiscarder(t, f)
	writeDecideFile(t, filepath.Join(f.store.Decided(), "stub-decision"), "0000000004 accepted")
	f.koto.outOn["decisions list"] = unreadableDecisionList
	// As above: with the instance gone the rule has nothing to keep.
	if err := os.RemoveAll(f.inst); err != nil {
		t.Fatal(err)
	}

	reason := d.discard(f.discardRow())
	want := "whether " + f.store.Decided() + " holds a decision can't be read (koto can't read decision 0000000004: can't be opened as a regular file: Permission denied (os error 13))"
	if !strings.Contains(reason, want) {
		t.Fatalf("reason = %q, want it to say %q\n%s", reason, want, out)
	}
	if !f.hasRecord(t) || pathGone(f.store.Decided()) || pathGone(f.store.Live) || len(*destroyed) != 0 {
		t.Errorf("the session was cleaned up: destroyed %v", *destroyed)
	}
}

// A document session the removal rule keeps is left whole: its session isn't
// stopped, and its instance, record and koto store stay.
func TestWatchDiscardDocument_ASessionTheRuleKeepsIsLeftWhole(t *testing.T) {
	f := setupDecide(t)
	d, out, destroyed, c := documentDiscarder(t, f)

	reason := d.discard(f.discardRow())
	if !strings.Contains(reason, "outside check: ") {
		t.Fatalf("reason = %q, want the rule's keep\n%s", reason, out)
	}
	if !f.hasRecord(t) || pathGone(f.inst) || pathGone(f.store.Dir()) || len(*destroyed) != 0 || len(c.rms) != 0 || len(c.stops) != 0 {
		t.Errorf("a kept session was touched: destroyed %v, stops %v, rms %v", *destroyed, c.stops, c.rms)
	}
}

// A record under the documents source must be a document session's, and
// must name the koto store niwa names for its handle.
func TestWatchDiscardDocument_RefusesARecordThatIsntADocumentSessions(t *testing.T) {
	f := setupDecide(t)
	d, _, destroyed, _ := documentDiscarder(t, f)

	row := f.discardRow()
	row.rec.Kind = ""
	if reason := d.discard(row); !strings.Contains(reason, "isn't a document session's") {
		t.Errorf("non-document record: reason = %q", reason)
	}
	row = f.discardRow()
	row.rec.KotoRoot = filepath.Join(f.home, "elsewhere")
	if reason := d.discard(row); !strings.Contains(reason, "not the one niwa names for the handle") {
		t.Errorf("foreign store: reason = %q", reason)
	}
	if !f.hasRecord(t) || pathGone(f.store.Dir()) || len(*destroyed) != 0 {
		t.Errorf("a refused record was touched: destroyed %v", *destroyed)
	}
}
