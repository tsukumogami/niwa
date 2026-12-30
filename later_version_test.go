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
	"testing"

	"github.com/tsukumogami/niwa/internal/launchreg"
	"github.com/tsukumogami/niwa/internal/testutil/fixturews"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// A session-state file of the version after the newest one niwa writes is a
// later niwa's. The read a change starts with says so by that version's name.
// ReadSessionState refuses the file too, but says only which versions it takes,
// so the name is held where niwa gives it. No call of the library changes the
// file or puts another beside it.
func TestALaterSessionStateIsLeftAsItIs(t *testing.T) {
	// Publishing this version makes the next one the later one.
	const later = "niwa.session-state/v3"
	w := inside(t)
	s, ctx := w.Stopped, t.Context()
	path := fixturews.SessionStatePath(s)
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

	compose := func(instance, dispatchID, session string) (*Launch, error) {
		opts := besideOptions()
		opts.SessionID = session
		reg, err := RegisterSession(ctx, registrable(t, w, instance, dispatchID), opts)
		if err != nil {
			return nil, err
		}
		return ComposeLaunch(ctx, reg)
	}
	calls := map[string]func() error{
		"RegisterSession": func() error {
			_, err := RegisterSession(ctx, registrable(t, w, "ws+registered", "0a0a0a0a-0a0a-4a0a-8a0a-0a0a0a0a0a0a"), besideOptions())
			return err
		},
		"ComposeLaunch": func() error {
			_, err := compose("ws+composed", "0c0c0c0c-0c0c-4c0c-8c0c-0c0c0c0c0c0c", "66666666-6666-4666-8666-666666666666")
			return err
		},
		"ConfirmHooks": func() error {
			const session = "77777777-7777-4777-8777-777777777777"
			l, err := compose("ws+confirmed", "0d0d0d0d-0d0d-4d0d-8d0d-0d0d0d0d0d0d", session)
			if err != nil {
				return err
			}
			for _, p := range []launchreg.Place{launchreg.PlaceFolder, launchreg.PlaceLaunch} {
				must(t, launchreg.MarkStart(w.Root, l.composed.made.path, session, l.StartID, p))
			}
			return ConfirmHooks(ctx, l)
		},
		"EndHold": func() error {
			inst := registrable(t, w, "ws+ended", "0b0b0b0b-0b0b-4b0b-8b0b-0b0b0b0b0b0b")
			opts := besideOptions()
			opts.SessionID = "55555555-5555-4555-8555-555555555555"
			if _, err := RegisterSession(ctx, inst, opts); err != nil {
				return err
			}
			ending := besideEnding(inst)
			ending.SessionID = opts.SessionID
			return EndHold(ctx, ending)
		},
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
		"ReadGateRecord":  func() error { _, err := ReadGateRecord(ctx, s.ID); return err },
		"RemovalVerdict":  func() error { _, err := asked(ctx, s, nil); return err },
		"CallerStanding":  func() error { CallerStanding(w.Root, ClaimNone); return nil },
		"PrepareInstance": func() error { _, err := PrepareInstance(ctx, prepareIn(t, w)); return err },
	}
	if called, all := slices.Sorted(maps.Keys(calls)), ExportedCalls(t); !slices.Equal(called, all) {
		t.Errorf("the test makes the calls %q, and the package exports %q", called, all)
	}
	for name, call := range calls {
		if err := call(); err != nil {
			t.Errorf("%s returned %v", name, err)
		}
		if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, want) {
			t.Errorf("after %s the file reads as %v and\n%s\nwant\n%s", name, err, got, want)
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
