package cli

import (
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/github"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/watch"
)

// launchRefusedError is a stage whose Claude Code launch never handed off a
// session, such as one Claude Code refused with "Workspace not trusted". The
// stage's rollback leaves the review's pull-request clone out of the removal
// rule, so the instance is removed unless something else in it keeps it, and
// leaves the PR's head unrecorded, so the pass records the refusal and a
// later pass retries it (see watch.LaunchFailure).
type launchRefusedError struct {
	err error
	// head is the PR head the stage was for.
	head string
	// kept is the instance the removal rule kept in the rollback, or empty
	// when the rollback destroyed it.
	kept string
}

func (e *launchRefusedError) Error() string { return "launching review agent: " + e.err.Error() }
func (e *launchRefusedError) Unwrap() error { return e.err }

// launchSetupFailedError is a stage whose launch the host's own setup
// stopped before Claude Code could hand off or refuse a session (see
// launchSetupError): no claude binary, or a launcher that couldn't start or
// died before the hand-off. Its rollback is a refused launch's, since no
// session ran either: the review's pull-request clone is left out of the
// removal rule and the PR's head stays unrecorded, so the pass after the host
// is fixed stages it. Unlike a refusal it is never recorded or backed off:
// the pass fails at once naming the cause.
type launchSetupFailedError struct {
	err error
	// kept is the instance the removal rule kept in the rollback, or empty
	// when the rollback destroyed it.
	kept string
}

func (e *launchSetupFailedError) Error() string {
	msg := "the host can't launch Claude Code: " + e.err.Error() + "; fix the host's setup, and a later pass stages it again"
	if e.kept != "" {
		msg += fmt.Sprintf("; the failed launch's instance %s was kept, %s", stripControlChars(e.kept), keptInstanceWay(e.kept))
	}
	return msg
}

// keptInstanceWay is how a line about a launch's kept instance ends: the
// command that removes it, or, when the directory's name can't be pasted as
// it is, a note that no command is printed.
func keptInstanceWay(kept string) string {
	if cmd, ok := removalpass.DestroyPasteCommand(filepath.Base(kept)); ok {
		return "run `" + cmd + "` once you no longer need it"
	}
	return "remove it with niwa destroy once you no longer need it; " + removalpass.NoCommandNote
}

func (e *launchSetupFailedError) Unwrap() error { return e.err }

// launchBackoffError is a stage that provisioned nothing because the PR's
// launch was refused at the same head before and the refusal's backoff
// hasn't run out.
type launchBackoffError struct {
	failure watch.LaunchFailure
}

func (e *launchBackoffError) Error() string {
	return fmt.Sprintf("waiting until %s to retry a launch refused %d time(s) at head %s",
		e.failure.NextRetry().UTC().Format(time.RFC3339), e.failure.Attempts, e.failure.Head)
}

// recordRefusedLaunch records a refused launch for pr and reports it on w:
// the refusal, that the head stays unrecorded, when a later pass retries it,
// and the instance the removal rule kept, if any, with the command that
// removes it. A record that can't be written is reported too; the pass goes
// on either way, and without a record the next pass simply retries.
func recordRefusedLaunch(w io.Writer, root string, pr github.PRRef, refused *launchRefusedError) {
	name := fmt.Sprintf("%s/%s#%d", pr.Owner, pr.Repo, pr.Number)
	reason := watch.SanitizeErrorLine(refused.err.Error())
	f, err := watch.RecordLaunchFailure(root, watch.HandledIdentity(pr.Owner, pr.Repo, pr.Number), refused.head, reason, refused.kept, timeNow())
	retry := "the next pass retries it"
	if err != nil {
		fmt.Fprintf(w, "niwa watch: warning: could not record the refused launch for %s: %s\n", name, watch.SanitizeErrorLine(err.Error()))
	} else if f.Attempts > 1 {
		retry = fmt.Sprintf("refused %d times at this head, so a pass retries it after %s", f.Attempts, f.NextRetry().UTC().Format(time.RFC3339))
	}
	fmt.Fprintf(w, "niwa watch: Claude Code refused the review launch for %s at head %s: %s; the head stays unrecorded and %s\n",
		name, refused.head, reason, retry)
	if refused.kept != "" {
		fmt.Fprintf(w, "niwa watch: the refused launch's instance %s was kept; %s\n", stripControlChars(refused.kept), keptInstanceWay(refused.kept))
	}
}

// backoffLine is the pass's line for a PR left alone while an earlier
// refusal's backoff runs.
func backoffLine(pr github.PRRef, f watch.LaunchFailure) string {
	return fmt.Sprintf("niwa watch: %s/%s#%d: Claude Code refused its launch %d time(s) at head %s (last: %s); the next retry is after %s",
		pr.Owner, pr.Repo, pr.Number, f.Attempts, f.Head, f.Error, f.NextRetry().UTC().Format(time.RFC3339))
}

// refusedLaunchesError is the pass's error once every PR was tried: the
// refused launches, named, so the pass outcome is failed and its record and
// `niwa watch schedule status` say which PRs were dropped.
func refusedLaunchesError(names []string) error {
	return fmt.Errorf("niwa watch: Claude Code refused %d review launch(es): %s; a later pass retries them", len(names), strings.Join(names, ", "))
}

// refusalWait is a PR a pass left alone while an earlier refusal's backoff
// runs: its identity and the refused-launch record at its current head.
type refusalWait struct {
	name    string
	failure watch.LaunchFailure
}

// refusalWaitError is the error of a pass that waited out a refusal's
// backoff and staged nothing: each PR still refused at its head, with how
// many launches were refused there and when the next retry is due. It keeps
// the pass failing while the refusal lasts, so the failure notice fires.
func refusalWaitError(waits []refusalWait) error {
	parts := make([]string, len(waits))
	for i, w := range waits {
		parts[i] = fmt.Sprintf("%s (refused %d time(s), next retry after %s)",
			w.name, w.failure.Attempts, w.failure.NextRetry().UTC().Format(time.RFC3339))
	}
	return fmt.Errorf("niwa watch: Claude Code still refuses the review launch for %d PR(s) at the same head: %s", len(waits), strings.Join(parts, ", "))
}
