package removalpass_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/claudeconfig"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/testutil/fixturews"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// strayID is a session no record of niwa's names.
const strayID = "99999999-0000-4000-8000-000000000009"

// unplaced is what the reason says of a session niwa can't place.
const unplaced = "which instance it worked in can't be told"

func claudePath(c *cut, parts ...string) string {
	return filepath.Join(append([]string{c.w.Home, ".claude"}, parts...)...)
}

// owe has the session under id owed a wake, with its transcript in the stopped
// session's instance and no marker.
func (c *cut) owe(t *testing.T, id string, more ...string) {
	t.Helper()
	c.transcript(t, id, more...)
	c.state(t, id, observe.UnstickState{PendingWake: c.pending()})
}

// stray has a session with no transcript, no job entry and no marker owed a
// wake.
func (c *cut) stray(t *testing.T) {
	t.Helper()
	c.state(t, strayID, observe.UnstickState{PendingWake: c.pending()})
}

// folders makes the three folders of Claude Code's that say a session is gone.
func (c *cut) folders(t *testing.T) {
	t.Helper()
	for _, name := range []string{"jobs", "projects", "sessions"} {
		if err := os.MkdirAll(claudePath(c, name), 0o700); err != nil {
			t.Fatal(err)
		}
	}
}

func remove(t *testing.T, path string) {
	t.Helper()
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
}

// forget has Claude Code keep nothing of the stopped session.
func (c *cut) forget(t *testing.T) {
	t.Helper()
	remove(t, filepath.Dir(c.w.JobPath(c.w.Stopped)))
	remove(t, c.w.TranscriptPath(c.w.Stopped))
}

// job changes the stopped session's job entry and files it under the id it
// then has, and the listing's row with it.
func (c *cut) job(t *testing.T, change func(doc map[string]any)) {
	t.Helper()
	old := c.w.JobPath(c.w.Stopped)
	data, err := os.ReadFile(old)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	change(doc)
	remove(t, filepath.Dir(old))
	id := doc["sessionId"].(string)
	writeFile(t, claudePath(c, "jobs", id[:8], "state.json"), marshal(t, doc))
	rows := c.rows(t)
	for _, r := range rows {
		if r["sessionId"] == c.w.Stopped.ID {
			r["sessionId"] = id
			if _, ok := r["id"]; ok {
				r["id"] = id[:8]
			}
		}
	}
	writeFile(t, c.listing(), marshal(t, rows))
}

func (c *cut) listing() string {
	return filepath.Join(filepath.Dir(c.w.Home), "bin", "agents.json")
}

func (c *cut) rows(t *testing.T) []map[string]any {
	t.Helper()
	data, err := os.ReadFile(c.listing())
	if err != nil {
		t.Fatal(err)
	}
	var rows []map[string]any
	if err := json.Unmarshal(data, &rows); err != nil {
		t.Fatal(err)
	}
	return rows
}

// remap changes the stopped session's mapping, as niwa resume does when the
// session goes on under another id.
func (c *cut) remap(t *testing.T, change func(m *workspace.SessionMapping)) {
	t.Helper()
	old := c.w.Stopped.ID
	m, err := workspace.ReadSessionMapping(c.w.Root, old)
	if err != nil {
		t.Fatal(err)
	}
	change(&m)
	if m.SessionID != old {
		if err := workspace.DeleteSessionMapping(c.w.Root, old); err != nil {
			t.Fatal(err)
		}
	}
	if err := workspace.WriteSessionMapping(c.w.Root, m); err != nil {
		t.Fatal(err)
	}
}

// resumed has the session go on under newID, with niwa's mapping, Claude Code's
// job entry and the listing all under it.
func (c *cut) resumed(t *testing.T) {
	t.Helper()
	c.remap(t, func(m *workspace.SessionMapping) { m.SessionID = newID })
	c.job(t, func(doc map[string]any) { doc["sessionId"] = newID })
}

// process has Claude Code's record of process pid say doc.
func (c *cut) process(t *testing.T, pid int, doc string) {
	t.Helper()
	writeFile(t, claudePath(c, "sessions", fmt.Sprintf("%d.json", pid)), doc)
}

// elsewhere has the watcher's marker put strayID in the running session's
// instance.
func (c *cut) elsewhere(t *testing.T) {
	t.Helper()
	m := c.marker(strayID)
	m.Instance = c.w.Running.Dir
	c.mark(t, m)
}

// inFolder writes strayID's transcript into the project folder of dir, with
// lines that name cwd when it isn't empty.
func (c *cut) inFolder(t *testing.T, dir, cwd string) string {
	t.Helper()
	path := filepath.Join(claudeconfig.ProjectDir(claudePath(c), dir), strayID+".jsonl")
	line := map[string]any{"type": "user", "uuid": "call-1", "timestamp": c.stopped.Format(time.RFC3339Nano)}
	if cwd != "" {
		line["cwd"] = cwd
	}
	writeFile(t, path, marshal(t, line)+"\n")
	return path
}

// turnIn is inFolder with a whole turn after the stop.
func (c *cut) turnIn(t *testing.T, dir string) {
	t.Helper()
	path := c.inFolder(t, dir, dir)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, string(data)+c.laterTurn(t))
}

// configElsewhere sets Claude Code's folder to another one, where all three
// places can be read.
func (c *cut) configElsewhere(t *testing.T) {
	t.Helper()
	at := filepath.Join(filepath.Dir(c.w.Home), "moved")
	for _, name := range []string{"jobs", "projects", "sessions"} {
		if err := os.MkdirAll(filepath.Join(at, name), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv(claudeconfig.EnvVar, at)
}

// launched has the launch record of the stopped session's instance name newID.
func (c *cut) launched(t *testing.T) {
	t.Helper()
	rec, err := workspace.ReadLaunchRecordChecked(c.w.Root, c.w.Stopped.DispatchID)
	if err != nil {
		t.Fatal(err)
	}
	rec.SessionID = newID
	if err := workspace.WriteLaunchRecord(c.w.Root, rec); err != nil {
		t.Fatal(err)
	}
}

// movedOn has strayID owed a wake with everything that can be read of it in the
// running session's instance.
func (c *cut) movedOn(t *testing.T) {
	t.Helper()
	c.folders(t)
	c.stray(t)
	c.inFolder(t, c.w.Running.Dir, c.w.Running.Dir)
}

// midID is an id a session woken twice ran under between newID and strayID.
const midID = "55555555-0000-4000-8000-000000000005"

// wentOn has a job entry, which names the running session's instance, say that
// the session went on from one id to the next, for each pair of ids.
func (c *cut) wentOn(t *testing.T, ids ...string) {
	t.Helper()
	for i := 1; i < len(ids); i++ {
		writeFile(t, claudePath(c, "jobs", ids[i-1][:8], "state.json"), marshal(t, map[string]any{"sessionId": ids[i-1], "resumeSessionId": ids[i], "cwd": c.w.Running.Dir}))
	}
}

func launchPath(s fixturews.Session) string {
	return filepath.Join(workspace.LaunchDir(s.Root), s.DispatchID+".json")
}

func breakLaunch(t *testing.T, s fixturews.Session) {
	t.Helper()
	writeFile(t, launchPath(s), "{")
}

// breakMapping has niwa's mapping of session id hold doc.
func (c *cut) breakMapping(t *testing.T, id, doc string) {
	t.Helper()
	writeFile(t, fixturews.MappingPath(fixturews.Session{Root: c.w.Root, ID: id}), doc)
}

// brokenLine has strayID's transcript in the running session's instance end in a
// line cut off before it names a folder, and gives the transcript's path.
func (c *cut) brokenLine(t *testing.T) string {
	t.Helper()
	path := c.inFolder(t, c.w.Running.Dir, c.w.Running.Dir)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, string(data)+`{"type":"attachment","uuid":"cut-1"`+"\n")
	return path
}

// noProcess is a pid no system gives out.
const noProcess = 1 << 30

// Each case is a state file that no marker and no mapping ties to the stopped
// session's instance. The words are the one reason that instance stays for.
func TestOwedWakes_WithoutAMarker(t *testing.T) {
	type kase struct {
		set  func(t *testing.T, c *cut)
		want string
		// names is what else the reason has to say.
		names string
		// long is what it may say in place of names where the paths are long.
		// Empty is a case that has to say all of names at 62 too. At 110 only the
		// cases with a long are run.
		long string
		// cut is whether the reason is longer than fits, at 30 already: the error in it
		// names a path of its own.
		cut bool
	}
	kases := map[string]kase{
		// The session's other ids.
		"under a later id": {set: func(t *testing.T, c *cut) { c.owe(t, newID) }, want: owes},
		"under a later id, given up on": {set: func(t *testing.T, c *cut) {
			c.transcript(t, newID)
			c.state(t, newID, observe.UnstickState{DroppedWake: c.dropped()})
		}, want: gaveUp},
		"under a later id, by the transcript alone": {set: func(t *testing.T, c *cut) {
			c.owe(t, newID)
			remove(t, filepath.Dir(c.w.JobPath(c.w.Stopped)))
		}, want: owes},
		"under a later id, by the job entry alone": {set: func(t *testing.T, c *cut) {
			c.state(t, newID, observe.UnstickState{PendingWake: c.pending()})
			c.job(t, func(doc map[string]any) { doc["resumeSessionId"] = newID })
		}, want: turnOpen},
		"under a later id, by the launch record alone": {set: func(t *testing.T, c *cut) {
			c.state(t, newID, observe.UnstickState{PendingWake: c.pending()})
			c.launched(t)
		}, want: turnOpen},
		"under an earlier id": {set: func(t *testing.T, c *cut) {
			c.resumed(t)
			c.owe(t, c.w.Stopped.ID)
		}, want: owes},
		"under an earlier id, beside a marker for the later one": {set: func(t *testing.T, c *cut) {
			c.resumed(t)
			c.mark(t, c.marker(newID))
			c.owe(t, c.w.Stopped.ID)
		}, want: owes},
		"beside a mapping that can't be read": {set: func(t *testing.T, c *cut) {
			c.owe(t, strayID)
			writeFile(t, fixturews.MappingPath(fixturews.Session{Root: c.w.Root, ID: strayID}), "{")
		}, want: owes},
		"a state file that can't be read either": {set: func(t *testing.T, c *cut) {
			c.owe(t, newID)
			writeFile(t, filepath.Join(observe.UnstickDir(c.w.Home), newID+".json"), "{")
		}, want: "the watcher's state file can't be read", names: newID},

		// The wake is over.
		"under a later id, a turn since": {set: func(t *testing.T, c *cut) { c.owe(t, newID, c.laterTurn(t)) }},
		"under an earlier id, a turn since under the later one": {set: func(t *testing.T, c *cut) {
			c.resumed(t)
			c.owe(t, c.w.Stopped.ID)
			c.transcript(t, newID, c.laterTurn(t))
		}},
		"under a later id, a state that owes nothing": {set: func(t *testing.T, c *cut) {
			c.transcript(t, newID)
			c.state(t, newID, observe.UnstickState{Attempts: 1, LastAttempt: c.stopped})
		}},

		// No record says where the session worked.
		"a job entry that can't be read": {set: func(t *testing.T, c *cut) {
			c.folders(t)
			c.stray(t)
			writeFile(t, claudePath(c, "jobs", "88888888", "state.json"), "{")
		}, want: unplaced, names: filepath.Join("jobs", "88888888", "state.json")},
		"no jobs folder": {set: func(t *testing.T, c *cut) {
			c.folders(t)
			c.stray(t)
			remove(t, claudePath(c, "jobs"))
		}, want: unplaced, names: filepath.Join(".claude", "jobs"), long: "ends in jobs"},
		"no transcript folder": {set: func(t *testing.T, c *cut) {
			c.folders(t)
			c.stray(t)
			remove(t, claudePath(c, "projects"))
		}, want: unplaced, names: filepath.Join(".claude", "projects"), long: "ends in projects"},
		"a transcript folder that can't be read": {set: func(t *testing.T, c *cut) {
			c.folders(t)
			c.stray(t)
			remove(t, claudePath(c, "projects"))
			writeFile(t, claudePath(c, "projects"), "")
		}, want: unplaced, names: filepath.Join(".claude", "projects")},
		"no folder of process records": {set: func(t *testing.T, c *cut) {
			c.folders(t)
			c.stray(t)
			remove(t, claudePath(c, "sessions"))
		}, want: unplaced, names: filepath.Join(".claude", "sessions"), long: "ends in sessions"},
		"a process record that can't be read": {set: func(t *testing.T, c *cut) {
			c.folders(t)
			c.stray(t)
			c.process(t, os.Getpid(), "{")
		}, want: unplaced, names: fmt.Sprintf("%d.json", os.Getpid())},
		"a process still runs it": {set: func(t *testing.T, c *cut) {
			c.folders(t)
			c.stray(t)
			c.process(t, os.Getpid(), marshal(t, map[string]any{"sessionId": strayID}))
		}, want: unplaced, names: fmt.Sprintf("process %d", os.Getpid())},
		"a job entry that doesn't say where": {set: func(t *testing.T, c *cut) {
			c.folders(t)
			c.stray(t)
			writeFile(t, claudePath(c, "jobs", strayID[:8], "state.json"), marshal(t, map[string]any{"sessionId": strayID}))
		}, want: unplaced, names: strayID[:8]},
		"Claude Code's folders set to another place": {set: func(t *testing.T, c *cut) {
			c.folders(t)
			c.stray(t)
			c.configElsewhere(t)
		}, want: unplaced, names: "`niwa destroy --force`"},
		"a transcript here that can't be read": {set: func(t *testing.T, c *cut) {
			c.folders(t)
			c.stray(t)
			if err := os.Mkdir(filepath.Join(filepath.Dir(c.w.TranscriptPath(c.w.Stopped)), strayID+".jsonl"), 0o700); err != nil {
				t.Fatal(err)
			}
		}, want: unplaced, names: strayID + ".jsonl"},
		"a transcript that names no folder, in one that may be of this instance": {set: func(t *testing.T, c *cut) {
			c.folders(t)
			c.stray(t)
			c.inFolder(t, c.w.Stopped.Dir+"-x", "")
		}, want: unplaced, names: strayID + ".jsonl"},
		// A path cut short could read as another one.
		"a transcript that names no folder, with a path too long to show": {set: func(t *testing.T, c *cut) {
			c.folders(t)
			c.stray(t)
			// The folder is named after the whole path, and a name ends at 255.
			c.inFolder(t, c.w.Stopped.Dir+"-"+strings.Repeat("x", 254-len(c.w.Stopped.Dir)), "")
		}, want: unplaced, names: "too long to show", long: "too long to show"},
		"a transcript that names no folder, a turn since, and one that can't be read": {set: func(t *testing.T, c *cut) {
			c.stray(t)
			c.inFolder(t, c.w.Stopped.Dir+"-x", "")
			c.turnIn(t, c.w.Running.Dir)
			if err := os.MkdirAll(filepath.Join(claudeconfig.ProjectDir(claudePath(c), c.w.Stopped.Dir+"-y"), strayID+".jsonl"), 0o700); err != nil {
				t.Fatal(err)
			}
		}, want: unplaced, names: strayID + ".jsonl"},
		"a transcript that names no folder, and a turn since": {set: func(t *testing.T, c *cut) {
			c.stray(t)
			c.inFolder(t, c.w.Stopped.Dir+"-x", "")
			c.turnIn(t, c.w.Running.Dir)
		}},

		// The session worked somewhere else.
		"a transcript in another instance": {set: func(t *testing.T, c *cut) {
			c.stray(t)
			c.inFolder(t, c.w.Running.Dir, c.w.Running.Dir)
		}},
		"a transcript that can't be read, in another instance": {set: func(t *testing.T, c *cut) {
			c.stray(t)
			if err := os.MkdirAll(filepath.Join(filepath.Dir(c.w.TranscriptPath(c.w.Running)), strayID+".jsonl"), 0o700); err != nil {
				t.Fatal(err)
			}
		}, want: unplaced, names: strayID + ".jsonl"},
		"a transcript that can't be read, in another instance, and nothing owed": {set: func(t *testing.T, c *cut) {
			c.state(t, strayID, observe.UnstickState{Attempts: 1, LastAttempt: c.stopped})
			if err := os.MkdirAll(filepath.Join(filepath.Dir(c.w.TranscriptPath(c.w.Running)), strayID+".jsonl"), 0o700); err != nil {
				t.Fatal(err)
			}
		}},
		"a transcript in an instance whose name starts as this one's": {set: func(t *testing.T, c *cut) {
			c.stray(t)
			c.inFolder(t, c.w.Stopped.Dir+"-x", c.w.Stopped.Dir+"-x")
		}},
		"a job entry in another instance, and one that can't be read": {set: func(t *testing.T, c *cut) {
			c.stray(t)
			writeFile(t, claudePath(c, "jobs", strayID[:8], "state.json"), marshal(t, map[string]any{"sessionId": strayID, "cwd": c.w.Running.Dir}))
			writeFile(t, claudePath(c, "jobs", "88888888", "state.json"), "{")
		}, want: unplaced, names: filepath.Join("jobs", "88888888", "state.json")},
		"another instance's own session, and a job entry that can't be read": {set: func(t *testing.T, c *cut) {
			c.state(t, c.w.Running.ID, observe.UnstickState{PendingWake: c.pending()})
			writeFile(t, claudePath(c, "jobs", "88888888", "state.json"), "{")
		}},

		// A marker puts the session in another instance.
		"a marker in another instance, and the transcript here": {set: func(t *testing.T, c *cut) {
			c.elsewhere(t)
			c.owe(t, strayID)
		}, want: owes},
		"a marker in another instance, and a transcript here that can't be read": {set: func(t *testing.T, c *cut) {
			c.elsewhere(t)
			c.stray(t)
			if err := os.Mkdir(filepath.Join(filepath.Dir(c.w.TranscriptPath(c.w.Stopped)), strayID+".jsonl"), 0o700); err != nil {
				t.Fatal(err)
			}
		}, want: unplaced, names: strayID + ".jsonl"},
		"a marker in another instance, and nothing here": {set: func(t *testing.T, c *cut) {
			c.elsewhere(t)
			c.stray(t)
			writeFile(t, claudePath(c, "jobs", "88888888", "state.json"), "{")
		}, want: unplaced, names: filepath.Join("jobs", "88888888", "state.json")},
		"a marker and the transcript in another instance, and a job entry that can't be read": {set: func(t *testing.T, c *cut) {
			c.elsewhere(t)
			c.stray(t)
			c.inFolder(t, c.w.Running.Dir, c.w.Running.Dir)
			writeFile(t, claudePath(c, "jobs", "88888888", "state.json"), "{")
		}},
		"a marker in another instance, and no transcript folder": {set: func(t *testing.T, c *cut) {
			c.elsewhere(t)
			c.stray(t)
			remove(t, claudePath(c, "projects"))
		}, want: unplaced, names: filepath.Join(".claude", "projects"), long: "ends in projects"},
		"a marker in another instance, and a transcript folder that can't be read": {set: func(t *testing.T, c *cut) {
			c.elsewhere(t)
			c.stray(t)
			remove(t, claudePath(c, "projects"))
			writeFile(t, claudePath(c, "projects"), "")
		}, want: unplaced, names: filepath.Join(".claude", "projects")},

		"a marker in another instance, and Claude Code's folders set to another place": {set: func(t *testing.T, c *cut) {
			c.elsewhere(t)
			c.stray(t)
			c.configElsewhere(t)
		}, want: unplaced, names: "niwa looked in "},
		// The watcher stopped after it wrote the marker for the later id.
		"under the id before, with the marker already on the later one": {set: func(t *testing.T, c *cut) {
			c.folders(t)
			m := c.marker(newID)
			m.RecordedID, m.PreviousID = strayID, strayID
			c.mark(t, m)
			c.stray(t)
			c.transcript(t, newID)
		}, want: turnOpen, names: strayID},
		"under the id before, with the marker already on the later one, and a turn since": {set: func(t *testing.T, c *cut) {
			c.folders(t)
			m := c.marker(newID)
			m.RecordedID, m.PreviousID = strayID, strayID
			c.mark(t, m)
			c.stray(t)
			c.transcript(t, newID, c.laterTurn(t))
		}},

		// Without the stopped turn's id, only a turn that ended by itself counts.
		"no turn id, and the turn since cut off": {set: func(t *testing.T, c *cut) {
			c.transcript(t, c.w.Stopped.ID, c.laterCut(t, 10*time.Hour))
			c.state(t, c.w.Stopped.ID, observe.UnstickState{PendingWake: &observe.PendingWake{StoppedAt: c.stopped}})
		}, want: cutOff},
		"no turn id, given up on, and the turn since cut off": {set: func(t *testing.T, c *cut) {
			c.transcript(t, c.w.Stopped.ID, c.laterCut(t, 10*time.Hour))
			d := c.dropped()
			d.TurnID = ""
			c.state(t, c.w.Stopped.ID, observe.UnstickState{DroppedWake: d})
		}, want: cutOff},
		// A clean turn of a schedule after it doesn't show that the work went on.
		"no turn id, the turn since cut off, and a keep-alive's after it": {set: func(t *testing.T, c *cut) {
			c.transcript(t, c.w.Stopped.ID, c.laterCut(t, 10*time.Hour), c.keepAlive(t))
			c.state(t, c.w.Stopped.ID, observe.UnstickState{PendingWake: &observe.PendingWake{StoppedAt: c.stopped}})
		}, want: cutOff},
		"no turn id, given up on, the turn since cut off, and a keep-alive's after it": {set: func(t *testing.T, c *cut) {
			c.transcript(t, c.w.Stopped.ID, c.laterCut(t, 10*time.Hour), c.keepAlive(t))
			d := c.dropped()
			d.TurnID = ""
			c.state(t, c.w.Stopped.ID, observe.UnstickState{DroppedWake: d})
		}, want: cutOff},

		// The session is gone for good.
		"gone for good": {set: func(t *testing.T, c *cut) {
			c.folders(t)
			c.stray(t)
		}},
		"gone for good, beside an ended process's record": {set: func(t *testing.T, c *cut) {
			c.folders(t)
			c.stray(t)
			c.process(t, noProcess, "{")
			c.process(t, noProcess+1, marshal(t, map[string]any{"sessionId": strayID}))
		}},
		"gone for good, and its state file can't be read": {set: func(t *testing.T, c *cut) {
			c.folders(t)
			writeFile(t, filepath.Join(observe.UnstickDir(c.w.Home), strayID+".json"), "{")
		}},
		"the instance's own session, gone for good": {set: func(t *testing.T, c *cut) {
			c.folders(t)
			c.state(t, c.w.Stopped.ID, observe.UnstickState{PendingWake: c.pending()})
			c.forget(t)
		}},
		"the instance's own session, and a process record that can't be read": {set: func(t *testing.T, c *cut) {
			c.folders(t)
			c.state(t, c.w.Stopped.ID, observe.UnstickState{PendingWake: c.pending()})
			c.forget(t)
			c.process(t, os.Getpid(), "{")
		}, want: turnOpen},
		"the instance's own session, gone but for a process": {set: func(t *testing.T, c *cut) {
			c.folders(t)
			c.state(t, c.w.Stopped.ID, observe.UnstickState{PendingWake: c.pending()})
			c.forget(t)
			c.process(t, os.Getpid(), marshal(t, map[string]any{"sessionId": c.w.Stopped.ID}))
		}, want: turnOpen},
		"the instance's own session, gone but for its transcript under a later id": {set: func(t *testing.T, c *cut) {
			c.folders(t)
			c.mark(t, c.movedMarker())
			c.state(t, newID, observe.UnstickState{PendingWake: c.pending()})
			c.forget(t)
			c.transcript(t, newID)
		}, want: owes},
		"the instance's own session, gone but for its transcript under the id before": {set: func(t *testing.T, c *cut) {
			c.folders(t)
			m := c.marker(newID)
			m.RecordedID, m.PreviousID = c.w.Stopped.ID, strayID
			c.mark(t, m)
			c.state(t, newID, observe.UnstickState{PendingWake: c.pending()})
			c.forget(t)
			c.transcript(t, strayID)
		}, want: turnOpen},
		"the instance's own session, and no transcript folder": {set: func(t *testing.T, c *cut) {
			c.folders(t)
			c.state(t, c.w.Stopped.ID, observe.UnstickState{PendingWake: c.pending()})
			c.forget(t)
			remove(t, claudePath(c, "projects"))
		}, want: turnOpen, names: filepath.Join(".claude", "projects"), long: "ends in projects"},
		"gone but for another session of the instance": {set: func(t *testing.T, c *cut) {
			c.folders(t)
			c.launched(t)
			c.state(t, newID, observe.UnstickState{PendingWake: c.pending()})
		}, want: turnOpen, names: "another session of this instance"},
		// The session worked here first and in another instance since, and only its
		// launch record says the first.
		"its launch record can't be read": {set: func(t *testing.T, c *cut) {
			c.movedOn(t)
			breakLaunch(t, c.w.Stopped)
		}, want: unplaced, names: "a launch record can't be read"},
		"its launch record can't be read, and no lineage entry says whose it is": {set: func(t *testing.T, c *cut) {
			c.movedOn(t)
			breakLaunch(t, c.w.Running)
			remove(t, filepath.Join(workspace.LineageDir(c.w.Root), c.w.Running.DispatchID+".json"))
		}, want: unplaced, names: "a launch record can't be read"},
		"the launch records can't be read": {set: func(t *testing.T, c *cut) {
			c.movedOn(t)
			if err := os.Chmod(workspace.LaunchDir(c.w.Root), 0o755); err != nil {
				t.Fatal(err)
			}
		}, want: unplaced, names: workspace.LaunchDirName},
		"another instance's launch record can't be read": {set: func(t *testing.T, c *cut) {
			c.movedOn(t)
			breakLaunch(t, c.w.Running)
		}},
		"its launch record can't be read, nothing owed": {set: func(t *testing.T, c *cut) {
			c.movedOn(t)
			c.state(t, strayID, observe.UnstickState{})
			breakLaunch(t, c.w.Stopped)
		}},
		"its launch record can't be read, a turn since": {set: func(t *testing.T, c *cut) {
			c.movedOn(t)
			c.turnIn(t, c.w.Running.Dir)
			breakLaunch(t, c.w.Stopped)
		}},
		"its launch record can't be read, gone for good": {set: func(t *testing.T, c *cut) {
			c.folders(t)
			c.stray(t)
			c.elsewhere(t)
			breakLaunch(t, c.w.Stopped)
		}},
		// Everything that can be read of the session is in another instance, and
		// what can't be read may be what puts it in this one.
		"its mapping can't be read": {set: func(t *testing.T, c *cut) {
			c.movedOn(t)
			c.breakMapping(t, strayID, "{")
		}, want: unplaced, names: "session mapping can't be read"},
		"its mapping names no instance": {set: func(t *testing.T, c *cut) {
			c.movedOn(t)
			c.breakMapping(t, strayID, "{}")
		}, want: unplaced, names: "session mapping can't be read"},
		"the path its mapping records can't be resolved": {set: func(t *testing.T, c *cut) {
			c.movedOn(t)
			loop := filepath.Join(filepath.Dir(c.w.Home), "loop")
			if err := os.Symlink("loop", loop); err != nil {
				t.Fatal(err)
			}
			c.breakMapping(t, strayID, marshal(t, map[string]any{"session_id": strayID, "instance_path": filepath.Join(loop, filepath.Base(c.w.Stopped.Dir))}))
		}, want: unplaced, names: "session mapping can't be read", long: "session mapping can't be read", cut: true},
		"the mapping of an id its job entry links to it can't be read": {set: func(t *testing.T, c *cut) {
			c.movedOn(t)
			writeFile(t, claudePath(c, "jobs", newID[:8], "state.json"), marshal(t, map[string]any{"sessionId": newID, "resumeSessionId": strayID, "cwd": c.w.Running.Dir}))
			c.breakMapping(t, newID, "{")
		}, want: unplaced, names: newID + ".json"},
		"the mapping of an id a marker links to it can't be read": {set: func(t *testing.T, c *cut) {
			c.movedOn(t)
			m := c.marker(newID)
			m.Instance, m.RecordedID, m.PreviousID = c.w.Running.Dir, strayID, strayID
			c.mark(t, m)
			c.breakMapping(t, newID, "{")
		}, want: unplaced, names: newID + ".json"},
		"another session's mapping can't be read": {set: func(t *testing.T, c *cut) {
			c.movedOn(t)
			c.breakMapping(t, newID, "{")
		}},
		// Every record can be read, and the one that puts the session here names it
		// by an id it had before.
		"only its launch record names the instance, by the id before": {set: func(t *testing.T, c *cut) {
			c.movedOn(t)
			c.wentOn(t, newID, strayID)
			c.launched(t)
		}, want: owes},
		"only its launch record names the instance, by the first of three ids": {set: func(t *testing.T, c *cut) {
			c.movedOn(t)
			c.wentOn(t, newID, midID, strayID)
			c.launched(t)
		}, want: owes},
		"only its launch record names the instance, by an id a marker links": {set: func(t *testing.T, c *cut) {
			c.movedOn(t)
			c.wentOn(t, midID, strayID)
			m := c.marker(midID)
			m.Instance, m.RecordedID, m.PreviousID = c.w.Running.Dir, newID, newID
			c.mark(t, m)
			c.launched(t)
		}, want: owes},
		"only its transcript names the instance, under the id before": {set: func(t *testing.T, c *cut) {
			c.movedOn(t)
			c.wentOn(t, newID, strayID)
			c.transcript(t, newID)
		}, want: owes},
		"only its transcript names the instance, under the first of three ids": {set: func(t *testing.T, c *cut) {
			c.movedOn(t)
			c.wentOn(t, newID, midID, strayID)
			c.transcript(t, newID)
		}, want: owes},
		"only its transcript names the instance, under the second of three ids": {set: func(t *testing.T, c *cut) {
			c.movedOn(t)
			c.wentOn(t, newID, midID, strayID)
			c.transcript(t, midID)
		}, want: owes},
		"only a job entry names the instance, for the first of three ids": {set: func(t *testing.T, c *cut) {
			c.movedOn(t)
			c.wentOn(t, newID, midID, strayID)
			writeFile(t, claudePath(c, "jobs", newID[:8], "state.json"), marshal(t, map[string]any{"sessionId": newID, "resumeSessionId": midID, "cwd": c.w.Stopped.Dir}))
		}, want: owes},
		"the transcript under the id before can't be read": {set: func(t *testing.T, c *cut) {
			c.movedOn(t)
			c.wentOn(t, newID, strayID)
			if err := os.MkdirAll(filepath.Join(filepath.Dir(c.w.TranscriptPath(c.w.Stopped)), newID+".jsonl"), 0o700); err != nil {
				t.Fatal(err)
			}
		}, want: unplaced, names: newID + ".jsonl"},
		"three ids, and none of them here": {set: func(t *testing.T, c *cut) {
			c.movedOn(t)
			c.wentOn(t, newID, midID, strayID)
		}},
		"three ids, the first of them here, a turn since": {set: func(t *testing.T, c *cut) {
			c.movedOn(t)
			c.wentOn(t, newID, midID, strayID)
			c.launched(t)
			c.turnIn(t, c.w.Running.Dir)
		}},
		"three ids, the first of them here, a turn since under the last": {set: func(t *testing.T, c *cut) {
			c.movedOn(t)
			c.wentOn(t, strayID, midID, newID)
			c.launched(t)
			c.transcript(t, newID, c.laterTurn(t))
		}},
		"mapped, woken twice, a turn since under the last id": {set: func(t *testing.T, c *cut) {
			c.owe(t, c.w.Stopped.ID)
			c.wentOn(t, c.w.Stopped.ID, midID, newID)
			c.transcript(t, newID, c.laterTurn(t))
		}},
		"mapped, woken twice, no turn since": {set: func(t *testing.T, c *cut) {
			c.owe(t, c.w.Stopped.ID)
			c.wentOn(t, c.w.Stopped.ID, midID, newID)
			c.transcript(t, newID)
		}, want: owes},
		"mapped, woken twice, only a transcript under the last id": {set: func(t *testing.T, c *cut) {
			c.folders(t)
			c.state(t, c.w.Stopped.ID, observe.UnstickState{PendingWake: c.pending()})
			c.forget(t)
			c.wentOn(t, c.w.Stopped.ID, midID, newID)
			c.transcript(t, newID)
		}, want: turnOpen},
		"mapped, woken twice, the entry between can't be read": {set: func(t *testing.T, c *cut) {
			c.owe(t, c.w.Stopped.ID)
			c.wentOn(t, c.w.Stopped.ID, midID, newID)
			writeFile(t, claudePath(c, "jobs", midID[:8], "state.json"), "{")
			c.transcript(t, newID, c.laterTurn(t))
		}, want: owes},
		"mapped, its ids lead back to the first": {set: func(t *testing.T, c *cut) {
			c.owe(t, c.w.Stopped.ID)
			c.wentOn(t, c.w.Stopped.ID, midID, newID, c.w.Stopped.ID)
			c.transcript(t, newID)
		}, want: owes},
		"mapped, its ids lead back to the first, a turn since": {set: func(t *testing.T, c *cut) {
			c.owe(t, c.w.Stopped.ID)
			c.wentOn(t, c.w.Stopped.ID, midID, newID, c.w.Stopped.ID)
			c.transcript(t, newID, c.laterTurn(t))
		}},
		"its mapping can't be read, a turn since": {set: func(t *testing.T, c *cut) {
			c.movedOn(t)
			c.turnIn(t, c.w.Running.Dir)
			c.breakMapping(t, strayID, "{")
		}},
		"its mapping can't be read, gone for good": {set: func(t *testing.T, c *cut) {
			c.folders(t)
			c.stray(t)
			c.breakMapping(t, strayID, "{")
		}},
		"a job entry can't be read": {set: func(t *testing.T, c *cut) {
			c.movedOn(t)
			writeFile(t, claudePath(c, "jobs", "88888888", "state.json"), "{")
		}, want: unplaced, names: filepath.Join("jobs", "88888888", "state.json")},
		"a job entry can't be read, a turn since": {set: func(t *testing.T, c *cut) {
			c.movedOn(t)
			c.turnIn(t, c.w.Running.Dir)
			writeFile(t, claudePath(c, "jobs", "88888888", "state.json"), "{")
		}},
		// A folder that isn't there holds no entry that could name this instance.
		"no jobs folder, its transcript in another instance": {set: func(t *testing.T, c *cut) {
			c.movedOn(t)
			remove(t, claudePath(c, "jobs"))
		}},
		"a line of its transcript doesn't parse": {set: func(t *testing.T, c *cut) {
			c.movedOn(t)
			c.brokenLine(t)
		}, want: unplaced, names: "a line of its transcript doesn't parse"},
		"a line of its transcript doesn't parse, a turn since": {set: func(t *testing.T, c *cut) {
			c.movedOn(t)
			path := c.brokenLine(t)
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			writeFile(t, path, string(data)+c.laterTurn(t))
		}},
		"its launch record is of a newer niwa": {set: func(t *testing.T, c *cut) {
			c.movedOn(t)
			data, err := os.ReadFile(launchPath(c.w.Stopped))
			if err != nil {
				t.Fatal(err)
			}
			writeFile(t, launchPath(c.w.Stopped), strings.Replace(string(data), "/v1\"", "/v99\"", 1))
		}, want: unplaced, names: "use that niwa"},
		"the instance's own session, and whether it's gone can't be told": {set: func(t *testing.T, c *cut) {
			c.folders(t)
			c.state(t, c.w.Stopped.ID, observe.UnstickState{PendingWake: c.pending()})
			c.forget(t)
			writeFile(t, claudePath(c, "jobs", "88888888", "state.json"), "{")
		}, want: turnOpen},
	}
	for _, n := range []int{30, 62, 110} {
		for name, k := range kases {
			if n > 62 && k.long == "" {
				continue
			}
			t.Run(fmt.Sprintf("%s, %d", name, n), func(t *testing.T) {
				fixturews.TempOfLength(t, n)
				w := fixturews.New(t)
				w.Use(t)
				c := newCut(t, w)
				k.set(t, c)
				keeps := c.keeps(t)
				if k.want == "" {
					if len(keeps) != 0 {
						t.Errorf("the instance is kept: %+v", keeps)
					}
					return
				}
				class := removal.KeepHeld
				if k.want != owes && k.want != gaveUp {
					class = removal.KeepCouldNotCheck
				}
				if len(keeps) != 1 || keeps[0].Class != class || !strings.Contains(keeps[0].Evidence, k.want) || !strings.Contains(keeps[0].Evidence, k.names) && (n == 30 || k.long == "" || !strings.Contains(keeps[0].Evidence, k.long)) {
					t.Errorf("the instance's keeps are %+v, want one of class %v that says %q and names %q", keeps, class, k.want, k.names)
				}
				if k.want == unplaced && len(keeps) == 1 && !strings.Contains(keeps[0].Evidence, strayID) {
					t.Errorf("the reason doesn't name the session: %s", keeps[0].Evidence)
				}
				if !k.cut && k.want == unplaced && len(keeps) == 1 && len([]rune(keeps[0].Evidence)) > removalpass.VerdictEvidenceMax {
					t.Errorf("the reason would be cut: %s", keeps[0].Evidence)
				}
			})
		}
	}
}

// A folder of Claude Code's that isn't there keeps the instance, and the reason says
// to put it back with what it held. That names the wake again. With an empty folder in
// its place the session reads as gone for good, as it would after Claude Code cleaned
// it up, and niwa can't tell the two apart. So the reason has to warn of that.
func TestOwedWakes_AMissingFolderPutBack(t *testing.T) {
	setup := func(t *testing.T) (c *cut, folder string) {
		w := fixturews.New(t)
		w.Use(t)
		c = newCut(t, w)
		c.folders(t)
		c.owe(t, newID)
		folder = claudePath(c, "projects")
		if err := os.Rename(folder, folder+".aside"); err != nil {
			t.Fatal(err)
		}
		keeps := c.keeps(t)
		if len(keeps) != 1 || !strings.Contains(keeps[0].Evidence, "put it back with what it held, as an empty one can lose the wake") {
			t.Fatalf("without the folder the instance's keeps are %+v, want one that says to put it back and warns of an empty one", keeps)
		}
		return c, folder
	}
	t.Run("with what it held", func(t *testing.T) {
		c, folder := setup(t)
		if err := os.Rename(folder+".aside", folder); err != nil {
			t.Fatal(err)
		}
		if keeps := c.keeps(t); len(keeps) != 1 || !strings.Contains(keeps[0].Evidence, owes) {
			t.Errorf("the instance's keeps are %+v, want one that says %q", keeps, owes)
		}
	})
	t.Run("empty", func(t *testing.T) {
		c, folder := setup(t)
		if err := os.Mkdir(folder, 0o700); err != nil {
			t.Fatal(err)
		}
		if keeps := c.keeps(t); len(keeps) != 0 {
			t.Errorf("with an empty folder the instance's keeps are %+v; if niwa can tell now, the warning can go", keeps)
		}
	})
}

// A wake that may belong to two instances keeps both, and neither once the
// session has had a turn.
func TestOwedWakes_InTwoInstances(t *testing.T) {
	for name, set := range map[string]func(t *testing.T, c *cut, more ...string) string{
		// The mapping names the second instance, and the work is in the first.
		"registered in a second one": func(t *testing.T, c *cut, more ...string) string {
			c.remap(t, func(m *workspace.SessionMapping) {
				m.InstancePath, m.InstanceName = c.w.Running.Dir, c.w.Running.Instance
			})
			c.owe(t, c.w.Stopped.ID, more...)
			return c.w.Stopped.ID
		},
		"the transcript names both": func(t *testing.T, c *cut, more ...string) string {
			there := marshal(t, map[string]any{"type": "attachment", "cwd": filepath.Join(c.w.Running.Dir, "app")}) + "\n"
			c.owe(t, newID, append([]string{there}, more...)...)
			return newID
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := fixturews.New(t)
			w.Use(t)
			c := newCut(t, w)
			id := set(t, c)
			for what, dir := range map[string]string{"first": w.Stopped.Dir, "second": w.Running.Dir} {
				items := removalpass.OwedWakeItems(w.Root, dir)
				if len(items) != 1 || !strings.Contains(items[0].Reason, owes) || !strings.Contains(items[0].Reason, id) {
					t.Errorf("the %s instance's items are %+v, want one that says niwa %s %s", what, items, owes, id)
				}
			}
			set(t, c, c.laterTurn(t))
			for what, dir := range map[string]string{"first": w.Stopped.Dir, "second": w.Running.Dir} {
				if items := removalpass.OwedWakeItems(w.Root, dir); len(items) != 0 {
					t.Errorf("the %s instance is kept after a turn: %+v", what, items)
				}
			}
		})
	}
}

// Whatever ends the wake of a session registered in a second instance frees
// both.
func TestOwedWakes_InTwoInstancesEnd(t *testing.T) {
	for name, end := range map[string]func(t *testing.T, c *cut){
		"gone for good": func(t *testing.T, c *cut) {
			c.folders(t)
			c.forget(t)
		},
		// The transcript there begins after the stop.
		"a turn in the second one's folder": func(t *testing.T, c *cut) {
			writeFile(t, filepath.Join(filepath.Dir(c.w.TranscriptPath(c.w.Running)), c.w.Stopped.ID+".jsonl"), c.laterTurn(t))
		},
		// The prompt there names the stopped turn as the one it follows.
		"a turn in the second one's folder that points back at the stop": func(t *testing.T, c *cut) {
			later := strings.Replace(c.laterTurn(t), `"uuid":"prompt-2"`, `"parentUuid":"call-1","uuid":"prompt-2"`, 1)
			if !strings.Contains(later, "parentUuid") {
				t.Fatal("the prompt's parent wasn't set")
			}
			writeFile(t, filepath.Join(filepath.Dir(c.w.TranscriptPath(c.w.Running)), c.w.Stopped.ID+".jsonl"), later)
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := fixturews.New(t)
			w.Use(t)
			c := newCut(t, w)
			c.remap(t, func(m *workspace.SessionMapping) {
				m.InstancePath, m.InstanceName = w.Running.Dir, w.Running.Instance
			})
			c.owe(t, w.Stopped.ID)
			end(t, c)
			for what, dir := range map[string]string{"first": w.Stopped.Dir, "second": w.Running.Dir} {
				if items := removalpass.OwedWakeItems(w.Root, dir); len(items) != 0 {
					t.Errorf("the %s instance is still kept: %+v", what, items)
				}
			}
		})
	}
}

// Only a whole turn after the stop ends the wake by a transcript that lacks the
// stopped turn's line.
func TestOwedWakes_InTwoInstancesNoWholeTurn(t *testing.T) {
	for name, there := range map[string]func(t *testing.T, c *cut) string{
		"a prompt with no answer": func(t *testing.T, c *cut) string {
			return c.prompt(t, "prompt-2", c.stopped.Add(10*time.Hour))
		},
		"a turn cut off": func(t *testing.T, c *cut) string { return c.laterCut(t, 10*time.Hour) },
		"a turn without a date": func(t *testing.T, c *cut) string {
			at := c.stopped.Add(10 * time.Hour).Format(time.RFC3339Nano)
			later := strings.Replace(c.laterTurn(t), at, "not a time", 1)
			if !strings.Contains(later, "not a time") {
				t.Fatal("the prompt's time wasn't replaced")
			}
			return later
		},
		"a turn dated at the stop": func(t *testing.T, c *cut) string {
			return c.prompt(t, "prompt-2", c.stopped) + c.answer(t, "answer-2", c.stopped, map[string]any{"type": "text", "text": "done"})
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := fixturews.New(t)
			w.Use(t)
			c := newCut(t, w)
			c.remap(t, func(m *workspace.SessionMapping) {
				m.InstancePath, m.InstanceName = w.Running.Dir, w.Running.Instance
			})
			c.owe(t, w.Stopped.ID)
			writeFile(t, filepath.Join(filepath.Dir(w.TranscriptPath(w.Running)), w.Stopped.ID+".jsonl"), there(t, c))
			for what, dir := range map[string]string{"first": w.Stopped.Dir, "second": w.Running.Dir} {
				if items := removalpass.OwedWakeItems(w.Root, dir); len(items) != 1 || !strings.Contains(items[0].Reason, w.Stopped.ID) {
					t.Errorf("the %s instance's items are %+v, want one for the session", what, items)
				}
			}
		})
	}
}

// With the stopped turn's id unknown, a turn cut off in either transcript ends
// nothing.
func TestOwedWakes_InTwoInstancesNoTurnID(t *testing.T) {
	w := fixturews.New(t)
	w.Use(t)
	c := newCut(t, w)
	c.remap(t, func(m *workspace.SessionMapping) {
		m.InstancePath, m.InstanceName = w.Running.Dir, w.Running.Instance
	})
	c.state(t, w.Stopped.ID, observe.UnstickState{PendingWake: &observe.PendingWake{StoppedAt: c.stopped}})
	writeFile(t, filepath.Join(filepath.Dir(w.TranscriptPath(w.Running)), w.Stopped.ID+".jsonl"), c.laterCut(t, 10*time.Hour))
	for what, dir := range map[string]string{"first": w.Stopped.Dir, "second": w.Running.Dir} {
		if items := removalpass.OwedWakeItems(w.Root, dir); len(items) != 1 || !strings.Contains(items[0].Reason, w.Stopped.ID) {
			t.Errorf("the %s instance's items are %+v, want one for the session", what, items)
		}
	}
}

// State files that can't be listed may be of any session, so they keep an
// instance that no mapping names too.
func TestOwedWakes_StateFilesThatCantBeListed(t *testing.T) {
	w := fixturews.New(t)
	w.Use(t)
	c := newCut(t, w)
	c.remap(t, func(m *workspace.SessionMapping) {
		m.InstancePath, m.InstanceName = w.Running.Dir, w.Running.Instance
	})
	remove(t, observe.UnstickDir(w.Home))
	writeFile(t, observe.UnstickDir(w.Home), "")
	items := removalpass.OwedWakeItems(w.Root, w.Stopped.Dir)
	if len(items) != 1 || !strings.Contains(items[0].Reason, "whether niwa owes it a wake can't be told") || !strings.Contains(items[0].Reason, observe.UnstickDir(w.Home)) {
		t.Errorf("the instance's items are %+v, want one that names %s", items, observe.UnstickDir(w.Home))
	}
}

// A marker that can't be read may be what puts an owed session in an instance
// that no mapping names.
func TestOwedWakes_AMarkerThatCantBeRead(t *testing.T) {
	for name, k := range map[string]struct {
		set   func(t *testing.T, c *cut)
		keeps bool
	}{
		"owed":         {func(t *testing.T, c *cut) {}, true},
		"a turn since": {func(t *testing.T, c *cut) { c.turnIn(t, c.w.Running.Dir) }, false},
		"gone for good": {func(t *testing.T, c *cut) {
			remove(t, filepath.Join(filepath.Dir(c.w.TranscriptPath(c.w.Running)), strayID+".jsonl"))
		}, false},
		"another marker names it": {func(t *testing.T, c *cut) { c.elsewhere(t) }, false},
	} {
		t.Run(name, func(t *testing.T) {
			w := fixturews.New(t)
			w.Use(t)
			c := newCut(t, w)
			c.remap(t, func(m *workspace.SessionMapping) {
				m.InstancePath, m.InstanceName = w.Running.Dir, w.Running.Instance
			})
			c.movedOn(t)
			bad := newID + ".json"
			writeFile(t, filepath.Join(hostdir.ObserverWatchedDir(w.Home), bad), "{")
			k.set(t, c)
			items := removalpass.OwedWakeItems(w.Root, w.Stopped.Dir)
			if !k.keeps {
				if len(items) != 0 {
					t.Errorf("the instance is kept: %+v", items)
				}
				return
			}
			if len(items) != 1 || !items[0].Repair || !strings.Contains(items[0].Reason, strayID) || !strings.Contains(items[0].Reason, bad) {
				t.Errorf("the instance's items are %+v, want one to repair that names %s and %s", items, strayID, bad)
			}
		})
	}
}

// A directory without instance state may be the folder a launch record that can't
// be read is of, when that folder is gone.
func TestOwedWakes_ALaunchRecordOfAMissingFolderThatCantBeRead(t *testing.T) {
	w := fixturews.New(t)
	w.Use(t)
	c := newCut(t, w)
	c.movedOn(t)
	breakLaunch(t, w.Stopped)
	moved := filepath.Join(w.Root, "moved")
	if err := os.Rename(w.Stopped.Dir, moved); err != nil {
		t.Fatal(err)
	}
	for _, what := range []string{"with its state", "without it"} {
		if what == "without it" {
			remove(t, filepath.Join(moved, workspace.StateDir, workspace.StateFile))
		}
		items := removalpass.OwedWakeItems(w.Root, moved)
		if len(items) != 1 || !strings.Contains(items[0].Reason, "a launch record can't be read") {
			t.Errorf("the renamed folder's items %s are %+v, want one for the launch record", what, items)
		}
	}
}

// What a reason says to do must not lose the wake. The entry and the record are
// read again after somebody did it, and the instance stays.
func TestOwedWakes_WhatAReasonSaysToDoKeepsTheWake(t *testing.T) {
	for name, k := range map[string]struct {
		set    func(t *testing.T, c *cut)
		says   string
		follow func(t *testing.T, c *cut)
	}{
		"repair a job entry": {func(t *testing.T, c *cut) {
			c.movedOn(t)
			writeFile(t, claudePath(c, "jobs", strayID[:8], "state.json"), `{"sessionId":`)
		}, "a job entry can't be read; repair it: ", func(t *testing.T, c *cut) {
			writeFile(t, claudePath(c, "jobs", strayID[:8], "state.json"), marshal(t, map[string]any{"sessionId": strayID, "cwd": c.w.Stopped.Dir}))
		}},
		"repair a process's record": {func(t *testing.T, c *cut) {
			c.folders(t)
			c.stray(t)
			c.process(t, os.Getpid(), "{")
		}, "can't be read; repair it: ", func(t *testing.T, c *cut) {
			c.process(t, os.Getpid(), marshal(t, map[string]any{"sessionId": strayID}))
		}},
		"wait for a process": {func(t *testing.T, c *cut) {
			c.folders(t)
			c.stray(t)
			c.process(t, os.Getpid(), marshal(t, map[string]any{"sessionId": strayID}))
		}, fmt.Sprintf("process %d still runs it; let it finish its work first", os.Getpid()), func(*testing.T, *cut) {}},
	} {
		t.Run(name, func(t *testing.T) {
			w := fixturews.New(t)
			w.Use(t)
			c := newCut(t, w)
			k.set(t, c)
			items := removalpass.OwedWakeItems(w.Root, w.Stopped.Dir)
			if len(items) != 1 || !strings.Contains(items[0].Reason, k.says) {
				t.Fatalf("the instance's items are %+v, want one that says %q", items, k.says)
			}
			for _, not := range []string{"remove it", "end that process"} {
				if strings.Contains(items[0].Reason, not) {
					t.Errorf("the reason says %q: %s", not, items[0].Reason)
				}
			}
			k.follow(t, c)
			if items := removalpass.OwedWakeItems(w.Root, w.Stopped.Dir); len(items) != 1 || !strings.Contains(items[0].Reason, strayID) {
				t.Errorf("after doing what the reason says, the items are %+v, want one for %s", items, strayID)
			}
		})
	}
}

// A state file that went to another id after the listing is found by reading
// once more.
func TestOwedWakes_AStateFileMovedAfterTheListing(t *testing.T) {
	w := fixturews.New(t)
	w.Use(t)
	c := newCut(t, w)
	// The instance's own session gives no reason to read again.
	c.state(t, w.Stopped.ID, observe.UnstickState{})
	c.owe(t, newID)
	lists := 0
	removalpass.SetStateIDs(t, func(home string, next func(string) ([]string, error)) ([]string, error) {
		if lists++; lists == 1 {
			return []string{strayID}, nil
		}
		return next(home)
	})
	items := removalpass.OwedWakeItems(w.Root, w.Stopped.Dir)
	if len(items) != 1 || !strings.Contains(items[0].Reason, owes) || !strings.Contains(items[0].Reason, newID) {
		t.Errorf("the instance's items are %+v, want one that says niwa %s %s", items, owes, newID)
	}
	if lists != 2 {
		t.Errorf("the state files were listed %d times, want 2", lists)
	}
}

// A state file that goes to another id while niwa looks for its instance hasn't
// been settled: it is found under that id by reading once more.
func TestOwedWakes_AStateFileMovedWhileItIsPlaced(t *testing.T) {
	w := fixturews.New(t)
	w.Use(t)
	c := newCut(t, w)
	// The instance's own session gives no reason to read again.
	c.state(t, w.Stopped.ID, observe.UnstickState{})
	c.owe(t, strayID)
	c.transcript(t, newID)
	reads := 0
	removalpass.SetReadState(t, func(home, id string, next func(home, id string) (observe.UnstickState, error)) (observe.UnstickState, error) {
		if id == strayID {
			if reads++; reads == 2 {
				dir := observe.UnstickDir(home)
				if err := os.Rename(filepath.Join(dir, strayID+".json"), filepath.Join(dir, newID+".json")); err != nil {
					t.Error(err)
				}
			}
		}
		return next(home, id)
	})
	items := removalpass.OwedWakeItems(w.Root, w.Stopped.Dir)
	if len(items) != 1 || !strings.Contains(items[0].Reason, owes) || !strings.Contains(items[0].Reason, newID) {
		t.Errorf("the instance's items are %+v, want one that says niwa %s %s", items, owes, newID)
	}
	// The first read finds the wake, the second is of the session it is owed to.
	if reads != 2 {
		t.Errorf("the state file was read %d times under its first id, want 2", reads)
	}
}

// The recorded time of a stop can lie before the turn that was stopped. That
// turn is no turn since the stop, whatever follows it.
func TestOwedWakes_InTwoInstancesCutTurnDatedLater(t *testing.T) {
	keepAlive := func(t *testing.T, c *cut) string { return c.keepAlive(t) }
	unanswered := func(t *testing.T, c *cut) string { return c.prompt(t, "prompt-3", c.stopped.Add(11*time.Hour)) }
	for name, k := range map[string]struct {
		after, there func(t *testing.T, c *cut) string
	}{
		"nothing after it":                 {func(*testing.T, *cut) string { return "" }, unanswered},
		"a prompt with no answer after it": {unanswered, unanswered},
		"a keep-alive's turn after it":     {keepAlive, keepAlive},
	} {
		t.Run(name, func(t *testing.T) {
			w := fixturews.New(t)
			w.Use(t)
			c := newCut(t, w)
			c.remap(t, func(m *workspace.SessionMapping) {
				m.InstancePath, m.InstanceName = w.Running.Dir, w.Running.Instance
			})
			c.transcript(t, w.Stopped.ID, c.laterCut(t, 10*time.Hour), k.after(t, c))
			writeFile(t, filepath.Join(filepath.Dir(w.TranscriptPath(w.Running)), w.Stopped.ID+".jsonl"), k.there(t, c))
			c.state(t, w.Stopped.ID, observe.UnstickState{PendingWake: &observe.PendingWake{StoppedAt: c.stopped.Add(9 * time.Hour), TurnID: "call-2"}})
			for what, dir := range map[string]string{"first": w.Stopped.Dir, "second": w.Running.Dir} {
				if items := removalpass.OwedWakeItems(w.Root, dir); len(items) != 1 || !strings.Contains(items[0].Reason, w.Stopped.ID) {
					t.Errorf("the %s instance's items are %+v, want one for the session", what, items)
				}
			}
		})
	}
}

// A pass keeps the instance for the wake and for nothing else: with nothing
// owed, the same instance goes.
func TestRun_KeepsAnInstanceOwedAWakeWithoutAMarker(t *testing.T) {
	for _, k := range []struct {
		name string
		set  func(t *testing.T, c *cut)
		want string
	}{
		{"nothing owed", func(*testing.T, *cut) {}, ""},
		{"nothing owed, under a later id", func(t *testing.T, c *cut) { c.resumed(t) }, ""},
		{"under a later id", func(t *testing.T, c *cut) { c.owe(t, newID) }, owes},
		{"under an earlier id", func(t *testing.T, c *cut) {
			c.resumed(t)
			c.owe(t, c.w.Stopped.ID)
		}, owes},
		{"under a later id, a turn since", func(t *testing.T, c *cut) { c.owe(t, newID, c.laterTurn(t)) }, ""},
		{"the stop unconfirmed", func(t *testing.T, c *cut) {
			d := c.dropped()
			d.UnconfirmedStop = true
			c.state(t, c.w.Stopped.ID, observe.UnstickState{DroppedWake: d})
		}, unsure},
		{"no record says where, the projects folder is missing", func(t *testing.T, c *cut) {
			c.folders(t)
			c.stray(t)
			remove(t, claudePath(c, "projects"))
		}, unplaced},
		{"a launch record can't be read, nothing owed", func(t *testing.T, c *cut) { breakLaunch(t, c.w.Running) }, ""},
		{"another instance's launch record can't be read", func(t *testing.T, c *cut) {
			c.movedOn(t)
			breakLaunch(t, c.w.Running)
		}, ""},
		{"gone for good", func(t *testing.T, c *cut) {
			c.folders(t)
			c.stray(t)
		}, ""},
	} {
		t.Run(k.name, func(t *testing.T) {
			w := inOwnFolder(t)
			c := newCut(t, w)
			k.set(t, c)
			c.removable(t)
			jobs, err := removal.ResolveJobsRoot(os.LookupEnv, w.Home)
			if err != nil {
				t.Fatal(err)
			}
			var out bytes.Buffer
			res, err := removalpass.Run(context.Background(), w.Root, removalpass.PassActAll, removalpass.PassScope{
				JobsDir: jobs, Now: time.Now(), Out: &out, Grace: &sessionlist.GraceWarning{Out: &out},
			})
			if err != nil {
				t.Fatalf("the pass failed: %v\n%s", err, &out)
			}
			_, err = os.Stat(w.Stopped.Dir)
			if kept := err == nil; kept != (k.want != "") {
				t.Errorf("the instance is there: %v, want %v (%d removed)\n%s", kept, k.want != "", res.Reaped, &out)
			}
			if k.want != "" && !strings.Contains(out.String(), k.want) {
				t.Errorf("the pass doesn't say %q:\n%s", k.want, &out)
			}
		})
	}

	// Without the sessions folder the pass can't tell whether a program has the
	// session open. It asks that before the wake and prints nothing for it, so the
	// reason is only in its result.
	t.Run("no record says where, the sessions folder is missing", func(t *testing.T) {
		w := inOwnFolder(t)
		c := newCut(t, w)
		c.folders(t)
		c.stray(t)
		remove(t, claudePath(c, "sessions"))
		c.removable(t)
		jobs, err := removal.ResolveJobsRoot(os.LookupEnv, w.Home)
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		res, err := removalpass.Run(context.Background(), w.Root, removalpass.PassActAll, removalpass.PassScope{
			JobsDir: jobs, Now: time.Now(), Out: &out, Grace: &sessionlist.GraceWarning{Out: &out},
		})
		if err != nil {
			t.Fatalf("the pass failed: %v\n%s", err, &out)
		}
		if _, err := os.Stat(w.Stopped.Dir); err != nil || res.Reaped != 0 {
			t.Errorf("want the instance kept and none removed, got %v and %d removed\n%s", err, res.Reaped, &out)
		}
		var skipped []string
		for _, o := range res.Over {
			if o.InstancePath == w.Stopped.Dir {
				skipped = append(skipped, o.Skipped)
			}
		}
		if len(skipped) != 1 || !strings.HasPrefix(skipped[0], "open-elsewhere-unknown: ") ||
			!strings.Contains(skipped[0], filepath.Join(".claude", "sessions")+" is missing") {
			t.Errorf("the pass's result doesn't say that the sessions folder is missing: %q", skipped)
		}
	})
}

// removable has the fixture's claude take the finished session away when asked,
// under the id its job entry and its row have now.
func (c *cut) removable(t *testing.T) {
	t.Helper()
	id := c.w.Stopped.ID
	var left []map[string]any
	for _, r := range c.rows(t) {
		if s := r["sessionId"]; s == c.w.Stopped.ID || s == newID {
			id = s.(string)
			continue
		}
		left = append(left, r)
	}
	bin := filepath.Dir(c.listing())
	writeFile(t, filepath.Join(bin, "agents-after.json"), marshal(t, left))
	script := strings.NewReplacer("SHORT", id[:8], "JOB", claudePath(c, "jobs", id[:8])).Replace(claudeThatRemoves)
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
}
