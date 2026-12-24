package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/filelock"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/watch/scheduler"
)

// named discards the one review or document session name names among those
// staged under roots. The name is looked up with no lock held; the workspace's pass lock is
// then taken and the record read again, so a pass that replaced or removed the
// review in between is seen.
func (r *discardRun) named(roots []string, name string) error {
	m, found, err := resolveStaged(roots, verbWatchDiscard, name, stagedSessionRecords)
	if err != nil {
		return err
	}
	if !found {
		return &reviewNameRefusal{
			reason: retaskUnknownTarget,
			err:    fmt.Errorf("niwa: error: cannot %s %q: no review or document session niwa watch staged in a registered workspace has this handle, session id or short id", verbWatchDiscard, name),
		}
	}
	home, err := watchHomeDir()
	if err != nil {
		return fmt.Errorf("niwa watch discard: %w; nothing was discarded", err)
	}
	root := filelock.CanonicalPath(m.Root)
	release, err := waitForPassLock("discard", home, scheduler.KeyFor(root))
	if err != nil {
		var lt *scheduler.LockTimeoutError
		if !errors.As(err, &lt) {
			return fmt.Errorf("%w; nothing was discarded", err)
		}
		return r.keepNamed(m.Record, failedWhy(lt.Error()))
	}
	defer release()

	rec, why := rereadNamedReview(root, m.Record, name)
	if why.Reason != "" {
		return r.keepNamed(m.Record, why)
	}
	src, ok := watch.LookupSource(watch.SourceOf(rec))
	if !ok {
		return r.keepNamed(rec, heldWhy("its record names source "+safeText(watch.SourceOf(rec))+", which niwa doesn't know"))
	}
	instances, err := workspaceInstanceSet(root)
	if err != nil {
		return r.keepNamed(rec, failedWhy("the workspace's instances can't be listed: "+removal.ScrubEvidence(err.Error(), 400)))
	}
	if refused := discardPathRefusal(root, rec, instances); refused != "" {
		return r.keepNamed(rec, heldWhy(refused))
	}
	if rec.Decided != nil {
		return r.keepNamed(rec, heldWhy(decidedDocumentKept))
	}

	rows := []discardRow{{handle: rec.Handle, rec: rec}}
	r.findUnrecordedSessions(root, rows)
	if why := rows[0].refused; why.Reason != "" {
		return r.keepNamed(rec, why)
	}
	r.findEditedSettings(rows)
	question := namedDiscardQuestion(root, rec)
	// What else goes is said before anything is touched, asked or not.
	say := func(note string) {
		if r.yes || r.jsonOut {
			r.say(rec, note)
		}
	}
	if withoutSessionID(rec) {
		question += " Also, " + unrecordedNote + "."
		say(unrecordedNote)
	}
	if len(rows[0].edited) > 0 {
		note := editedNote(rows[0].edited)
		question += " The " + note + "."
		say(note)
	}
	goOn, err := r.confirm(question)
	if err != nil || !goOn {
		return err
	}
	report := r.discardRows(root, src, rows)
	if r.discarded == 1 {
		fmt.Fprintf(r.out, "niwa watch: discarded %s (handle %s)\n", stagedLabel(rec), rec.Handle)
	}
	report()
	return r.finish(r.namedError(rec))
}

// keepNamed ends a run whose one review a check kept.
func (r *discardRun) keepNamed(rec watch.StagedRecord, why keepWhy) error {
	r.keep(rec, clidoc.DiscardStepChecks, why)
	return r.finish(r.namedError(rec))
}

// namedError is the error of a run that kept its one review, and nil when the
// review was discarded.
func (r *discardRun) namedError(rec watch.StagedRecord) error {
	if r.held+r.failed == 0 {
		return nil
	}
	noun := "review"
	if rec.IsDocument() {
		noun = "document session"
	}
	return fmt.Errorf("niwa watch discard: the %s %s was kept, for the reason above", noun, safeText(rec.Handle))
}

// rereadNamedReview reads the record of the review name resolved to again,
// under the pass lock. The steps find the record by the handle it holds, so a
// handle niwa wouldn't issue, or one another review's record is filed under,
// keeps the review rather than discarding whatever the handle reaches.
func rereadNamedReview(root string, seen watch.StagedRecord, name string) (watch.StagedRecord, keepWhy) {
	if !watch.IsSafeHandle(seen.Handle) {
		return seen, heldWhy("its handle isn't one niwa will use")
	}
	rec, err := watch.LoadStagedRecord(root, seen.Handle)
	if errors.Is(err, fs.ErrNotExist) {
		return seen, failedWhy("no staged record is filed under its handle any more; another command may have removed it")
	}
	if err != nil {
		return seen, failedWhy("its staged record can't be read: " + removal.ScrubEvidence(err.Error(), 400))
	}
	if rec.Handle != seen.Handle || !reviewNamed(rec, name) {
		return seen, heldWhy("the staged record filed under its handle isn't the one you named")
	}
	return rec, keepWhy{}
}

// namedDiscardQuestion is what discard asks about the one review rec: its
// handle, its request and title, whether it has a draft, and whether its
// session is waiting on a person. A document session's names its document,
// and needs no word about the draft: one still in the instance keeps it.
func namedDiscardQuestion(root string, rec watch.StagedRecord) string {
	if rec.IsDocument() {
		return fmt.Sprintf("Discard the staged document session %s for %s? Its instance and koto store go with it.%s",
			rec.Handle, safeText(watch.RequestIdentity(rec)), attachedNote(rec))
	}
	review := reviewSessionRow(root, rec, time.Now()).Review
	q := fmt.Sprintf("Discard the staged review %s for %s", rec.Handle, safeText(watch.RequestIdentity(rec)))
	if review.Title != "" {
		q += fmt.Sprintf(", %q", review.Title)
	}
	switch {
	case review.HasDraft:
		q += "? It has a draft, which goes with it."
	case review.DraftUnreadable:
		q += "? It has a draft niwa can't read, which goes with it."
	default:
		q += "? It has no draft."
	}
	return q + attachedNote(rec)
}

// attachedNote says a session is waiting on a person, for the end of the
// question about it, and is empty otherwise.
func attachedNote(rec watch.StagedRecord) string {
	if watch.ClassifySessionActivity(recordJobActivity(defaultJobsDir(), rec)) == watch.ActivityAttached {
		return " Its session is waiting on a person at a terminal."
	}
	return ""
}
