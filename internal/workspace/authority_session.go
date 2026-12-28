package workspace

import (
	"errors"
	"fmt"
	"io/fs"
)

// AuthoritySessionError is a record that says which session an authority record
// belongs to and can't be read.
type AuthoritySessionError struct {
	Path  string
	Class string // what is wrong with the file, such as "is malformed"
	Err   error
}

func (e *AuthoritySessionError) Error() string {
	return fmt.Sprintf("%s %s: %v", e.Path, e.Class, e.Err)
}

func (e *AuthoritySessionError) Unwrap() error { return e.Err }

// AuthorityRecordSession is the id of the session the authority record of a
// dispatch belongs to, empty when no record names one yet. An instance can hold
// one session after another, all of one dispatch, and only one authority record.
//
// The launch record decides when it names a session. It is the last record niwa
// writes when the session changes: niwa resume moves it, and only it, to the new
// id of a session it brought back under one, and a composed launch writes it
// after the authority record and the lineage entry. The lineage entry counts only
// when no launch record names a session.
func AuthorityRecordSession(root, dispatchID string) (string, error) {
	path, err := LaunchRecordPath(root, dispatchID)
	if err != nil {
		return "", err
	}
	launch, err := ReadLaunchRecordChecked(root, dispatchID)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return "", &AuthoritySessionError{Path: path, Class: launchRecordClass(err), Err: err}
	case launch.SessionID != "":
		return launch.SessionID, nil
	}

	if path, err = lineageEntryPath(root, dispatchID); err != nil {
		return "", err
	}
	entry, found, err := ReadLineageEntry(root, dispatchID)
	if err != nil {
		class := RecordClassUnreadable
		var bad *LineageEntryError
		if errors.As(err, &bad) {
			class = bad.Class
		}
		return "", &AuthoritySessionError{Path: path, Class: class, Err: err}
	}
	if !found {
		return "", nil
	}
	return entry.Parsed.Entry.SessionID, nil
}

// launchRecordClass says what is wrong with a launch record that gave err.
func launchRecordClass(err error) string {
	switch {
	case errors.Is(err, ErrLaunchRecordUnchecked):
		return "fails its file checks"
	case errors.Is(err, ErrLaunchRecordTooLarge):
		return "is too large"
	case errors.Is(err, ErrLaunchRecordLater):
		return "is of a later version"
	case errors.Is(err, ErrLaunchRecordMalformed):
		return RecordClassMalformed
	}
	return RecordClassUnreadable
}
