package watch

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/workspace"
)

const (
	coordHeadRef   = "docs/alpha"
	coordHeadOID   = "abcdefabcdefabcdefabcdefabcdefabcdefabcd"
	coordOtherOID  = "0123456789012345678901234567890123456789"
	coordWorkerID  = "3c803591-4c01-486f-a927-f96ec399d6a7"
	coordWorker2ID = "4d914602-5d12-4597-a038-0a7ed4aa7eb8"
	coordParentID  = "7f1d2c3b-9a8e-4d6c-b5a4-0e1f2a3b4c5d"
	coordSession   = "coordinator-session-1"
)

// coordWorkspace is a workspace root with launch records, their instances
// and clones, and the authority copies the lookup reads.
type coordWorkspace struct {
	t    *testing.T
	root string
}

func newCoordWorkspace(t *testing.T) *coordWorkspace {
	t.Helper()
	return &coordWorkspace{t: t, root: t.TempDir()}
}

// session records a dispatched session: its launch record, its instance
// (state included) and the instance's clone with an empty .git, and its
// authority copy naming parentSession as its dispatcher. It returns the
// clone's .git directory.
func (w *coordWorkspace) session(dispatchID, instance, parentSession string) string {
	t := w.t
	t.Helper()
	if err := workspace.WriteLaunchRecord(w.root, workspace.LaunchRecord{
		DispatchID: dispatchID, SessionID: "worker-" + dispatchID[:8], Agent: "claude", InstanceName: instance,
	}); err != nil {
		t.Fatal(err)
	}
	inst := filepath.Join(w.root, instance)
	if err := workspace.SaveState(inst, &workspace.InstanceState{SchemaVersion: workspace.SchemaVersion}); err != nil {
		t.Fatal(err)
	}
	git := filepath.Join(inst, "app", ".git")
	if err := os.MkdirAll(filepath.Join(git, "refs", "heads"), 0o700); err != nil {
		t.Fatal(err)
	}
	rec := authority.Record{
		Schema: authority.SchemaV1, Present: true, DispatchID: dispatchID,
		ParentSessionID: parentSession, ParentDispatchSource: authority.ParentSourceNone,
		Level: authority.Strict, LevelSource: authority.LayerFlag,
		LevelCeiling: authority.Supervised, LevelCeilingSource: authority.LayerWorkspace,
		GrantCeiling: []authority.Authority{}, GrantCeilingSource: authority.LayerMachine,
		Grant: []authority.GrantEntry{}, UnknownGrant: []authority.RawGrantEntry{},
		DispatchSource: authority.LayerDispatcher, Roles: []string{},
		MCPServers: []string{}, MCPServersSource: authority.LayerDispatcher,
	}
	if parentSession != "" {
		rec.ParentDispatchID = coordParentID
		rec.ParentDispatchSource = authority.ParentSourceCwd
	}
	if err := workspace.WriteAuthorityCopy(w.root, rec); err != nil {
		t.Fatal(err)
	}
	return git
}

func writeCoordFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func looseRef(t *testing.T, git, ref, oid string) {
	t.Helper()
	writeCoordFile(t, filepath.Join(git, "refs", "heads", ref), oid+"\n")
}

func (w *coordWorkspace) lookup(ref, oid string) (*EligibleCoordinator, string) {
	return FindEligibleCoordinator(CoordinatorLookup{
		Root: w.root, HeadRef: ref, HeadOID: oid,
		CloneDir: func(inst string) (string, error) {
			dir := filepath.Join(inst, "app")
			if _, err := os.Stat(dir); err != nil {
				return "", err
			}
			return dir, nil
		},
	})
}

func TestFindEligibleCoordinatorLooseRef(t *testing.T) {
	w := newCoordWorkspace(t)
	git := w.session(coordWorkerID, "ws-1", coordSession)
	looseRef(t, git, coordHeadRef, coordHeadOID)
	// The dispatcher's own launch record gives its session name.
	if err := workspace.WriteLaunchRecord(w.root, workspace.LaunchRecord{
		DispatchID: coordParentID, SessionID: coordSession, Agent: "claude", InstanceName: "ws-0", SessionName: "coord-0a1b2c3d",
	}); err != nil {
		t.Fatal(err)
	}
	c, why := w.lookup(coordHeadRef, coordHeadOID)
	if c == nil {
		t.Fatalf("no coordinator: %s", why)
	}
	want := EligibleCoordinator{SessionID: coordSession, SessionName: "coord-0a1b2c3d", DispatchID: coordWorkerID}
	if *c != want {
		t.Errorf("coordinator = %+v, want %+v", *c, want)
	}
	if c, _ := w.lookup(coordHeadRef, coordOtherOID); c != nil {
		t.Errorf("a branch at another commit matched: %+v", c)
	}
}

func TestFindEligibleCoordinatorPackedRef(t *testing.T) {
	w := newCoordWorkspace(t)
	git := w.session(coordWorkerID, "ws-1", coordSession)
	writeCoordFile(t, filepath.Join(git, "packed-refs"), "# pack-refs with: peeled fully-peeled sorted\n"+
		coordOtherOID+" refs/heads/main\n"+
		coordHeadOID+" refs/heads/"+coordHeadRef+"\n^"+coordOtherOID+"\n")
	c, why := w.lookup(coordHeadRef, coordHeadOID)
	if c == nil || c.SessionID != coordSession || c.SessionName != "" {
		t.Fatalf("coordinator = %+v (%s), want the packed ref's dispatcher", c, why)
	}
	// A loose ref wins over the packed one, as in git.
	looseRef(t, git, coordHeadRef, coordOtherOID)
	if c, _ := w.lookup(coordHeadRef, coordHeadOID); c != nil {
		t.Errorf("a packed ref matched under a loose ref at another commit: %+v", c)
	}
}

func TestFindEligibleCoordinatorFollowsNoLinks(t *testing.T) {
	t.Run("ref file", func(t *testing.T) {
		w := newCoordWorkspace(t)
		git := w.session(coordWorkerID, "ws-1", coordSession)
		target := filepath.Join(t.TempDir(), "ref")
		writeCoordFile(t, target, coordHeadOID+"\n")
		if err := os.MkdirAll(filepath.Join(git, "refs", "heads", "docs"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(git, "refs", "heads", coordHeadRef)); err != nil {
			t.Fatal(err)
		}
		if c, _ := w.lookup(coordHeadRef, coordHeadOID); c != nil {
			t.Errorf("a symlinked ref file matched: %+v", c)
		}
	})
	t.Run("ref directory", func(t *testing.T) {
		w := newCoordWorkspace(t)
		git := w.session(coordWorkerID, "ws-1", coordSession)
		elsewhere := t.TempDir()
		writeCoordFile(t, filepath.Join(elsewhere, "alpha"), coordHeadOID+"\n")
		if err := os.Symlink(elsewhere, filepath.Join(git, "refs", "heads", "docs")); err != nil {
			t.Fatal(err)
		}
		if c, _ := w.lookup(coordHeadRef, coordHeadOID); c != nil {
			t.Errorf("a ref under a symlinked directory matched: %+v", c)
		}
	})
	t.Run("git directory", func(t *testing.T) {
		w := newCoordWorkspace(t)
		git := w.session(coordWorkerID, "ws-1", coordSession)
		real := filepath.Join(t.TempDir(), "git")
		if err := os.Rename(git, real); err != nil {
			t.Fatal(err)
		}
		looseRef(t, real, coordHeadRef, coordHeadOID)
		if err := os.Symlink(real, git); err != nil {
			t.Fatal(err)
		}
		if c, _ := w.lookup(coordHeadRef, coordHeadOID); c != nil {
			t.Errorf("a symlinked .git matched: %+v", c)
		}
	})
}

func TestValidHeadRefRefusals(t *testing.T) {
	for _, ref := range []string{
		"", "../x", "docs/../x", "a..b", "/docs/x", "-x", "docs/x/", "x.lock",
		"docs//x", "./x", "docs/./x", "docs/\x01x", "docs\nx", "docs\x7fx", `docs\x`,
		strings.Repeat("a", maxHeadRefBytes+1),
	} {
		if err := ValidHeadRef(ref); err == nil {
			t.Errorf("ValidHeadRef(%q) accepted it", ref)
		}
	}
	for _, ref := range []string{"main", "docs/alpha", "feat/x-1.2_y"} {
		if err := ValidHeadRef(ref); err != nil {
			t.Errorf("ValidHeadRef(%q) = %v", ref, err)
		}
	}
	// A refused ref is never looked up, even when a file at its path would
	// match.
	w := newCoordWorkspace(t)
	git := w.session(coordWorkerID, "ws-1", coordSession)
	writeCoordFile(t, filepath.Join(git, "refs", "x"), coordHeadOID+"\n")
	if c, why := w.lookup("../x", coordHeadOID); c != nil || !strings.Contains(why, "..") {
		t.Errorf("lookup of ../x = %+v (%s)", c, why)
	}
	if c, _ := w.lookup(coordHeadRef, "not-an-oid"); c != nil {
		t.Errorf("a malformed oid matched: %+v", c)
	}
}

// A staged instance holding the matching branch is skipped, whether the
// staged record or the instance's own marker says it is staged.
func TestFindEligibleCoordinatorSkipsStagedInstances(t *testing.T) {
	t.Run("staged record", func(t *testing.T) {
		w := newCoordWorkspace(t)
		looseRef(t, w.session(coordWorkerID, "ws-1", coordSession), coordHeadRef, coordHeadOID)
		if err := SaveStagedRecord(w.root, StagedRecord{Handle: "doc_alpha-0a1b2c3d", Kind: RecordKindDocument, InstancePath: filepath.Join(w.root, "ws-1")}); err != nil {
			t.Fatal(err)
		}
		if c, why := w.lookup(coordHeadRef, coordHeadOID); c != nil || !strings.Contains(why, "no dispatched session") {
			t.Errorf("a staged instance named a coordinator: %+v (%s)", c, why)
		}
	})
	t.Run("review marker", func(t *testing.T) {
		w := newCoordWorkspace(t)
		looseRef(t, w.session(coordWorkerID, "ws-1", coordSession), coordHeadRef, coordHeadOID)
		inst := filepath.Join(w.root, "ws-1")
		if err := workspace.SaveState(inst, &workspace.InstanceState{SchemaVersion: workspace.SchemaVersion, ReviewInstance: true}); err != nil {
			t.Fatal(err)
		}
		if c, _ := w.lookup(coordHeadRef, coordHeadOID); c != nil {
			t.Errorf("a marked review instance named a coordinator: %+v", c)
		}
	})
}

func TestFindEligibleCoordinatorNamesNoneUnlessExactlyOne(t *testing.T) {
	t.Run("no match", func(t *testing.T) {
		w := newCoordWorkspace(t)
		looseRef(t, w.session(coordWorkerID, "ws-1", coordSession), "other", coordHeadOID)
		if c, why := w.lookup(coordHeadRef, coordHeadOID); c != nil || !strings.Contains(why, "no dispatched session") {
			t.Errorf("lookup = %+v (%s)", c, why)
		}
	})
	t.Run("several matches", func(t *testing.T) {
		w := newCoordWorkspace(t)
		looseRef(t, w.session(coordWorkerID, "ws-1", coordSession), coordHeadRef, coordHeadOID)
		looseRef(t, w.session(coordWorker2ID, "ws-2", coordSession), coordHeadRef, coordHeadOID)
		if c, why := w.lookup(coordHeadRef, coordHeadOID); c != nil || !strings.Contains(why, "2 dispatched sessions") {
			t.Errorf("lookup = %+v (%s)", c, why)
		}
	})
	t.Run("removed instance", func(t *testing.T) {
		w := newCoordWorkspace(t)
		looseRef(t, w.session(coordWorkerID, "ws-1", coordSession), coordHeadRef, coordHeadOID)
		if err := os.RemoveAll(filepath.Join(w.root, "ws-1")); err != nil {
			t.Fatal(err)
		}
		if c, why := w.lookup(coordHeadRef, coordHeadOID); c != nil || !strings.Contains(why, "no dispatched session") {
			t.Errorf("lookup = %+v (%s)", c, why)
		}
	})
	t.Run("no dispatcher", func(t *testing.T) {
		w := newCoordWorkspace(t)
		looseRef(t, w.session(coordWorkerID, "ws-1", ""), coordHeadRef, coordHeadOID)
		if c, why := w.lookup(coordHeadRef, coordHeadOID); c != nil || !strings.Contains(why, "names no dispatcher") {
			t.Errorf("lookup = %+v (%s)", c, why)
		}
	})
	t.Run("no authority copy", func(t *testing.T) {
		w := newCoordWorkspace(t)
		looseRef(t, w.session(coordWorkerID, "ws-1", coordSession), coordHeadRef, coordHeadOID)
		if err := workspace.RemoveAuthorityCopy(w.root, coordWorkerID); err != nil {
			t.Fatal(err)
		}
		if c, _ := w.lookup(coordHeadRef, coordHeadOID); c != nil {
			t.Errorf("lookup with no authority copy = %+v", c)
		}
	})
	t.Run("no clone", func(t *testing.T) {
		w := newCoordWorkspace(t)
		w.session(coordWorkerID, "ws-1", coordSession)
		c, _ := FindEligibleCoordinator(CoordinatorLookup{
			Root: w.root, HeadRef: coordHeadRef, HeadOID: coordHeadOID,
			CloneDir: func(string) (string, error) { return "", errors.New("no clone") },
		})
		if c != nil {
			t.Errorf("lookup with no clone = %+v", c)
		}
	})
}
