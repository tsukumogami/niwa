package cli

import (
	"maps"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// A wake owed to another session, for work in a folder that is gone too, doesn't
// stop the discard of a review whose instance is gone. It stays owed: its state
// file, its marker and its mapping are as they were.
func TestOpenElsewhere_DiscardLeavesAnotherSessionsWake(t *testing.T) {
	const other = "cafe1234-0000-4000-8000-000000000003"
	s := withoutProcessRecords(t)
	home := enginebase.HomeDir()
	if err := hostdir.EnsureObserverTree(home); err != nil {
		t.Fatal(err)
	}
	// Without Claude Code's transcripts niwa couldn't tell whose the wake is.
	if err := os.MkdirAll(filepath.Join(filepath.Dir(s.jobsDir), "projects"), 0o700); err != nil {
		t.Fatal(err)
	}
	m, err := workspace.ReadSessionMapping(s.root, s.rec.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	m.SessionID, m.InstanceName = other, "ws+other"
	m.InstancePath = filepath.Join(s.root, m.InstanceName)
	if err := workspace.WriteSessionMapping(s.root, m); err != nil {
		t.Fatal(err)
	}
	stopped := time.Now().Add(-time.Hour)
	if err := observe.WriteMarker(hostdir.ObserverWatchedDir(home), observe.Marker{
		SessionID: other, DispatchID: "0a1b2c3d4e5f60718293a4b5c6d7e8f9", WorkspaceRoot: s.root, Instance: m.InstancePath, DispatchedAt: stopped,
	}); err != nil {
		t.Fatal(err)
	}
	if err := observe.WriteUnstickState(home, other, observe.UnstickState{
		Updated: stopped, PendingWake: &observe.PendingWake{StoppedAt: stopped, TurnID: "call-1"},
	}); err != nil {
		t.Fatal(err)
	}
	mapping := filepath.Join(workspace.SessionsDir(s.root), other+".json")
	kept := func() map[string]string {
		files := tree(t, hostdir.ObserverWatchedDir(home), observe.UnstickDir(home))
		data, err := os.ReadFile(mapping)
		if err != nil {
			t.Fatal(err)
		}
		files[mapping] = string(data)
		return files
	}
	before := kept()
	if len(before) != 3 {
		t.Fatalf("want a marker, a state file and a mapping, got %v", before)
	}

	s.assertDiscarded(t, s.rec)
	if after := kept(); !maps.Equal(before, after) {
		t.Errorf("the other session's records changed\nbefore: %v\nafter: %v", before, after)
	}
	st, err := observe.ReadUnstickState(home, other)
	if err != nil || st.PendingWake == nil {
		t.Errorf("the other session's wake isn't owed any more: %+v, %v", st, err)
	}
}
