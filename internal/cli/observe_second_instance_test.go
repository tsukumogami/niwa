package cli

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/claudeconfig"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/launchreg"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/observe/runner"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// A program can register a session in one instance, end that hold and register
// the session in a second one. The watcher's marker is from the first. Every
// home, instance and session here is the test's own.

const (
	firstPlaceDispatch  = "00000000-0000-4000-8000-000000000001"
	secondPlaceDispatch = "00000000-0000-4000-8000-000000000002"
	laterDispatch       = "00000000-0000-4000-8000-000000000003"
)

// twoPlaces is a session a program registered in the instance held first and in
// free after that, with the marker the watcher wrote in between.
type twoPlaces struct{ home, root, first, second string }

// registerIn registers ownerSID in instance through the function the library's
// RegisterSession calls.
func registerIn(t *testing.T, root, instance, dispatchID string) {
	t.Helper()
	key, err := launchreg.NewCallerKey()
	if err != nil {
		t.Fatal(err)
	}
	if err := launchreg.Register(t.Context(), launchreg.Registering{
		Root: root, Instance: instance, SessionID: ownerSID, DispatchID: dispatchID, CallerKey: key,
		Agent: "claude", Program: "a.program", CopyID: "copy-1",
	}); err != nil {
		t.Fatalf("registering in %s: %v", filepath.Base(instance), err)
	}
}

// startWatcher runs the watcher as observe run configures it until its first
// pass, with the session running, and returns the session's one marker.
func (p twoPlaces) startWatcher(t *testing.T) observe.Marker {
	t.Helper()
	// firstPassSessions waits for a pass line, which an earlier run left too.
	if err := os.RemoveAll(hostdir.ObserverRecordDir(p.home)); err != nil {
		t.Fatal(err)
	}
	_, log := firstPassSessions(t, p.home, &fillInReader{listing: listed(ownerSID)})
	markers, bad := observe.ReadMarkers(hostdir.ObserverWatchedDir(p.home))
	if len(bad) != 0 || len(markers) != 1 || markers[0].SessionID != ownerSID {
		t.Fatalf("markers = %+v (bad %v), want the session's one; log:\n%s", markers, bad, log)
	}
	return markers[0]
}

// registeredOnce is a session registered in the instance held, which the
// watcher has given a marker.
func registeredOnce(t *testing.T) twoPlaces {
	t.Helper()
	root := destroyTestSetup(t, []string{"held", "free"})
	p := twoPlaces{home: fillInHome(t, root), root: root, first: filepath.Join(root, "held"), second: filepath.Join(root, "free")}
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	chdirTo(t, root)
	installFakeClaudeSessions(t, &fakeClaudeSessions{})
	prev := launchreg.ListProcesses
	t.Cleanup(func() { launchreg.ListProcesses = prev })
	launchreg.ListProcesses = func(context.Context, string) *removal.Listing { return &removal.Listing{} }

	registerIn(t, root, p.first, firstPlaceDispatch)
	if m := p.startWatcher(t); m.Instance != p.first || m.DispatchID != firstPlaceDispatch {
		t.Fatalf("the marker is %+v, want the first instance's", m)
	}
	return p
}

// registeredTwice is registeredOnce and then the second registration, with a
// watcher started again after it.
func registeredTwice(t *testing.T) twoPlaces {
	t.Helper()
	p := registeredOnce(t)
	if err := launchreg.EndHold(t.Context(), launchreg.Ending{
		Root: p.root, Instance: p.first, SessionID: ownerSID, Program: "a.program", CopyID: "copy-1", ClaudeDir: t.TempDir(),
	}); err != nil {
		t.Fatal(err)
	}
	registerIn(t, p.root, p.second, secondPlaceDispatch)
	m, err := workspace.ReadSessionMapping(p.root, ownerSID)
	if err != nil || m.InstancePath != p.second {
		t.Fatalf("the mapping is %+v (%v), want the second instance", m, err)
	}
	if m := p.startWatcher(t); m.Instance != p.first || m.DispatchID != firstPlaceDispatch {
		t.Fatalf("the marker is %+v, want it to name the first instance still", m)
	}
	return p
}

// kept reports whether the session's marker and its state are there.
func (p twoPlaces) kept(t *testing.T) (marker, state bool) {
	t.Helper()
	there := func(path string) bool {
		_, err := os.Lstat(path)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			t.Fatal(err)
		}
		return err == nil
	}
	return there(filepath.Join(hostdir.ObserverWatchedDir(p.home), ownerSID+".json")),
		there(filepath.Join(observe.UnstickDir(p.home), ownerSID+".json"))
}

// wantKept fails unless the session's marker and its state are both there, or
// with keep false both gone.
func (p twoPlaces) wantKept(t *testing.T, keep bool, log string) {
	t.Helper()
	marker, state := p.kept(t)
	if marker == keep && state == keep {
		return
	}
	want := "both gone"
	if keep {
		want = "the marker and the state file stay"
	}
	t.Errorf("marker there: %v, state there: %v, want: %s; log: %q", marker, state, want, log)
}

// passOver makes one pass of a watcher that isn't armed, with the session
// finished, gone or only stopped, and returns its log.
func (p twoPlaces) passOver(t *testing.T, how string) string {
	t.Helper()
	var log syncBuffer
	cfg := observerConfig(p.home, "", &log)
	cfg.DaemonLog = filepath.Join(p.home, "daemon.log")
	reading := observe.TreeReading{Tree: observe.TreeQuiet}
	reader := &fillInReader{}
	switch how {
	case "gone":
		reading.Liveness = observe.LivenessGone
	default:
		reader.listing.Rows = []runner.Row{{ID: ownerSID[:8], SessionID: ownerSID, State: how}}
	}
	if how == "done" {
		for _, dir := range []string{p.first, p.second} {
			writeTestFile(t, claudeconfig.TranscriptPath(claudeconfig.Dir(p.home, os.Getenv), dir, ownerSID),
				`{"type":"user","uuid":"u-0","message":{"content":"go"}}`+"\n"+
					`{"type":"assistant","uuid":"turn-1","message":{"stop_reason":"end_turn","content":[{"type":"text","text":"done"}]}}`+"\n")
		}
	}
	cfg.Reader = reader
	cfg.Trees = func(context.Context, []observe.TreeQuery) map[string]observe.TreeReading {
		return map[string]observe.TreeReading{ownerSID: reading}
	}
	if err := observe.NewWatcher(cfg, "v").Pass(t.Context()); err != nil {
		t.Fatal(err)
	}
	return log.String()
}

// destroyFirst removes the first instance as a person would, which without
// --force is refused because of what is owed.
func (p twoPlaces) destroyFirst(t *testing.T) {
	t.Helper()
	if err, stderr := destroyHeld(t, false); err == nil {
		t.Fatalf("an ordinary destroy went ahead:\n%s", stderr)
	}
	if err, stderr := destroyHeld(t, true); err != nil {
		t.Fatalf("destroy --force: %v\n%s", err, stderr)
	}
	assertDirGone(t, p.first)
	assertInstancesExist(t, p.root, "free")
	if marker, state := p.kept(t); !marker || !state {
		t.Fatalf("destroy itself removed the marker (there: %v) or the state (there: %v)", marker, state)
	}
}

// The watcher's marker goes on naming the first instance. What is open in the
// session's state is kept while either instance is there, and let go once
// neither is.
func TestTheWatcherKeepsAWakeWhileTheSecondInstanceIsThere(t *testing.T) {
	inFlight := func(t *testing.T, dir, sid string) {
		began := time.Now().Add(-time.Hour).UTC()
		writeStopped(t, dir, sid, began, observe.UnstickState{InFlight: began})
	}
	nothing := func(t *testing.T, dir, sid string) {
		writeStopped(t, dir, sid, time.Now().Add(-time.Hour).UTC(), observe.UnstickState{Attempts: 1})
	}
	firstGone := func(t *testing.T, p twoPlaces) { p.destroyFirst(t) }
	firstRetaken := func(t *testing.T, p twoPlaces) {
		p.destroyFirst(t)
		remakeByAnother(t, p.first)
	}
	for name, c := range map[string]struct {
		owe  func(t *testing.T, dir, sid string)
		how  string
		then func(t *testing.T, p twoPlaces)
		keep bool
	}{
		"owed, finished":                                    {oweWake, "done", firstGone, true},
		"owed, gone":                                        {oweWake, "gone", firstGone, true},
		"given up on, finished":                             {dropWake, "done", firstGone, true},
		"given up on, gone":                                 {dropWake, "gone", firstGone, true},
		"act unsettled, finished":                           {inFlight, "done", firstGone, true},
		"act unsettled, gone":                               {inFlight, "gone", firstGone, true},
		"owed, another dispatch at the first path":          {oweWake, "gone", firstRetaken, true},
		"given up on, another dispatch at the first path":   {dropWake, "gone", firstRetaken, true},
		"act unsettled, another dispatch at the first path": {inFlight, "gone", firstRetaken, true},

		"owed, only stopped":               {oweWake, "stopped", firstGone, true},
		"owed, finished, both there":       {oweWake, "done", nil, true},
		"owed, gone, both there":           {oweWake, "gone", nil, true},
		"owed, gone, only the first there": {oweWake, "gone", func(t *testing.T, p twoPlaces) { removeDir(t, p.second) }, true},
		"owed, gone, neither there": {oweWake, "gone", func(t *testing.T, p twoPlaces) {
			p.destroyFirst(t)
			removeDir(t, p.second)
		}, false},
		"owed, finished, neither there": {oweWake, "done", func(t *testing.T, p twoPlaces) {
			p.destroyFirst(t)
			removeDir(t, p.second)
		}, false},
		"owed, another dispatch at both paths": {oweWake, "gone", func(t *testing.T, p twoPlaces) {
			p.destroyFirst(t)
			removeDir(t, p.second)
			remakeByAnother(t, p.first)
			remakeByAnother(t, p.second)
		}, false},
		"nothing open, the second there": {nothing, "gone", func(t *testing.T, p twoPlaces) { removeDir(t, p.first) }, false},
	} {
		t.Run(name, func(t *testing.T) {
			p := registeredTwice(t)
			c.owe(t, p.second, ownerSID)
			if c.then != nil {
				c.then(t, p)
			}
			p.wantKept(t, c.keep, p.passOver(t, c.how))
		})
	}
}

// remakeByAnother makes an instance of laterDispatch at dir.
func remakeByAnother(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, workspace.StateDir), 0o755); err != nil {
		t.Fatal(err)
	}
	writeShowRecord(t, dir, showRecord(laterDispatch, authority.Autonomous, authority.LayerWorkspace))
}

func removeDir(t *testing.T, dir string) {
	t.Helper()
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
}

// TestNoActStopsASessionWithoutALaunchRecord: RegisterSession writes no launch
// record, only ComposeLaunch does, and the watcher's act needs one before it stops
// anything. So while a session has none, no stop of the watcher's own leaves it
// owed a wake.
func TestNoActStopsASessionWithoutALaunchRecord(t *testing.T) {
	p := registeredOnce(t)
	writeShowRecord(t, p.first, showRecord(firstPlaceDispatch, authority.Autonomous, authority.LayerWorkspace))
	withFacts(t, autoFacts)
	markers, _ := observe.ReadMarkers(hostdir.ObserverWatchedDir(p.home))
	records, err := workspace.ListLaunchRecords(p.root)
	if err != nil || len(records) != 0 {
		t.Fatalf("launch records = %+v (%v), want none", records, err)
	}
	if err := observeAuthorityCheck(markers[0]); err != nil {
		t.Fatalf("the authority check refuses before the launch record is looked for: %v", err)
	}
	res := observerUnstick(t.Context(), markers[0], observe.UnstickRequest{Class: observe.ClassPermissionPrompt, StillArmed: armedNow})
	if res.Stopped || res.Sent || !res.StoppedAt.IsZero() {
		t.Fatalf("result = %+v, want nothing stopped", res)
	}
	if _, err := resolveRetaskTarget(p.root, ownerSID); err == nil || !strings.Contains(err.Error(), "launch record") {
		t.Fatalf("err = %v, want it to name the missing launch record", err)
	}
}
