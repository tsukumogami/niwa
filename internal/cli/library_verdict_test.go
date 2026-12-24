package cli

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/testutil/fixturews"
)

// verdictOnly is what niwa reap --verdict-only --json prints for s's
// instance, run in this process.
func verdictOnly(t *testing.T, s fixturews.Session) (string, error) {
	t.Helper()
	prevOnly, prevJSON, prevErr := reapVerdictOnly, reapJSON, reapStderr
	reapVerdictOnly, reapJSON, reapStderr = true, true, &bytes.Buffer{}
	defer func() { reapVerdictOnly, reapJSON, reapStderr = prevOnly, prevJSON, prevErr }()
	var out bytes.Buffer
	reapCmd.SetOut(&out)
	defer reapCmd.SetOut(nil)
	chdirTo(t, s.Root)
	err := runReap(reapCmd, []string{s.Instance})
	return out.String(), err
}

// The library's verdict of an instance that is removed while it is read, or
// whose time runs out, says so and is no error, and its document is the
// command's.
func TestLibraryVerdictOfAnInstanceNotReached(t *testing.T) {
	for name, c := range map[string]struct {
		cut  func(*testing.T, fixturews.Session)
		gone bool
	}{
		"removed after it was listed": {gone: true, cut: func(t *testing.T, s fixturews.Session) {
			list := removalpass.ListProcessesFunc
			t.Cleanup(func() { removalpass.ListProcessesFunc = list })
			removalpass.ListProcessesFunc = func(ctx context.Context, env *removal.Env) *removal.Listing {
				if err := os.RemoveAll(s.Dir); err != nil {
					t.Error(err)
				}
				return list(ctx, env)
			}
		}},
		"out of time": {cut: func(t *testing.T, _ fixturews.Session) {
			deadline := removalpass.VerdictUnitDeadline
			t.Cleanup(func() { removalpass.VerdictUnitDeadline = deadline })
			removalpass.VerdictUnitDeadline = time.Nanosecond
		}},
	} {
		t.Run(name, func(t *testing.T) {
			// Each read gets a fixture of its own, since the first may remove
			// the instance.
			w := fixturews.New(t)
			w.Use(t)
			c.cut(t, w.Stopped)
			want, err := verdictOnly(t, w.Stopped)
			if err != nil {
				t.Fatal(err)
			}

			w = fixturews.New(t)
			w.Use(t)
			c.cut(t, w.Stopped)
			v, err := niwa.RemovalVerdict(t.Context(), w.Stopped.Dir, niwa.VerdictOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if v.Verdict != "keep" || v.Reached || v.RemovalAnswer != niwa.AnswerCouldNotCheck || len(v.Reasons) != 0 ||
				v.Gone != c.gone || (v.OutOfTime == "") != c.gone {
				t.Errorf("got %+v", *v)
			}
			var got strings.Builder
			if err := v.WriteJSON(&got); err != nil {
				t.Fatal(err)
			}
			if got.String() != want {
				t.Errorf("the library's document is\n%s\nand the command's\n%s", got.String(), want)
			}
		})
	}
}

// An instance the pass finds no unit for is an error, with no verdict.
func TestLibraryVerdictWithNoUnit(t *testing.T) {
	w := fixturews.New(t)
	w.Use(t)
	pass := removalpass.VerdictPassFunc
	t.Cleanup(func() { removalpass.VerdictPassFunc = pass })
	removalpass.VerdictPassFunc = func(ctx context.Context, root string, mode removalpass.PassMode, scope removalpass.PassScope) (removalpass.PassResult, error) {
		if err := os.RemoveAll(w.Stopped.Dir); err != nil {
			t.Error(err)
		}
		return pass(ctx, root, mode, scope)
	}
	if v, err := niwa.RemovalVerdict(t.Context(), w.Stopped.Dir, niwa.VerdictOptions{}); err == nil || v != nil || !strings.Contains(err.Error(), "no unit to judge") {
		t.Errorf("got %+v and %v, want an error that says there is no unit to judge", v, err)
	}
}

// The command prints what the one entry point to a verdict hands back.
func TestVerdictOnlyAsksTheOneEntryPoint(t *testing.T) {
	w := fixturews.New(t)
	w.Use(t)
	pass := removalpass.VerdictPassFunc
	t.Cleanup(func() { removalpass.VerdictPassFunc = pass })
	removalpass.VerdictPassFunc = func(context.Context, string, removalpass.PassMode, removalpass.PassScope) (removalpass.PassResult, error) {
		return removalpass.PassResult{Verdicts: []removalpass.UnitVerdict{{Name: "marker-from-the-test", Reached: true}}}, nil
	}
	if out, err := verdictOnly(t, w.Stopped); err != nil || !strings.Contains(out, "marker-from-the-test") {
		t.Errorf("got %v and\n%s\nwant the marker", err, out)
	}
}
