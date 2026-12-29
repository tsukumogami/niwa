package launchreg

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/filelock"
	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/workspace"
)

const startedSession = "44444444-4444-4444-8444-444444444444"

// sessionLock makes try the lock on a session's id until the test ends.
func sessionLock(t *testing.T, try func(id, holder string) (func(), error)) {
	t.Helper()
	prev := instancelock.TrySessionFunc
	t.Cleanup(func() { instancelock.TrySessionFunc = prev })
	instancelock.TrySessionFunc = try
}

// wantNothing fails the test when a refused registration left a record.
func wantNothing(t *testing.T, r Registering) {
	t.Helper()
	if _, err := ReadHolder(r.Root, r.SessionID); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the holder record: %v", err)
	}
	if _, err := workspace.ReadSessionMapping(r.Root, r.SessionID); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the session's record: %v", err)
	}
}

// A registration holds the lock on its session id until its record is written.
// One that finds it taken writes nothing, and one of another session isn't kept
// by it.
func TestRegister_SessionLock(t *testing.T) {
	root := newRoot(t)
	r := newRegistering(t, root, "ws+a", holderDispatch)
	other := newRegistering(t, root, "ws+b", secondDispatch)
	other.SessionID = secondSession

	release, err := instancelock.TakeSession(r.SessionID, instancelock.Holder("retask"))
	must(t, err)
	if err := Register(t.Context(), r); !errors.Is(err, filelock.ErrLockHeld) {
		t.Errorf("with the session's lock taken: %v", err)
	}
	wantNothing(t, r)
	must(t, Register(t.Context(), other))
	wantHold(t, other)
	release()

	p := replaceRecord
	t.Cleanup(func() { replaceRecord = p })
	during := false
	replaceRecord = func(root string, h HolderRecord) error {
		during = true
		if _, err := instancelock.TakeSession(r.SessionID, instancelock.Holder("retask")); !errors.Is(err, filelock.ErrLockHeld) {
			t.Errorf("before the finished record: %v", err)
		}
		return p(root, h)
	}
	must(t, Register(t.Context(), r))
	if !during {
		t.Error("the finished record was never written")
	}
	wantHold(t, r)
	release, err = instancelock.TakeSession(r.SessionID, instancelock.Holder("retask"))
	must(t, err)
	release()
	// The same launch again.
	must(t, Register(t.Context(), r))
}

// The lock of a process that was killed while it had it keeps nobody out.
func TestRegister_AfterTheLocksHolderWasKilled(t *testing.T) {
	const childEnv = "NIWA_TEST_HOLD_SESSION_LOCK"
	if os.Getenv(childEnv) != "" {
		if _, err := instancelock.TrySession(holderSession, "a killed process"); err != nil {
			t.Fatal(err)
		}
		must(t, os.WriteFile(os.Getenv(childEnv), nil, 0o600))
		time.Sleep(time.Minute)
		return
	}
	r := newRegistering(t, newRoot(t), "ws+a", holderDispatch)
	ready := filepath.Join(t.TempDir(), "ready")
	child := exec.Command(os.Args[0], "-test.run=^TestRegister_AfterTheLocksHolderWasKilled$")
	child.Env = append(os.Environ(), childEnv+"="+ready)
	must(t, child.Start())
	t.Cleanup(func() { _ = child.Process.Kill(); _ = child.Wait() })
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the other process never took the lock")
		}
	}
	if err := Register(t.Context(), r); !errors.Is(err, filelock.ErrLockHeld) {
		t.Errorf("while the process lives: %v", err)
	}
	must(t, child.Process.Kill())
	_ = child.Wait()
	must(t, Register(t.Context(), r))
	wantHold(t, r)
}

// The agent's records decide about an id niwa hasn't recorded: one that a
// session niwa has another record of runs under is in use.
func TestRegister_AgentRecords(t *testing.T) {
	launched := func(t *testing.T, r Registering, instance string) {
		t.Helper()
		must(t, WriteLaunchRecord(r.Root, workspace.LaunchRecord{
			DispatchID: secondDispatch, SessionID: startedSession, InstanceName: instance, Agent: "claude",
		}))
	}
	mapped := func(t *testing.T, r Registering) {
		t.Helper()
		must(t, workspace.WriteSessionMapping(r.Root, workspace.SessionMapping{
			SessionID: startedSession, InstanceName: "ws+b", InstancePath: filepath.Join(r.Root, "ws+b"),
			DispatchID: secondDispatch, Origin: workspace.MappingOriginDispatch,
		}))
	}
	unknown := AgentRecord{SessionID: secondSession, Cwd: "/elsewhere"}
	for name, tc := range map[string]struct {
		before  func(t *testing.T, r Registering)
		records []AgentRecord
		err     error
		reason  string
	}{
		"none": {},
		"a session niwa launched continues under it": {
			before:  func(t *testing.T, r Registering) { launched(t, r, "ws+b") },
			records: []AgentRecord{{SessionID: startedSession}}, reason: clidoc.ReasonSessionInUse,
		},
		"a session niwa has a record of does": {
			before: mapped, records: []AgentRecord{{SessionID: startedSession}}, reason: clidoc.ReasonSessionInUse,
		},
		"two records name it and one is of a session niwa has": {
			before: mapped, records: []AgentRecord{unknown, {SessionID: startedSession}}, reason: clidoc.ReasonSessionInUse,
		},
		"it works in an instance niwa launched a session in": {
			before:  func(t *testing.T, r Registering) { launched(t, r, "ws+b") },
			records: []AgentRecord{{SessionID: holderSession, Cwd: "ws+b/repo"}}, reason: clidoc.ReasonSessionInUse,
		},
		"a session niwa doesn't know continues under it": {
			before:  func(t *testing.T, r Registering) { launched(t, r, "ws+b") },
			records: []AgentRecord{unknown},
		},
		"it is the holder's own earlier session that does": {
			before: func(t *testing.T, r Registering) {
				first := newRegistering(t, r.Root, "ws+b", secondDispatch)
				first.SessionID = startedSession
				must(t, Register(t.Context(), first))
				must(t, EndHold(t.Context(), first.ending(t)))
			},
			records: []AgentRecord{{SessionID: startedSession}},
		},
		"the records can't be listed": {err: errDisk},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRegistering(t, newRoot(t), "ws+a", holderDispatch)
			if tc.before != nil {
				tc.before(t, r)
			}
			r.AgentRecords = func(id string) ([]AgentRecord, error) {
				if id != r.SessionID {
					t.Errorf("asked about %s", id)
				}
				out := append([]AgentRecord(nil), tc.records...)
				for i := range out {
					if out[i].Cwd != "" && !filepath.IsAbs(out[i].Cwd) {
						out[i].Cwd = filepath.Join(r.Root, out[i].Cwd)
					}
				}
				return out, tc.err
			}
			err := Register(t.Context(), r)
			switch {
			case tc.reason != "":
				wantReason(t, err, tc.reason)
				wantNothing(t, r)
			case tc.err != nil:
				if !errors.Is(err, tc.err) {
					t.Errorf("the error is %v", err)
				}
				wantNothing(t, r)
			default:
				must(t, err)
				wantHold(t, r)
			}
		})
	}
}
