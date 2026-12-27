package sources

import (
	"bytes"
	"encoding/json"
	"os"
	"slices"
	"strings"

	"github.com/tsukumogami/niwa/internal/jobstate"
)

// JobAgents is what a session's job state says about the subagents it has at
// work: inFlight counts what runs beside the turn, and fan lists each
// subagent and background shell with the time it was done.
type JobAgents struct {
	// Known is false when the job state doesn't settle which subagents are
	// at work, so the zero value never reads as none.
	Known bool
	// Working are the ids of the subagents fan shows as not done.
	Working []string
}

// JobLook is a session's JobRecord with its JobAgents, from one read.
type JobLook struct {
	JobRecord
	Agents JobAgents
}

// ReadJobLook reads the job state of the session running under the id running,
// filed under recorded, with the checked reads of ReadJobRecord and
// ReadResumedJobRecord. A session at a dialog has a job state, so one that
// isn't found is unreadable here.
func ReadJobLook(jobsDir, running, recorded string) JobLook {
	var entry jobstate.Entry
	var err error
	if running == recorded {
		entry, err = jobstate.ReadChecked(jobsDir, running, os.Getuid())
	} else {
		entry, err = jobstate.ReadResumed(jobsDir, running, recorded, os.Getuid())
	}
	if err != nil {
		return JobLook{JobRecord: JobRecord{Ask: AskUnreadable, Block: JobBlockUnreadable}}
	}
	return JobLook{JobRecord: jobOf(entry.Data), Agents: agentsOf(entry.Data)}
}

// agentsOf judges a state file's inFlight and fan. A missing fan is normal
// while inFlight counts no subagent; everything else missing, of another type
// or at odds with the rest leaves the answer unknown: a missing inFlight, a
// count with no kinds, a subagent counted that fan doesn't show at work, a
// fan entry that names no kind, or no id for a subagent, and work of a kind
// niwa doesn't know, which may have calls of its own where niwa doesn't look.
func agentsOf(data []byte) JobAgents {
	var s struct {
		InFlight json.RawMessage `json:"inFlight"`
		Fan      json.RawMessage `json:"fan"`
	}
	if json.Unmarshal(data, &s) != nil || absent(bytes.TrimSpace(s.InFlight)) {
		return JobAgents{}
	}
	var f struct {
		Tasks *int      `json:"tasks"`
		Kinds *[]string `json:"kinds"`
	}
	if json.Unmarshal(s.InFlight, &f) != nil || f.Tasks == nil || f.Kinds == nil || *f.Tasks < 0 {
		return JobAgents{}
	}
	if *f.Tasks > 0 && len(*f.Kinds) == 0 {
		return JobAgents{}
	}
	var fan []struct {
		ID     string          `json:"id"`
		Kind   string          `json:"kind"`
		DoneAt json.RawMessage `json:"doneAt"`
	}
	if !absent(bytes.TrimSpace(s.Fan)) && json.Unmarshal(s.Fan, &fan) != nil {
		return JobAgents{}
	}
	var working []string
	for _, e := range fan {
		switch {
		case e.Kind == "":
			return JobAgents{}
		case !absent(bytes.TrimSpace(e.DoneAt)) || callFreeKinds[e.Kind]:
			continue
		case !agentKind(e.Kind) || e.ID == "":
			return JobAgents{}
		}
		working = append(working, e.ID)
	}
	if slices.ContainsFunc(*f.Kinds, func(k string) bool { return !agentKind(k) && !callFreeKinds[k] }) {
		return JobAgents{}
	}
	if slices.ContainsFunc(*f.Kinds, agentKind) {
		// With other kinds in flight the count doesn't say how many are
		// subagents; with none, each one counted has to be in fan.
		others := slices.ContainsFunc(*f.Kinds, func(k string) bool { return !agentKind(k) })
		if len(working) == 0 || (!others && *f.Tasks > len(working)) {
			return JobAgents{}
		}
	}
	return JobAgents{Known: true, Working: working}
}

// callFreeKinds are the kind words of work that makes no tool calls of its
// own: a background shell, in inFlight and in fan, a monitor, and an armed
// self-wake, whose turn is one of the session's own when it comes.
var callFreeKinds = map[string]bool{"local_bash": true, "shell": true, "monitor": true, "session_cron": true}

// agentKind reports whether a kind word of inFlight ("local_agent") or fan
// ("agent") is a subagent's.
func agentKind(kind string) bool { return strings.Contains(kind, "agent") }
