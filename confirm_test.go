package niwa_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa"
	"github.com/tsukumogami/niwa/internal/launchreg"
)

const (
	folderPlace = "the one in the settings of the folder it starts in"
	launchPlace = "the one in the launch's settings file"
)

// mark leaves the marks of the start hooks loaded from places in a start.
func (w *launchFixture) mark(t *testing.T, startID string, places ...launchreg.Place) {
	t.Helper()
	for _, p := range places {
		must(t, launchreg.MarkStart(w.root, heldSession, startID, p))
	}
}

// refused fails unless err is hooks-not-confirmed and names the places missing
// and no other.
func refused(t *testing.T, err error, missing ...string) {
	t.Helper()
	if err == nil {
		t.Error("the start is confirmed")
		return
	}
	if r := reasonOf(t, "ConfirmHooks", err); r != "hooks-not-confirmed" {
		t.Errorf("the reason is %s: %v", r, err)
	}
	for _, place := range []string{folderPlace, launchPlace} {
		want := false
		for _, m := range missing {
			want = want || m == place
		}
		if strings.Contains(err.Error(), place) != want {
			t.Errorf("the message names %q: %v, want %v: %v", place, !want, want, err)
		}
	}
}

// waiting is a context that calls then when a call first waits on it.
type waiting struct {
	context.Context
	then func()
}

func (c *waiting) Done() <-chan struct{} {
	if f := c.then; f != nil {
		c.then = nil
		f()
	}
	return c.Context.Done()
}

// A start is confirmed by both marks of that start, and by nothing less.
func TestConfirmHooksNeedsBothMarks(t *testing.T) {
	if niwa.ConfirmWithin() != 30*time.Second {
		t.Errorf("the call waits %s, want 30 seconds", niwa.ConfirmWithin())
	}
	w := launchHere(t, recordedKind{name: "skips"})
	earlier := w.start(t)
	w.mark(t, earlier.StartID, launchreg.PlaceFolder, launchreg.PlaceLaunch)
	must(t, niwa.ConfirmHooks(t.Context(), earlier))

	o := w.again(earlier)
	o.NotStarted, o.Task = true, w.task
	compose := func(t *testing.T) *niwa.Launch {
		t.Helper()
		l, err := niwa.ComposeResume(t.Context(), o)
		must(t, err)
		return l
	}
	for name, c := range map[string]struct {
		left    []launchreg.Place
		missing []string
	}{
		"only an earlier start's":  {nil, []string{folderPlace, launchPlace}},
		"the folder's":             {[]launchreg.Place{launchreg.PlaceFolder}, []string{launchPlace}},
		"the launch's":             {[]launchreg.Place{launchreg.PlaceLaunch}, []string{folderPlace}},
		"both":                     {[]launchreg.Place{launchreg.PlaceFolder, launchreg.PlaceLaunch}, nil},
		"both, in another session": {nil, []string{folderPlace, launchPlace}},
	} {
		t.Run(name, func(t *testing.T) {
			marked := func(t *testing.T) *niwa.Launch {
				t.Helper()
				l := compose(t)
				w.mark(t, l.StartID, c.left...)
				if strings.Contains(name, "another session") {
					for _, p := range []string{"folder", "launch"} {
						w.write(t, "work/.niwa-launch/starts/11111111-1111-4111-8111-111111111111."+l.StartID+"."+p, "", 0o600)
					}
				}
				return l
			}
			t.Run("until its limit", func(t *testing.T) {
				l := marked(t)
				defer niwa.SetConfirmWithin(time.Millisecond)()
				check(t, niwa.ConfirmHooks(context.Background(), l), c.missing)
			})
			t.Run("until the context ends", func(t *testing.T) {
				l, late := marked(t), marked(t)
				ctx, cancel := context.WithCancel(t.Context())
				check(t, niwa.ConfirmHooks(&waiting{ctx, cancel}, l), c.missing)
				check(t, niwa.ConfirmHooks(ctx, late), c.missing)
			})
		})
	}

	t.Run("written while it waits", func(t *testing.T) {
		l := compose(t)
		w.mark(t, l.StartID, launchreg.PlaceLaunch)
		waited := false
		err := niwa.ConfirmHooks(&waiting{t.Context(), func() {
			waited = true
			w.mark(t, l.StartID, launchreg.PlaceFolder)
		}}, l)
		if err != nil || !waited {
			t.Errorf("the call gives %v, having waited: %v", err, waited)
		}
	})
}

func check(t *testing.T, err error, missing []string) {
	t.Helper()
	if len(missing) == 0 {
		must(t, err)
		return
	}
	refused(t, err, missing...)
}

// Only a launch a compose call returned in this process can be confirmed.
func TestConfirmHooksTakesNoOtherLaunch(t *testing.T) {
	w := launchHere(t, recordedKind{name: "skips"})
	l := w.start(t)
	w.mark(t, l.StartID, launchreg.PlaceFolder, launchreg.PlaceLaunch)
	same := &niwa.Launch{
		Dir: l.Dir, Program: l.Program, Args: l.Args, Env: l.Env, FirstMessage: l.FirstMessage, Settings: l.Settings,
		PermissionMode: l.PermissionMode, Model: l.Model, PermissionModeFrom: l.PermissionModeFrom,
		PluginDirs: l.PluginDirs, DispatchID: l.DispatchID, StartID: l.StartID,
	}
	data, err := json.Marshal(l)
	must(t, err)
	var read niwa.Launch
	must(t, json.Unmarshal(data, &read))
	for name, other := range map[string]*niwa.Launch{"no launch": nil, "one put together": same, "one read back": &read} {
		if err := niwa.ConfirmHooks(t.Context(), other); err == nil {
			t.Errorf("%s is confirmed", name)
		} else if r := reasonOf(t, "ConfirmHooks", err); r != "failed" {
			t.Errorf("%s gives %s: %v", name, r, err)
		}
	}
	passedOn := *l
	must(t, niwa.ConfirmHooks(t.Context(), &passedOn))
}

// The marks of a launch's first start are there for a second one too, so a
// launch gets one answer.
func TestConfirmHooksAnswersALaunchOnce(t *testing.T) {
	for name, places := range map[string][]launchreg.Place{
		"confirmed":     {launchreg.PlaceFolder, launchreg.PlaceLaunch},
		"not confirmed": {launchreg.PlaceFolder},
	} {
		t.Run(name, func(t *testing.T) {
			w := launchHere(t, recordedKind{name: "skips"})
			l := w.start(t)
			passedOn := *l
			w.mark(t, l.StartID, places...)
			ended, end := context.WithCancel(t.Context())
			end()
			if err := niwa.ConfirmHooks(ended, l); (err == nil) != (name == "confirmed") {
				t.Fatalf("the first call gives %v", err)
			}
			w.mark(t, l.StartID, launchreg.PlaceFolder, launchreg.PlaceLaunch)
			usedUp(t, l, &passedOn)
		})
	}
	// The program's own context can end the wait, and that's an answer too.
	t.Run("cut off by the caller", func(t *testing.T) {
		w := launchHere(t, recordedKind{name: "skips"})
		l := w.start(t)
		ctx, cancel := context.WithCancel(t.Context())
		if err := niwa.ConfirmHooks(&waiting{ctx, cancel}, l); err == nil {
			t.Fatal("a start with no mark is confirmed")
		} else if r := reasonOf(t, "ConfirmHooks", err); r != "hooks-not-confirmed" {
			t.Fatalf("the call cut off gives %s: %v", r, err)
		}
		w.mark(t, l.StartID, launchreg.PlaceFolder, launchreg.PlaceLaunch)
		usedUp(t, l)
	})
	t.Run("two calls at once", func(t *testing.T) {
		w := launchHere(t, recordedKind{name: "skips"})
		l := w.start(t)
		w.mark(t, l.StartID, launchreg.PlaceFolder, launchreg.PlaceLaunch)
		answers := make(chan error, 2)
		for range 2 {
			go func() { answers <- niwa.ConfirmHooks(t.Context(), l) }()
		}
		if a, b := <-answers, <-answers; (a == nil) == (b == nil) {
			t.Errorf("the calls give %v and %v, want one confirmed", a, b)
		}
	})
}

// usedUp checks that no copy of a launch is confirmed again, and that the
// refusal says to end what was started from it before composing again.
func usedUp(t *testing.T, launches ...*niwa.Launch) {
	t.Helper()
	for i, l := range launches {
		if err := niwa.ConfirmHooks(t.Context(), l); err == nil {
			t.Errorf("launch %d is confirmed a second time", i)
		} else if r := reasonOf(t, "ConfirmHooks", err); r != "failed" || !strings.Contains(err.Error(), "End every process started from it, then compose again") {
			t.Errorf("launch %d gives %s: %v", i, r, err)
		}
	}
}

// Marks in a folder others can reach are worth nothing: neither call uses it.
func TestConfirmHooksRefusesASharedFolder(t *testing.T) {
	for name, spoil := range map[string]func(t *testing.T, dir string){
		"a link": func(t *testing.T, dir string) {
			elsewhere := filepath.Join(t.TempDir(), "elsewhere")
			must(t, os.Rename(dir, elsewhere))
			must(t, os.Symlink(elsewhere, dir))
		},
		"written by others": func(t *testing.T, dir string) { must(t, os.Chmod(dir, 0o777)) },
	} {
		t.Run(name, func(t *testing.T) {
			w := launchHere(t, recordedKind{name: "skips"})
			l := w.start(t)
			w.mark(t, l.StartID, launchreg.PlaceFolder, launchreg.PlaceLaunch)
			spoil(t, w.store("starts"))
			if launchreg.MarkStart(w.root, heldSession, l.StartID, launchreg.PlaceFolder) == nil {
				t.Error("the folder takes a mark")
			}
			if err := niwa.ConfirmHooks(t.Context(), l); err == nil {
				t.Error("the start is confirmed")
			} else if r := reasonOf(t, "ConfirmHooks", err); r != "failed" {
				t.Errorf("the reason is %s: %v", r, err)
			}
			before := w.files(t)
			o := w.again(l)
			o.NotStarted = true
			if _, err := niwa.ComposeResume(t.Context(), o); err == nil {
				t.Error("a start is composed that could never be confirmed")
			} else if r := reasonOf(t, "ComposeResume", err); r != "failed" {
				t.Errorf("the reason is %s: %v", r, err)
			}
			if paths := changed(before, w.files(t)); len(paths) > 0 {
				t.Errorf("the refused call changed %q", paths)
			}
		})
	}
}

// A compose clears marks more than an hour old, and a refused one clears none.
func TestConfirmHooksOldMarksGo(t *testing.T) {
	w := launchHere(t, recordedKind{name: "skips"})
	reg, err := niwa.RegisterSession(t.Context(), w.prepare(t), niwa.RegisterOptions{SessionID: heldSession, Holder: example})
	must(t, err)
	const old, recent = "0123456789abcdef0123456789abcdef", "fedcba9876543210fedcba9876543210"
	plant := func() {
		t.Helper()
		for id, age := range map[string]time.Duration{old: 61 * time.Minute, recent: 59 * time.Minute} {
			w.mark(t, id, launchreg.PlaceFolder)
			at := time.Now().Add(-age)
			must(t, os.Chtimes(w.store("starts", heldSession+"."+id+".folder"), at, at))
		}
	}
	left := func(when string, oldToo bool) {
		t.Helper()
		if is := isThere(w.store("starts", heldSession+"."+old+".folder")); is != oldToo {
			t.Errorf("after %s the old mark is there: %v", when, is)
		}
		if !isThere(w.store("starts", heldSession+"."+recent+".folder")) {
			t.Errorf("after %s the mark of less than an hour is gone", when)
		}
	}

	plant()
	l, err := niwa.ComposeLaunch(t.Context(), reg)
	must(t, err)
	left("a first start", false)

	plant()
	if _, err := niwa.ComposeResume(t.Context(), w.again(l)); err == nil {
		t.Fatal("a session with no conversation is resumed")
	}
	left("a refused resume", true)
	w.converse(t, l.Dir)
	_, err = niwa.ComposeResume(t.Context(), w.again(l))
	must(t, err)
	left("a resume", false)

	plant()
	must(t, os.Rename(l.Dir, l.Dir+"-gone"))
	if _, err := niwa.ComposeLaunch(t.Context(), reg); err == nil {
		t.Fatal("a start in a folder that's gone is composed")
	}
	left("a refused first start", true)
}

// A session isn't started in a folder whose settings lack the start hook: its
// start could never be confirmed. Putting it back is what the message says.
func TestConfirmHooksNeedsTheFoldersHook(t *testing.T) {
	for _, folder := range []string{"the instance", "a clone", "a worktree"} {
		t.Run(folder, func(t *testing.T) {
			w := launchHere(t, recordedKind{name: "skips"})
			l := w.start(t)
			in := l.Dir
			switch folder {
			case "a clone":
				in = filepath.Join(l.Dir, "all", "app")
			case "a worktree":
				in = w.worktree(t, l.Dir)
			}
			w.converse(t, in)
			w.trust(t, in)
			settings := settingsIn(in, in == l.Dir)
			whole := contents(t, settings)
			var doc map[string]any
			must(t, json.Unmarshal(whole, &doc))
			delete(doc["hooks"].(map[string]any), "SessionStart")
			without, err := json.Marshal(doc)
			must(t, err)
			must(t, os.WriteFile(settings, without, 0o600))

			before := w.files(t)
			_, err = niwa.ComposeResume(t.Context(), w.again(l))
			if err == nil {
				t.Fatal("the session is resumed")
			}
			if r := reasonOf(t, "ComposeResume", err); r != "hooks-missing" || !strings.Contains(err.Error(), in) || !strings.Contains(err.Error(), "install it with") && !strings.Contains(err.Error(), "install them with") {
				t.Errorf("the reason is %s: %v", r, err)
			}
			if paths := changed(before, w.files(t)); len(paths) > 0 {
				t.Errorf("the refused call changed %q", paths)
			}
			w.dir = l.Dir
			if folder == "a worktree" {
				id := filepath.Base(in)
				w.quiet(t, "worktree", "apply", id[strings.LastIndex(id, "-")+1:])
			} else {
				w.quiet(t, "apply")
			}
			again, err := niwa.ComposeResume(t.Context(), w.again(l))
			must(t, err)
			w.mark(t, again.StartID, launchreg.PlaceLaunch)
			ended, end := context.WithCancel(t.Context())
			end()
			err = niwa.ConfirmHooks(ended, again)
			refused(t, err, folderPlace)
			if err != nil && !strings.Contains(err.Error(), in) {
				t.Errorf("the message doesn't name the folder: %v", err)
			}
			again, err = niwa.ComposeResume(t.Context(), w.again(l))
			must(t, err)
			w.mark(t, again.StartID, launchreg.PlaceFolder, launchreg.PlaceLaunch)
			must(t, niwa.ConfirmHooks(t.Context(), again))
		})
	}
}

// worktree has niwa make a worktree of an instance's app repository.
func (w *launchFixture) worktree(t *testing.T, instance string) string {
	t.Helper()
	was := w.dir
	w.dir = instance
	defer func() { w.dir = was }()
	w.quiet(t, "worktree", "create", "app", "a branch of its own")
	made := worktrees(t, instance)
	if len(made) != 1 {
		t.Fatalf("the instance's worktrees are %q", made)
	}
	return made[0]
}

// trust has Claude Code trust a folder.
func (w *launchFixture) trust(t *testing.T, dir string) {
	t.Helper()
	data, err := json.Marshal(map[string]any{"projects": map[string]any{dir: map[string]any{"hasTrustDialogAccepted": true}}})
	must(t, err)
	w.write(t, "home/.claude.json", string(data), 0o600)
}
