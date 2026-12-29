package cli

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/lineage"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// thirdDispatch made the instance third, which only a launch record names. The
// tests write that record by hand, since niwa itself doesn't normally leave a
// registered session one: RegisterSession writes no launch record.
const thirdDispatch = "00000000-0000-4000-8000-000000000004"

func (p twoPlaces) third() string { return filepath.Join(p.root, "third") }

// recordThird writes thirdDispatch's launch record, for session sid.
func (p twoPlaces) recordThird(t *testing.T, sid string) (path string) {
	t.Helper()
	if err := workspace.WriteLaunchRecord(p.root, workspace.LaunchRecord{
		DispatchID: thirdDispatch, SessionID: sid, Agent: "claude", InstanceName: "third",
	}); err != nil {
		t.Fatal(err)
	}
	return p.thirdRecord()
}

func (p twoPlaces) thirdRecord() string {
	return filepath.Join(workspace.LaunchDir(p.root), thirdDispatch+".json")
}

// breakThird leaves thirdDispatch a launch record nobody can parse.
func (p twoPlaces) breakThird(t *testing.T) {
	t.Helper()
	spoil(t, p.recordThird(t, ownerSID))
}

// enterThird writes thirdDispatch's lineage entry, for session sid.
func (p twoPlaces) enterThird(t *testing.T, sid string) {
	t.Helper()
	if err := workspace.CreateLineageEntry(p.root, lineage.Entry{
		DispatchID: thirdDispatch, Instance: "third", Agent: "claude", Origin: lineage.OriginDispatch,
		WrittenAt: "2026-03-04T05:06:07Z", SessionID: sid,
		ParentSession:  lineage.Link{Source: lineage.SourceNone},
		ParentDispatch: lineage.Link{Source: lineage.SourceNone},
		Principal:      lineage.Principal{Source: lineage.SourceNone, Trust: lineage.TrustObserved},
	}); err != nil {
		t.Fatal(err)
	}
}

func (p twoPlaces) mappingPath() string {
	return filepath.Join(p.root, workspace.StateDir, "sessions", ownerSID+".json")
}

func (p twoPlaces) statePath() string {
	return filepath.Join(observe.UnstickDir(p.home), ownerSID+".json")
}

// spoil replaces what path holds with something no reader takes.
func spoil(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func makeDir(t *testing.T, dir string) {
	t.Helper()
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
}

// With neither the first nor the second instance there, what niwa's records
// still say decides: a session one of them may put in an instance that's there
// is watched on, and the log names the file that couldn't be read.
func TestTheWatcherKeepsAWakeItCantPlace(t *testing.T) {
	const other = "77777777-7777-4777-8777-777777777777"
	nothing := func(twoPlaces) string { return "" }
	for name, c := range map[string]struct {
		set  func(t *testing.T, p twoPlaces)
		keep bool
		// names is the file the log has to name, or "" for an empty log.
		names func(p twoPlaces) string
	}{
		"a launch record names a third, there": {func(t *testing.T, p twoPlaces) {
			p.recordThird(t, ownerSID)
			makeDir(t, p.third())
		}, true, nothing},
		"a launch record names a third, gone": {func(t *testing.T, p twoPlaces) { p.recordThird(t, ownerSID) }, false, nothing},
		"a launch record names a third another dispatch has": {func(t *testing.T, p twoPlaces) {
			p.recordThird(t, ownerSID)
			remakeByAnother(t, p.third())
		}, false, nothing},
		"another session's third is there": {func(t *testing.T, p twoPlaces) {
			p.recordThird(t, other)
			makeDir(t, p.third())
		}, false, nothing},

		"the mapping can't be read": {func(t *testing.T, p twoPlaces) { spoil(t, p.mappingPath()) }, true, twoPlaces.mappingPath},
		"the mapping names no instance": {func(t *testing.T, p twoPlaces) {
			if err := os.WriteFile(p.mappingPath(), []byte(`{"session_id":"`+ownerSID+`"}`), 0o600); err != nil {
				t.Fatal(err)
			}
		}, true, twoPlaces.mappingPath},
		"the mapping can't be read, a third is there": {func(t *testing.T, p twoPlaces) {
			spoil(t, p.mappingPath())
			p.recordThird(t, ownerSID)
			makeDir(t, p.third())
		}, true, nothing},
		"the workspace's .niwa isn't there": {func(t *testing.T, p twoPlaces) {
			t.Cleanup(config.SetConfigReadWaitForTest(time.Millisecond, func(string) {}))
			removeDir(t, filepath.Join(p.root, workspace.StateDir))
		}, true, func(p twoPlaces) string { return filepath.Join(p.root, workspace.StateDir) }},
		"the launch store can't be read": {func(t *testing.T, p twoPlaces) {
			p.recordThird(t, other)
			if err := os.Chmod(workspace.LaunchDir(p.root), 0o755); err != nil {
				t.Fatal(err)
			}
		}, true, func(p twoPlaces) string { return workspace.LaunchDir(p.root) }},

		"a broken launch record nothing explains": {func(t *testing.T, p twoPlaces) {
			p.breakThird(t)
			makeDir(t, p.third())
		}, true, twoPlaces.thirdRecord},
		"a broken launch record of another session": {func(t *testing.T, p twoPlaces) {
			p.breakThird(t)
			p.enterThird(t, other)
			makeDir(t, p.third())
		}, false, nothing},
		"a broken launch record of an instance that's gone": {func(t *testing.T, p twoPlaces) {
			p.breakThird(t)
			p.enterThird(t, ownerSID)
		}, false, nothing},
		"a broken launch record of the session, its instance there": {func(t *testing.T, p twoPlaces) {
			p.breakThird(t)
			p.enterThird(t, ownerSID)
			makeDir(t, p.third())
		}, true, twoPlaces.thirdRecord},
		"a file in the launch store that is no record": {func(t *testing.T, p twoPlaces) {
			spoil(t, filepath.Join(filepath.Dir(p.recordThird(t, other)), "notes.json"))
		}, false, nothing},

		"the whole workspace is gone": {func(t *testing.T, p twoPlaces) {
			t.Chdir(p.home)
			p.breakThird(t)
			removeDir(t, p.root)
		}, false, nothing},
	} {
		t.Run(name, func(t *testing.T) {
			p := registeredTwice(t)
			oweWake(t, p.second, ownerSID)
			p.destroyFirst(t)
			removeDir(t, p.second)
			c.set(t, p)
			log := p.passOver(t, "gone")
			p.wantKept(t, c.keep, log)
			if want := c.names(p); want == "" && log != "" || !strings.Contains(log, want) {
				t.Errorf("log = %q, want it to name %q and nothing else", log, want)
			}
		})
	}
}

// An instance niwa isn't allowed to look at may be there. The mapping can't be
// placed then, so the log names it, and the instance itself counts as there.
func TestTheWatcherKeepsAWakeForAnInstanceItMayNotLookAt(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can look into every folder")
	}
	p := registeredTwice(t)
	oweWake(t, p.second, ownerSID)
	p.destroyFirst(t)
	locked := filepath.Join(p.root, "locked")
	makeDir(t, locked)
	hidden := filepath.Join(locked, "free")
	if err := os.Rename(p.second, hidden); err != nil {
		t.Fatal(err)
	}
	m, err := workspace.ReadSessionMapping(p.root, ownerSID)
	if err != nil {
		t.Fatal(err)
	}
	m.InstancePath = hidden
	if err := workspace.WriteSessionMapping(p.root, m); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
	if _, err := os.Lstat(hidden); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("looking at the instance: %v, want a permission error", err)
	}
	if !ownInstanceThere(hidden, secondPlaceDispatch) {
		t.Error("an instance that can't be looked at counts as gone")
	}
	log := p.passOver(t, "gone")
	p.wantKept(t, true, log)
	if !strings.Contains(log, p.mappingPath()) {
		t.Errorf("log = %q, want it to name %q", log, p.mappingPath())
	}
}

// A mapping from before mappings held a dispatch id says nothing about whose
// the instance at the marker's path is, and the marker does.
func TestAMappingWithoutADispatchLeavesARetakenInstanceGone(t *testing.T) {
	p := registeredOnce(t)
	oweWake(t, p.first, ownerSID)
	m, err := workspace.ReadSessionMapping(p.root, ownerSID)
	if err != nil {
		t.Fatal(err)
	}
	m.DispatchID = ""
	if err := workspace.WriteSessionMapping(p.root, m); err != nil {
		t.Fatal(err)
	}
	remakeByAnother(t, p.first)
	p.wantKept(t, false, p.passOver(t, "gone"))
}

// A state file nobody can read keeps the session while the second instance is
// there, and goes with it.
func TestAnUnreadableStateIsKeptForTheSecondInstance(t *testing.T) {
	for _, there := range []bool{true, false} {
		p := registeredTwice(t)
		oweWake(t, p.second, ownerSID)
		p.destroyFirst(t)
		spoil(t, p.statePath())
		if !there {
			removeDir(t, p.second)
		}
		m := observe.Marker{SessionID: ownerSID, DispatchID: firstPlaceDispatch, WorkspaceRoot: p.root, Instance: p.first}
		if got, err := observerOtherInstance(m); got != there || err != nil {
			t.Fatalf("another instance there: %v (%v), want %v", got, err, there)
		}
		p.wantKept(t, there, p.passOver(t, "gone"))
	}
}
