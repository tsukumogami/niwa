package cli

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/lineage"
	"github.com/tsukumogami/niwa/internal/linksource"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// lineageDirector is the session that dispatched manager A in these tests,
// which A's mapping names as its parent session.
const lineageDirector = "e3e3e3e3-e3e3-4e3e-8e3e-e3e3e3e3e3e3"

// lineageWorkerKey is the caller key niwa dispatch minted for the worker.
var lineageWorkerKey = strings.Repeat("ef", 32)

// seedParentFromRecords writes the records niwa dispatch leaves when manager
// A, dispatched before caller keys, dispatches s with --parent-from naming
// its own instance. A's mapping is dispatch-written with no caller key hash
// and names its own parent session. s's mapping holds a caller key hash.
// s's lineage entry records the parent session as stripped and the parent
// dispatch as entryParent, handed ("" records none). s's launch record is
// placed on A's Claude Code session record and keeps recordParent as
// record_parent_dispatch ("" keeps none).
func seedParentFromRecords(t *testing.T, root string, s tgtSession, entryParent, recordParent string) {
	t.Helper()
	seedLineageManager(t, root, lineageManagerA, lineageManagerADispatch, "")
	m, err := workspace.ReadSessionMapping(root, lineageManagerA)
	if err != nil {
		t.Fatal(err)
	}
	m.ParentSessionID = lineageDirector
	if err := workspace.WriteSessionMapping(root, m); err != nil {
		t.Fatal(err)
	}
	w, err := workspace.ReadSessionMapping(root, s.sessionID)
	if err != nil {
		t.Fatal(err)
	}
	w.Origin = workspace.MappingOriginDispatch
	w.CallerKeySHA256 = callerplace.KeyHash(lineageWorkerKey)
	if err := workspace.WriteSessionMapping(root, w); err != nil {
		t.Fatal(err)
	}
	parent := lineage.Link{Source: linksource.None}
	if entryParent != "" {
		parent = lineage.Link{ID: entryParent, Source: linksource.Handed}
	}
	if err := workspace.CreateLineageEntry(root, lineage.Entry{
		DispatchID:     s.dispatchID,
		Instance:       s.instanceName,
		Agent:          "claude",
		Origin:         lineage.OriginDispatch,
		WrittenAt:      "2026-12-18T12:00:00Z",
		SessionID:      s.sessionID,
		ParentSession:  lineage.Link{Source: linksource.Stripped},
		ParentDispatch: parent,
		Principal:      lineage.Principal{Source: lineage.SourceNone, Trust: lineage.TrustNone},
	}); err != nil {
		t.Fatal(err)
	}
	if err := workspace.WriteLaunchRecord(root, workspace.LaunchRecord{
		DispatchID:           s.dispatchID,
		SessionID:            s.sessionID,
		Agent:                string(agent.AgentClaude),
		InstanceName:         s.instanceName,
		Attribution:          &attribution.Attribution{Kind: attribution.Agent, Session: lineageManagerA, Evidence: callerplace.EvidenceSessionRecordPrefix + "4211"},
		RecordParentDispatch: recordParent,
		WrittenAt:            time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC),
	}); err != nil {
		t.Fatal(err)
	}
}

// parentFromStopFixture is a stop fixture whose running worker tgtAlpha has
// seedParentFromRecords' records, with the caller placed for real.
func parentFromStopFixture(t *testing.T, entryParent, recordParent string) *stopFixture {
	t.Helper()
	f := newStopFixture(t)
	tgtSeed(t, f.root, tgtAlpha)
	f.job(t, tgtAlpha.sessionID, stopJob(tgtAlpha.sessionID, stopJobBusy))
	f.before = []removalpass.ClaudeSessionRow{stopLiveRow(tgtAlpha)}
	f.after = []removalpass.ClaudeSessionRow{stopDoneRow(tgtAlpha)}
	seedParentFromRecords(t, f.root, tgtAlpha, entryParent, recordParent)
	stopPlace = func(root string) attribution.Attribution { return callerplace.PlaceWithSessionRecord(root) }
	return f
}

// A manager with no caller key stops a worker it dispatched with
// --parent-from: the worker's lineage entry hands the manager's own dispatch
// as its parent, and its launch record links the same dispatch, so the
// claim only repeats the record's link.
func TestStopAKeylessManagerStopsAWorkerItDispatchedWithParentFrom(t *testing.T) {
	f := parentFromStopFixture(t, lineageManagerADispatch, lineageManagerADispatch)
	asKeylessClaude(t, lineageManagerA)
	if out, err := f.run(t, "--json", tgtAlpha.sessionID); err != nil {
		t.Fatalf("manager A couldn't stop the worker it dispatched with --parent-from: %v\n%s", err, out)
	}
	if len(f.stops) != 1 {
		t.Fatalf("claude stop ran %v; want one stop", f.stops)
	}
}

// Each caller and record shape the link doesn't cover is still refused that
// worker, with nothing stopped: an entry that hands another dispatch than
// the record links, a record that links none, a caller niwa finds only by
// its claude process id, and a keyed session that isn't the manager.
func TestStopRefusesWhatTheParentFromLinkDoesNotCover(t *testing.T) {
	for _, tc := range []struct {
		name         string
		entryParent  string
		recordParent string
		caller       func(t *testing.T, f *stopFixture)
		want         string
	}{
		{
			name:         "entry hands another dispatch",
			entryParent:  lineageManagerBDispatch,
			recordParent: lineageManagerADispatch,
			caller:       func(t *testing.T, f *stopFixture) { asKeylessClaude(t, lineageManagerA) },
			want:         clidoc.ReasonSessionContext,
		},
		{
			name:         "record links no dispatch",
			entryParent:  lineageManagerADispatch,
			recordParent: "",
			caller:       func(t *testing.T, f *stopFixture) { asKeylessClaude(t, lineageManagerA) },
			want:         clidoc.ReasonSessionContext,
		},
		{
			name:         "caller found only by process id",
			entryParent:  lineageManagerADispatch,
			recordParent: lineageManagerADispatch,
			caller:       func(t *testing.T, f *stopFixture) { asKeylessClaude(t, "") },
			want:         clidoc.ReasonUnboundSession,
		},
		{
			name:         "keyed session that isn't the manager",
			entryParent:  lineageManagerADispatch,
			recordParent: lineageManagerADispatch,
			caller: func(t *testing.T, f *stopFixture) {
				seedLineageManager(t, f.root, lineageManagerB, lineageManagerBDispatch, callerplace.KeyHash(lineageManagerBKey))
				withoutAgentVariables(t)
				t.Setenv(config.CallerKeyEnv, lineageManagerBKey)
			},
			want: clidoc.ReasonSessionContext,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := parentFromStopFixture(t, tc.entryParent, tc.recordParent)
			tc.caller(t, f)
			out, err := f.run(t, "--json", tgtAlpha.sessionID)
			assertStopRefused(t, f, out, err, tgtAlpha.sessionID, tc.want)
		})
	}
}

// niwa cleanup shares stop's check: the manager cleans up the finished
// worker it dispatched with --parent-from, and a keyed session that isn't
// the manager is refused it with nothing removed.
func TestCleanupAKeylessManagerCleansUpAWorkerItDispatchedWithParentFrom(t *testing.T) {
	setup := func(t *testing.T) *cleanupFixture {
		f := newCleanupFixture(t)
		f.seed(t, tgtAlpha)
		seedParentFromRecords(t, f.root, tgtAlpha, lineageManagerADispatch, lineageManagerADispatch)
		cleanupPlace = func(root string) attribution.Attribution { return callerplace.PlaceWithSessionRecord(root) }
		return f
	}
	t.Run("the manager", func(t *testing.T) {
		f := setup(t)
		asKeylessClaude(t, lineageManagerA)
		out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
		if err != nil {
			t.Fatalf("manager A couldn't clean up the worker it dispatched with --parent-from: %v\n%s", err, out)
		}
		if _, err := os.Lstat(filepath.Join(f.root, tgtAlpha.instanceName)); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("the worker's instance is still there: %v", err)
		}
	})
	t.Run("a keyed session that isn't the manager", func(t *testing.T) {
		f := setup(t)
		seedLineageManager(t, f.root, lineageManagerB, lineageManagerBDispatch, callerplace.KeyHash(lineageManagerBKey))
		withoutAgentVariables(t)
		t.Setenv(config.CallerKeyEnv, lineageManagerBKey)
		out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
		assertCleanupLineageRefused(t, f, out, err, tgtAlpha.sessionID, clidoc.ReasonSessionContext)
	})
}
