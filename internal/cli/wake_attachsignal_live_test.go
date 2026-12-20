//go:build live

package cli

// wake_attachsignal_live_test.go holds the VM probe that reads what Claude
// Code records while a terminal is attached to a background session, before
// the wake's stop is made to hold for one:
//
//   - the `unwatched` and `status` fields of the session's status record,
//     <harness home>/sessions/<pid>.json;
//   - whether a `claude attach <short>` process is alive, from pgrep.
//
// It dispatches one worker, lets its turn end, and reads both at seven
// points: before any attach, 5s after an attach has drawn, with text typed
// and not sent, 5s and 60s after that terminal closes, and 5s into and 5s
// after a second attach, to see whether the field moves both times. Viewers
// other than `claude attach` (Agent View, the desktop app) aren't available
// in the VM image, so they're reported "not set up", never approximated.
//
// It starts a real Claude Code session, so it runs only in the probes'
// throwaway VM: startLiveProbe refuses without NIWA_LIVE_DISPOSABLE=1. It
// turns no wake switch on and runs no wake pass.
//
//	NIWA_LIVE_DISPOSABLE=1 go test -tags live -count=1 -timeout 20m \
//	  -run 'TestWakeLiveAttachSignal$' -v ./internal/cli/
//
// What it logs holds field values, states and yes-or-no facts, never
// transcript text.

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/testutil/livegate"
)

const asBudget = 15 * time.Minute

// asPoint is what the probe read at one point.
type asPoint struct {
	name      string
	pid       int
	record    string // "read", or why the record couldn't be read
	unwatched string // the raw JSON value, or "absent"
	status    string // the raw JSON value, or "absent"
	process   string // the attach process: "alive (n)", "gone" or "can't tell (...)"
}

func (a asPoint) String() string {
	return fmt.Sprintf("%s: pid %d, status record %s, unwatched %s, status %s, attach process %s",
		a.name, a.pid, a.record, a.unwatched, a.status, a.process)
}

func TestWakeLiveAttachSignal(t *testing.T) {
	p := &dcProbe{liveProbe: startLiveProbe(t, asBudget, livegate.BypassPermissions)}
	w := &liWorker{dcWorker: &dcWorker{name: "attach-signal", need: "n-b09", waitID: "w-b09b09b09b09", closedAt: -1, wakeAt: -1}}
	p.setUp(t)
	p.cleanupOn(t, []*dcWorker{w.dcWorker})
	if err := liDispatch(t, p, w); err != nil {
		t.Fatalf("not observed: the dispatch failed: %v", err)
	}
	if err := liAwaitIdle(p, w, w.token); err != nil {
		t.Fatalf("not observed: %v", err)
	}
	dir := statusRecordsDirFor(p.home)
	if dir == "" || !p.run.Root.Contains(dir) {
		t.Fatalf("not observed: the status record directory resolves to %q, outside the probe's own root", dir)
	}

	var points []asPoint
	read := func(name string) {
		pt := asRead(p, w, dir, name)
		t.Log(pt.String())
		points = append(points, pt)
	}
	attach := func(n int) *liAttach {
		a, err := p.attach(w.short, filepath.Join(p.scratch, fmt.Sprintf("attach-%d.log", n)))
		if err != nil {
			t.Fatalf("not observed: attach %d: %v", n, err)
		}
		t.Cleanup(a.close)
		return a
	}

	read("before any attach")

	a := attach(1)
	time.Sleep(5 * time.Second)
	read("5s after the first attach drew")

	if err := a.send(liHalfTyped); err != nil {
		t.Fatalf("not observed: the text couldn't be typed: %v", err)
	}
	shown := a.awaitShows(0, liHalfTyped, 10*time.Second)
	read(fmt.Sprintf("text typed and not sent (on screen %t)", shown))

	a.close()
	time.Sleep(5 * time.Second)
	read("5s after the first terminal closed")
	time.Sleep(55 * time.Second)
	read("60s after the first terminal closed")

	b := attach(2)
	time.Sleep(5 * time.Second)
	read("5s after the second attach drew")
	b.close()
	time.Sleep(5 * time.Second)
	read("5s after the second terminal closed")

	t.Log("other viewers (Agent View, the desktop app): not set up, the VM image has none")
	t.Log("verdict: " + asVerdict(points))
	for _, pt := range points {
		if pt.record != "read" {
			t.Fatalf("not observed: %s", pt)
		}
	}
}

// asRead reads the status record of w's listed process and the attach
// process at one point.
func asRead(p *dcProbe, w *liWorker, dir, name string) asPoint {
	pt := asPoint{name: name, record: "not read", unwatched: "absent", status: "absent", process: asAttachProcess(w.short)}
	rows, err := p.list()
	if err != nil {
		pt.record = "can't be read: " + err.Error()
		return pt
	}
	row, ok := dcRow(rows, w.short)
	if !ok || row.PID <= 0 {
		pt.record = "can't be read: the listing shows no process for the session"
		return pt
	}
	pt.pid = row.PID
	data, err := os.ReadFile(filepath.Join(dir, strconv.Itoa(row.PID)+".json"))
	if err != nil {
		pt.record = "can't be read: " + err.Error()
		return pt
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		pt.record = "can't be decoded: " + err.Error()
		return pt
	}
	var sid string
	if json.Unmarshal(fields["sessionId"], &sid) != nil || sid != p.running(w.dcWorker, rows) {
		pt.record = "names another session"
		return pt
	}
	pt.record = "read"
	if v, ok := fields["unwatched"]; ok {
		pt.unwatched = string(v)
	}
	if v, ok := fields["status"]; ok {
		pt.status = string(v)
	}
	return pt
}

// asAttachProcess says whether a `claude attach <short>` process is alive:
// the pattern ends at the handle, so the script wrapper, whose command line
// goes on with its log path, isn't counted.
func asAttachProcess(short string) string {
	bin := lookPathIn("pgrep", "/usr/bin:/bin")
	if bin == "" {
		return "can't tell (pgrep isn't installed)"
	}
	out, err := exec.Command(bin, "-f", "--", "claude attach "+short+"$").Output()
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok && ee.ExitCode() == 1 {
			return "gone"
		}
		return "can't tell (" + err.Error() + ")"
	}
	return fmt.Sprintf("alive (%d)", len(strings.Fields(string(out))))
}

// asVerdict says whether unwatched moved with each attach and detach.
func asVerdict(points []asPoint) string {
	val := func(i int) string {
		if i < len(points) {
			return points[i].unwatched
		}
		return "unread"
	}
	moved := func(a, b int) bool { return val(a) != val(b) }
	return fmt.Sprintf("unwatched moved on the first attach %t, stayed while typing %t, came back 5s after the close %t, by 60s %t, moved on the second attach %t, came back after it %t",
		moved(0, 1), val(1) == val(2), val(3) == val(0), val(4) == val(0), moved(4, 5), val(6) == val(4))
}
