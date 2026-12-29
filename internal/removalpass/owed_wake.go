package removalpass

import (
	"errors"
	"io/fs"
	"path/filepath"
	"slices"
	"sort"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/observe/sources"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The words of a wake niwa can't tell about, after "session <id>: ".
const (
	wakeTurnUnknown   = "niwa stopped it, and whether it has had a turn since can't be told"
	wakeActUnknown    = "niwa began to act on it, and whether it has had a turn since can't be told"
	wakeActCutOff     = "niwa began to act on it, and whether the turn it has had since ran to its end can't be told"
	wakeStateUnread   = "the watcher's state file can't be read, so whether niwa owes it a wake can't be told: "
	wakeTwoMarkers    = "two of the watcher's markers name it, so whether niwa owes it a wake can't be told"
	wakeMarkersUnread = "whether niwa owes it a wake can't be told: "
)

// readMarkersFunc reads the watcher's markers. A variable so a test can have one
// move between two readings.
var readMarkersFunc = observe.ReadMarkers

// readTurnEndFunc reads how a transcript's last turn ended. A variable so a test
// can have it fail on a transcript whose turns can be read.
var readTurnEndFunc = sources.ReadTurnEnd

// owedWakes is the sessions of the instance at instancePath that the session
// watcher stopped and that had no turn since, by the id niwa's records name
// each by. It asks about every session a marker of the watcher's or a mapping
// puts in the instance, whoever started it and whether its job entry is still
// there, and it reads the transcripts itself, since no watcher may be running.
//
// A session with no marker and no state file has no entry. A marker that can't
// be read names nobody, so it gives an entry to one session of every instance a
// mapping names.
//
// The watcher moves a session to a new id in steps: the new marker, the state
// file, then the old marker's removal. A reading that found a marker or a state
// file gone, or two markers for one session, may have met a move half way, so
// it is made once more, and the second one stands.
func owedWakes(home string, mappings []workspace.SessionMapping, instancePath string) map[string]removal.OwedWake {
	r := wakeReading{home: home, want: workspace.CanonicalPath(instancePath), mapped: map[string]string{}}
	for _, m := range mappings {
		if workspace.ValidSessionID(m.SessionID) && m.InstancePath != "" && workspace.CanonicalPath(m.InstancePath) == r.want {
			r.mapped[m.SessionID] = m.InstancePath
		}
	}
	if home == "" {
		wakes := map[string]removal.OwedWake{}
		for id := range r.mapped {
			wakes[id] = removal.OwedWake{State: removal.OwedWakeCantTell, Reason: wakeMarkersUnread + "the home directory isn't known"}
		}
		return wakes
	}
	wakes, again := r.read()
	if again {
		wakes, _ = r.read()
	}
	return wakes
}

// wakeReading is what one instance's reading goes by: want is the instance's
// canonical path, and mapped the instance path each of its sessions' mappings
// records.
type wakeReading struct {
	home   string
	want   string
	mapped map[string]string
}

// read makes one reading. again is whether a move may have been under way.
func (r wakeReading) read() (wakes map[string]removal.OwedWake, again bool) {
	wakes = map[string]removal.OwedWake{}
	markers, bad := readMarkersFunc(hostdir.ObserverWatchedDir(r.home))
	mine := map[string][]observe.Marker{}
	for _, m := range markers {
		id := m.Recorded()
		if r.mapped[id] == "" && r.mapped[m.SessionID] != "" {
			id = m.SessionID
		}
		if r.mapped[id] != "" || workspace.CanonicalPath(m.Instance) == r.want {
			mine[id] = append(mine[id], m)
		}
	}
	for id, path := range r.mapped {
		if len(mine[id]) == 0 {
			mine[id] = []observe.Marker{{SessionID: id, Instance: path}}
		}
	}
	for id, ms := range mine {
		if len(ms) > 1 {
			wakes[id], again = removal.OwedWake{State: removal.OwedWakeCantTell, Reason: wakeTwoMarkers}, true
			continue
		}
		wake, gone := r.session(ms[0])
		again = again || gone
		if wake.State != removal.OwedWakeNone {
			wakes[id] = wake
		}
	}
	for _, err := range bad {
		again = again || errors.Is(err, fs.ErrNotExist)
	}
	if len(bad) > 0 {
		ids := make([]string, 0, len(r.mapped))
		for id := range r.mapped {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		// A session with an entry of its own keeps the instance already.
		if i := slices.IndexFunc(ids, func(id string) bool { return wakes[id].State == removal.OwedWakeNone }); i >= 0 {
			wakes[ids[i]] = removal.OwedWake{State: removal.OwedWakeCantTell, Reason: wakeMarkersUnread + bad[0].Error()}
		}
	}
	return wakes, again
}

// session is the wake m's session is owed. gone is whether it has no state
// file under the id m has it running under.
func (r wakeReading) session(m observe.Marker) (wake removal.OwedWake, gone bool) {
	st, err := observe.ReadUnstickState(r.home, m.SessionID)
	if err != nil {
		return removal.OwedWake{State: removal.OwedWakeCantTell, Reason: wakeStateUnread + err.Error()}, false
	}
	if st.PendingWake == nil && st.DroppedWake == nil && st.InFlight.IsZero() {
		// Every state the watcher writes says when.
		return removal.OwedWake{}, st.Updated.IsZero()
	}
	path := sessionlist.TranscriptPath(r.home, m.Instance, m.SessionID, m.Recorded())
	unknown := ""
	if p := st.PendingWake; p != nil {
		switch p.Standing(sources.ReadTurnAfter(path, p.TurnID, p.StoppedAt)) {
		case observe.WakeCounts:
			return removal.OwedWake{State: removal.OwedWakePending, StoppedAt: p.StoppedAt}, false
		case observe.WakeCantTell:
			unknown = wakeTurnUnknown
		}
	}
	if d := st.DroppedWake; d != nil {
		switch d.Standing(sources.ReadTurnAfter(path, d.TurnID, d.StoppedAt)) {
		case observe.WakeCounts:
			return removal.OwedWake{State: removal.OwedWakeDropped, StoppedAt: d.StoppedAt}, false
		case observe.WakeCantTell:
			unknown = wakeTurnUnknown
		}
	}
	if !st.InFlight.IsZero() && unknown == "" {
		// The turn since may be the act's own wake, cut off by a second stop
		// whose outcome nobody recorded, so it has to have ended by itself.
		after, err := sources.ReadTurnAfter(path, "", st.InFlight)
		if err == nil && after == sources.TurnCutAfter {
			unknown = wakeActCutOff
		} else if observe.InFlightStanding(after, err) != observe.WakeOver {
			unknown = wakeActUnknown
		} else if end, err := readTurnEndFunc(path, m.Instance); err != nil || end != sources.TurnEndClean {
			unknown = wakeActCutOff
		}
	}
	if unknown != "" {
		return removal.OwedWake{State: removal.OwedWakeCantTell, Reason: unknown}, false
	}
	return removal.OwedWake{}, false
}

// withOwedWakes is facts with the wakes added: each one to its session's facts,
// or as facts that hold nothing else for a session that has none.
func withOwedWakes(facts []removal.SessionFacts, wakes map[string]removal.OwedWake) []removal.SessionFacts {
	left := make(map[string]removal.OwedWake, len(wakes))
	for id, w := range wakes {
		left[id] = w
	}
	for i := range facts {
		if w, ok := left[facts[i].ID]; ok {
			facts[i].OwedWake = w
			delete(left, facts[i].ID)
		}
	}
	for id, w := range left {
		facts = append(facts, removal.SessionFacts{ID: id, OwedWake: w})
	}
	return facts
}

// OwedWakeItems reads afresh which sessions of the instance at instancePath
// niwa still owes a wake, or gave up on waking, and which it can't tell about:
// one item for each, in the words the removal rule keeps the instance with.
// destroy, reset and cleanup ask it, before they start and again right before
// the first removal, and so does the pass in its last look (owedWakeWhy).
func OwedWakeItems(root, instancePath string) []PreflightItem {
	mappings, _, err := workspace.ReadSessionStore(root)
	if err != nil {
		return []PreflightItem{{Check: removal.CheckHold, Reason: "the session store can't be read, so whether niwa owes one of its sessions a wake can't be told: " + err.Error(), Answer: clidoc.AnswerCouldNotCheck}}
	}
	return owedWakeItems(mappings, instancePath)
}

// owedWakeItems is OwedWakeItems over the store's mappings, already read.
func owedWakeItems(mappings []workspace.SessionMapping, instancePath string) []PreflightItem {
	var items []PreflightItem
	facts := withOwedWakes(nil, owedWakes(enginebase.HomeDir(), mappings, filepath.Clean(instancePath)))
	for _, k := range removal.SessionKeeps(facts, time.Now()) {
		answer := clidoc.AnswerHeld
		if k.Class == removal.KeepCouldNotCheck {
			answer = clidoc.AnswerCouldNotCheck
		}
		items = append(items, PreflightItem{Check: removal.CheckHold, Reason: removal.ScrubEvidence(k.Evidence, VerdictEvidenceMax), Answer: answer})
	}
	return items
}

// owedWakeWhy is OwedWakeItems as the reason the pass keeps a unit.
func owedWakeWhy(root, instancePath string) KeepWhy {
	return itemsWhy(OwedWakeItems(root, instancePath))
}

func itemsWhy(items []PreflightItem) KeepWhy {
	if len(items) == 0 {
		return KeepWhy{}
	}
	answers := make([]string, len(items))
	for i, it := range items {
		answers[i] = it.Answer
	}
	return KeepWhy{Reason: "hold check: " + items[0].Reason, Answer: CombineAnswers(answers...)}
}
