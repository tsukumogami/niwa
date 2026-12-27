package cli

import (
	"context"
	"io"
	"testing"

	"github.com/tsukumogami/niwa/internal/github"
	"github.com/tsukumogami/niwa/internal/watch"
)

// TestPruneStagedRecords_RecordsStateAndOrderInputs: the prune writes what it
// found onto every kept record -- fresh, stale or halted -- and refreshes the
// open time and draft flag from the poll, so niwa watch staged can show both
// without a network call. A second prune with the same inputs writes nothing.
func TestPruneStagedRecords_RecordsStateAndOrderInputs(t *testing.T) {
	root := t.TempDir()
	recs := []watch.StagedRecord{
		// Fresh, staged as a draft at an old time; the poll says it's ready now.
		{Handle: "fresh0001", Owner: "acme", Repo: "api", Number: 1, InstancePath: "/inst/fresh", DispatchedSHA: "aaaa111",
			Source: watch.SourceGitHub, CreatedAt: "2026-12-01T00:00:00Z", Draft: true, State: watch.StateFresh},
		// No longer requested and live: stale, kept, order inputs untouched.
		{Handle: "notreq002", Owner: "acme", Repo: "api", Number: 2, InstancePath: "/inst/notreq", DispatchedSHA: "bbbb222",
			Source: watch.SourceGitHub, CreatedAt: "2026-12-02T00:00:00Z", State: watch.StateFresh},
		// Halted continuation: halted.
		{Handle: "halted003", Owner: "acme", Repo: "api", Number: 3, InstancePath: "/inst/halted", DispatchedSHA: "cccc333",
			ContinuationHalted: "dddd444"},
		// A record written before the order fields existed, still requested.
		{Handle: "legacy004", Owner: "acme", Repo: "api", Number: 4, InstancePath: "/inst/legacy", DispatchedSHA: "eeee555"},
	}
	for _, r := range recs {
		// With a list, no save is the note that an older niwa staged it.
		r.ReadPlaces = testReadPlaces(r.InstancePath)
		if err := watch.SaveStagedRecord(root, r); err != nil {
			t.Fatal(err)
		}
	}

	origLive := stagedInstanceLiveFunc
	stagedInstanceLiveFunc = func(_, _ string) bool { return true }
	t.Cleanup(func() { stagedInstanceLiveFunc = origLive })

	saves := 0
	origSave := saveStagedRecordFunc
	saveStagedRecordFunc = func(root string, rec watch.StagedRecord) error {
		saves++
		return origSave(root, rec)
	}
	t.Cleanup(func() { saveStagedRecordFunc = origSave })

	prs := []github.PRRef{
		{Owner: "acme", Repo: "api", Number: 1, CreatedAt: "2026-12-01T00:00:00Z", Draft: false},
		{Owner: "acme", Repo: "api", Number: 3, CreatedAt: "2026-12-03T00:00:00Z"},
		{Owner: "acme", Repo: "api", Number: 4, CreatedAt: "2026-12-04T00:00:00Z", Draft: true},
	}
	client := &fakeFreshnessClient{headByNum: map[int]github.PullHead{
		1: {SHA: "aaaa111"},
		4: {SHA: "eeee555"},
	}}

	pruneStagedRecords(context.Background(), io.Discard, root, client, requestedIdentities(prs), polledRequests(prs))

	load := func(h string) watch.StagedRecord {
		t.Helper()
		r, err := watch.LoadStagedRecord(root, h)
		if err != nil {
			t.Fatalf("load %s: %v", h, err)
		}
		return r
	}

	fresh := load("fresh0001")
	if fresh.State != watch.StateFresh || fresh.Draft || fresh.CreatedAt != "2026-12-01T00:00:00Z" {
		t.Errorf("fresh record = %+v; want state fresh, draft cleared from the poll", fresh)
	}
	stale := load("notreq002")
	if stale.State != watch.StateStale || stale.CreatedAt != "2026-12-02T00:00:00Z" {
		t.Errorf("not-requested record = %+v; want state stale, created_at kept", stale)
	}
	halted := load("halted003")
	if halted.State != watch.StateHalted || halted.CreatedAt != "2026-12-03T00:00:00Z" {
		t.Errorf("halted record = %+v; want state halted, created_at from the poll", halted)
	}
	legacy := load("legacy004")
	if legacy.Source != watch.SourceGitHub || legacy.State != watch.StateFresh ||
		legacy.CreatedAt != "2026-12-04T00:00:00Z" || !legacy.Draft {
		t.Errorf("legacy record = %+v; want source github, state fresh, poll's created_at and draft", legacy)
	}
	if saves != 4 {
		t.Errorf("first prune saved %d records, want 4 (each one changed)", saves)
	}

	// Nothing changed since: the second prune writes nothing.
	saves = 0
	pruneStagedRecords(context.Background(), io.Discard, root, client, requestedIdentities(prs), polledRequests(prs))
	if saves != 0 {
		t.Errorf("second prune with identical inputs saved %d records, want 0", saves)
	}
}

// A nil poll index still records the state, and leaves the order inputs as
// they were.
func TestPruneStagedRecords_NilPollRecordsStateOnly(t *testing.T) {
	root := t.TempDir()
	rec := watch.StagedRecord{Handle: "fresh0001", Owner: "acme", Repo: "api", Number: 1, InstancePath: "/inst/fresh",
		DispatchedSHA: "aaaa111", CreatedAt: "2026-12-01T00:00:00Z", Draft: true}
	if err := watch.SaveStagedRecord(root, rec); err != nil {
		t.Fatal(err)
	}
	origLive := stagedInstanceLiveFunc
	stagedInstanceLiveFunc = func(_, _ string) bool { return true }
	t.Cleanup(func() { stagedInstanceLiveFunc = origLive })

	client := &fakeFreshnessClient{headByNum: map[int]github.PullHead{1: {SHA: "aaaa111"}}}
	pruneStagedRecords(context.Background(), io.Discard, root, client, map[string]bool{"acme/api#1": true}, nil)

	got, err := watch.LoadStagedRecord(root, "fresh0001")
	if err != nil {
		t.Fatal(err)
	}
	if got.State != watch.StateFresh || got.Source != watch.SourceGitHub || got.CreatedAt != rec.CreatedAt || !got.Draft {
		t.Errorf("record = %+v; want state fresh, source github, order inputs unchanged", got)
	}
}
