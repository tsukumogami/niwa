package launchreg

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/lineage"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// second is a registration of another session in r's instance.
func second(r Registering) Registering {
	r.SessionID = secondSession
	return r
}

// mapped is the sessions whose mapping names r's dispatch.
func mapped(t *testing.T, r Registering) []string {
	t.Helper()
	all, err := workspace.ListSessionMappings(r.Root)
	must(t, err)
	var ids []string
	for _, m := range all {
		if m.DispatchID == r.DispatchID {
			ids = append(ids, m.SessionID)
		}
	}
	return ids
}

// Once a session was launched in an instance, no other is registered or launched
// there, whether its hold stands or has ended, and nothing is written.
func TestOneSession_ASecondIsRefused(t *testing.T) {
	for _, ended := range []bool{false, true} {
		t.Run(fmt.Sprintf("the first one's hold ended %v", ended), func(t *testing.T) {
			r := registered(t)
			must(t, Compose(t.Context(), r.composing()))
			if ended {
				must(t, EndHold(t.Context(), r.ending(t)))
			}
			before := tree(t, r.Root)
			err := Register(t.Context(), second(r))
			wantReason(t, err, clidoc.ReasonInstanceUsed)
			want := "session " + holderSession + " was launched in " + r.Instance + " already; prepare a new instance for another session"
			if err == nil || !strings.HasSuffix(err.Error(), want) {
				t.Errorf("the refusal is %v, want %s", err, want)
			}
			wantTree(t, r.Root, before)
		})
	}
	t.Run("a hold from before the first launch", func(t *testing.T) {
		// Two sessions can't be held at once, so the first one's records are
		// put there beside the second one's hold.
		r := registered(t)
		launch := r.composing().Launch
		launch.DispatchID, launch.SessionID, launch.InstanceName = r.DispatchID, secondSession, filepath.Base(r.Instance)
		must(t, workspace.WriteLaunchRecord(r.Root, launch))
		before := tree(t, r.Root)
		wantReason(t, Compose(t.Context(), r.composing()), clidoc.ReasonInstanceUsed)
		wantTree(t, r.Root, before)
	})
}

// A launched session stays in its instance: it is registered in no other, even by
// its own holder, once its hold has ended or its instance is gone, and nothing is
// written. One that was registered and never launched can move.
func TestOneSession_StaysInItsInstance(t *testing.T) {
	for name, tc := range map[string]struct {
		set   func(t *testing.T, r Registering)
		moves bool
	}{
		"held": {set: func(t *testing.T, r Registering) { must(t, Compose(t.Context(), r.composing())) }},
		"its hold ended": {set: func(t *testing.T, r Registering) {
			must(t, Compose(t.Context(), r.composing()))
			must(t, EndHold(t.Context(), r.ending(t)))
		}},
		"its instance gone": {set: func(t *testing.T, r Registering) {
			must(t, Compose(t.Context(), r.composing()))
			must(t, os.RemoveAll(r.Instance))
		}},
		"its launch cut short after the first record": {set: func(t *testing.T, r Registering) {
			killedAt(t, 1, true, func() error { return Compose(t.Context(), r.composing()) })
			must(t, EndHold(t.Context(), r.ending(t)))
		}},
		"a resume gave it a new id": {set: func(t *testing.T, r Registering) {
			must(t, Compose(t.Context(), r.composing()))
			must(t, EndHold(t.Context(), r.ending(t)))
			resumedAs(t, r, secondSession)
		}},
		"never launched": {set: func(t *testing.T, r Registering) { must(t, EndHold(t.Context(), r.ending(t))) }, moves: true},
	} {
		t.Run(name, func(t *testing.T) {
			r := registered(t)
			tc.set(t, r)
			other := newRegistering(t, r.Root, "ws+b", secondDispatch)
			before := tree(t, r.Root)
			err := Register(t.Context(), other)
			if tc.moves {
				must(t, err)
				must(t, Compose(t.Context(), other.composing()))
				return
			}
			wantReason(t, err, clidoc.ReasonSessionInUse)
			want := "session " + holderSession + " was launched in " + r.Instance + "; use a new session id for another instance"
			if err == nil || !strings.HasSuffix(err.Error(), want) {
				t.Errorf("the refusal is %v, want %s", err, want)
			}
			wantTree(t, r.Root, before)
		})
	}
	t.Run("a resume gave it a new id and its lineage entry is a later niwa's", func(t *testing.T) {
		r := registered(t)
		must(t, Compose(t.Context(), r.composing()))
		must(t, EndHold(t.Context(), r.ending(t)))
		resumedAs(t, r, secondSession)
		entry := filepath.Join(workspace.LineageDir(r.Root), r.DispatchID+".json")
		must(t, os.WriteFile(entry, []byte(`{"schema":"niwa.lineage.entry/v9","dispatch_id":"`+r.DispatchID+`"}`), 0o600))
		other := newRegistering(t, r.Root, "ws+b", secondDispatch)
		before := tree(t, r.Root)
		if err := Register(t.Context(), other); !errors.Is(err, lineage.ErrLaterVersion) || !strings.Contains(err.Error(), "can't read "+entry+",") {
			t.Errorf("the error is %v, want one that names %s and its later version", err, entry)
		}
		wantTree(t, r.Root, before)
	})
	t.Run("a record nobody can read", func(t *testing.T) {
		r := registered(t)
		must(t, Compose(t.Context(), r.composing()))
		must(t, EndHold(t.Context(), r.ending(t)))
		path, err := workspace.LaunchRecordPath(r.Root, r.DispatchID)
		must(t, err)
		must(t, os.WriteFile(path, []byte("{"), 0o600))
		other := newRegistering(t, r.Root, "ws+b", secondDispatch)
		before := tree(t, r.Root)
		err = Register(t.Context(), other)
		wantReason(t, err, "")
		if err == nil || !strings.Contains(err.Error(), "niwa can't read "+path) {
			t.Errorf("the error is %v", err)
		}
		wantTree(t, r.Root, before)
	})
}

// resumedAs puts id in the launch record of r's session and removes the mapping of
// the earlier id, as a resume does that brings the session back under a new one.
func resumedAs(t *testing.T, r Registering, id string) {
	t.Helper()
	launch, err := workspace.ReadLaunchRecordStrict(r.Root, r.DispatchID)
	must(t, err)
	launch.SessionID = id
	must(t, workspace.WriteLaunchRecord(r.Root, launch))
	must(t, workspace.DeleteSessionMapping(r.Root, r.SessionID))
}

// A session that moved to another instance while Compose runs keeps the mapping it
// has there, whether Compose was about to remove the old one or puts it back.
func TestOneSession_LeavesAMovedMappingAlone(t *testing.T) {
	r := registered(t)
	must(t, EndHold(t.Context(), r.ending(t)))
	third := r
	third.SessionID = "33333333-3333-4333-8333-333333333333"
	must(t, Register(t.Context(), third))
	must(t, EndHold(t.Context(), third.ending(t)))
	must(t, Register(t.Context(), second(r)))
	moved := []string{r.SessionID, third.SessionID}
	eachWrite(t, func(n int, write func() error) error {
		err := write()
		if n > 1 {
			must(t, err)
			return errDisk
		}
		for _, id := range moved {
			must(t, workspace.WriteSessionMapping(r.Root, workspace.SessionMapping{
				SessionID: id, DispatchID: secondDispatch, InstancePath: filepath.Join(r.Root, "ws+b"), InstanceName: "ws+b",
			}))
		}
		return err
	})
	if err := Compose(t.Context(), second(r).composing()); !errors.Is(err, errDisk) {
		t.Fatalf("Compose gave %v, want the failed write", err)
	}
	for _, id := range moved {
		if m, err := workspace.ReadSessionMapping(r.Root, id); err != nil || m.DispatchID != secondDispatch {
			t.Errorf("session %s has the mapping %+v (%v), want the other instance's", id, m, err)
		}
	}
}

// A session that a resume gave a new id is launched under that one: the old id is
// refused as any other is, and the new one keeps what a person gave the session.
func TestOneSession_AfterAResumeWithANewID(t *testing.T) {
	r := registered(t)
	composedAndChanged(t, r)
	must(t, EndHold(t.Context(), r.ending(t)))
	resumedAs(t, r, secondSession)

	err := Register(t.Context(), r)
	wantReason(t, err, clidoc.ReasonInstanceUsed)
	if err == nil || !strings.Contains(err.Error(), "session "+secondSession+" was launched") {
		t.Errorf("the refusal doesn't name the id the session has now: %v", err)
	}
	must(t, Register(t.Context(), second(r)))
	must(t, Compose(t.Context(), second(r).composing()))
	wantLevel(t, r, authority.Autonomous)
}

// The old id is refused as well while the launch's own records still name it and
// the new one has a session mapping.
func TestOneSession_AfterAResumeTheRecordsDontShow(t *testing.T) {
	refused := func(t *testing.T, r Registering, call func() error) {
		t.Helper()
		before := tree(t, r.Root)
		err := call()
		wantReason(t, err, clidoc.ReasonInstanceUsed)
		want := "session " + secondSession + " was launched in " + r.Instance + " already; prepare a new instance for another session"
		if err == nil || !strings.HasSuffix(err.Error(), want) {
			t.Errorf("the refusal is %v, want %s", err, want)
		}
		wantTree(t, r.Root, before)
	}
	composed := func(t *testing.T) Registering {
		t.Helper()
		r := registered(t)
		must(t, Compose(t.Context(), r.composing()))
		m, err := workspace.ReadSessionMapping(r.Root, r.SessionID)
		must(t, err)
		m.SessionID = secondSession
		must(t, workspace.WriteSessionMapping(r.Root, m))
		return r
	}
	t.Run("the resume was cut short", func(t *testing.T) {
		r := composed(t)
		refused(t, r, func() error { return Compose(t.Context(), r.composing()) })
		must(t, EndHold(t.Context(), r.ending(t)))
		refused(t, r, func() error { return Register(t.Context(), r) })
	})
	t.Run("a removal pass took the launch record", func(t *testing.T) {
		r := composed(t)
		must(t, workspace.DeleteSessionMapping(r.Root, r.SessionID))
		path, err := workspace.LaunchRecordPath(r.Root, r.DispatchID)
		must(t, err)
		must(t, os.Remove(path))
		refused(t, r, func() error { return Compose(t.Context(), r.composing()) })
		must(t, EndHold(t.Context(), r.ending(t)))
		refused(t, r, func() error { return Register(t.Context(), r) })
	})
}

// A record that says which session was launched and can't be read refuses every
// session, and nothing is written.
func TestOneSession_ARecordNobodyCanRead(t *testing.T) {
	record, err := workspace.LaunchRecordPath("", holderDispatch)
	must(t, err)
	entry := filepath.Join(workspace.LineageDir(""), holderDispatch+".json")
	for name, tc := range map[string]struct{ path, text string }{
		"the launch record":                 {record, "{"},
		"the lineage entry":                 {entry, "{"},
		"the lineage entry of a later niwa": {entry, `{"schema":"niwa.lineage.entry/v9","dispatch_id":"` + holderDispatch + `"}`},
	} {
		path := tc.path
		t.Run(name, func(t *testing.T) {
			r := registered(t)
			must(t, Compose(t.Context(), r.composing()))
			launch, err := workspace.LaunchRecordPath(r.Root, r.DispatchID)
			must(t, err)
			must(t, os.Remove(launch))
			must(t, os.WriteFile(filepath.Join(r.Root, path), []byte(tc.text), 0o600))
			before := tree(t, r.Root)
			for who, err := range map[string]error{
				"the same session, registered": Register(t.Context(), r),
				"the same session, composed":   Compose(t.Context(), r.composing()),
				"another session":              Register(t.Context(), second(r)),
			} {
				wantReason(t, err, "")
				if err == nil || !strings.Contains(err.Error(), "niwa can't read "+filepath.Join(r.Root, path)+", the record of the session launched in "+r.Instance+" (") {
					t.Errorf("%s: %v", who, err)
				}
			}
			wantTree(t, r.Root, before)
		})
	}
}

// However a launched session's start failed, the same program registers and
// composes it again, and what a person gave it stays.
func TestOneSession_AgainAfterAFailedStart(t *testing.T) {
	for name, between := range map[string]func(t *testing.T, r Registering){
		"it never started, or ended at once": func(*testing.T, Registering) {},
		"its hold was ended":                 func(t *testing.T, r Registering) { must(t, EndHold(t.Context(), r.ending(t))) },
		"the program died with the hold on, and its files are left": func(t *testing.T, r Registering) {
			must(t, WritePending(r.Instance))
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := registered(t)
			composedAndChanged(t, r)
			between(t, r)
			// What a new process has is the values, and none of the first one's.
			again := Registering{
				Root: r.Root, Instance: r.Instance, SessionID: r.SessionID, DispatchID: r.DispatchID, CallerKey: r.CallerKey,
				Agent: r.Agent, Program: r.Program, CopyID: r.CopyID,
			}
			must(t, Register(t.Context(), again))
			must(t, Compose(t.Context(), again.composing()))
			wantHold(t, again)
			wantLevel(t, r, authority.Autonomous)
		})
	}
}

// Wherever the first launch of an instance stops, a second session gets in only
// when no record names the first, and then the first one's mapping is gone once
// the second is launched. An authority record is never there without a record
// that says whose it is.
func TestOneSession_AtEachStopOfTheFirstLaunch(t *testing.T) {
	for n := 1; n <= 5; n++ {
		for _, did := range []bool{false, true} {
			t.Run(fmt.Sprintf("write %d, made %v", n, did), func(t *testing.T) {
				r := registered(t)
				killedAt(t, n, did, func() error { return Compose(t.Context(), r.composing()) })
				must(t, EndHold(t.Context(), r.ending(t)))
				owner, _, err := workspace.AuthorityRecordSession(r.Root, r.DispatchID)
				must(t, err)
				_, haveRecord, err := workspace.ReadAuthorityRecord(r.Instance)
				must(t, err)
				if haveRecord && owner != holderSession {
					t.Errorf("there is an authority record, and its session is %q", owner)
				}
				err = Register(t.Context(), second(r))
				if n > 1 || did {
					wantReason(t, err, clidoc.ReasonInstanceUsed)
					must(t, Register(t.Context(), r))
					must(t, Compose(t.Context(), r.composing()))
					return
				}
				must(t, err)
				must(t, Compose(t.Context(), second(r).composing()))
				if ids := mapped(t, r); len(ids) != 1 || ids[0] != secondSession {
					t.Errorf("the instance's sessions are %v", ids)
				}
			})
		}
	}
}

// Wherever the launch of a session stops in an instance where another was
// registered and never launched, the launch record is there only when that one's
// mapping is gone, and composing again ends the same way.
func TestOneSession_AtEachStopAfterAnUnlaunchedOne(t *testing.T) {
	for n := 1; n <= 6; n++ {
		for _, did := range []bool{false, true} {
			t.Run(fmt.Sprintf("write %d, made %v", n, did), func(t *testing.T) {
				r := registered(t)
				must(t, EndHold(t.Context(), r.ending(t)))
				r = second(r)
				must(t, Register(t.Context(), r))
				if ids := mapped(t, r); len(ids) != 2 {
					t.Fatalf("before the launch the instance's sessions are %v", ids)
				}
				killedAt(t, n, did, func() error { return Compose(t.Context(), r.composing()) })
				if owner, _, err := workspace.AuthorityRecordSession(r.Root, r.DispatchID); err != nil || owner != "" && len(mapped(t, r)) != 1 {
					t.Errorf("session %q is launched, %v, and the instance's sessions are %v", owner, err, mapped(t, r))
				}
				must(t, Compose(t.Context(), r.composing()))
				if ids := mapped(t, r); len(ids) != 1 || ids[0] != secondSession {
					t.Errorf("the instance's sessions are %v", ids)
				}
				wantLevel(t, r, authority.Strict)
			})
		}
	}
}

// killedAt runs call, a Compose, and has the process die at write n, after it when
// did.
func killedAt(t *testing.T, n int, did bool, call func() error) {
	t.Helper()
	killed := false
	eachWrite(t, func(i int, write func() error) error {
		if i != n || killed {
			return write()
		}
		killed = true
		if did {
			must(t, write())
		}
		panic(errDisk)
	})
	defer func() {
		if r := recover(); r != nil && !errors.Is(r.(error), errDisk) {
			panic(r)
		}
		if !killed {
			t.Fatalf("the call never got to write %d", n)
		}
	}()
	_ = call()
}
