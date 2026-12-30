package niwa

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/launchreg"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/testutil/fixturews"
	"github.com/tsukumogami/niwa/internal/workspace"
)

const besideSession = "44444444-4444-4444-8444-444444444444"

// registrable is an instance named name in the fixture's workspace as
// PrepareInstance would return it, with no agent above this process and none of
// the person's processes in the list until the test ends.
func registrable(t *testing.T, w *fixturews.Workspace, name, dispatchID string) *PreparedInstance {
	t.Helper()
	t.Cleanup(callerplace.StubAncestry(func() callerplace.AncestryVerdict { return callerplace.AncestryVerdict{} }))
	swap(t, &launchreg.ListProcesses, func(context.Context, string) *removal.Listing { return &removal.Listing{} })
	dir := w.AddInstance(t, w.Root, name)
	return &PreparedInstance{Name: name, Path: dir, made: &made{
		root: w.Root, path: dir, dispatchID: dispatchID, callerKey: strings.Repeat("ab", 32),
		launch: &launching{program: "/bin/claude", shell: "/bin/sh", record: workspace.LaunchRecord{Agent: "claude"}},
	}}
}

// besideOptions and besideEnding are one program's registration of
// besideSession in inst and the end of its hold.
func besideOptions() RegisterOptions {
	return RegisterOptions{SessionID: besideSession, Holder: Holder{Program: "a.program", CopyID: "copy-1"}}
}

func besideEnding(inst *PreparedInstance) EndHoldOptions {
	return EndHoldOptions{InstancePath: inst.Path, SessionID: besideSession, Holder: besideOptions().Holder}
}

// While a session is registered, while its launch is composed, and while its
// hold is ended, every other call
// gives what it gives alone on another instance, and on the same one says that
// the lock is held. Each of the three is held where it has the instance's lock.
func TestRegisteringAndEndingBesideEveryCall(t *testing.T) {
	w := inside(t)
	ctx := t.Context()
	inst := registrable(t, w, "ws+beside", "0a0a0a0a-0a0a-4a0a-8a0a-0a0a0a0a0a0a")
	calls := map[string]func(fixturews.Session) (string, error){
		"CallerStanding": func(fixturews.Session) (string, error) {
			return fmt.Sprintf("%+v", CallerStanding(w.Root, ClaimNone)), nil
		},
		"ListSessions": func(fixturews.Session) (string, error) {
			l, err := ListSessions(ctx, SessionsOptions{})
			if err != nil {
				return "", err
			}
			var doc strings.Builder
			err = l.WriteJSON(&doc)
			return doc.String(), err
		},
		"LockInstance": func(s fixturews.Session) (string, error) {
			l, err := LockInstance(s.Dir, "overlap")
			l.Release()
			return "", err
		},
		"SessionAuthority": func(s fixturews.Session) (string, error) { return standing(ctx, s, "merge-pr", "close") },
		"ReadLaunchRecords": func(s fixturews.Session) (string, error) {
			l, err := ReadLaunchRecords(ctx, s.Root)
			return fmt.Sprintf("%+v", l), err
		},
		"RemovalVerdict": func(s fixturews.Session) (string, error) { return asked(ctx, s, nil) },
		"ReadGateRecord": func(s fixturews.Session) (string, error) { return recorded(ctx, s.ID) },
	}
	// A start of another held session, both of whose hooks have reported. Each
	// call confirms a launch of its own.
	const confirmedSession = "77777777-7777-4777-8777-777777777777"
	other := registrable(t, w, "ws+confirmed", "0d0d0d0d-0d0d-4d0d-8d0d-0d0d0d0d0d0d")
	opts := besideOptions()
	opts.SessionID = confirmedSession
	_, err := RegisterSession(ctx, other, opts)
	must(t, err)
	startID := strings.Repeat("cd", 16)
	for _, p := range []launchreg.Place{launchreg.PlaceFolder, launchreg.PlaceLaunch} {
		must(t, launchreg.MarkStart(w.Root, other.Path, confirmedSession, startID, p))
	}
	calls["ConfirmHooks"] = func(fixturews.Session) (string, error) {
		return "", ConfirmHooks(ctx, &Launch{composed: &composed{made: other.made, sessionID: confirmedSession, startID: startID}})
	}
	for _, s := range []fixturews.Session{w.Running, w.Stopped} {
		recordSteps(t, s)
	}
	names := []string{"PrepareInstance", "RegisterSession", "ComposeLaunch", "EndHold"}
	for name := range calls {
		names = append(names, name)
	}
	overlapsEvery(t, names)

	held, goOn := make(chan struct{}), make(chan struct{})
	try := instancelock.TryFunc
	var hold string // the instance whose next lock is held, "" for none
	var mu sync.Mutex
	swap(t, &instancelock.TryFunc, func(instance, holder string) (func(), error) {
		release, err := try(instance, holder)
		mu.Lock()
		stay := err == nil && instance == hold
		if stay {
			hold = ""
		}
		mu.Unlock()
		if stay {
			held <- struct{}{}
			<-goOn
		}
		return release, err
	})

	var reg *Registration
	for _, step := range []struct {
		name string
		do   func() error
	}{
		{"RegisterSession", func() (err error) { reg, err = RegisterSession(ctx, inst, besideOptions()); return err }},
		{"ComposeLaunch", func() error { _, err := ComposeLaunch(ctx, reg); return err }},
		{"EndHold", func() error { return EndHold(ctx, besideEnding(inst)) }},
	} {
		// Once it is registered, the session is in the listing.
		alone := map[string]string{}
		for name, call := range calls {
			for _, s := range []fixturews.Session{w.Running, w.Stopped} {
				doc, err := call(s)
				must(t, err)
				alone[name+s.Dir] = doc
			}
		}
		hold = inst.Path
		var err error
		var running sync.WaitGroup
		running.Go(func() { err = step.do() })
		select {
		case <-held:
		case <-time.After(time.Minute):
			t.Fatalf("%s never took the instance's lock", step.name)
		}
		for name, call := range calls {
			for _, s := range []fixturews.Session{w.Running, w.Stopped} {
				if doc, err := call(s); err != nil || doc != alone[name+s.Dir] {
					t.Errorf("beside %s, %s on %s gave %v and\n%s\nand alone\n%s", step.name, name, s.Instance, err, doc, alone[name+s.Dir])
				}
			}
		}
		// On the same instance the lock says no, to these two as well.
		if l, err := LockInstance(inst.Path, "overlap"); !errors.Is(err, ErrLockHeld) {
			l.Release()
			t.Errorf("beside %s, the instance's lock gave %v", step.name, err)
		}
		if _, err := RegisterSession(ctx, inst, besideOptions()); !errors.Is(err, ErrLockHeld) {
			t.Errorf("beside %s, a second registration gave %v", step.name, err)
		}
		if err := EndHold(ctx, besideEnding(inst)); !errors.Is(err, ErrLockHeld) {
			t.Errorf("beside %s, the end of the hold gave %v", step.name, err)
		}
		if step.name != "RegisterSession" {
			if _, err := ComposeLaunch(ctx, reg); !errors.Is(err, ErrLockHeld) {
				t.Errorf("beside %s, composing gave %v", step.name, err)
			}
		} else {
			if _, err := PrepareInstance(ctx, prepareIn(t, w)); err != nil {
				t.Errorf("beside a registration, PrepareInstance gave %v", err)
			}
		}
		goOn <- struct{}{}
		running.Wait()
		must(t, err)
	}
	if h, err := launchreg.ReadHolder(w.Root, besideSession); err != nil || h.Holds() || h.ReleasedAt == nil {
		t.Errorf("after them the record is %+v, %v", h, err)
	}
}
