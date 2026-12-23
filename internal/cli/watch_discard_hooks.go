package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
)

// sessionHookWait bounds how long discard waits for the review session's own
// processes to leave its instance, and sessionHookPoll how often it looks.
// Variables so a test can shorten them.
var (
	sessionHookWait = 10 * time.Second
	sessionHookPoll = 250 * time.Millisecond
)

// sessionOwnsProcessFunc reads whether a listed process is one of the named
// sessions' own. A variable so a test can stand in for the read.
var sessionOwnsProcessFunc = removal.SessionOwnsProcess

// waitSessionProcesses waits, for at most sessionHookWait, until no process
// that the sessions ids own has its working directory in instance, so a hook
// the stopped session started and that is still finishing doesn't keep the
// instance on the removal rule's liveness check.
//
// It only waits; it never stops a process and never changes what the rule
// decides. A process it can't prove is one of the sessions' own (by the
// session id its environment carries, see removal.SessionOwnsProcess) ends
// the wait at once, since the rule keeps the instance for it whatever
// happens. So does a listing that fails, which the rule keeps on too. It
// returns one line for each process left in the instance when it stopped
// waiting, saying why discard didn't wait it out; the rule's own kept line
// still names each one.
func waitSessionProcesses(ctx context.Context, env *removal.Env, instance string, ids []string) []string {
	if instance == "" || len(ids) == 0 {
		return nil
	}
	start := time.Now()
	deadline := start.Add(sessionHookWait)
	for {
		l := removalpass.ListProcessesFunc(ctx, env)
		if l == nil || l.Err != nil {
			return nil
		}
		var owned []removal.Process
		var notes []string
		pending := false
		for _, p := range l.CwdWithin(instance) {
			switch o, why := sessionOwnsProcessFunc(p, ids); o {
			case removal.OwnedBySession:
				owned = append(owned, p)
			case removal.ProcessGone:
				pending = true
			default:
				notes = append(notes, fmt.Sprintf("discard didn't wait for pid %d in %s: niwa can't tie it to the review's session: %s",
					p.PID, relToInstance(instance, p.Cwd), removal.ScrubEvidence(why, 200)))
			}
		}
		if len(notes) > 0 {
			return notes
		}
		if len(owned) == 0 && !pending {
			return nil
		}
		if !time.Now().Before(deadline) {
			for _, p := range owned {
				notes = append(notes, fmt.Sprintf("discard waited %s for pid %d in %s, a process of the review's own session, and it is still running",
					sessionHookWait, p.PID, relToInstance(instance, p.Cwd)))
			}
			return notes
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(sessionHookPoll):
		}
	}
}

// relToInstance is p relative to the instance, or "the instance" for the
// instance itself.
func relToInstance(instance, p string) string {
	rel := p
	for _, base := range []string{instance, resolvedOr(instance)} {
		if r, err := filepath.Rel(base, p); err == nil && r != ".." && !strings.HasPrefix(r, "../") {
			rel = r
			break
		}
	}
	if rel == "." {
		return "the instance"
	}
	return removal.StripControls(removal.StripBidi(rel))
}

// resolvedOr is p with its links resolved, or p when they can't be.
func resolvedOr(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return p
}

// waitDiscardedSessionHooks is waitSessionProcesses for one discarded
// review, with the process environment the removal rule takes its own
// listing through, printing a line for each process it didn't wait out.
func (d *discarder) waitDiscardedSessionHooks(label, handle, instance string, ids []string) {
	env := removalpass.NewRemovalEnv(d.root, enginebase.HomeDir(), os.Getenv("PATH"))
	defer env.Close()
	for _, note := range waitSessionProcesses(d.ctx, env, instance, ids) {
		fmt.Fprintf(d.out, "niwa watch: %s (handle %s): %s\n", label, handle, note)
	}
}
