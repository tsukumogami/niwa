package dispatchmode

import (
	"errors"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// RecordError is an authority record that is there and can't be used.
type RecordError struct {
	// RootCopy says it is the copy at the workspace root, not the instance's.
	RootCopy bool
	Err      error
}

func (e *RecordError) Error() string { return e.Err.Error() }
func (e *RecordError) Unwrap() error { return e.Err }

// InstanceRecord is the authority record of the dispatch that made instance,
// and whether the instance has one. The instance's own record says only which
// dispatch made it; the one returned is that dispatch's copy at the workspace
// root, the one niwa authority change writes first. rootCopy is false when
// there is no such copy, and only DispatchID is set then. The error is a
// *RecordError.
func InstanceRecord(root, instance string) (rec authority.Record, rootCopy, found bool, err error) {
	own, found, err := workspace.ReadAuthorityRecord(instance)
	if err != nil {
		return authority.Record{}, false, false, &RecordError{Err: err}
	}
	if !found {
		return authority.Record{}, false, false, nil
	}
	rec, rootCopy, err = workspace.ReadAuthorityCopy(root, own.DispatchID)
	if err == nil && rootCopy && rec.DispatchID != own.DispatchID {
		err = errors.New("it names another dispatch")
	}
	if err != nil {
		return authority.Record{}, false, false, &RecordError{RootCopy: true, Err: err}
	}
	if !rootCopy {
		return authority.Record{DispatchID: own.DispatchID}, false, true, nil
	}
	return rec, true, true, nil
}

// Naming finds a dispatch-written session mapping whose instance is instance,
// symlinks resolved. It is how an instance that lost its authority record is
// still known as a dispatch's.
func Naming(mappings []workspace.SessionMapping, instance string) (workspace.SessionMapping, bool) {
	for _, m := range mappings {
		if m.Origin == workspace.MappingOriginDispatch && removalpass.MappingNamesInstance(m, instance) {
			return m, true
		}
	}
	return workspace.SessionMapping{}, false
}
