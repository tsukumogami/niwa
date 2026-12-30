package workspace

import (
	"errors"
	"fmt"
	"io/fs"

	"github.com/tsukumogami/niwa/internal/lineage"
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

// The records AuthorityRecordSession goes by.
const (
	SessionFromLaunchRecord = "launch record"
	SessionFromLineageEntry = "lineage entry"
)

// AuthorityRecordSession is the id of the session the authority record of a
// dispatch belongs to, empty when no record names one yet.
//
// The launch record decides when it names a session, since niwa resume moves it,
// and not the lineage entry, to the new id of a session it brought back under
// one. The lineage entry counts only when no launch record names a session.
// record says which of the two it was.
func AuthorityRecordSession(root, dispatchID string) (sessionID, record string, err error) {
	path, err := LaunchRecordPath(root, dispatchID)
	if err != nil {
		return "", "", err
	}
	launch, err := ReadLaunchRecordChecked(root, dispatchID)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return "", "", &AuthoritySessionError{Path: path, Class: launchRecordClass(err), Err: err}
	case launch.SessionID != "":
		return launch.SessionID, SessionFromLaunchRecord, nil
	}

	if path, err = lineageEntryPath(root, dispatchID); err != nil {
		return "", "", err
	}
	entry, found, err := ReadLineageEntry(root, dispatchID)
	if err != nil {
		class := RecordClassUnreadable
		var bad *LineageEntryError
		if errors.As(err, &bad) {
			class = bad.Class
		}
		return "", "", &AuthoritySessionError{Path: path, Class: class, Err: err}
	}
	if found && entry.Parsed.LaterVersion {
		// It can name a session where this niwa doesn't look.
		return "", "", &AuthoritySessionError{Path: path, Class: "is of a later version", Err: lineage.ErrLaterVersion}
	}
	if !found || entry.Parsed.Entry.SessionID == "" {
		return "", "", nil
	}
	return entry.Parsed.Entry.SessionID, SessionFromLineageEntry, nil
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
