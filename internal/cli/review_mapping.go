package cli

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// reviewMapping is the session mapping a niwa watch review's session gets:
// origin watch, the review's instance and the reap key its staged record
// holds, with no dispatch id. It is not ephemeral: the reap never selects a
// review by its mapping, and its staged record keeps it (removalpass.ReviewKeeps).
func reviewMapping(rec watch.StagedRecord) workspace.SessionMapping {
	m := workspace.SessionMapping{
		SessionID:    rec.SessionID,
		InstanceName: filepath.Base(rec.InstancePath),
		InstancePath: rec.InstancePath,
		Origin:       workspace.MappingOriginWatch,
	}
	if isSafeShortID(rec.ShortID) {
		m.Handle = rec.ShortID
	}
	if removalpass.ValidReapKey(rec.ReapKey) {
		m.ReapKey = rec.ReapKey
	}
	return m
}

// isSafeShortID reports whether a captured short id is one niwa records as
// a session handle: the same charset the reap key allows.
func isSafeShortID(id string) bool {
	return id != "" && removalpass.ReapKeyPattern.MatchString(id)
}

// sameReviewMapping reports whether existing already says what want would:
// the fields a review's mapping carries, ignoring when it was written.
func sameReviewMapping(existing, want workspace.SessionMapping) bool {
	return existing.Origin == want.Origin && existing.SessionID == want.SessionID &&
		existing.InstancePath == want.InstancePath && existing.InstanceName == want.InstanceName &&
		existing.ReapKey == want.ReapKey && existing.Handle == want.Handle &&
		existing.DispatchID == "" && !existing.Ephemeral
}

// writeReviewMapping gives one staged review its watch mapping. A review
// with no valid session id, a document record, and a review whose instance
// is gone from disk get none. A mapping with no origin for the session (one
// a SessionStart hook wrote) is replaced. A dispatch mapping, or any other
// origin niwa doesn't write for a review, is left in place and the status
// line names the conflict. An equal watch mapping is left alone, so a pass
// rewrites nothing that hasn't changed.
func writeReviewMapping(out io.Writer, root string, rec watch.StagedRecord) {
	if rec.IsDocument() || !workspace.ValidSessionID(rec.SessionID) {
		return
	}
	if rec.InstancePath == "" || !filepath.IsAbs(rec.InstancePath) {
		return
	}
	if info, err := os.Lstat(rec.InstancePath); err != nil || !info.IsDir() {
		return
	}
	want := reviewMapping(rec)
	existing, err := workspace.ReadSessionMapping(root, rec.SessionID)
	// hadMapping is true when a mapping was read: the switch below returns
	// on every other read error, so past it the only other case is none.
	hadMapping := err == nil
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		fmt.Fprintf(out, "niwa watch: the session mapping of the staged review for %s (handle %s) can't be read, so it was left as it is: %s\n",
			removalpass.StagedReviewLabel(rec), rec.Handle, watch.SanitizeErrorLine(err.Error()))
		return
	case existing.Origin == workspace.MappingOriginWatch && sameReviewMapping(existing, want):
		return
	case existing.Origin != "" && existing.Origin != workspace.MappingOriginWatch:
		fmt.Fprintf(out, "niwa watch: the staged review for %s (handle %s) gets no watch mapping: session %s already has a mapping with origin %s, which niwa leaves in place\n",
			removalpass.StagedReviewLabel(rec), rec.Handle, rec.SessionID, watch.SanitizeErrorLine(existing.Origin))
		return
	}
	if err := workspace.WriteSessionMapping(root, want); err != nil {
		fmt.Fprintf(out, "niwa watch: writing the session mapping of the staged review for %s (handle %s) failed; the next pass tries again: %s\n",
			removalpass.StagedReviewLabel(rec), rec.Handle, watch.SanitizeErrorLine(err.Error()))
		return
	}
	// A hook mapping that named an instance of its own leaves that instance
	// with no mapping once replaced; the reap can't tell it is anyone's, so
	// it is named for the person to remove.
	if hadMapping && existing.Origin == "" && existing.InstancePath != "" &&
		filepath.Clean(existing.InstancePath) != filepath.Clean(rec.InstancePath) {
		if _, statErr := os.Lstat(existing.InstancePath); statErr == nil {
			fmt.Fprintf(out, "niwa watch: the staged review for %s (handle %s) now has a watch mapping; instance %s, which a SessionStart hook made for its session, is no longer mapped, and niwa destroy %s removes it\n",
				removalpass.StagedReviewLabel(rec), rec.Handle, watch.SanitizeErrorLine(filepath.Base(existing.InstancePath)), watch.SanitizeErrorLine(filepath.Base(existing.InstancePath)))
		}
	}
}

// deleteSessionMappingFunc is the seam over workspace.DeleteSessionMapping
// for a review's watch mapping, so a test can make the delete fail.
var deleteSessionMappingFunc = workspace.DeleteSessionMapping

// removeReviewMapping removes a review's watch mapping just before its
// staged record goes, so no mapping outlives the record. Only a mapping with
// origin watch is removed; a mapping another path wrote for the session is
// that path's to settle. A mapping that is already gone is no error; one
// that can't be read, so niwa can't tell whose it is, or can't be deleted is.
// With no session id on the record, the review's mappings are the watch ones
// that name its instance.
func removeReviewMapping(root string, rec watch.StagedRecord) error {
	if rec.IsDocument() {
		return nil
	}
	if !workspace.ValidSessionID(rec.SessionID) {
		mappings, err := workspace.ListSessionMappings(root)
		if err != nil {
			return err
		}
		// The store's readers respell a mapping's path under root, so the
		// record's is compared in that spelling too.
		instance, err := workspace.PathUnderRoot(root, rec.InstancePath)
		if err != nil {
			return err
		}
		for _, m := range mappings {
			if m.Origin == workspace.MappingOriginWatch && m.InstancePath != "" && m.InstancePath == instance {
				if err := deleteSessionMappingFunc(root, m.SessionID); err != nil {
					return err
				}
			}
		}
		return nil
	}
	m, err := workspace.ReadSessionMapping(root, rec.SessionID)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if m.Origin != workspace.MappingOriginWatch {
		return nil
	}
	return deleteSessionMappingFunc(root, rec.SessionID)
}

// deleteReviewMapping is removeReviewMapping for a pass, which goes on when
// it fails: the failure is said, and the next pass's sync drops the mapping
// once the instance is gone. niwa watch discard stops on it instead.
func deleteReviewMapping(out io.Writer, root string, rec watch.StagedRecord) {
	if err := removeReviewMapping(root, rec); err != nil {
		fmt.Fprintf(out, "niwa watch: warning: could not delete the watch mapping of %s (handle %s): %s\n",
			removalpass.StagedReviewLabel(rec), rec.Handle, watch.SanitizeErrorLine(err.Error()))
	}
}

// syncReviewMappings gives every staged review that has a session id and an
// instance on disk its watch mapping, and drops a watch mapping no staged
// record names whose instance is gone too: a discard that stopped between
// removing the instance and the record leaves one. A record that can't be
// read names nothing here; the reap keeps every review instance while one
// can't, and nothing is dropped. The mapping of a session a program has open, or
// may have, stays too. It runs once a pass, after the prune.
func syncReviewMappings(out io.Writer, root, jobsDir string) {
	handles, err := watch.ListStagedHandles(root)
	if err != nil {
		return
	}
	named := map[string]bool{}
	complete := true
	for _, h := range handles {
		rec, err := watch.LoadStagedRecord(root, h)
		if config.ConfigDirUnread(err) {
			return
		}
		if err != nil {
			complete = false
			continue
		}
		if workspace.ValidSessionID(rec.SessionID) {
			named[rec.SessionID] = true
		}
		writeReviewMapping(out, root, rec)
	}
	if !complete {
		return
	}
	mappings, err := workspace.ListSessionMappings(root)
	if err != nil {
		return
	}
	for _, m := range mappings {
		if m.Origin != workspace.MappingOriginWatch || named[m.SessionID] || m.InstancePath == "" {
			continue
		}
		if _, err := os.Lstat(m.InstancePath); !errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if why := removalpass.ProtectedWhy(root, m.InstancePath); why.Reason != "" {
			fmt.Fprintf(out, "niwa watch: kept the session record of %s: %s\n",
				removal.ScrubEvidence(filepath.Base(m.InstancePath), 80), why.Reason)
			continue
		}
		if why := removalpass.OpenHold(removalpass.OpenQuestion{Root: root, Instance: m.InstancePath, JobsDir: jobsDir, Now: time.Now()}); why.Reason != "" {
			fmt.Fprintf(out, "niwa watch: kept the session record of %s: %s\n",
				removal.ScrubEvidence(filepath.Base(m.InstancePath), 80), removal.ScrubEvidence(programHoldText(why), 600))
			continue
		}
		_ = workspace.DeleteSessionMapping(root, m.SessionID)
	}
}
