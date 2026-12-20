package observe

import (
	"bytes"
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/observe/runner"
)

// versionReader is a fakeReader with its own version line.
type versionReader struct {
	fakeReader
	version string
}

func (v *versionReader) Version(context.Context) (string, error) { return v.version, nil }

func passLines(t *testing.T, home string) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, l := range recordLines(t, home) {
		if l["kind"] == "pass" {
			out = append(out, l)
		}
	}
	return out
}

// Each pass finds the runner again: a runner that upgraded while the
// watcher ran is read at its new path, and the pass line names that binary
// and its version. A runner that can't be found makes the pass unreadable
// with no binary named, and the next pass that finds one reads again.
func TestPassResolvesTheRunnerAgain(t *testing.T) {
	home := testHome(t, sessA)
	listing := runner.Listing{Rows: []runner.Row{busy(sessA, "aaaaaaaa")}}
	old := &versionReader{fakeReader: fakeReader{listing: listing}, version: "2.1.339 (Claude Code)"}
	upgraded := &versionReader{fakeReader: fakeReader{listing: listing}, version: "2.1.346 (Claude Code)"}

	type found struct {
		r    runner.Reader
		path string
		err  error
	}
	next := found{old, "/v/2.1.339", nil}
	var log bytes.Buffer
	w := NewWatcher(Config{
		Home: home, Reader: old, RunnerPath: "/v/2.1.339", PID: 77, Log: &log,
		Now:     (&fakeClock{t: time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)}).now,
		Resolve: func() (runner.Reader, string, error) { return next.r, next.path, next.err },
	}, "2.1.339 (Claude Code)")
	ctx := context.Background()

	pass := func() {
		t.Helper()
		if err := w.Pass(ctx); err != nil {
			t.Fatal(err)
		}
	}
	pass()
	next = found{upgraded, "/v/2.1.346", nil}
	pass()
	next = found{nil, "", errors.New("no claude on PATH")}
	pass()
	next = found{upgraded, "/v/2.1.346", nil}
	pass()

	p := passLines(t, home)
	if len(p) != 4 {
		t.Fatalf("got %d pass lines, want 4", len(p))
	}
	want := []struct {
		runner, path string
		unreadable   bool
	}{
		{"2.1.339 (Claude Code)", "/v/2.1.339", false},
		{"2.1.346 (Claude Code)", "/v/2.1.346", false},
		{"", "", true},
		{"2.1.346 (Claude Code)", "/v/2.1.346", false},
	}
	for i, wl := range want {
		unreadable, _ := p[i]["unreadable"].(bool)
		if p[i]["runner"] != wl.runner || p[i]["runner_path"] != wl.path || unreadable != wl.unreadable {
			t.Errorf("pass %d = runner %v path %v unreadable %v, want %+v", i, p[i]["runner"], p[i]["runner_path"], unreadable, wl)
		}
	}
	if old.listCalls() != 1 || upgraded.listCalls() != 2 {
		t.Errorf("listings read: old %d, upgraded %d; want 1 and 2", old.listCalls(), upgraded.listCalls())
	}
	if !strings.Contains(log.String(), "the runner is now /v/2.1.346 (2.1.346 (Claude Code)), was /v/2.1.339") {
		t.Errorf("log doesn't say the runner changed: %q", log.String())
	}
}

// The unreadable file appears once ListingUnreadablePasses passes in a row
// have failed to read the listing, counts them from the first, and goes
// with the first pass that reads one.
func TestUnreadableFileFollowsTheListing(t *testing.T) {
	home := testHome(t, sessA)
	r := &fakeReader{listErr: errors.New("fork/exec /v/2.1.346: no such file\nor directory")}
	w := newTestWatcher(home, r, &fakeClock{t: time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)})
	ctx := context.Background()
	for i := 1; i <= ListingUnreadablePasses+1; i++ {
		if err := w.Pass(ctx); err != nil {
			t.Fatal(err)
		}
		u, ok, err := ReadListingUnreadable(home)
		if err != nil {
			t.Fatal(err)
		}
		if ok != (i >= ListingUnreadablePasses) {
			t.Fatalf("after %d failed passes the file is there: %v", i, ok)
		}
		if ok {
			if u.Passes != i || u.PID != 77 || u.Error != "fork/exec /v/2.1.346: no such file or directory" {
				t.Fatalf("file after %d passes = %+v", i, u)
			}
			if first := passLines(t, home)[0]["t"]; u.Since.Format(time.RFC3339Nano) != first {
				t.Errorf("since %v, want the first failed pass %v", u.Since, first)
			}
		}
	}
	r.set(runner.Listing{Rows: []runner.Row{busy(sessA, "aaaaaaaa")}}, nil)
	if err := w.Pass(ctx); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := ReadListingUnreadable(home); ok || err != nil {
		t.Fatalf("after a readable pass the file is there: %v %v", ok, err)
	}
}

// A watcher keeps the version file while it holds the lock and removes it
// on its way out, and removes an unreadable file an earlier watcher left.
func TestRunKeepsItsVersionFileAndClearsAnOldUnreadableFile(t *testing.T) {
	home := testHome(t, sessA)
	if err := os.WriteFile(hostdir.ObserverListingUnreadablePath(home), []byte(`{"schema":"`+ListingUnreadableSchema+`","pid":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	r := &fakeReader{listing: runner.Listing{Rows: []runner.Row{busy(sessA, "aaaaaaaa")}}}
	done, cancel := runUntil(t, Config{Home: home, Reader: r, PID: 321, NiwaVersion: "0.66.0", Interval: time.Hour, LockWait: 100 * time.Millisecond})
	deadline := time.Now().Add(10 * time.Second)
	for r.listCalls() < 1 {
		if time.Now().After(deadline) {
			t.Fatal("no pass")
		}
		time.Sleep(10 * time.Millisecond)
	}
	v, ok, err := ReadWatcherVersion(home)
	if err != nil || !ok || v.PID != 321 || v.Version != "0.66.0" {
		t.Fatalf("version file %+v %v %v", v, ok, err)
	}
	if _, ok, _ := ReadListingUnreadable(home); ok {
		t.Fatal("an earlier watcher's unreadable file is still there")
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if _, ok, err := ReadWatcherVersion(home); ok || err != nil {
		t.Fatalf("the version file outlived its watcher: %v %v", ok, err)
	}
}
