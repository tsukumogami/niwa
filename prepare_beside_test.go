package niwa

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/launchreg"
	"github.com/tsukumogami/niwa/internal/testutil/fixturews"
)

// prepareIn is what PrepareInstance needs in the fixture's workspace. Until the
// test ends no agent is above this process, and it runs in the folder that holds
// the workspace, since the checkout can be in an instance of niwa's.
func prepareIn(t *testing.T, w *fixturews.Workspace) PrepareOptions {
	t.Helper()
	t.Cleanup(callerplace.StubAncestry(func() callerplace.AncestryVerdict { return callerplace.AncestryVerdict{} }))
	t.Chdir(filepath.Dir(w.Root))
	program, err := os.Executable()
	must(t, err)
	return PrepareOptions{WorkspaceRoot: w.Root, NiwaPath: program, Env: os.Environ()}
}

// PrepareInstance changes nothing another call answers, wherever in the create
// the other call comes. The create is held where it writes its pending marker,
// before and after the rest of the instance, and every call is made at each. Two
// at once are TestTwoPreparesAtOnce's.
func TestPrepareInstanceBesideEveryCall(t *testing.T) {
	w := inside(t)
	opts, ctx := prepareIn(t, w), t.Context()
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
	for _, s := range []fixturews.Session{w.Running, w.Stopped} {
		recordSteps(t, s)
	}
	names := []string{"PrepareInstance", "RegisterSession", "ComposeLaunch", "ConfirmHooks", "EndHold"} // TestRegisteringAndEndingBesideEveryCall
	each := func(use func(what string, call func() (string, error))) {
		for name, call := range calls {
			for _, s := range []fixturews.Session{w.Running, w.Stopped} {
				use(name+" on "+s.Instance, func() (string, error) { return call(s) })
			}
		}
	}
	for name := range calls {
		names = append(names, name)
	}
	overlapsEvery(t, names)

	alone := map[string]string{}
	each(func(what string, call func() (string, error)) {
		doc, err := call()
		must(t, err)
		alone[what] = doc
	})
	held, goOn := make(chan struct{}), make(chan struct{})
	swap(t, &launchreg.MarkerClock, func() time.Time {
		held <- struct{}{}
		<-goOn
		return time.Now()
	})
	var inst *PreparedInstance
	var err error
	var prepare sync.WaitGroup
	prepare.Go(func() { inst, err = PrepareInstance(context.WithoutCancel(ctx), opts) })
	for _, at := range []string{"before the instance", "after it"} {
		select {
		case <-held:
		case <-time.After(time.Minute):
			t.Fatal("PrepareInstance never wrote its marker")
		}
		each(func(what string, call func() (string, error)) {
			if doc, err := call(); err != nil || doc != alone[what] {
				t.Errorf("%s, %s gave %v and\n%s\nand alone\n%s", at, what, err, doc, alone[what])
			}
		})
		goOn <- struct{}{}
	}
	prepare.Wait()
	must(t, err)
	if _, err := os.Stat(inst.Path); err != nil {
		t.Error(err)
	}
}
