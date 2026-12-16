package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/watch"
)

// The staging controls over the document source: the pause records what the
// source would have staged and stages nothing, and the daily staging limit
// counts a document's staging in the same ledger as a review's.

// A paused pass records each fresh document as new at its BRIEF's commit,
// drops a waiting document the source no longer returns, and keeps a
// source's entries as they were when that source failed this pass.
func TestRecordPausedPass_RecordsDocuments(t *testing.T) {
	root, home := setupWatchCharEnv(t)
	s, key := newTestDocumentSource(t, root, true)
	plans, err := s.Decide(context.Background())
	if err != nil || len(plans) != 1 || plans[0].Kind != watch.Fresh {
		t.Fatalf("plans = %+v, %v; want one fresh document", plans, err)
	}
	docKey := watch.WaitingKey(watch.SourceDocuments, key)
	oldDoc := watch.WaitingKey(watch.SourceDocuments, "acme/app:docs/briefs/BRIEF-gone.md")
	review := watch.WaitingKey(watch.SourceGitHub, "acme/api#1")
	at := "2026-12-14T08:00:00Z"
	if err := watch.SavePause(home, root, watch.Pause{Since: at, Waiting: map[string]watch.WaitingItem{
		oldDoc: {Kind: watch.WaitingNew, LastSeen: at},
		review: {Kind: watch.WaitingNew, Head: "r1", LastSeen: at},
	}}); err != nil {
		t.Fatal(err)
	}

	// The review poll failed: its entry stays; the documents source
	// answered: its gone entry is dropped and its fresh one recorded.
	var out bytes.Buffer
	paused, err := recordPausedPass(&out, root, &reviewSource{}, false, plans, true)
	if err != nil || !paused {
		t.Fatalf("paused = %v, %v", paused, err)
	}
	p, err := watch.LoadPause(home, root)
	if err != nil || p == nil {
		t.Fatalf("pause = %+v, %v", p, err)
	}
	if got := p.Waiting[docKey]; got.Kind != watch.WaitingNew || got.Head != docTestCommit {
		t.Errorf("document entry = %+v; want new at %s", got, docTestCommit)
	}
	if _, ok := p.Waiting[oldDoc]; ok {
		t.Errorf("a document the source no longer returns is still waiting")
	}
	if got := p.Waiting[review]; got.Head != "r1" {
		t.Errorf("the failed review source's entry = %+v; want it kept", got)
	}
	if !strings.Contains(out.String(), "staging paused since "+at+": 2 waiting") {
		t.Errorf("paused line missing:\n%s", out.String())
	}

	// Now the documents source failed: its entry stays though no plan
	// names it.
	if _, err := recordPausedPass(&out, root, &reviewSource{}, false, nil, false); err != nil {
		t.Fatal(err)
	}
	if p, _ = watch.LoadPause(home, root); p == nil || p.Waiting[docKey].Head != docTestCommit {
		t.Errorf("a failed documents source's entry was dropped: %+v", p)
	}
}

// A paused pass in a workspace with [watch] reviews = false reads the review
// source as one that answered with nothing, since the pass never polls it:
// a review an earlier paused pass recorded as waiting is dropped, so resume
// doesn't count a review no pass will stage, and the documents are recorded
// as before.
func TestRecordPausedPass_ReviewsOffDropsWaitingReviews(t *testing.T) {
	root, home := setupWatchCharEnv(t)
	s, key := newTestDocumentSource(t, root, true)
	plans, err := s.Decide(context.Background())
	if err != nil || len(plans) != 1 || plans[0].Kind != watch.Fresh {
		t.Fatalf("plans = %+v, %v; want one fresh document", plans, err)
	}
	docKey := watch.WaitingKey(watch.SourceDocuments, key)
	review := watch.WaitingKey(watch.SourceGitHub, "acme/api#1")
	at := "2026-12-14T08:00:00Z"
	if err := watch.SavePause(home, root, watch.Pause{Since: at, Waiting: map[string]watch.WaitingItem{
		review: {Kind: watch.WaitingNew, Head: "r1", LastSeen: at},
	}}); err != nil {
		t.Fatal(err)
	}

	// The pass with reviews off: no poll, no error, so the review source is
	// passed as answered with no pull requests.
	var out bytes.Buffer
	paused, err := recordPausedPass(&out, root, &reviewSource{}, true, plans, true)
	if err != nil || !paused {
		t.Fatalf("paused = %v, %v", paused, err)
	}
	p, err := watch.LoadPause(home, root)
	if err != nil || p == nil {
		t.Fatalf("pause = %+v, %v", p, err)
	}
	if got, ok := p.Waiting[review]; ok {
		t.Errorf("a review is still waiting with reviews off: %+v", got)
	}
	if got := p.Waiting[docKey]; got.Kind != watch.WaitingNew || got.Head != docTestCommit {
		t.Errorf("document entry = %+v; want new at %s", got, docTestCommit)
	}
	if !strings.Contains(out.String(), "staging paused since "+at+": 1 waiting") {
		t.Errorf("paused line missing:\n%s", out.String())
	}
}

// ledgerEntries reads the host's staging ledger.
func ledgerEntries(t *testing.T, home string) []watch.LedgerEntry {
	t.Helper()
	data, err := os.ReadFile(watch.LedgerPath(home))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Entries []watch.LedgerEntry `json:"entries"`
	}
	if err := json.Unmarshal(data, &f); err != nil {
		t.Fatal(err)
	}
	return f.Entries
}

// A document staged under a daily limit takes one ledger entry under the
// documents source and its key; one with no place left is held by the limit
// and left pending.
func TestRunDocumentPlans_CountsTowardTheDailyLimit(t *testing.T) {
	root, home := setupWatchCharEnv(t)
	fakes := installWatchCharFakes(t)
	stubWatchTrust(t, home, false)
	stubKotoVersion(t, "koto 0.49.0 (stub)")
	stubDispatchRand(t, constByteReader(0xab))
	setReviewCallerEnv(t)
	t.Setenv(config.KotoHomeEnv, filepath.Join(home, "dev-koto"))

	// Limit 0: no place, so the document is held and nothing launches.
	s, key := newTestDocumentSource(t, root, true)
	plans, err := s.Decide(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	limit, err := openStageLimit(context.Background(), home, 0, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	st := &passStaging{root: root, budget: 0, limit: limit, limitBinds: true}
	var out bytes.Buffer
	res := &watchPassResult{}
	dr := runDocumentPlans(context.Background(), &out, s, plans, st, res)
	st.settle(&out, res)
	limit.close()
	if dr.failed || res.staged != 0 || res.heldByLimit != 1 || len(fakes.launches) != 0 {
		t.Fatalf("limit 0: failed=%v staged=%d held=%d launches=%d\n%s", dr.failed, res.staged, res.heldByLimit, len(fakes.launches), out.String())
	}
	if !strings.Contains(out.String(), "staging limit: held 1 new request(s) (limit 0)") {
		t.Errorf("limit line missing:\n%s", out.String())
	}
	if got := s.state.Documents[key].State; got != watch.DocPending {
		t.Errorf("held document state = %s; want pending", got)
	}

	// Limit 1: the document stages and its ledger entry names its source.
	limit, err = openStageLimit(context.Background(), home, 1, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	defer limit.close()
	st = &passStaging{root: root, budget: limit.room(), limit: limit}
	out.Reset()
	res = &watchPassResult{}
	dr = runDocumentPlans(context.Background(), &out, s, plans, st, res)
	st.settle(&out, res)
	if dr.failed || res.staged != 1 || len(fakes.launches) != 1 {
		t.Fatalf("limit 1: failed=%v staged=%d launches=%d\n%s", dr.failed, res.staged, len(fakes.launches), out.String())
	}
	entries := ledgerEntries(t, home)
	if len(entries) != 1 || entries[0].Source != watch.SourceDocuments || entries[0].Identity != key {
		t.Errorf("ledger = %+v; want one documents entry for %s", entries, key)
	}
}
