package niwa_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa"
	"github.com/tsukumogami/niwa/internal/launchreg"
	"github.com/tsukumogami/niwa/internal/workspace"
)

const (
	folder = launchreg.PlaceFolder
	launch = launchreg.PlaceLaunch
)

// confirming is a registered session whose starts a test composes, and whose
// marks it plants in place of the hooks.
type confirming struct {
	w    *launchFixture
	inst *niwa.PreparedInstance
	reg  *niwa.Registration
}

func confirmHere(t *testing.T) *confirming {
	t.Helper()
	w, opts := prepareHere(t)
	inst, reg := registerHere(t, opts)
	return &confirming{w, inst, reg}
}

func (c *confirming) compose(t *testing.T) *niwa.Launch {
	t.Helper()
	l, err := niwa.ComposeLaunch(t.Context(), c.reg)
	must(t, err)
	return l
}

func (c *confirming) mark(t *testing.T, startID string, places ...launchreg.Place) {
	t.Helper()
	for _, p := range places {
		must(t, launchreg.MarkStart(c.w.root, c.inst.Path, registeredSession, startID, p))
	}
}

func (c *confirming) starts() string {
	return filepath.Join(workspace.LaunchDir(c.w.root), launchreg.StartsDirName)
}

// over is a context that has ended.
func over(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	return ctx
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

// A start is confirmed by both marks of that start and by nothing less, and the
// message names each hook whose mark is missing and no other. A person reads
// these messages, so they are here in full.
func TestConfirmHooks(t *testing.T) {
	c := confirmHere(t)
	earlier := c.compose(t)
	c.mark(t, earlier.StartID, folder, launch)
	must(t, niwa.ConfirmHooks(t.Context(), earlier))

	inFolder := "one in the settings of the folder it started in (" + c.inst.Path + ")"
	inLaunch := "one in the settings file niwa wrote for this start (" + earlier.Settings + ")"
	const first = "niwa: niwa couldn't confirm that its start hooks ran in this Claude Code session, so the session shouldn't be used. "
	for _, test := range []struct {
		left []launchreg.Place
		want string // with %s for how long the call waited
	}{
		{nil, first + "Neither reported %s: not the " + inFolder + ", and not the " + inLaunch + ". " +
			"Most likely the niwa this session uses (" + c.w.niwa + ") is missing or too old, or hooks are turned off: look for disableAllHooks or allowManagedHooksOnly in Claude Code's settings, and for CLAUDE_CODE_SAFE_MODE in the environment. " +
			"Fix that, then start the session again. " +
			"If none of that applies, the program that started the session may have passed --bare or --safe-mode; report it to that program."},
		{[]launchreg.Place{launch}, first + "The " + inFolder + " didn't report %s; the other one did. " +
			"Most likely the hook is no longer in that folder's settings, or Claude Code didn't read them. " +
			"Run \"niwa apply\" in the folder, then start the session again. " +
			"If it happens again, report it to the program that started the session: it may have passed --restricted or --setting-sources."},
		{[]launchreg.Place{folder}, first + "The " + inLaunch + " didn't report %s; the other one did. " +
			"Start the session again. " +
			"If it happens again, report it to the program that started it: it may have passed another --settings, or the settings file was changed."},
		{[]launchreg.Place{folder, launch}, ""},
	} {
		// Marks another session left under the same start's id count for nothing.
		start := func() *niwa.Launch {
			l := c.compose(t)
			c.mark(t, l.StartID, test.left...)
			for _, p := range []launchreg.Place{folder, launch} {
				another := "11111111-1111-4111-8111-111111111111." + l.StartID + "." + string(p)
				must(t, os.MkdirAll(c.starts(), 0o700))
				must(t, os.WriteFile(filepath.Join(c.starts(), another), nil, 0o600))
			}
			return l
		}
		says := func(err error, waited string) {
			t.Helper()
			if test.want == "" {
				must(t, err)
				return
			}
			reasonIs(t, err, "hooks-not-confirmed")
			if want := fmt.Sprintf(test.want, waited); err != nil && err.Error() != want {
				t.Errorf("with the marks %q the message is\n%s\nwant\n%s", test.left, err, want)
			}
		}
		silent(t, func() {
			restore := niwa.SetConfirmWithin(time.Millisecond)
			says(niwa.ConfirmHooks(t.Context(), start()), "within 30 seconds")
			restore()
			ctx, cancel := context.WithCancel(t.Context())
			for _, ctx := range []context.Context{&waiting{ctx, cancel}, over(t)} {
				err := niwa.ConfirmHooks(ctx, start())
				says(err, "before the program stopped waiting")
				if test.want != "" && !errors.Is(err, context.Canceled) {
					t.Errorf("the error isn't the context's: %v", err)
				}
			}
		})
	}

	l := c.compose(t)
	c.mark(t, l.StartID, launch)
	waited := false
	must(t, niwa.ConfirmHooks(&waiting{t.Context(), func() {
		waited = true
		c.mark(t, l.StartID, folder)
	}}, l))
	if !waited {
		t.Error("the call didn't wait for the second mark")
	}
	if within := niwa.ConfirmWithin(); within != 30*time.Second {
		t.Errorf("the call waits %s", within)
	}
}

// Every refusal that isn't about a missing mark, and that the documentation and
// the guide name each reason.
func TestConfirmHooksRefuses(t *testing.T) {
	c := confirmHere(t)
	given := map[string]bool{"hooks-not-confirmed": true} // TestConfirmHooks
	refused := func(ctx context.Context, l *niwa.Launch, reason, says string) {
		t.Helper()
		err := niwa.ConfirmHooks(ctx, l)
		reasonIs(t, err, reason)
		given[reason] = true
		if err != nil && err.Error() != "niwa: "+says {
			t.Errorf("%s says\n%s\nwant\nniwa: %s", reason, err, says)
		}
	}
	const (
		notComposed = "this start can't be confirmed: the launch isn't one niwa composed in this process. End the session's process and compose a new launch"
		answered    = "this start was already confirmed or refused, and each launch gets one answer. End every process started from it and compose a new launch"
		untrusted   = "niwa can't trust the reports of its start hooks: "
	)
	marked := func() *niwa.Launch {
		l := c.compose(t)
		c.mark(t, l.StartID, folder, launch)
		return l
	}

	l := marked()
	refused(t.Context(), nil, "launch-not-composed", notComposed)
	refused(t.Context(), &niwa.Launch{
		Dir: l.Dir, Program: l.Program, Args: l.Args, Env: l.Env, Settings: l.Settings, DispatchID: l.DispatchID, StartID: l.StartID,
	}, "launch-not-composed", notComposed)

	// One answer for a launch and its copies, whatever that was.
	passedOn := *l
	must(t, niwa.ConfirmHooks(t.Context(), &passedOn))
	refused(t.Context(), l, "launch-answered", answered)
	cut := c.compose(t)
	reasonIs(t, niwa.ConfirmHooks(over(t), cut), "hooks-not-confirmed")
	c.mark(t, cut.StartID, folder, launch)
	refused(t.Context(), cut, "launch-answered", answered)
	atOnce, answers := marked(), make(chan error, 2)
	for range 2 {
		go func() { answers <- niwa.ConfirmHooks(t.Context(), atOnce) }()
	}
	if a, b := <-answers, <-answers; (a == nil) == (b == nil) {
		t.Errorf("two calls at once give %v and %v, want one confirmed", a, b)
	}

	// Marks somebody else could have written.
	l = marked()
	must(t, os.Chmod(c.starts(), 0o770))
	refused(t.Context(), l, "failed", untrusted+c.starts()+" can be written by other users. Make it private with mode 700, then start the session again")
	must(t, os.Chmod(c.starts(), 0o700))

	// A folder the hooks can't write in is named, and neither hook is blamed. A
	// read-only one of the person's own isn't that: a hook makes it private again
	// and writes, so there the hooks are what is missing.
	l = c.compose(t)
	c.mark(t, l.StartID, folder)
	if os.Geteuid() != 0 { // no mode keeps root out
		must(t, os.Chmod(c.starts(), 0o300)) // can't be opened, so not made private either
		refused(over(t), l, "failed", "niwa can't write the reports of its start hooks in "+c.starts()+": permission denied. Fix that, then start the session again")
	}
	must(t, os.Chmod(c.starts(), 0o500))
	reasonIs(t, niwa.ConfirmHooks(over(t), c.compose(t)), "hooks-not-confirmed")

	record := filepath.Join(workspace.LaunchDir(c.w.root), launchreg.HolderDirName, registeredSession+".json")
	held := contents(t, record)
	l = marked()
	must(t, os.WriteFile(record, []byte("{"), 0o600))
	_, composing := niwa.ComposeLaunch(t.Context(), c.reg)
	refused(t.Context(), l, "hold-unreadable", strings.TrimPrefix(composing.Error(), "niwa: "))
	must(t, os.WriteFile(record, held, 0o600))

	// Once the hold has ended, registering again is the way on, as it says.
	l = marked()
	ending := niwa.EndHoldOptions{InstancePath: c.inst.Path, SessionID: registeredSession, Holder: registeredHolder}
	must(t, niwa.EndHold(t.Context(), ending))
	refused(t.Context(), l, "hold-ended", "session "+registeredSession+" can't be confirmed: its hold has ended. End its process, then register the session again")
	var err error
	c.reg, err = niwa.RegisterSession(t.Context(), c.inst, niwa.RegisterOptions{SessionID: registeredSession, Holder: registeredHolder})
	must(t, err)
	must(t, niwa.ConfirmHooks(t.Context(), marked()))

	reasons := make([]string, 0, len(given))
	for r := range given {
		reasons = append(reasons, r)
	}
	slices.Sort(reasons)
	if documented := reasonsIn(t, "confirm.go", "ConfirmHooks"); !slices.Equal(reasons, documented) {
		t.Errorf("the call gives the reasons %q, and its documentation lists %q", reasons, documented)
	}
	if listed := listedReasons(string(contents(t, filepath.Join(niwa.Checkout, libraryPage))), "ConfirmHooks"); !slices.Equal(reasons, listed) {
		t.Errorf("the call gives the reasons %q, and the guide lists %q", reasons, listed)
	}
}

// The message about the folder's hook says to run niwa apply there. That works
// while the program holds the instance, and puts the hook back.
func TestConfirmHooksAfterNiwaApply(t *testing.T) {
	c := confirmHere(t)
	settings := filepath.Join(c.inst.Path, ".claude", "settings.json")
	const hook = "instance context"
	whole := string(contents(t, settings))
	without := regexp.MustCompile(hook).ReplaceAllString(whole, "instance taken-out")
	if whole == without {
		t.Fatalf("the folder's settings have no hook that runs %q", hook)
	}
	must(t, os.WriteFile(settings, []byte(without), 0o600))
	c.w.dir = c.inst.Path
	c.w.quiet(t, "apply")
	if now := string(contents(t, settings)); strings.Count(now, hook) != strings.Count(whole, hook) || strings.Contains(now, "taken-out") {
		t.Errorf("after niwa apply the folder's settings are\n%s", now)
	}
	l := c.compose(t)
	c.mark(t, l.StartID, folder, launch)
	must(t, niwa.ConfirmHooks(t.Context(), l))
}
