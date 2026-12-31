package removalpass

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// A session record that can't be used as it is (it can't be opened or parsed, or
// it gives no instance_path) still belongs to a session, and that session may
// work in an instance somebody is about to remove. Every removal asks here which
// instance such a record is of. A readable record that names the instance too is
// no answer: it says nothing about the damaged one's session.

// damagedPlace is where placeDamaged puts a damaged record.
type damagedPlace int

const (
	// damagedAnywhere is a record nobody can place: it may name any instance.
	damagedAnywhere damagedPlace = iota
	// damagedHere is a record of the instance asked about.
	damagedHere
	// damagedElsewhere is a record of another instance, which is there.
	damagedElsewhere
)

// placeDamaged says whether rec is of the instance at instancePath, a path
// spelled under root. Three sources name a record's instance: what can still be
// read of the record itself, the launch record of the session its file is named
// for, and that session's staged review record. It is elsewhere only when a
// source names another instance directly under root and nothing contradicts it: a
// path that leads to no instance, two sources that disagree and a source that
// can't be read all leave it unplaced. So does an instance that isn't known to be
// as old as the record: somebody may have renamed the one the record is of, and a
// younger one has its name now. age says so then (unlikeAge).
func placeDamaged(root, instancePath string, rec *workspace.UnreadRecordError) (place damagedPlace, age string) {
	paths, written, sure := damagedSources(root, rec)
	instance := filepath.Clean(instancePath)
	here, other := false, ""
	for _, p := range paths {
		p, err := workspace.PathUnderRoot(root, p)
		p = filepath.Clean(p)
		switch {
		case err != nil || !filepath.IsAbs(p):
			sure = false
		case p == instance:
			here = true
		case !isInstance(root, p) || other != "" && other != p:
			sure = false
		default:
			other = p
		}
	}
	switch {
	case here && other == "":
		return damagedHere, ""
	case !here && other != "" && sure:
		if age = unlikeAge(other, written); age == "" {
			return damagedElsewhere, ""
		}
	}
	return damagedAnywhere, age
}

// unlikeAge is why the instance at path isn't known to have been there when a
// record of it was written, or "" when it is.
func unlikeAge(path string, written time.Time) string {
	created, err := removal.InstanceCreated(path)
	switch {
	case written.IsZero():
		return " (its age can't be told)"
	case err != nil:
		return " (its instance is undated)"
	case created.After(written):
		return " (older than its instance)"
	}
	return ""
}

// damagedSources is every instance path a source gives for rec, and when the
// record was written, or its session launched where the record doesn't say. sure
// is false when a source that may give a path can't be read.
func damagedSources(root string, rec *workspace.UnreadRecordError) (paths []string, written time.Time, sure bool) {
	written, sure = rec.Created, true
	named := func(name string) {
		if name == "" {
			return
		}
		if !workspace.ValidName(name) {
			sure = false
			return
		}
		paths = append(paths, filepath.Join(filepath.Clean(root), name))
	}
	if rec.InstancePath != "" {
		paths = append(paths, rec.InstancePath)
	}
	named(rec.InstanceName)
	id := rec.SessionID()
	if id == "" {
		return paths, written, sure
	}

	launches, err := workspace.ListLaunchRecords(root)
	if err != nil {
		sure = false
	}
	for _, l := range launches {
		if l.Err != nil {
			sure = false
		} else if l.Record.SessionID == id {
			named(l.Record.InstanceName)
			if written.IsZero() {
				written = l.Record.WrittenAt
			}
		}
	}
	handles, err := watch.ListStagedHandles(root)
	if err != nil {
		sure = false
	}
	for _, h := range handles {
		staged, err := watch.LoadStagedRecord(root, h)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			sure = false
		} else if staged.SessionID == id && staged.InstancePath != "" {
			paths = append(paths, staged.InstancePath)
		}
	}
	return paths, written, sure
}

// isInstance reports whether path is an instance directly under root, one whose
// removal stopped part way included.
func isInstance(root, path string) bool {
	if filepath.Dir(path) != filepath.Clean(root) {
		return false
	}
	instances, err := workspace.EnumerateInstances(root)
	if err != nil {
		return false
	}
	return slices.Contains(instances, path) || workspace.IsLeftover(path)
}

// damagedRecords is unread, as ReadSessionStore gave it, and every one of
// mappings that names no instance path.
func damagedRecords(mappings []workspace.SessionMapping, unread []error) []*workspace.UnreadRecordError {
	var out []*workspace.UnreadRecordError
	for _, err := range unread {
		var rec *workspace.UnreadRecordError
		if !errors.As(err, &rec) {
			rec = &workspace.UnreadRecordError{Err: err}
		}
		out = append(out, rec)
	}
	for _, m := range mappings {
		if rec := m.Pathless(); rec != nil {
			out = append(out, rec)
		}
	}
	return out
}

// damagedFor is the damaged records that keep the instance at instancePath, the
// ones that may be of it before the ones that may be of any, and whether the first
// of them is one of the former. An instance no readable record names is kept beside
// a record of another one too: somebody may have renamed it since, and then nothing
// else says that a session needs it.
func damagedFor(mappings []workspace.SessionMapping, unread []error, instancePath string) (recs []*workspace.UnreadRecordError, here bool) {
	var anywhere []*workspace.UnreadRecordError
	root := filepath.Dir(filepath.Clean(instancePath))
	named := slices.ContainsFunc(mappings, func(m workspace.SessionMapping) bool {
		return m.InstancePath != "" && filepath.Clean(m.InstancePath) == filepath.Clean(instancePath)
	})
	for _, rec := range damagedRecords(mappings, unread) {
		switch place, _ := placeDamaged(root, instancePath, rec); {
		case place == damagedHere || place == damagedElsewhere && !named:
			recs = append(recs, rec)
		case place == damagedAnywhere:
			anywhere = append(anywhere, rec)
		}
	}
	return append(recs, anywhere...), len(recs) > 0
}

// Who reads the reason for a file nobody can place: a person who named the
// instance, or whoever looks at what an automatic removal left.
const (
	anywhereByHand = " and may name any instance, this one too"
	anywhereInPass = " and may name any instance, so no automatic removal runs"
)

// damagedWhy is why the damaged records keep the instance at instancePath, or "".
func damagedWhy(mappings []workspace.SessionMapping, unread []error, instancePath, anywhere string) string {
	recs, here := damagedFor(mappings, unread, instancePath)
	if len(recs) == 0 {
		return ""
	}
	return damagedReason(recs, here, instancePath, anywhere)
}

// damagedReason words what damagedFor found for the instance at instancePath, at
// least one record.
func damagedReason(recs []*workspace.UnreadRecordError, here bool, instancePath, anywhere string) string {
	if here {
		return damagedStep(recs, " and may name this instance")
	}
	// A pass's reason has no room for the age: the pass's own line gives it.
	if _, age := placeDamaged(filepath.Dir(filepath.Clean(instancePath)), instancePath, recs[0]); age != "" && anywhere == anywhereByHand {
		return damagedStep(recs, age+" and may name any instance")
	}
	return damagedStep(recs, anywhere)
}

// anyDamagedWhy is what a person does about the damaged records of the workspace,
// whatever instance each is of, or "" when there is none.
func anyDamagedWhy(mappings []workspace.SessionMapping, unread []error) string {
	recs := damagedRecords(mappings, unread)
	if len(recs) == 0 {
		return ""
	}
	return damagedStep(recs, "")
}

// damagedStep names the first of recs, says what it means for the reader and what
// a person does about it, and last what is wrong with it, which is what a caller
// that cuts the reason may lose. Moving the file out comes after the session is
// gone: without its record, an instance reads as one no session needs.
func damagedStep(recs []*workspace.UnreadRecordError, means string) string {
	more := ""
	if n := len(recs) - 1; n > 0 {
		more = fmt.Sprintf("; %d more like it", n)
	}
	return "session record " + damagedFile(recs[0]) + " is damaged" + means +
		"; repair it in .niwa/sessions as niwa's guide ephemeral-session-instances.md says. Or, if its session's work is over and niwa owes it no wake (leave it when unsure), a person stops and removes it in Claude Code's agent view, then moves the file out: " +
		removal.ScrubEvidence(recs[0].Err.Error(), UnitEvidenceMax) + more
}

func damagedFile(rec *workspace.UnreadRecordError) string {
	return removal.ScrubEvidence(rec.File, 80)
}

// reportUnplaced prints the pass's own line about the damaged records nobody can
// place. They stop every removal the pass makes, not only one instance's, and the
// kept line of an instance is easily read as being about that one.
func reportUnplaced(w io.Writer, root string) {
	mappings, unread, err := workspace.ReadSessionStore(root)
	if err != nil {
		return
	}
	var recs []*workspace.UnreadRecordError
	first := ""
	for _, rec := range damagedRecords(mappings, unread) {
		if place, age := placeDamaged(root, "", rec); place == damagedAnywhere {
			if len(recs) == 0 {
				first = age
			}
			recs = append(recs, rec)
		}
	}
	if len(recs) > 0 {
		fmt.Fprintln(w, "niwa: "+removal.ScrubEvidence(damagedStep(recs,
			first+" and may name any instance, so every automatic removal in this workspace stops until it is repaired or moved out"), GateReasonMax))
	}
}

// reportDamagedHere prints the kept line of a stopped unit nobody asked whether
// its work is over because a damaged record is of it: such a unit is no target, so
// nothing else says why it stays. One that is kept for a record nobody can place
// has reportUnplaced's line.
func reportDamagedHere(w io.Writer, root string, u stoppedUnit) {
	mappings, unread, err := workspace.ReadSessionStore(root)
	if err != nil {
		return
	}
	if _, here := damagedFor(mappings, unread, u.InstancePath); here {
		ReportReapKept(w, KeptUnit{Name: u.Name, Reason: damagedWhy(mappings, unread, u.InstancePath, anywhereInPass), Class: clidoc.AnswerCouldNotCheck})
	}
}

// unrecordedSessions is the Claude sessions started for the instance at
// instancePath that no session record names: the ones its launch records give.
// As in recordReader.launches, only the record of the instance's own dispatch
// counts where the instance gives one. A launch record that can't be read gives
// none here. owned is whether a session record names the instance.
func unrecordedSessions(root, instancePath string) (ids []string, owned bool, err error) {
	entries, err := workspace.ListLaunchRecords(root)
	if len(entries) == 0 && err == nil {
		return nil, false, nil
	}
	mappings, unread, serr := workspace.ReadSessionStore(root)
	if err := errors.Join(err, serr); err != nil {
		return nil, false, fmt.Errorf("the sessions started for it can't be told: %w", err)
	}
	recorded := map[string]bool{}
	for _, m := range mappings {
		recorded[m.SessionID] = true
	}
	for _, rec := range damagedRecords(mappings, unread) {
		// It isn't missing: damagedFor says which instances a damaged record keeps.
		recorded[rec.SessionID()] = true
	}
	own, name := dispatchOf(instancePath), filepath.Base(instancePath)
	for _, e := range entries {
		r := e.Record
		if e.Err != nil || !strings.EqualFold(r.InstanceName, name) || own != "" && r.DispatchID != own {
			continue
		}
		if ObservedAgentMapping(r.Agent) && workspace.ValidSessionID(r.SessionID) && !recorded[r.SessionID] {
			ids = append(ids, r.SessionID)
		}
	}
	return ids, len(ClaudeOwners(mappings, []string{instancePath})) > 0, nil
}

// UnrecordedSessionWhy is why the instance at instancePath stays for a session
// started for it that has no session record and that Claude Code still lists, or
// "". Where no session record names the instance, a session running in its folder
// keeps it too. A session among known has its own checks.
//
// It stands beside a removal's other steps and shares no reading with them: it
// takes paths and ids, reads everything itself, and gives only a sentence. A
// listing it took would otherwise be the answer a later step looks at, and hide
// what came since. It lists only when there is such a session, with the
// ClaudeCalls ctx carries.
func UnrecordedSessionWhy(ctx context.Context, root, instancePath string, known ...string) string {
	ids, owned, err := unrecordedSessions(root, instancePath)
	if err != nil {
		return err.Error()
	}
	ids = slices.DeleteFunc(ids, func(id string) bool { return slices.Contains(known, id) })
	if len(ids) == 0 {
		return ""
	}
	rows, err := ListClaudeSessionsFunc(ctx)
	if err != nil {
		return "Claude Code's sessions could not be listed: " + err.Error()
	}
	if why := unrecordedWhy(ids, rows); why != "" || owned {
		return why
	}
	return RunningHereWhy(rows, instancePath, nil).Reason
}

// unrecordedWhy is why the instance stays while Claude Code lists one of ids,
// which unrecordedSessions gave, or "".
func unrecordedWhy(ids []string, rows []ClaudeSessionRow) string {
	for _, r := range rows {
		if r.SessionID != "" && slices.Contains(ids, r.SessionID) {
			return "session " + r.SessionID + " was started for this instance and Claude Code still lists it, but it has no session record; once its work is over and niwa owes it no wake, a person stops and removes it in Claude Code's agent view; leave it when unsure (see niwa's guide held-sessions.md)"
		}
	}
	return ""
}
