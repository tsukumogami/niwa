package cli

import (
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/watch/scheduler"
)

func init() {
	watchCmd.AddCommand(watchPauseCmd)
	watchCmd.AddCommand(watchResumeCmd)
}

// watchPauseCmd pauses staging in the workspace. It writes the pause file and
// nothing else: the schedule, its units and its timer stay as they are, and
// every later pass, scheduled or run by hand, polls and prunes but stages and
// continues nothing until resume.
var watchPauseCmd = &cobra.Command{
	Use:   "pause",
	Short: "Stop new staging in this workspace until niwa watch resume",
	Long: `Pause staging in this workspace. Every later watch pass, scheduled or run
by hand, still polls GitHub and prunes staged sessions, but stages no new
review or document session and continues no review. It records what it would
have done from each source and prints "staging paused since <time>: <n>
waiting".

The pause is a file in the workspace's host directory
(~/.niwa/w-<key>/watch-pause.json). The installed schedule, its unit files,
crontab block or launchd agent are left untouched.

Pause takes the workspace's pass lock, waiting up to 60 seconds for a running
pass, and exits 1 naming the pass if it still runs. Pausing a paused workspace
prints "already paused" and changes nothing.`,
	Args: cobra.NoArgs,
	RunE: runWatchPause,
}

// watchResumeCmd ends the pause and reports, from the pause file alone, how
// many requests arrived while it lasted.
var watchResumeCmd = &cobra.Command{
	Use:   "resume",
	Short: "Resume staging in this workspace and say what arrived while paused",
	Long: `Resume staging in this workspace and remove the pause file. Resume prints
"<n> arrived while paused (<a> new, <b> updates to staged reviews)", counted
from the pause file and the staged records with no network call: a new one
has no staged session, an update is a staged review whose pull request moved
to a new head. An accepted document waiting to be staged counts as new. A pull
request that closed, or stopped requesting your review, while paused isn't
counted. The next pass stages and continues them under the
usual cap and per-pass bound.

Resume takes the workspace's pass lock, waiting up to 60 seconds for a running
pass, and exits 1 naming the pass if it still runs; the workspace stays
paused. Resuming when not paused prints "not paused". A pause file that can't
be read is removed, and resume says the count is unknown.`,
	Args: cobra.NoArgs,
	RunE: runWatchResume,
}

// lockWatchWorkspace resolves the workspace and takes its pass lock, waiting
// for a running pass the way schedule remove does. Pause, resume and discard
// hold it for as long as they change what a pass reads.
func lockWatchWorkspace(verb string) (scheduleWorkspace, func(), error) {
	gc, _ := config.LoadGlobalConfig()
	ws, err := resolveScheduleWorkspace(gc)
	if err != nil {
		return ws, nil, fmt.Errorf("niwa watch %s: %w", verb, err)
	}
	if ws.root == "" {
		return ws, nil, fmt.Errorf("niwa watch %s: not inside a niwa workspace; run it from within a workspace", verb)
	}
	release, err := waitForPassLock(verb, ws.home, ws.key)
	if err != nil {
		return ws, nil, err
	}
	return ws, release, nil
}

// waitForPassLock takes the pass lock of the workspace whose key is key,
// waiting for a running pass.
func waitForPassLock(verb, home, key string) (func(), error) {
	release, err := scheduler.WaitForLock(scheduler.KeyLocker(home, key, scheduleClock.Now), scheduleClock, lockWait())
	if err != nil {
		return nil, fmt.Errorf("niwa watch %s: %w", verb, err)
	}
	return release, nil
}

func runWatchPause(cmd *cobra.Command, _ []string) error {
	ws, release, err := lockWatchWorkspace("pause")
	if err != nil {
		var lt *scheduler.LockTimeoutError
		if errors.As(err, &lt) {
			return fmt.Errorf("%w; the workspace is not paused", err)
		}
		return err
	}
	defer release()
	out := cmd.OutOrStdout()
	p, err := watch.LoadPause(ws.home, ws.root)
	if err != nil {
		var pe *watch.PauseError
		if errors.As(err, &pe) {
			// The file is there, so passes already stage nothing; leave it.
			fmt.Fprintln(out, "niwa watch: already paused (the pause file can't be read; `niwa watch resume` clears it)")
			return nil
		}
		return fmt.Errorf("niwa watch pause: %w", err)
	}
	if p != nil {
		fmt.Fprintf(out, "niwa watch: already paused since %s\n", p.Since)
		return nil
	}
	since := timeNow().UTC().Format(time.RFC3339)
	if err := watch.SavePause(ws.home, ws.root, watch.Pause{Since: since}); err != nil {
		return fmt.Errorf("niwa watch pause: %w", err)
	}
	fmt.Fprintf(out, "niwa watch: staging paused since %s; passes keep polling and pruning but stage nothing until `niwa watch resume`\n", since)
	return nil
}

func runWatchResume(cmd *cobra.Command, _ []string) error {
	ws, release, err := lockWatchWorkspace("resume")
	if err != nil {
		var lt *scheduler.LockTimeoutError
		if errors.As(err, &lt) {
			return fmt.Errorf("%w; the workspace is still paused", err)
		}
		return err
	}
	defer release()
	out := cmd.OutOrStdout()
	p, err := watch.LoadPause(ws.home, ws.root)
	if err != nil {
		var pe *watch.PauseError
		if !errors.As(err, &pe) {
			return fmt.Errorf("niwa watch resume: %w", err)
		}
		if err := watch.ClearPause(ws.home, ws.root); err != nil {
			return fmt.Errorf("niwa watch resume: %w", err)
		}
		fmt.Fprintf(out, "niwa watch: staging resumed; the pause file %s couldn't be read, so what arrived while paused is unknown\n", watch.SanitizeErrorLine(pe.Path))
		return nil
	}
	if p == nil {
		fmt.Fprintln(out, "niwa watch: not paused")
		return nil
	}
	recs, err := loadStagedRecords(ws.root, io.Discard)
	if err != nil {
		return fmt.Errorf("niwa watch resume: reading staged records: %w", err)
	}
	a := watch.CountArrivals(p, recs)
	if err := watch.ClearPause(ws.home, ws.root); err != nil {
		return fmt.Errorf("niwa watch resume: %w", err)
	}
	fmt.Fprintf(out, "niwa watch: staging resumed; %d arrived while paused (%d new, %d updates to staged reviews)\n", a.Total(), a.New, a.Updates)
	if p.Truncated {
		fmt.Fprintf(out, "niwa watch: the waiting list reached its cap of %d, so the oldest were dropped and the count may be low\n", watch.MaxWaiting)
	}
	return nil
}
