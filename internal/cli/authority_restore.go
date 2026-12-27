package cli

import (
	"fmt"
	"io"
	"path/filepath"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// restoreAuthorityRecordFunc is the restore resume and reset run, a variable
// so a test can watch the order it runs in.
var restoreAuthorityRecordFunc = workspace.RestoreAuthorityRecord

// restoreAuthorityRecord writes the authority record of dispatchID back into
// an instance niwa resume restored or niwa reset recreated, from the copy
// the workspace root keeps. A dispatch with no copy, one dispatched before
// records existed, gets no record and no warning. A copy that can't be used
// (malformed, unreadable, of a later schema version, naming another
// dispatch, or locked past the wait) restores nothing: one warning names the
// dispatch, and the session runs without a record rather than with one
// niwa guessed. It never refuses the command that called it.
func restoreAuthorityRecord(stderr io.Writer, root, instancePath, dispatchID string) {
	if !authority.ValidDispatchID(dispatchID) {
		return
	}
	if _, err := restoreAuthorityRecordFunc(root, instancePath, dispatchID); err != nil {
		fmt.Fprintf(stderr, "niwa: warning: the authority record of dispatch %s wasn't restored (%v), so the session runs without one\n", dispatchID, err)
	}
}

// instanceDispatchID is the dispatch whose authority record reset puts back
// into the instance it recreates: the one the instance's own record names,
// or, when that record is missing or can't be read, the one the newest
// session mapping for the instance names. "" when neither names one, as for
// an instance no dispatch made. Mappings that are needed and can't be read are
// an error.
func instanceDispatchID(root, instancePath string) (string, error) {
	if rec, found, err := workspace.ReadAuthorityRecord(instancePath); err == nil && found && authority.ValidDispatchID(rec.DispatchID) {
		return rec.DispatchID, nil
	}
	resolved, err := filepath.EvalSymlinks(instancePath)
	if err != nil {
		return "", nil
	}
	mappings, err := workspace.ListSessionMappings(root)
	if err != nil {
		return "", err
	}
	var named []workspace.SessionMapping
	for _, m := range mappings {
		if removalpass.MappingNamesInstance(m, resolved) {
			named = append(named, m)
		}
	}
	for _, m := range workspace.NewestMappingPerInstance(named) {
		if authority.ValidDispatchID(m.DispatchID) {
			return m.DispatchID, nil
		}
	}
	return "", nil
}
