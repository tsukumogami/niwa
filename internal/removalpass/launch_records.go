package removalpass

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/claudeconfig"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/launchreg"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/sessiontranscript"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// LaunchRecordGrace is how young a launch record is kept regardless of its
// transcript. A dispatch writes its record once it has captured the session
// id, which can be before Claude Code has written the first line of the
// transcript, and a reap running alongside it must not read that gap as a
// transcript that is gone.
const LaunchRecordGrace = time.Hour

// findTranscriptFunc looks for a session's transcript. A variable so a test can
// change the workspace while the sweep looks.
var findTranscriptFunc = sessiontranscript.Find

// sweepRunningModes removes the old running mode records of sessions no launch
// record names and no program holds. A session still running writes its own again
// at its next tool call. Nothing is swept when niwa can't tell which sessions
// those are: a launch record can't be read or names no valid session, a file
// beside them has a name that is no dispatch's, the holder records can't be
// listed, or one that can't be read has no session id in its file name. The
// record of a session mapped to a protected instance stays too. So does that of a
// session whose mapping doesn't say its instance, while the workspace has a list:
// a mapping that can't be read and isn't named for a session, or that has no valid
// session id in it, stops the sweep.
func sweepRunningModes(workspaceRoot string, entries []workspace.LaunchRecordEntry, w io.Writer, now time.Time) {
	owned := map[string]bool{}
	for _, e := range entries {
		// An entry with an error has no record, and its file name gives a
		// dispatch id at most, not whose session it is.
		if !workspace.ValidSessionID(e.Record.SessionID) {
			return
		}
		owned[e.Record.SessionID] = true
	}
	// A folder that can't be listed is named in the kept line of every instance.
	holders, unread, err := launchreg.ListHolders(workspaceRoot)
	if err != nil {
		return
	}
	for _, u := range unread {
		if u.SessionID == "" {
			return
		}
		owned[u.SessionID] = true
	}
	for _, h := range holders {
		if keepsInstance(h, now) {
			owned[h.SessionID] = true
		}
	}
	if workspace.HasProtected(workspaceRoot) {
		mappings, unread, err := workspace.ReadSessionStore(workspaceRoot)
		if err != nil {
			return
		}
		for _, err := range unread {
			var u *workspace.UnreadRecordError
			if !errors.As(err, &u) || u.SessionID() == "" {
				return
			}
			owned[u.SessionID()] = true
		}
		for _, m := range mappings {
			if !workspace.ValidSessionID(m.SessionID) {
				return
			}
			if m.InstancePath == "" || ProtectedWhy(workspaceRoot, m.InstancePath).Reason != "" {
				owned[m.SessionID] = true
			}
		}
	}
	if err := workspace.SweepRunningModes(workspaceRoot, owned, now); err != nil {
		fmt.Fprintf(w, "niwa: warning: sweeping the running mode records: %s\n", removal.ScrubEvidence(err.Error(), 400))
	}
}

// SweepLaunchRecords removes the launch records whose transcripts Claude Code
// no longer holds, and keeps every other one. It returns how many it removed.
// The running mode records no launch record names and no program holds are swept
// with them, and aren't in the count (sweepRunningModes).
//
// A record is the only way back into a worker's launch posture once its
// instance is gone, so the rule only ever removes on positive evidence: the
// transcript's path answers "does not exist" under a projects directory that
// does. The projects directory is the one Claude Code writes to: under
// CLAUDE_CONFIG_DIR when it is set, under home's .claude otherwise. A
// transcript that exists, a projects directory that is missing or can't be
// read, a home that can't be found, a CLAUDE_CONFIG_DIR that isn't an
// absolute path, an agent whose transcripts niwa
// doesn't know how to find, a record younger than LaunchRecordGrace, and a
// session a program that hosts Claude Code holds (launchRecordHeld) all keep the
// record. A file that isn't a record niwa can read is kept
// with one warning line naming it, and the sweep goes on with the others. A path
// or error a warning names passes removal.ScrubEvidence first: a record's
// file name and its decode error come from whatever wrote the file.
//
// The holder records that keep nothing any more go in the same sweep, whether
// or not there are launch records (sweepHolders). They aren't in the count.
func SweepLaunchRecords(workspaceRoot, home string, w io.Writer, now time.Time) int {
	sweepHolders(workspaceRoot, w, now)
	entries, err := workspace.ListLaunchRecords(workspaceRoot)
	if err != nil {
		fmt.Fprintf(w, "niwa: warning: could not read the launch store %s, so no launch record was removed: %s\n",
			removal.ScrubEvidence(workspace.LaunchDir(workspaceRoot), 400), removal.ScrubEvidence(err.Error(), 400))
		return 0
	}
	sweepRunningModes(workspaceRoot, entries, w, now)
	if len(entries) == 0 {
		return 0
	}
	// Transcripts sit under CLAUDE_CONFIG_DIR when it is set, as Claude Code
	// writes them. A relative value is no evidence of anything: claudeconfig
	// reads it as unset, but a transcript missing from ~/.claude would then
	// remove a record whose transcript sits wherever Claude Code put it, so
	// the sweep keeps every record instead. A directory that isn't absolute
	// is no evidence either.
	claudeDir := claudeconfig.Dir(home, os.Getenv)
	projectsReadable := false
	if !claudeconfig.IgnoredRelative(os.Getenv) && filepath.IsAbs(claudeDir) {
		if info, err := os.Stat(filepath.Join(claudeDir, "projects")); err == nil && info.IsDir() {
			projectsReadable = true
		}
	}
	removed := 0
	for _, e := range entries {
		path := filepath.Join(workspace.LaunchDir(workspaceRoot), e.Name)
		if e.Err != nil {
			fmt.Fprintf(w, "niwa: warning: kept launch record %s: %s\n",
				removal.ScrubEvidence(path, 400), removal.ScrubEvidence(e.Err.Error(), 400))
			continue
		}
		rec := e.Record
		if !workspace.ValidSessionID(rec.SessionID) || !enginebase.ValidInstanceName(rec.InstanceName) {
			fmt.Fprintf(w, "niwa: warning: kept launch record %s: it does not name a valid session and instance\n",
				removal.ScrubEvidence(path, 400))
			continue
		}
		if !projectsReadable {
			continue
		}
		if ag, err := agent.ParseAgent(rec.Agent); err != nil || ag != agent.AgentClaude {
			continue
		}
		if now.Sub(rec.WrittenAt) < LaunchRecordGrace {
			continue
		}
		if launchRecordHeld(workspaceRoot, rec, now) || launchRecordProtected(workspaceRoot, rec) {
			continue
		}
		// Only a session with no file at all loses its record. One niwa can't
		// read, or doesn't accept as this worker's, isn't proof the
		// transcript is gone.
		_, err := findTranscriptFunc(sessiontranscript.Query{
			ClaudeDir: claudeDir, Instance: filepath.Join(workspaceRoot, rec.InstanceName), SessionID: rec.SessionID, Deep: true,
		})
		var missing *sessiontranscript.NotFoundError
		if !errors.As(err, &missing) || len(missing.Rejected) > 0 {
			continue
		}
		gone, err := dropLaunchRecord(workspaceRoot, rec, now)
		if err != nil {
			fmt.Fprintf(w, "niwa: warning: could not remove launch record %s: %s\n",
				removal.ScrubEvidence(path, 400), removal.ScrubEvidence(err.Error(), 400))
			continue
		}
		if gone {
			removed++
		}
	}
	return removed
}

// launchRecordProtected reports whether the workspace's list keeps the instance
// rec names, or may.
func launchRecordProtected(root string, rec workspace.LaunchRecord) bool {
	return ProtectedWhy(root, filepath.Join(root, rec.InstanceName)).Reason != ""
}

// dropLaunchRecord removes a launch record the sweep chose, and reports whether
// it did. Registering a session takes the instance's lock, so in a workspace
// with holder records whether the session is held is asked again under it, last
// before the removal. Without the lock the record is left for a later pass
// (lockUntaken). A workspace without holder records takes no lock.
func dropLaunchRecord(root string, rec workspace.LaunchRecord, now time.Time) (bool, error) {
	if anyHolder(root) || workspace.HasProtected(root) {
		release, err := instancelock.Take(filepath.Join(root, rec.InstanceName), "reap")
		if err != nil {
			return false, lockUntaken(err)
		}
		defer release()
		if launchRecordHeld(root, rec, now) || launchRecordProtected(root, rec) {
			return false, nil
		}
	}
	if err := workspace.RemoveLaunchRecord(root, rec.DispatchID); err != nil {
		return false, err
	}
	return true, nil
}
