package niwa

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/launchreg"
	"github.com/tsukumogami/niwa/internal/testutil/fixturews"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// A session-state file of the version after the newest one niwa writes is a
// later niwa's. The read a change starts with says so by that version's name.
// ReadSessionState refuses the file too, but says only which versions it takes,
// so the name is held where niwa gives it. No call of the library changes the
// file or puts another beside it. The calls that start a session find such a
// file for that session too.
func TestALaterSessionStateIsLeftAsItIs(t *testing.T) {
	// Publishing this version makes the next one the later one.
	const later = "niwa.session-state/v3"
	w := inside(t)
	s, ctx := w.Stopped, t.Context()
	path := fixturews.SessionStatePath(s)
	const started = "77777777-7777-4777-8777-777777777777"
	startedPath := filepath.Join(filepath.Dir(path), started+filepath.Ext(path))
	body, err := os.ReadFile(path)
	must(t, err)
	// Whichever version niwa writes the fixture's file in.
	var stated struct {
		Schema string `json:"schema"`
	}
	must(t, json.Unmarshal(body, &stated))
	if stated.Schema == "" || stated.Schema == later {
		t.Fatalf("the fixture's session state states the version %q:\n%s", stated.Schema, body)
	}
	want := bytes.Replace(body, []byte(stated.Schema), []byte(later), 1)
	must(t, os.WriteFile(path, want, 0o600))
	wantStarted := bytes.ReplaceAll(want, []byte(s.ID), []byte(started))
	must(t, os.WriteFile(startedPath, wantStarted, 0o600))
	beside := func() []string {
		entries, err := os.ReadDir(filepath.Dir(path))
		must(t, err)
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		return names
	}
	names := beside()

	// PrepareInstance and ComposeResume refuse to run below an agent, which may run the tests.
	t.Cleanup(callerplace.StubAncestry(func() callerplace.AncestryVerdict {
		return callerplace.AncestryVerdict{Verdict: callerplace.AncestryNone}
	}))
	prepare := sync.OnceValues(func() (*PreparedInstance, error) {
		return PrepareInstance(ctx, PrepareOptions{
			WorkspaceRoot: w.Root, NiwaPath: "/bin/sh", Shell: "/bin/sh", Env: os.Environ(),
		})
	})
	holder := Holder{Program: "example-host", CopyID: "copy-1"}
	register := sync.OnceValues(func() (*Registration, error) {
		inst, err := prepare()
		if err != nil {
			return nil, err
		}
		return RegisterSession(ctx, inst, RegisterOptions{SessionID: started, Holder: holder})
	})

	calls := map[string]func() error{
		"ListSessions": func() error {
			_, err := ListSessions(ctx, SessionsOptions{Workspace: w.Root})
			return err
		},
		"LockInstance": func() error {
			l, err := LockInstance(s.Dir, "later version")
			l.Release()
			return err
		},
		"SessionAuthority": func() error { _, err := standing(ctx, s, "merge-pr", "close"); return err },
		"ReadLaunchRecords": func() error {
			_, err := ReadLaunchRecords(ctx, s.Root)
			return err
		},
		"RemovalVerdict":  func() error { _, err := asked(ctx, s, nil); return err },
		"CallerStanding":  func() error { CallerStanding(w.Root, ClaimNone); return nil },
		"PrepareInstance": func() error { _, err := prepare(); return err },
		"RegisterSession": func() error { _, err := register(); return err },
		"ComposeLaunch": func() error {
			reg, err := register()
			if err != nil {
				return err
			}
			_, err = ComposeLaunch(ctx, reg)
			return err
		},
		"ComposeResume": func() error {
			reg, err := register()
			if err != nil {
				return err
			}
			_, err = ComposeResume(ctx, ResumeOptions{
				InstancePath: reg.InstancePath, SessionID: started, NotStarted: true, Shell: "/bin/sh", Env: os.Environ(),
			})
			return err
		},
		"ConfirmHooks": func() error {
			reg, err := register()
			if err != nil {
				return err
			}
			l, err := ComposeLaunch(ctx, reg)
			if err != nil {
				return err
			}
			for _, place := range []launchreg.Place{launchreg.PlaceFolder, launchreg.PlaceLaunch} {
				if err := launchreg.MarkStart(w.Root, started, l.StartID, place); err != nil {
					return err
				}
			}
			return ConfirmHooks(ctx, l)
		},
		"EndHold": func() error {
			reg, err := register()
			if err != nil {
				return err
			}
			return EndHold(ctx, EndHoldOptions{InstancePath: reg.InstancePath, SessionID: started, Holder: holder})
		},
	}
	if called, all := slices.Sorted(maps.Keys(calls)), ExportedCalls(t); !slices.Equal(called, all) {
		t.Errorf("the test makes the calls %q, and the package exports %q", called, all)
	}
	// EndHold goes last: after it no call starts or confirms the session.
	order := slices.DeleteFunc(slices.Collect(maps.Keys(calls)), func(name string) bool { return name == "EndHold" })
	for _, name := range append(order, "EndHold") {
		if err := calls[name](); err != nil {
			t.Errorf("%s returned %v", name, err)
		}
		if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, want) {
			t.Errorf("after %s the file reads as %v and\n%s\nwant\n%s", name, err, got, want)
		}
		if got, err := os.ReadFile(startedPath); err != nil || !bytes.Equal(got, wantStarted) {
			t.Errorf("after %s the started session's file reads as %v and\n%s\nwant\n%s", name, err, got, wantStarted)
		}
		if got := beside(); !slices.Equal(got, names) {
			t.Errorf("after %s the files are %q, want %q", name, got, names)
		}
	}

	// Last, since a change may make its lock beside the file.
	_, err = workspace.UpdateSessionState(ctx, s.Root, s.ID, "a test", func(*workspace.SessionState) error { return nil })
	if !errors.Is(err, workspace.ErrSessionStateNewer) || !strings.Contains(err.Error(), later) {
		t.Errorf("a change was refused with %v, want a later version named %s", err, later)
	}
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, want) {
		t.Errorf("after a refused change the file reads as %v and\n%s\nwant\n%s", err, got, want)
	}
}
