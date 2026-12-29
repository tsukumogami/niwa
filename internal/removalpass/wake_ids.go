package removalpass

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/launchreg"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// eachAgentRecord calls visit with the folder and the file of every session
// record under the agents' record roots (CallerRecordsRoot), and the document
// in it, nil when it can't be read (ReadSessionRecordDoc). A missing root has
// no records; one that can't be listed is an error.
func eachAgentRecord(visit func(r agentplan.SessionRecords, dir, file string, doc map[string]any)) error {
	for _, ag := range agent.All() {
		spec, ok := enginebase.DispatchLaunchSpec(ag)
		if !ok || len(spec.Records.ResumeIDPath) == 0 || spec.Records.FileName == "" {
			continue
		}
		r := spec.Records
		root := CallerRecordsRoot(r)
		if root == "" {
			continue
		}
		dirs, err := descend(root, r.Depth)
		if err != nil {
			return err
		}
		for _, dir := range dirs {
			doc, _ := ReadSessionRecordDoc(dir, r)
			visit(r, dir, filepath.Join(dir, r.FileName), doc)
		}
	}
	return nil
}

// recordFolderOf reports whether dir is where the agent keeps the record of
// session id: it names the folder by the id or by its first eight or more
// characters.
func recordFolderOf(dir, id string) bool {
	name := filepath.Base(dir)
	return len(name) >= 8 && strings.HasPrefix(id, name)
}

// WakeRunningID is the id a wake of the session recorded as original has to
// lock and ask about beside original: the one the agent's record of original
// says it runs under, or original when it names no other.
//
// It differs from ResumedRunningID in what it does when the records don't tie
// the two together. A record that is gone, the agent's or the session mapping,
// is no obstacle, and without the mapping the named id is given as it is.
// Records that contradict each other are an error, and so is one that can't be
// read: the wake might otherwise miss an id the session runs under. Of the
// agent's unreadable records only the session's own counts, told by its folder
// (recordFolderOf), and only when no other record of original can be read. The
// error names the file and what a person can do about it.
func WakeRunningID(original, instancePath, root string) (string, error) {
	type named struct{ file, id, cwd string }
	var own []named
	byResume := map[string][]string{} // the files that name an id as the one they continue under
	found, damaged := false, ""
	err := eachAgentRecord(func(r agentplan.SessionRecords, dir, file string, doc map[string]any) {
		if doc == nil {
			if _, err := os.Lstat(file); recordFolderOf(dir, original) && !errors.Is(err, fs.ErrNotExist) {
				damaged = file
			}
			return
		}
		id, resume := StringAt(doc, r.IDPath), StringAt(doc, r.ResumeIDPath)
		if resume != "" && resume != id {
			byResume[resume] = append(byResume[resume], file)
		}
		if id != original {
			return
		}
		found = true
		if resume != "" && resume != id {
			own = append(own, named{file, resume, StringAt(doc, r.CwdPath)})
		}
	})
	switch {
	case err != nil:
		return "", fmt.Errorf("the agent's session records can't be listed: %w; try again once they can", err)
	case !found && damaged != "":
		return "", fmt.Errorf("the agent's record of session %s, %s, can't be read; repair it, or move its folder away if the session has ended", original, damaged)
	case len(own) == 0:
		return original, nil
	case len(own) > 1:
		return "", fmt.Errorf("two of the agent's records, %s and %s, each say which id session %s runs under; move away the folder of the one that isn't current", own[0].file, own[1].file, original)
	}
	running := own[0]
	refuse := func(format string, args ...any) (string, error) {
		return "", fmt.Errorf("%s says session %s runs under another id, but %s", running.file, original, fmt.Sprintf(format, args...))
	}
	const old = "; move its folder away if that record is out of date"
	if !workspace.ValidSessionID(running.id) {
		return refuse("that isn't a session id%s", old)
	}
	if files := byResume[running.id]; len(files) > 1 {
		return refuse("%s and %s name the same one; move away the folder of the one that isn't current", files[0], files[1])
	}
	instance := workspace.CanonicalPath(instancePath)
	if !filepath.IsAbs(running.cwd) || !removal.PathWithin(NormalizePath(running.cwd), instance) {
		return refuse("not in instance %s%s", instance, old)
	}
	mapping := filepath.Join(root, workspace.StateDir, "sessions", original+".json")
	switch m, err := workspace.ReadSessionMapping(root, original); {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return refuse("niwa's record of the session, %s, can't be read: %v; repair it", mapping, err)
	case m.Origin != workspace.MappingOriginDispatch || !MappingNamesInstance(m, instance):
		return refuse("niwa's record of the session, %s, isn't of a session it started in instance %s; repair it", mapping, instance)
	}
	return running.id, nil
}

// AgentRecordsNaming gives the agent's records that name sessionID, as the
// session's own id or as the one it continues under. One that can't be read
// names nobody. A registration asks (launchreg.Registering).
func AgentRecordsNaming(sessionID string) ([]launchreg.AgentRecord, error) {
	var out []launchreg.AgentRecord
	err := eachAgentRecord(func(r agentplan.SessionRecords, _, _ string, doc map[string]any) {
		if doc == nil {
			return
		}
		id, cwd := StringAt(doc, r.IDPath), StringAt(doc, r.CwdPath)
		if id != sessionID && StringAt(doc, r.ResumeIDPath) != sessionID {
			return
		}
		if filepath.IsAbs(cwd) {
			cwd = NormalizePath(cwd)
		}
		out = append(out, launchreg.AgentRecord{SessionID: id, Cwd: cwd})
	})
	return out, err
}
