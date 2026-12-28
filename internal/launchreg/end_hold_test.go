package launchreg

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/removal"
)

func registered(t *testing.T) Registering {
	t.Helper()
	r := newRegistering(t, newRoot(t), "ws+a", holderDispatch)
	must(t, Register(t.Context(), r))
	return r
}

func TestEndHold(t *testing.T) {
	r := registered(t)
	must(t, EndHold(t.Context(), r.ending(t)))
	ended := readHold(t, r)
	if ended.Holds() || ended.ReleasedAt == nil {
		t.Errorf("the record is %+v", ended)
	}
	// Again, for a program that doesn't know whether the first call got through.
	must(t, EndHold(t.Context(), r.ending(t)))
	if again := readHold(t, r); !again.ReleasedAt.Equal(*ended.ReleasedAt) {
		t.Errorf("the second call wrote %+v over %+v", again, ended)
	}
}

func TestEndHold_Refusals(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(t *testing.T, e *Ending)
		reason string
	}{
		"no session id":               {func(t *testing.T, e *Ending) { e.SessionID = "x" }, clidoc.ReasonSessionIDInvalid},
		"no copy":                     {func(t *testing.T, e *Ending) { e.CopyID = "" }, clidoc.ReasonRequestInvalid},
		"another program":             {func(t *testing.T, e *Ending) { e.Program = "another" }, clidoc.ReasonHeldByProgram},
		"another copy":                {func(t *testing.T, e *Ending) { e.CopyID = "copy-2" }, clidoc.ReasonHeldByProgram},
		"another instance":            {func(t *testing.T, e *Ending) { e.Instance = filepath.Join(e.Root, "ws+b") }, clidoc.ReasonSessionUnknown},
		"no record":                   {func(t *testing.T, e *Ending) { must(t, RemoveHolder(e.Root, e.SessionID)) }, clidoc.ReasonSessionUnknown},
		"a record that can't be read": {func(t *testing.T, e *Ending) { putHolder(t, e.Root, "{", 0o600) }, clidoc.ReasonHoldUnreadable},
		"no folder of Claude Code's":  {func(t *testing.T, e *Ending) { e.ClaudeDir = "" }, clidoc.ReasonStateUnknown},
	} {
		t.Run(name, func(t *testing.T) {
			e := registered(t).ending(t)
			tc.change(t, &e)
			wantReason(t, EndHold(t.Context(), e), tc.reason)
			if h, err := ReadHolder(e.Root, holderSession); err == nil && !h.Holds() {
				t.Errorf("the hold ended: %+v", h)
			}
		})
	}
}

// A process of the session keeps the hold, and the message has its id. So does
// not knowing whether one runs.
func TestEndHold_WhileAProcessRuns(t *testing.T) {
	r := registered(t)
	e := r.ending(t)
	refused := func(what, reason, says string) {
		t.Helper()
		err := EndHold(t.Context(), e)
		wantReason(t, err, reason)
		if err == nil || !strings.Contains(err.Error(), says) {
			t.Errorf("%s: %v doesn't say %q", what, err, says)
		}
		if !readHold(t, r).Holds() {
			t.Errorf("%s: the hold ended", what)
		}
	}

	processes(t, removal.Process{PID: 4711, Cwd: filepath.Join(r.Instance, "repo")})
	refused("one in the instance", clidoc.ReasonSessionRunning, "process 4711 ")

	processes(t, removal.Process{PID: 4712, Cwd: "/"})
	record := filepath.Join(e.ClaudeDir, "sessions", "4712.json")
	must(t, os.MkdirAll(filepath.Dir(record), 0o700))
	must(t, os.WriteFile(record, []byte(fmt.Sprintf(`{"pid":4712,"sessionId":%q}`, r.SessionID)), 0o600))
	refused("one elsewhere", clidoc.ReasonSessionRunning, "process 4712 ")

	must(t, os.WriteFile(record, []byte("{"), 0o600))
	refused("a process whose record can't be read", clidoc.ReasonStateUnknown, r.SessionID)

	ListProcesses = func(context.Context, string) *removal.Listing { return &removal.Listing{Err: errDisk} }
	refused("no listing", clidoc.ReasonStateUnknown, errDisk.Error())

	processes(t)
	must(t, EndHold(t.Context(), e))
}

// With the instance's folder gone, an open hold is ended in its record, one
// that ended is a success, and one that isn't there has its own reason. A folder
// that comes back, as from a disk that wasn't mounted, isn't held any more.
func TestEndHold_FolderGone(t *testing.T) {
	r := registered(t)
	e := r.ending(t)
	away := filepath.Join(t.TempDir(), "away")
	must(t, os.Rename(r.Instance, away))

	processes(t, removal.Process{PID: 4711, Cwd: r.Instance})
	wantReason(t, EndHold(t.Context(), e), clidoc.ReasonSessionRunning)
	processes(t)
	for range 2 {
		must(t, EndHold(t.Context(), e))
	}
	must(t, os.Rename(away, r.Instance))
	if h := readHold(t, r); h.ReleasedAt == nil || h.Holds() {
		t.Errorf("once the folder is back the record is %+v", h)
	}

	must(t, os.RemoveAll(r.Instance))
	must(t, RemoveHolder(r.Root, r.SessionID))
	wantReason(t, EndHold(t.Context(), e), clidoc.ReasonSessionUnknown)
}

// The folder's absence doesn't change which lock is needed.
func TestEndHold_FolderGoneTakesTheLock(t *testing.T) {
	r := registered(t)
	must(t, os.RemoveAll(r.Instance))
	release, err := instancelock.Take(r.Instance, "a test")
	must(t, err)
	if err := EndHold(t.Context(), r.ending(t)); err == nil || reasonOf(err) != "" {
		t.Errorf("with the lock taken: %v", err)
	}
	release()
	must(t, EndHold(t.Context(), r.ending(t)))
}

// Ending a hold of a gone instance while the session is registered in a new one:
// whichever comes first, the new hold stands once its call succeeded, and an end
// that succeeded was the old one's.
func TestEndHold_BesideARegistration(t *testing.T) {
	for range 20 {
		root := newRoot(t)
		first := newRegistering(t, root, "ws+a", holderDispatch)
		must(t, Register(t.Context(), first))
		must(t, os.RemoveAll(first.Instance))
		second := newRegistering(t, root, "ws+b", secondDispatch)
		e := first.ending(t)

		var regErr, endErr error
		var both sync.WaitGroup
		both.Add(2)
		go func() { defer both.Done(); regErr = Register(t.Context(), second) }()
		go func() { defer both.Done(); endErr = EndHold(t.Context(), e) }()
		both.Wait()

		h := readHold(t, first)
		switch {
		case regErr == nil:
			if !h.Holds() || h.Instance != second.Instance {
				t.Fatalf("the registration succeeded and the record is %+v (the end: %v)", h, endErr)
			}
		case endErr == nil:
			if h.Holds() || h.Instance != first.Instance {
				t.Fatalf("the end succeeded and the record is %+v (the registration: %v)", h, regErr)
			}
		default:
			t.Fatalf("neither succeeded: %v; %v", regErr, endErr)
		}
	}
}

func TestEndAnyHold(t *testing.T) {
	r := registered(t)
	claude := t.TempDir()
	processes(t, removal.Process{PID: 4711, Cwd: r.Instance})
	wantReason(t, EndAnyHold(t.Context(), r.Root, r.Instance, r.SessionID, claude), clidoc.ReasonSessionRunning)
	processes(t)
	if err := EndAnyHold(t.Context(), r.Root, filepath.Join(r.Root, "ws+b"), r.SessionID, claude); err == nil || !readHold(t, r).Holds() {
		t.Errorf("the hold of another instance: %v", err)
	}
	must(t, EndAnyHold(t.Context(), r.Root, r.Instance, r.SessionID, claude))
	if readHold(t, r).Holds() {
		t.Error("the hold stands")
	}

	// A record niwa can't read is removed.
	putHolder(t, r.Root, "{", 0o600)
	must(t, EndAnyHold(t.Context(), r.Root, "", r.SessionID, claude))
	if _, err := ReadHolder(r.Root, r.SessionID); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the record is still there: %v", err)
	}
	wantReason(t, EndAnyHold(t.Context(), r.Root, "", r.SessionID, claude), clidoc.ReasonSessionUnknown)
}
