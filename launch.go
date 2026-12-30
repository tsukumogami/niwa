package niwa

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The values of UnreadRecord.Reason.
const (
	UnreadName       = "name"          // the file's name isn't a launch record's
	UnreadFileChecks = "file-checks"   // a symlink, or not a file only this account can read and write
	UnreadTooLarge   = "too-large"     // more than a launch record can hold
	UnreadMalformed  = "malformed"     // the file holds no launch record
	UnreadLater      = "later-version" // a later niwa wrote it
	UnreadFailed     = "read-failed"   // reading the file failed
)

// LaunchRecords is what a workspace's launch store holds.
type LaunchRecords struct {
	Records []LaunchRecord // ordered by dispatch id
	Unread  []UnreadRecord // ordered by name
}

// LaunchRecord is one session niwa dispatched, or one whose launch a program
// composed with ComposeLaunch. niwa keeps more about a launch,
// the session's environment among it, and none of that is here. Instance and
// SessionID are empty when the record holds no valid one.
type LaunchRecord struct {
	DispatchID string
	Instance   string // the instance's name; niwa may have removed the instance
	Agent      string
	SessionID  string // the id niwa recorded for the session
}

// UnreadRecord is a file in the launch store that gave no record. A directory
// in the store, and the temporary file of a write that didn't finish, whose name
// ends in .tmp, aren't listed.
type UnreadRecord struct {
	Name   string // the file's name
	Reason string // one of the Unread constants, never text from the file
	// LaterNiwa is true when a later niwa than this one wrote the file.
	LaterNiwa bool
}

// ReadLaunchRecords reads the launch records of the workspace whose root is
// workspaceRoot, an absolute path. The workspace needn't be registered, and
// its configuration may be part way through a refresh. It returns what the store
// still holds: niwa removes a record once the agent's transcript of the session
// is gone. It changes nothing.
//
// The error is an *Error. A path that isn't absolute, or that holds no
// workspace, has the reason workspace-unknown. A launch store that fails
// niwa's own check, being a symlink or open to another account, is an error
// too, and never an empty answer. A file in the store that can't be used is no
// error: it is in Unread. A workspace that has launched nothing gives no
// records.
//
// It sets no time limit of its own. Once ctx has ended the call returns ctx's
// error, though a single read of a file isn't cut short. Several goroutines
// may call it at once, and may read one LaunchRecords.
func ReadLaunchRecords(ctx context.Context, workspaceRoot string) (*LaunchRecords, error) {
	if err := ctx.Err(); err != nil {
		return nil, newError(err)
	}
	if !filepath.IsAbs(workspaceRoot) {
		return nil, newError(enginebase.Refuse(clidoc.ReasonWorkspaceUnknown, "the workspace %q isn't an absolute path", workspaceRoot))
	}
	switch state := sessionlist.ProbeWorkspaceRoot(workspaceRoot); state {
	// A refresh of the configuration leaves the launch store alone.
	case clidoc.RowOK, clidoc.RowMidRefresh:
	case clidoc.RowRootUnreadable:
		return nil, newError(fmt.Errorf("the workspace %s can't be read", workspaceRoot))
	default:
		return nil, newError(enginebase.Refuse(clidoc.ReasonWorkspaceUnknown, "no workspace is at %s: %s", workspaceRoot, state))
	}
	entries, err := workspace.ListLaunchRecordsContext(ctx, workspaceRoot)
	if err != nil {
		return nil, newError(err)
	}
	l := &LaunchRecords{}
	for _, e := range entries {
		switch {
		case e.Err == nil:
			r := LaunchRecord{DispatchID: e.Record.DispatchID, Agent: enginebase.Text(e.Record.Agent)}
			// Reading a record doesn't check these two.
			if name, ok := clidoc.Clean(e.Record.InstanceName); ok && enginebase.ValidInstanceName(name) {
				r.Instance = name
			}
			if workspace.ValidSessionID(e.Record.SessionID) {
				r.SessionID = e.Record.SessionID
			}
			l.Records = append(l.Records, r)
		case errors.Is(e.Err, fs.ErrNotExist):
			// Removed since the store was listed.
		default:
			reason := unreadReason(e.Err)
			l.Unread = append(l.Unread, UnreadRecord{Name: enginebase.Text(e.Name), Reason: reason, LaterNiwa: reason == UnreadLater})
		}
	}
	return l, nil
}

// unreadReason is the word for a launch record's error, whose text can quote
// the file.
func unreadReason(err error) string {
	for _, r := range []struct {
		mark error
		word string
	}{
		{workspace.ErrLaunchRecordName, UnreadName},
		{workspace.ErrLaunchRecordUnchecked, UnreadFileChecks},
		{workspace.ErrLaunchRecordTooLarge, UnreadTooLarge},
		{workspace.ErrLaunchRecordLater, UnreadLater},
		{workspace.ErrLaunchRecordMalformed, UnreadMalformed},
	} {
		if errors.Is(err, r.mark) {
			return r.word
		}
	}
	return UnreadFailed
}
