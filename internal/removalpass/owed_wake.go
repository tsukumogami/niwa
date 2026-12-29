package removalpass

import (
	"errors"
	"io/fs"
	"maps"
	"path/filepath"
	"slices"
	"sort"
	"sync"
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
	wakeStopUnconfirmed = "niwa tried to stop it in the middle of its work, and whether the stop took effect can't be told"
	wakeTurnUnknown     = "niwa stopped it, and whether it has had a turn since can't be told"
	wakeTurnCutOff      = "niwa stopped it, and whether the turn it has had since ran to its end can't be told"
	wakeActUnknown      = "niwa began to act on it, and whether it has had a turn since can't be told"
	wakeActCutOff       = "niwa began to act on it, and whether the turn it has had since ran to its end can't be told"
	wakeStateUnread     = "the watcher's state file can't be read, so whether niwa owes it a wake can't be told: "
	wakeTwoMarkers      = "two of the watcher's markers name it, so whether niwa owes it a wake can't be told"
	wakeMarkersUnread   = "whether niwa owes it a wake can't be told: "
	wakeUnplaced        = "niwa may owe it a wake, and which instance it worked in can't be told: "
	wakeFolderGone      = "niwa may owe it a wake: "
	wakeFilesVanish     = "the watcher's files kept disappearing while niwa read them, so whether niwa owes it a wake can't be told; try again"
)

// maxWakeReadings is how many readings owedWakes makes at most. A third and a
// fourth are made only when a file vanished during the one before. The number is
// a judgement: files seldom vanish in two readings running, and without a limit a
// removal could go on reading while the watcher removes one file after another.
const maxWakeReadings = 4

// The words of a wake that counts, after "held by session <id>: ", and what goes
// between them and something a person can repair that may show it's over.
const (
	wakeOwed      = "niwa stopped it and still owes it a wake"
	wakeGivenUp   = "niwa stopped it in the middle of its work and gave up on waking it"
	wakeMayBeOver = "; but this may say it's over: "
)

// wakeMoreLater is what a reason ends with when what else is in the way of it
// doesn't fit beside something a person can repair.
const wakeMoreLater = "; more is named once that is repaired"

// wakeActNoTurn is what a mark says, after "held by session <id>: ", when the
// stop it is about may not have been niwa's.
const wakeActNoTurn = "niwa began to act on it, and no turn since shows that it went on"

// unknownSession stands for the session of a state file niwa can't even list.
const unknownSession = "unknown"

// readMarkersFunc reads the watcher's markers. A variable so a test can have one
// move between two readings.
var readMarkersFunc = observe.ReadMarkers

// readStateFunc reads a session's state file. A variable so a test can have it
// move between two readings.
var readStateFunc = observe.ReadUnstickState

// stateIDsFunc lists the watcher's state files. A variable so a test can have
// one move after the listing.
var stateIDsFunc = stateIDs

// readTurnEndFunc reads how a transcript's last turn ended. A variable so a test
// can have it fail on a transcript whose turns can be read.
var readTurnEndFunc = sources.ReadTurnEnd

// owedWakes is the sessions of the instance at instancePath that the session
// watcher stopped and that had no turn since, by the id niwa's records name
// each by. It asks about every session a marker of the watcher's or a mapping
// puts in the instance, whoever started it and whether its job entry is still
// there, and it reads the transcripts itself, since no watcher may be running.
// A state file that no marker and no mapping puts here is asked about too, when
// another record does (place) or when niwa can't tell whose it is: it may be
// under an earlier or a later id of a session here. A session that is gone for
// good is owed nothing, since nothing can wake it.
//
// A session with no marker and no state file has no entry. A marker that can't
// be read names nobody, so it gives an entry to one session of every instance a
// mapping names, and in any other instance to each session owed a wake that no
// other marker names (place). State files that can't be listed may be of any instance's
// session, so they give every instance an entry.
//
// An instance somebody renamed is looked for under its old path too, which its
// own state holds until the next apply. So is a copy of an instance. A directory
// with no state may be a renamed instance too, and nothing says of which path. So
// it has an entry for every wake owed for work in a folder of the workspace that
// is gone, unless it holds nothing but an empty .niwa/. What it holds is read at
// at, which is another path than instancePath while destroy has the directory
// under a holding name. gone is whether the caller found the instance gone for good
// (goneForGood): there is no directory left that was renamed, so only a wake that is
// or may be owed for work in it counts. One that is only missing isn't that, and
// neither is an empty at.
//
// The watcher moves a session to a new id in steps: the new marker, the state
// file, then the old marker's removal. A reading that found a marker or a state
// file gone, or two markers for one session, may have met a move half way, so
// it is made once more. The second one stands, unless a file vanished during it:
// one that was there and was gone when niwa opened it, or a state file an earlier
// reading had found. A session with no state file at all isn't that.
//
// One more reading tells a move from a session that is over. In a move the old
// marker goes last (finishMove in internal/observe), so a reading that begins
// after that finds the new one. Otherwise the watcher removes a marker only when
// nothing is owed, or when the session's own instance is gone (keepsWatching); one
// that another dispatch has made at the same path isn't its own. When files still
// vanish during the last reading, niwa can't tell, whether a mapping names the
// instance or not.
func owedWakes(home, root string, mappings []workspace.SessionMapping, instancePath, at string, gone bool) map[string]removal.OwedWake {
	r := wakeReading{home: home, root: root, gone: gone, dir: filepath.Clean(instancePath), want: workspace.CanonicalPath(instancePath),
		mapped: map[string]string{}, others: map[string]string{}, files: &stateFiles{found: map[string]bool{}, missed: map[string]bool{}}}
	r.past = sync.OnceValue(func() string { return wayPast(root, r.dir) })
	if gone {
		// It has no state to read, and nothing to lose, move or remove.
		r.past = func() string { return "" }
	} else if at == "" {
		r.noState = true
	} else if st, err := workspace.LoadState(at); err == nil && st.Root != "" {
		r.recorded, r.was = filepath.Clean(st.Root), workspace.CanonicalPath(st.Root)
	} else {
		r.noState = !workspace.IsLeftoverShape(at)
	}
	for _, m := range mappings {
		if !workspace.ValidSessionID(m.SessionID) || m.InstancePath == "" {
			continue
		}
		if r.is(m.InstancePath) {
			r.mapped[m.SessionID] = m.InstancePath
		} else {
			r.others[m.SessionID] = m.InstancePath
		}
	}
	if home == "" {
		wakes := map[string]removal.OwedWake{}
		for id := range r.mapped {
			wakes[id] = removal.OwedWake{State: removal.OwedWakeCantTell, Reason: wakeMarkersUnread + "the home directory isn't known"}
		}
		return wakes
	}
	for n := 1; ; n++ {
		wakes, again, vanished := r.read()
		if !vanished && (!again || n > 1) {
			return wakes
		}
		if n == maxWakeReadings {
			return r.cantTell(wakes)
		}
	}
}

// cantTell is wakes, of a last reading during which a file vanished, with an
// entry that keeps the instance if none does. An earlier reading may have found
// a wake that this one missed. There is nothing to repair, but Repair is set all
// the same: the next look can tell, so running the command again comes before
// removing the instance anyway.
func (r wakeReading) cantTell(wakes map[string]removal.OwedWake) map[string]removal.OwedWake {
	for _, w := range wakes {
		if w.State != removal.OwedWakeNone {
			return wakes
		}
	}
	id := unknownSession
	if len(r.mapped) > 0 {
		id = slices.Min(slices.Collect(maps.Keys(r.mapped)))
	}
	wakes[id] = removal.OwedWake{State: removal.OwedWakeCantTell, Reason: wakeFilesVanish, Repair: true}
	return wakes
}

// stateFiles is what the readings of one owedWakes know of the watcher's state
// files. found is the ones that were there. missed is the ones that were found and
// then weren't there, which has counted as vanished: that counts once until the
// file is read again with something in it, or can't be read (gone). vanished is
// whether a state file vanished during the reading under way.
type stateFiles struct {
	found, missed map[string]bool
	vanished      bool
}

// read reads the state file of session id. absent is whether there is none, or one
// that doesn't say when it was written.
func (f *stateFiles) read(home, id string) (st observe.UnstickState, absent bool, err error) {
	st, err = readStateFunc(home, id)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		// It was there when niwa looked and gone when niwa opened it. No file
		// somebody made does that by itself, so it counts every time.
		f.vanished = true
		delete(f.found, id)
	case err == nil && owesNothing(st) && st.Updated.IsZero():
		// Every state the watcher writes says when, so it has none here.
		f.gone(id)
		return st, true, nil
	default:
		f.found[id] = true
		delete(f.missed, id)
	}
	return st, false, err
}

// list lists the state files.
func (f *stateFiles) list(home string) ([]string, error) {
	ids, err := stateIDsFunc(home)
	if err != nil {
		return nil, err
	}
	for id := range f.found {
		if !slices.Contains(ids, id) {
			f.gone(id)
		}
	}
	for _, id := range ids {
		f.found[id] = true
	}
	return ids, nil
}

// gone notes that id has no state file. That counts as vanished if one was found
// before, and once until one is read with something in it: a file somebody made
// by hand can be listed at every reading and hold nothing that says when.
func (f *stateFiles) gone(id string) {
	if f.found[id] && !f.missed[id] {
		f.vanished, f.missed[id] = true, true
	}
	delete(f.found, id)
}

// wakeReading is what one instance's reading goes by: root is the workspace,
// dir the instance's path as the caller has it and want its canonical path,
// recorded and was the same two of the path its own state holds, which is another
// one once somebody renamed it. noState is whether no instance state in dir could
// be read that says so, and dir isn't a half-removed instance, which holds nothing
// at all. gone is whether the caller found the instance gone for good.
// past is the way past a keep that nothing can repair, worked out when a reason
// first needs it. mapped is the instance path each of its sessions' mappings
// records, and others the same of the sessions a mapping puts elsewhere. files is
// what its readings so far found of the state files.
type wakeReading struct {
	home, root, dir, want string
	recorded, was         string
	noState, gone         bool
	past                  func() string
	mapped                map[string]string
	others                map[string]string
	files                 *stateFiles

	// What one reading found: the markers, the first that can't be read, and the
	// session mappings that can't be used, by the id of the session each is of.
	markers   []observe.Marker
	badMarker error
	damaged   func() (map[string]obstacle, obstacle)
	claude    *claudeRecords
}

// is reports whether path is the instance's, now or before somebody renamed it.
func (r wakeReading) is(path string) bool {
	p := workspace.CanonicalPath(path)
	return p == r.want || p == r.was
}

// read makes one reading. again is whether a move may have been under way, and
// vanished whether a file vanished during it.
func (r wakeReading) read() (wakes map[string]removal.OwedWake, again, vanished bool) {
	r.files.vanished = false
	wakes = map[string]removal.OwedWake{}
	// whys is what else keeps niwa from telling, for each of wakes.
	whys := map[string][]obstacle{}
	r.claude = newClaudeRecords(r.home, r.past)
	r.claude.instanceGone = r.gone
	r.damaged = sync.OnceValues(r.damagedMappings)
	markers, bad := readMarkersFunc(hostdir.ObserverWatchedDir(r.home))
	r.markers = markers
	if len(bad) > 0 {
		r.badMarker = bad[0]
	}
	mine := map[string][]observe.Marker{}
	// marked is whether a session's state file is read by a marker or a mapping
	// of this instance (true), or a marker puts it in another one (false).
	marked := map[string]bool{}
	// before is the marker of this instance that names an id its session had
	// earlier. The state file is still under that id when the watcher stopped
	// between writing the marker and moving the file.
	before := map[string]observe.Marker{}
	for _, m := range markers {
		id := m.Recorded()
		if r.mapped[id] == "" && r.mapped[m.SessionID] != "" {
			id = m.SessionID
		}
		if r.mapped[id] != "" || r.is(m.Instance) {
			mine[id] = append(mine[id], m)
			marked[m.SessionID] = true
			before[m.Recorded()], before[m.PreviousID] = m, m
		} else if m.Instance != "" && !marked[m.SessionID] {
			marked[m.SessionID] = false
		}
	}
	for id, path := range r.mapped {
		if len(mine[id]) == 0 {
			mine[id] = []observe.Marker{{SessionID: id, Instance: path}}
			marked[id] = true
		}
	}
	for id, ms := range mine {
		if len(ms) > 1 {
			wakes[id], again = removal.OwedWake{State: removal.OwedWakeCantTell, Reason: wakeTwoMarkers}, true
			continue
		}
		wake, also, gone := r.session(ms[0])
		again = again || gone
		if wake.State != removal.OwedWakeNone {
			wakes[id], whys[id] = wake, also
		}
	}
	states, err := r.files.list(r.home)
	if err != nil {
		bad = append(bad, err)
		if len(r.mapped) == 0 && len(wakes) == 0 {
			wakes[unknownSession] = removal.OwedWake{State: removal.OwedWakeCantTell, Reason: wakeMarkersUnread + err.Error(), Repair: true}
		}
	}
	for _, id := range states {
		here, elsewhere := marked[id]
		if here || wakes[id].State != removal.OwedWakeNone {
			continue
		}
		st, absent, err := r.files.read(r.home, id)
		if err == nil && owesNothing(st) {
			// Listed and not there any more: it may have moved to another id.
			again = again || absent
			continue
		}
		own := observe.Marker{SessionID: id, Instance: r.dir}
		var also []obstacle
		ids := r.linked(id)
		if m, ok := before[id]; ok {
			here = true
			own.Instance, own.RecordedID = m.Instance, m.Recorded()
		} else {
			here, also = r.place(id, ids, elsewhere || r.others[id] != "")
		}
		var wake removal.OwedWake
		if here {
			var gone bool
			wake, also, gone = r.session(own)
			again = again || gone
		} else if len(also) > 0 && (err != nil || !r.settled(id, ids, st)) {
			wake = removal.OwedWake{State: removal.OwedWakeCantTell, Reason: wakeUnplaced}
			if err != nil {
				wake.Reason, wake.Repair = wakeStateUnread+err.Error(), true
			}
			also = append(also, r.repairs()...)
		} else if gone := r.missingFolder(ids); gone != "" {
			own.Instance = gone
			var moved bool
			wake, also, moved = r.session(own)
			again = again || moved
			if wake.State != removal.OwedWakeNone {
				if !wake.Repair {
					wake.Reason = wakeFolderGone
				}
				wake.State = removal.OwedWakeCantTell
				// Repaired, one of these may say that nothing is owed.
				also = append(slices.DeleteFunc(also, func(o obstacle) bool { return !o.repair }),
					obstacle{step: "this directory has no readable instance state and may be the folder that session worked in, unless somebody removed that one, which is gone", path: gone})
			}
		}
		if wake.State != removal.OwedWakeNone {
			wakes[id], whys[id] = wake, also
		}
	}
	vanished = r.files.vanished || slices.ContainsFunc(bad, func(err error) bool { return errors.Is(err, fs.ErrNotExist) })
	if len(bad) > 0 {
		ids := make([]string, 0, len(r.mapped))
		for id := range r.mapped {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		// A session with an entry of its own keeps the instance already.
		if i := slices.IndexFunc(ids, func(id string) bool { return wakes[id].State == removal.OwedWakeNone }); i >= 0 {
			wakes[ids[i]] = removal.OwedWake{State: removal.OwedWakeCantTell, Reason: wakeMarkersUnread + bad[0].Error(), Repair: true}
		} else if err != nil && len(wakes) > 0 && wakes[unknownSession].State == removal.OwedWakeNone {
			// Every one has its own reason, so the first says this too. A
			// marker that can't be read is in each of them (repairs).
			first := slices.Min(slices.Collect(maps.Keys(wakes)))
			whys[first] = append(whys[first], obstacle{step: err.Error(), unread: true, repair: true})
		}
	}
	for id, w := range wakes {
		wakes[id] = worded(id, w, whys[id])
	}
	return wakes, again, vanished
}

// session is the wake m's session is owed, and also what else niwa couldn't read
// that may say more. gone is whether it has no state file under the id m has it
// running under.
func (r wakeReading) session(m observe.Marker) (wake removal.OwedWake, also []obstacle, gone bool) {
	st, absent, err := r.files.read(r.home, m.SessionID)
	if err == nil && owesNothing(st) {
		return removal.OwedWake{}, nil, absent
	}
	known := r.linked(m.SessionID)
	var unread obstacle
	if err != nil {
		wake = removal.OwedWake{State: removal.OwedWakeCantTell, Reason: wakeStateUnread + err.Error(), Repair: true}
	} else {
		wake, unread = r.standing(st, m, known...)
	}
	if wake.State == removal.OwedWakeNone {
		return wake, nil, false
	}
	// The session's own ids first: a trace of another session of the instance
	// only says that this one may have gone on as that one.
	why := r.claude.stillThere(append([]string{m.SessionID, m.Recorded(), m.PreviousID}, known...)...)
	if why == (obstacle{}) {
		if why = r.claude.stillThere(r.ownIDs(m)...); why == (obstacle{}) {
			return removal.OwedWake{}, nil, false
		}
		why = obstacle{step: "it may have gone on as another session of this instance; look at that one", path: why.path, then: r.claude.past(), unread: true}
	}
	also = append([]obstacle{unread}, r.repairs()...)
	if why.unread {
		also = append(also, why)
	}
	return wake, also, false
}

// repairs is what niwa couldn't read and a person can repair, whichever session it
// is of: each may link a session to one more id, and the transcript under that one
// may hold the turn that settles its wake. A jobs folder that isn't there counts
// only where no other trace of the session is left (stillThere).
func (r wakeReading) repairs() (whys []obstacle) {
	_, jobs := r.claude.jobEntries()
	if !jobs.absent {
		whys = append(whys, jobs)
	}
	if _, folders := r.claude.transcripts(""); !folders.absent || !r.claude.elsewhere {
		whys = append(whys, folders)
	}
	if r.badMarker != nil {
		whys = append(whys, r.markerWhy())
	}
	return whys
}

// markerWhy is the obstacle of the first marker that can't be read.
func (r wakeReading) markerWhy() obstacle {
	return obstacle{step: "one of the watcher's markers can't be read (" + r.badMarker.Error() + "); repair it", unread: true, repair: true}
}

// standing is the wake st holds for m's session, by its transcripts: the one in
// m's instance, then any other under the same id, and then those under its other
// ids. A turn since in any of them settles the wake. unread names the first of them
// that can't be read, which may hold that turn.
func (r wakeReading) standing(st observe.UnstickState, m observe.Marker, known ...string) (wake removal.OwedWake, unread obstacle) {
	by := func(path string) removal.OwedWake {
		wake, err := standingBy(st, path, m.Instance)
		if err != nil && unread == (obstacle{}) {
			unread = transcriptUnread(path, err)
		}
		return wake
	}
	wake = by(sessionlist.TranscriptPath(r.home, m.Instance, m.SessionID, m.Recorded()))
	same, _ := r.claude.transcripts(m.SessionID)
	for _, path := range same {
		if wake.State == removal.OwedWakeNone {
			return wake, unread
		}
		w := by(path)
		if len(same) > 1 && w.State == removal.OwedWakeCantTell && !holdsStop(path, st) {
			if timed, _ := standingBy(byTime(st), path, m.Instance); timed.State == removal.OwedWakeNone {
				w = removal.OwedWake{}
			}
		}
		if w.State == removal.OwedWakeNone || wake.State == removal.OwedWakeCantTell {
			wake = w
		}
	}
	// Only the stopped turn's own line shows that a transcript under another id
	// is this session's. A time alone could be another session's.
	p, d := st.PendingWake, st.DroppedWake
	if wake.State == removal.OwedWakeNone || !st.InFlight.IsZero() || p != nil && p.TurnID == "" || d != nil && d.TurnID == "" {
		return wake, unread
	}
	for _, id := range append(r.otherIDs(m), known...) {
		paths, _ := r.claude.transcripts(id)
		for _, path := range paths {
			if w := by(path); w.State == removal.OwedWakeNone {
				return w, unread
			}
		}
	}
	return wake, unread
}

// byTime is st judged by the time of its stops alone. A session that went on in
// another folder may have a transcript there that begins after the stop, without
// the stopped turn's line. So this asks what an act with no outcome asks: a turn
// after that time that ended by itself. It isn't for a transcript that holds the
// line (holdsStop): the recorded time can lie before the turn that was stopped,
// which would then count as a turn since.
func byTime(st observe.UnstickState) observe.UnstickState {
	at := st.InFlight
	if p := st.PendingWake; p != nil {
		if p.StoppedAt.IsZero() {
			return st
		}
		if p.StoppedAt.After(at) {
			at = p.StoppedAt
		}
	}
	if d := st.DroppedWake; d != nil {
		if d.StoppedAt.IsZero() {
			return st
		}
		if d.StoppedAt.After(at) {
			at = d.StoppedAt
		}
	}
	return observe.UnstickState{InFlight: at}
}

// endedByItself reports whether the last turn of the transcript at path ran to
// its end. Where only a time says that a turn came after the stop, the stopped
// turn itself can be dated after it, so a turn that was cut off proves nothing.
func endedByItself(path, instance string) bool {
	end, err := readTurnEndFunc(path, instance)
	return err == nil && end == sources.TurnEndClean
}

// standingBy is the wake st holds, by the transcript at path of a session of the
// instance at instance. With both a wake and a mark, each has to be over. unread is
// why the transcript can't be read, or nil, as for one that isn't there.
func standingBy(st observe.UnstickState, path, instance string) (_ removal.OwedWake, unread error) {
	// look is how one stop stands. cut is whether it stays open because a turn
	// since may not have run to its end, which only matters where no line names
	// the stopped turn.
	look := func(turnID string, at time.Time, standing func(sources.TurnAfter, error) observe.WakeStanding) (_ observe.WakeStanding, cut bool) {
		after, err := sources.ReadTurnAfter(path, turnID, at)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			unread = err
		}
		stands := standing(after, err)
		if turnID == "" && (err == nil && after == sources.TurnCutAfter || stands == observe.WakeOver && !endedByItself(path, instance)) {
			return observe.WakeCantTell, true
		}
		return stands, false
	}
	unknown := ""
	if p := st.PendingWake; p != nil {
		switch stands, cut := look(p.TurnID, p.StoppedAt, p.Standing); {
		case stands == observe.WakeOver:
		case p.UnconfirmedStop:
			unknown = wakeStopUnconfirmed
		case stands == observe.WakeCounts:
			return removal.OwedWake{State: removal.OwedWakePending, StoppedAt: p.StoppedAt}, unread
		case cut:
			unknown = wakeTurnCutOff
		default:
			unknown = wakeTurnUnknown
		}
	}
	if d := st.DroppedWake; d != nil {
		// With this word niwa can't say that the stop was its own.
		unproven := d.Why == observe.DropTurnUnproven
		switch stands, cut := look(d.TurnID, d.StoppedAt, d.Standing); {
		case stands == observe.WakeOver:
		case d.UnconfirmedStop:
			unknown = wakeStopUnconfirmed
		case stands == observe.WakeCounts && unproven:
			return removal.OwedWake{State: removal.OwedWakeDropped, StoppedAt: d.StoppedAt, Reason: wakeActNoTurn}, unread
		case stands == observe.WakeCounts:
			return removal.OwedWake{State: removal.OwedWakeDropped, StoppedAt: d.StoppedAt}, unread
		case cut && unproven:
			unknown = wakeActCutOff
		case cut:
			unknown = wakeTurnCutOff
		case unproven:
			unknown = wakeActUnknown
		default:
			unknown = wakeTurnUnknown
		}
	}
	if !st.InFlight.IsZero() && unknown == "" {
		// The turn since may be the act's own wake, cut off by a second stop
		// whose outcome nobody recorded, so it has to have ended by itself.
		if stands, cut := look("", st.InFlight, observe.InFlightStanding); cut {
			unknown = wakeActCutOff
		} else if stands != observe.WakeOver {
			unknown = wakeActUnknown
		}
	}
	if unknown != "" {
		return removal.OwedWake{State: removal.OwedWakeCantTell, Reason: unknown}, unread
	}
	return removal.OwedWake{}, unread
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
// one item for each, in the words the removal rule keeps the instance with. The
// path may also be that of a directory under the root that is no instance.
// destroy, reset and cleanup ask it, before they start and again right before
// the first removal, and so does the pass in its last look (owedWakeWhy).
func OwedWakeItems(root, instancePath string) []PreflightItem {
	return OwedWakeItemsAt(root, instancePath, instancePath)
}

// OwedWakeItemsAt is OwedWakeItems for a directory that is at another path for the
// moment. The session's records name it by instancePath, and what it holds is read
// at at.
func OwedWakeItemsAt(root, instancePath, at string) []PreflightItem {
	mappings, _, err := workspace.ReadSessionStore(root)
	if err != nil {
		return []PreflightItem{{Check: removal.CheckHold, Reason: "the session store can't be read, so whether niwa owes one of its sessions a wake can't be told: " + err.Error(), Answer: clidoc.AnswerCouldNotCheck, Repair: true}}
	}
	return owedWakeItems(root, mappings, instancePath, at, false)
}

// owedWakeItems is OwedWakeItemsAt over the store's mappings, already read.
// gone is whether the instance is gone for good (owedWakes).
func owedWakeItems(root string, mappings []workspace.SessionMapping, instancePath, at string, gone bool) []PreflightItem {
	var items []PreflightItem
	facts := withOwedWakes(nil, owedWakes(enginebase.HomeDir(), root, mappings, filepath.Clean(instancePath), at, gone))
	sort.Slice(facts, func(i, j int) bool { return facts[i].ID < facts[j].ID })
	for _, f := range facts {
		for _, k := range removal.SessionKeeps([]removal.SessionFacts{f}, time.Now()) {
			answer := clidoc.AnswerHeld
			if k.Class == removal.KeepCouldNotCheck {
				answer = clidoc.AnswerCouldNotCheck
			}
			items = append(items, PreflightItem{Check: removal.CheckHold, Reason: removal.ScrubEvidence(k.Evidence, VerdictEvidenceMax), Answer: answer, Repair: f.OwedWake.Repair})
		}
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
