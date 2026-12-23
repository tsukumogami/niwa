package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/observe/runner"
	"github.com/tsukumogami/niwa/internal/workspace"
)

const (
	fillSessA = "aaaaaaaa-1111-4111-8111-111111111111"
	fillSessB = "bbbbbbbb-2222-4222-8222-222222222222"
	fillSessC = "cccccccc-3333-4333-8333-333333333333"
	fillSessD = "dddddddd-4444-4444-8444-444444444444"
	fillSessE = "eeeeeeee-5555-4555-8555-555555555555"
	fillSessF = "ffffffff-6666-4666-8666-666666666666"
	fillSessG = "abababab-7777-4777-8777-777777777777"
	fillSessH = "cdcdcdcd-8888-4888-8888-888888888888"

	fillDispatchA = "0a0a0a0a-1111-4111-8111-111111111111"
)

// fillInHome is a home of its own, set as HOME, with the observer tree made
// and a global config registering each of roots under its own name.
func fillInHome(t *testing.T, roots ...string) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	cfg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfg)
	var body strings.Builder
	for i, r := range roots {
		fmt.Fprintf(&body, "[registry.ws%d]\nsource = %q\nroot = %q\n\n", i, filepath.Join(r, "workspace.toml"), r)
	}
	if err := os.MkdirAll(filepath.Join(cfg, "niwa"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfg, "niwa", "config.toml"), []byte(body.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := hostdir.EnsureObserverTree(home); err != nil {
		t.Fatal(err)
	}
	return home
}

// fillInRoot is a workspace root holding the named instance directories.
func fillInRoot(t *testing.T, instances ...string) string {
	t.Helper()
	root := t.TempDir()
	for _, i := range instances {
		if err := os.MkdirAll(filepath.Join(root, i), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// writeFillInMapping writes a session mapping for session under root, naming
// instance and origin.
func writeFillInMapping(t *testing.T, root, session, instance, origin string) {
	t.Helper()
	m := workspace.SessionMapping{
		SessionID:    session,
		InstanceName: filepath.Base(instance),
		InstancePath: instance,
		Created:      time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC),
		Ephemeral:    true,
		Origin:       origin,
	}
	if err := workspace.WriteSessionMapping(root, m); err != nil {
		t.Fatal(err)
	}
}

// listed is a listing with one busy row for each session.
func listed(sessions ...string) runner.Listing {
	var l runner.Listing
	for i, s := range sessions {
		l.Rows = append(l.Rows, runner.Row{ID: s[:8], SessionID: s, PID: 5000 + i, Status: "busy", State: "working"})
	}
	return l
}

// fillInReader is a runner that always answers with its listing.
type fillInReader struct {
	mu      sync.Mutex
	listing runner.Listing
	lists   int
}

func (f *fillInReader) List(context.Context) (runner.Listing, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lists++
	return f.listing, nil
}

func (f *fillInReader) Version(context.Context) (string, error) { return "2.1.332 (Claude Code)", nil }

// firstPassSessions runs the watcher as observe run configures it, with
// reader as its runner, until its first pass is recorded, and returns the
// watched session lines of that pass by session id, and its log.
func firstPassSessions(t *testing.T, home string, reader runner.Reader) (map[string]map[string]any, string) {
	t.Helper()
	var log syncBuffer
	cfg := observerConfig(home, "", &log)
	cfg.Reader = reader
	cfg.Trees = nil
	cfg.Interval = time.Hour
	cfg.LockWait = 100 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- observe.Run(ctx, cfg) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}()
	deadline := time.Now().Add(10 * time.Second)
	for {
		files, _ := filepath.Glob(filepath.Join(hostdir.ObserverRecordDir(home), "*.jsonl"))
		var lines []map[string]any
		for _, f := range files {
			data, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			for _, l := range strings.Split(strings.TrimSpace(string(data)), "\n") {
				if l == "" {
					continue
				}
				var m map[string]any
				if err := json.Unmarshal([]byte(l), &m); err != nil {
					t.Fatalf("record line %q: %v", l, err)
				}
				lines = append(lines, m)
			}
		}
		out := map[string]map[string]any{}
		for _, l := range lines {
			if l["kind"] == "pass" {
				return out, log.String()
			}
			if l["kind"] == "session" && l["watched"] == true {
				if _, dup := out[l["session"].(string)]; dup {
					t.Fatalf("the first pass recorded %s twice", l["session"])
				}
				out[l["session"].(string)] = l
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("the watcher recorded no pass")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// TestObserverFillInEveryRegisteredWorkspace starts the watcher on a home
// with two registered workspaces, each holding a live dispatched mapping and
// no marker: its first pass records both sessions as watched.
func TestObserverFillInEveryRegisteredWorkspace(t *testing.T) {
	one, two := fillInRoot(t, "inst-1"), fillInRoot(t, "inst-2")
	home := fillInHome(t, one, two)
	writeFillInMapping(t, one, fillSessA, filepath.Join(one, "inst-1"), workspace.MappingOriginDispatch)
	writeFillInMapping(t, two, fillSessB, filepath.Join(two, "inst-2"), workspace.MappingOriginDispatch)
	got, log := firstPassSessions(t, home, &fillInReader{listing: listed(fillSessA, fillSessB)})
	if len(got) != 2 || got[fillSessA] == nil || got[fillSessB] == nil {
		t.Fatalf("first pass watched %v, want both dispatched sessions; log:\n%s", keys(got), log)
	}
	if got[fillSessA]["workspace"] != one || got[fillSessB]["instance"] != filepath.Join(two, "inst-2") {
		t.Fatalf("the lines name the wrong places: %v", got)
	}
}

// TestObserverFillInKeepsAnExistingMarker fills in beside a marker dispatch
// already wrote: that session is recorded once and its marker is untouched.
func TestObserverFillInKeepsAnExistingMarker(t *testing.T) {
	one, two := fillInRoot(t, "inst-1"), fillInRoot(t, "inst-2")
	home := fillInHome(t, one, two)
	writeFillInMapping(t, one, fillSessA, filepath.Join(one, "inst-1"), workspace.MappingOriginDispatch)
	writeFillInMapping(t, two, fillSessB, filepath.Join(two, "inst-2"), workspace.MappingOriginDispatch)
	m := observerMarker(fillSessA, "d-from-dispatch", one, filepath.Join(one, "inst-1"), time.Now())
	if err := observe.WriteMarker(hostdir.ObserverWatchedDir(home), m); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(hostdir.ObserverWatchedDir(home), fillSessA+".json")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := firstPassSessions(t, home, &fillInReader{listing: listed(fillSessA, fillSessB)})
	if len(got) != 2 {
		t.Fatalf("first pass watched %v, want both sessions once", keys(got))
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("the marker dispatch wrote was rewritten:\n%s\n%s", before, after)
	}
}

// TestObserverFillInLeavesOut gives the fill-in one live dispatched mapping
// beside every kind it must leave out: an instance directory removed, a
// session the listing holds no row for, an instance outside its workspace
// root, a mapping with no dispatch origin (as a niwa watch review's is), a
// session whose only row is a done job with no process, and a mapping that
// doesn't parse. Only the live one gets a marker; the bad
// mapping is reported once by its file, without its content. A registered
// root that no longer exists is passed over.
func TestObserverFillInLeavesOut(t *testing.T) {
	root := fillInRoot(t, "live", "unlisted", "review")
	outside := fillInRoot(t, "elsewhere")
	gone := filepath.Join(t.TempDir(), "removed-root")
	home := fillInHome(t, root, gone)
	writeFillInMapping(t, root, fillSessA, filepath.Join(root, "live"), workspace.MappingOriginDispatch)
	writeFillInMapping(t, root, fillSessB, filepath.Join(root, "removed"), workspace.MappingOriginDispatch)
	writeFillInMapping(t, root, fillSessC, filepath.Join(root, "unlisted"), workspace.MappingOriginDispatch)
	writeFillInMapping(t, root, fillSessD, filepath.Join(outside, "elsewhere"), workspace.MappingOriginDispatch)
	writeFillInMapping(t, root, fillSessE, filepath.Join(root, "review"), "")
	// A niwa watch review's mapping: never dispatched, so never marked.
	writeFillInMapping(t, root, fillSessH, filepath.Join(root, "review"), workspace.MappingOriginWatch)
	badPath := filepath.Join(workspace.SessionsDir(root), fillSessF+".json")
	if err := os.WriteFile(badPath, []byte(`{"session_id": "SECRET-CONTENT`), 0o600); err != nil {
		t.Fatal(err)
	}
	// A session whose job is done and has no process left already ended.
	writeFillInMapping(t, root, fillSessG, filepath.Join(root, "unlisted"), workspace.MappingOriginDispatch)
	l := listed(fillSessA, fillSessB, fillSessD, fillSessE, fillSessF, fillSessH)
	l.Rows = append(l.Rows, runner.Row{ID: fillSessG[:8], SessionID: fillSessG, State: "done"})
	reader := &fillInReader{listing: l}
	got, log := firstPassSessions(t, home, reader)
	if len(got) != 1 || got[fillSessA] == nil {
		t.Fatalf("first pass watched %v, want only the live dispatched session; log:\n%s", keys(got), log)
	}
	markers, _ := observe.ReadMarkers(hostdir.ObserverWatchedDir(home))
	if len(markers) != 1 || markers[0].SessionID != fillSessA {
		t.Fatalf("markers = %v, want only the live session's", markers)
	}
	if n := strings.Count(log, badPath); n != 1 {
		t.Fatalf("the unparsable mapping was reported %d times, want once:\n%s", n, log)
	}
	if !strings.Contains(log, "doesn't parse") || strings.Contains(log, "SECRET-CONTENT") {
		t.Fatalf("the report should name the fault and not the content:\n%s", log)
	}
}

// TestObserverFillInDispatchID reads the dispatch id from the workspace's
// lineage entry for the session, and gives a session no entry names the
// bare name fill-in, which WriteMarker accepts and the pass reads back.
func TestObserverFillInDispatchID(t *testing.T) {
	root := fillInRoot(t, "inst-1", "inst-2")
	home := fillInHome(t, root)
	writeFillInMapping(t, root, fillSessA, filepath.Join(root, "inst-1"), workspace.MappingOriginDispatch)
	writeFillInMapping(t, root, fillSessB, filepath.Join(root, "inst-2"), workspace.MappingOriginDispatch)
	writeLineage(t, root, fillDispatchA, "inst-1", fillSessA)
	markers, errs := observerFillIn(home)(context.Background(), listed(fillSessA, fillSessB))
	if len(errs) != 0 || len(markers) != 2 {
		t.Fatalf("fill-in = %v, %v", markers, errs)
	}
	ids := map[string]string{}
	for _, m := range markers {
		ids[m.SessionID] = m.DispatchID
		if err := observe.WriteMarker(hostdir.ObserverWatchedDir(home), m); err != nil {
			t.Fatalf("WriteMarker refused a filled-in marker: %v", err)
		}
	}
	if ids[fillSessA] != fillDispatchA || ids[fillSessB] != fillInDispatchID {
		t.Fatalf("dispatch ids = %v, want the lineage entry's and %q", ids, fillInDispatchID)
	}
	read, bad := observe.ReadMarkers(hostdir.ObserverWatchedDir(home))
	if len(bad) != 0 || len(read) != 2 || read[1].DispatchID != fillInDispatchID || !read[1].DispatchedAt.Equal(time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)) {
		t.Fatalf("markers read back = %v (bad %v)", read, bad)
	}
}

// TestObserverFillInStartsNothingAndDialsNothing runs the fill-in with every
// program it could plausibly start stubbed first on PATH, each recording its
// start, and every proxy variable pointed at a listener that records each
// connection: it starts no program and opens no connection. The one runner
// listing it works from is handed to it.
func TestObserverFillInStartsNothingAndDialsNothing(t *testing.T) {
	root := fillInRoot(t, "inst-1")
	home := fillInHome(t, root)
	writeFillInMapping(t, root, fillSessA, filepath.Join(root, "inst-1"), workspace.MappingOriginDispatch)
	writeLineage(t, root, fillDispatchA, "inst-1", fillSessA)

	bin := t.TempDir()
	starts := filepath.Join(bin, "starts.log")
	script := "#!/bin/sh\necho \"$(basename \"$0\") $*\" >> " + starts + "\nexit 1\n"
	for _, name := range []string{"claude", "git", "gh", "lsof", "ps", "pgrep", "sh", "bash", "ssh", "curl", "niwa", "op", "infisical"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var dials sync.WaitGroup
	var mu sync.Mutex
	accepted := 0
	dials.Add(1)
	go func() {
		defer dials.Done()
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			accepted++
			mu.Unlock()
			c.Close()
		}
	}()
	proxy := "http://" + ln.Addr().String()
	for _, v := range []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "http_proxy", "https_proxy", "all_proxy"} {
		t.Setenv(v, proxy)
	}

	markers, errs := observerFillIn(home)(context.Background(), listed(fillSessA))
	if len(markers) != 1 || len(errs) != 0 {
		t.Fatalf("fill-in = %v, %v", markers, errs)
	}
	ln.Close()
	dials.Wait()
	if data, err := os.ReadFile(starts); err == nil {
		t.Fatalf("the fill-in started programs:\n%s", data)
	}
	if accepted != 0 {
		t.Fatalf("the fill-in opened %d connections", accepted)
	}
}

// TestTheRestartCheckDoesNoFillIn runs the root's hook for an ordinary
// command on a host whose registered workspace holds a live dispatched
// mapping with no marker: the check writes no marker and starts no watcher,
// since only observe run fills in.
func TestTheRestartCheckDoesNoFillIn(t *testing.T) {
	root := fillInRoot(t, "inst-1")
	home := fillInHome(t, root)
	writeFillInMapping(t, root, fillSessA, filepath.Join(root, "inst-1"), workspace.MappingOriginDispatch)
	if out := runRootHook(t, listCmd); out != "" {
		t.Fatalf("stderr = %q, want nothing", out)
	}
	if has, err := observe.HasMarkers(hostdir.ObserverWatchedDir(home)); err != nil || has {
		t.Fatalf("the restart check filled in a marker: %v, %v", has, err)
	}
	if n := observerSpawnsFor(home); n != 0 {
		t.Fatalf("the restart check started %d watchers", n)
	}
}

func keys(m map[string]map[string]any) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}
