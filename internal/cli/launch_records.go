package cli

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/claudeconfig"
	"github.com/tsukumogami/niwa/internal/cli/sessionattach"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// launchRecordGrace is how young a launch record is kept regardless of its
// transcript. A dispatch writes its record once it has captured the session
// id, which can be before Claude Code has written the first line of the
// transcript, and a reap running alongside it must not read that gap as a
// transcript that is gone.
const launchRecordGrace = time.Hour

// sweepLaunchRecords removes the launch records whose transcripts Claude Code
// no longer holds, and keeps every other one. It returns how many it removed.
//
// A record is the only way back into a worker's launch posture once its
// instance is gone, so the rule only ever removes on positive evidence: the
// transcript's path answers "does not exist" under a projects directory that
// does. The projects directory is the one Claude Code writes to: under
// CLAUDE_CONFIG_DIR when it is set, under home's .claude otherwise. A
// transcript that exists, a projects directory that is missing or can't be
// read, a home that can't be found, a CLAUDE_CONFIG_DIR that isn't an
// absolute path, an agent whose transcripts niwa
// doesn't know how to find, and a record younger than launchRecordGrace all
// keep the record. A file that isn't a record niwa can read is kept with one
// warning line naming it, and the sweep goes on with the others. A path or
// error a warning names passes removal.ScrubEvidence first: a record's
// file name and its decode error come from whatever wrote the file.
func sweepLaunchRecords(workspaceRoot, home string, w io.Writer, now time.Time) int {
	entries, err := workspace.ListLaunchRecords(workspaceRoot)
	if err != nil {
		fmt.Fprintf(w, "niwa: warning: could not read the launch store %s: %s\n",
			removal.ScrubEvidence(workspace.LaunchDir(workspaceRoot), 400), removal.ScrubEvidence(err.Error(), 400))
		return 0
	}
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
		if !workspace.ValidSessionID(rec.SessionID) || !validInstanceName(rec.InstanceName) {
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
		if now.Sub(rec.WrittenAt) < launchRecordGrace {
			continue
		}
		transcript := sessionattach.TranscriptPathIn(claudeDir, filepath.Join(workspaceRoot, rec.InstanceName), rec.SessionID)
		if _, err := os.Lstat(transcript); err == nil || !errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err := workspace.RemoveLaunchRecord(workspaceRoot, rec.DispatchID); err != nil {
			fmt.Fprintf(w, "niwa: warning: could not remove launch record %s: %s\n",
				removal.ScrubEvidence(path, 400), removal.ScrubEvidence(err.Error(), 400))
			continue
		}
		removed++
	}
	return removed
}

// validInstanceName reports whether name is one path component naming an
// instance under the workspace root, so a record can't point the transcript
// lookup anywhere else.
func validInstanceName(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, `/\`)
}

// dispatchPlace places niwa dispatch's caller for the launch record, so the
// dispatch mode records who chose it as a later change records its setter,
// and for --pass-on, which only a person may give. Beyond that, dispatch's
// own rules read the walk and the caller key directly and don't change with
// it. A variable so tests can fix the placement.
var dispatchPlace = func(root string) attribution.Attribution { return callerplace.Place(root) }

// evidenceUnrecordablePlacement is the evidence dispatch records when its
// caller's placement can't stand in a record.
const evidenceUnrecordablePlacement = "placement could not be recorded"

// launchRecordAttribution is the attribution dispatch writes in the launch
// record: its caller's placement, or kind unknown with
// evidenceUnrecordablePlacement when the placement can't stand in a record,
// so the record says niwa couldn't tell rather than say nothing.
func launchRecordAttribution(root string) *attribution.Attribution {
	a := dispatchPlace(root)
	if a.Check(workspace.ValidSessionID) != nil {
		a = attribution.Attribution{Kind: attribution.Unknown, Evidence: evidenceUnrecordablePlacement}
	}
	return &a
}
