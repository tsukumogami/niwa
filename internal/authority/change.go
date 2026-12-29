package authority

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/tsukumogami/niwa/internal/attribution"
)

// A change to a running session's authority is kept in the record's one
// optional change member, while the top-level members always hold a safe
// projection of what the session holds now: a niwa that predates the member
// ignores it and reads the projection, which is equal to or narrower than
// what this niwa reads. Apply is the only code that edits the member and
// the projection together.

// Who made a change, as a history entry's by.kind names it.
const (
	ActorPerson  = "person"
	ActorSession = "session"
)

// How the changer was placed, as a history entry's via names it: a person at
// a terminal, a person's program with none, or a dispatcher session
// identified by its caller key.
const (
	ViaTerminal   = "terminal"
	ViaNoTerminal = "no-terminal"
	ViaCallerKey  = "caller-key"
)

// roleSourcePrefix starts a grant source a role gave, as RoleSource writes it.
const roleSourcePrefix = "role:"

// MaxHistory is how many history entries a record keeps; older ones are
// dropped and counted in dropped.
const MaxHistory = 32

// MaxReasonRunes is the longest reason a change may carry, in characters.
const MaxReasonRunes = 200

// ErrNoChange is Apply's answer for a request that changes nothing: every
// addition is already held. The record is left exactly as it was.
var ErrNoChange = errors.New("the request changes nothing")

// ErrChangeUnreadable is Apply's answer for a record whose change member
// this build can't read: changing it would replace a history it can't see.
var ErrChangeUnreadable = errors.New("the record's change member can't be read")

// Actor is who made a change. Via is written as the entry's via, beside by,
// not inside it.
type Actor struct {
	Kind       string // ActorPerson or ActorSession
	SessionID  string // ActorSession only
	DispatchID string // ActorSession only
	Via        string
	// Evidence is what niwa found when a person's change came without a
	// terminal, or from below a process it couldn't read: a phrase
	// attribution.Attribution's Check accepts, naming the program that
	// asked. It is written as the entry's evidence, and left out when empty.
	Evidence string // ActorPerson only
}

// LevelMove is a level a change moved, from and to.
type LevelMove struct {
	From, To Level
}

// HistoryEntry is one change, as the record's history keeps it. An entry is
// never rewritten: one read from a record keeps its stored bytes in raw and
// is written back from them, so a member a later niwa added to an entry
// survives, and an entry this build can't read at all (Unreadable) is kept
// as stored and counted like any other.
type HistoryEntry struct {
	At      time.Time // UTC, to the second
	By      Actor
	Added   []Authority // R3 order
	Removed []Authority // R3 order
	Level   *LevelMove  // nil when the level didn't move
	Reason  string      // empty when none was given
	// PassOnAdded and PassOnRemoved are the pass-on right the change gave
	// and took away, in R3 order; written only when non-empty.
	PassOnAdded   []Authority
	PassOnRemoved []Authority

	// Unreadable marks an entry this build couldn't read; only raw is
	// meaningful then.
	Unreadable bool
	raw        json.RawMessage
}

// DispatchedSnapshot is what dispatch resolved, written once at the first
// change and never touched again.
type DispatchedSnapshot struct {
	Level       Level
	LevelSource Layer
	Roles       []string
	Grant       []GrantEntry
	raw         json.RawMessage
}

// Change is the record's change member: the roles the session holds,
// authorities withheld against every source, the dispatched snapshot, the
// history, how many entries were dropped, and how many changes, counting the
// dropped ones, the session has been told of.
type Change struct {
	Roles      []string
	Withheld   []Authority
	Dispatched *DispatchedSnapshot
	History    []HistoryEntry
	Dropped    int
	Noticed    int

	// extra are the members this build doesn't know, in stored order, kept
	// byte for byte and written after the known ones.
	extra []rawMember
}

// rawMember is one member of a JSON object kept as stored.
type rawMember struct {
	Key   string
	Value json.RawMessage
}

// ChangeRequest is what a caller asks to change.
type ChangeRequest struct {
	Add    []Authority
	Remove []Authority
	Level  *Level
	Reason string
	// AddPassOn and RemovePassOn give and take away the pass-on right (the
	// record's pass_on member). Either is a change on its own.
	AddPassOn    []Authority
	RemovePassOn []Authority
	// AddSources is the source an addition is recorded with, from
	// AdditionSources; an authority it doesn't name is recorded with the
	// dispatch source.
	AddSources map[Authority]Source

	// Held is what the session holds now, as the live resolver reads it
	// (CurrentGrant under the policy and the dispatcher caps). When it is
	// set, it alone says what is held: the recorded view would miss an
	// authority a role gained since dispatch, and would count one the
	// ceiling or a dispatcher now excludes, so removing that one would be
	// recorded and adding it would read as no change. Nil, for a caller
	// that can't read the policy, reads the recorded grant minus what is
	// withheld.
	Held []Authority
}

// ValidReason reports whether reason may be recorded: one line of at most
// MaxReasonRunes characters with no control or format character. An empty
// reason is valid and means none was given.
func ValidReason(reason string) bool {
	if !utf8.ValidString(reason) || utf8.RuneCountInString(reason) > MaxReasonRunes {
		return false
	}
	for _, c := range reason {
		if unicode.IsControl(c) || unicode.Is(unicode.Cf, c) {
			return false
		}
	}
	return true
}

// Apply applies req to rec as one change made by by at at, and re-projects
// the top level. It returns the history entry it appended, or ErrNoChange,
// with rec untouched, when nothing would change: every addition is already
// held, every removal already not held, the level, if asked for, is the
// level the record holds, and the pass-on right it would give is already
// carried and the one it would take away already isn't (PassOnDelta).
//
// What counts as held is Delta's rule. Adding an authority the session
// holds through a role therefore changes nothing. Removing one the session
// holds withholds it against every source, roles included, so a later config
// edit that gives it to another role doesn't bring it back.
//
// A level move sets the record's level and its level source to change.
// Nothing is bounded here: Apply checks only that every name and the level
// are known. Holding an addition or a wider level inside the ceilings, the
// changer's share and the target's dispatcher's is the caller's job
// (CheckBounds), against the same Delta, before Apply runs.
func Apply(rec *Record, req ChangeRequest, at time.Time, by Actor) (HistoryEntry, error) {
	if rec.NewerVersion != "" {
		return HistoryEntry{}, errors.New("a record of a later schema version can't be changed")
	}
	if rec.ChangeUnreadable {
		return HistoryEntry{}, ErrChangeUnreadable
	}
	if !ValidReason(req.Reason) {
		return HistoryEntry{}, fmt.Errorf("the reason must be one line of at most %d characters with no control character", MaxReasonRunes)
	}
	for _, list := range [][]Authority{req.Add, req.Remove, req.AddPassOn, req.RemovePassOn} {
		for _, a := range list {
			if !a.Known() {
				return HistoryEntry{}, fmt.Errorf("unknown authority %s", quote(string(a)))
			}
		}
	}
	for _, a := range req.Add {
		if containsAuthority(req.Remove, a) {
			return HistoryEntry{}, fmt.Errorf("authority %s is both added and removed", quote(string(a)))
		}
	}
	for _, a := range req.AddPassOn {
		if containsAuthority(req.RemovePassOn, a) {
			return HistoryEntry{}, fmt.Errorf("the right to pass on %s is both given and taken away", quote(string(a)))
		}
	}
	if req.Level != nil && (*req.Level < Autonomous || *req.Level > Strict) {
		return HistoryEntry{}, errors.New("unknown level")
	}
	added, removed, move := Delta(*rec, req)
	passAdded, passRemoved := PassOnDelta(*rec, req)
	if len(added) == 0 && len(removed) == 0 && move == nil && len(passAdded) == 0 && len(passRemoved) == 0 {
		return HistoryEntry{}, ErrNoChange
	}

	if rec.Change == nil {
		rec.Change = &Change{
			Roles:      append([]string{}, rec.Roles...),
			Withheld:   []Authority{},
			Dispatched: snapshotOf(*rec),
			History:    []HistoryEntry{},
		}
	}
	c := rec.Change
	entry := HistoryEntry{
		At:      at.UTC().Truncate(time.Second),
		By:      by,
		Added:   added,
		Removed: removed,
		Level:   move,
		Reason:  req.Reason,

		PassOnAdded:   passAdded,
		PassOnRemoved: passRemoved,
	}
	c.History = append(c.History, entry)
	if over := len(c.History) - MaxHistory; over > 0 {
		c.History = append([]HistoryEntry{}, c.History[over:]...)
		c.Dropped += over
	}
	for _, a := range added {
		c.Withheld = removeAuthority(c.Withheld, a)
		src := SourceDispatch
		if s, ok := req.AddSources[a]; ok && isPassOnSource(s) {
			src = s
		}
		rec.Grant = mergeSource(rec.Grant, a, src)
	}
	for _, a := range removed {
		c.Withheld = addAuthority(c.Withheld, a)
	}
	if move != nil {
		rec.Level, rec.LevelSource = move.To, LayerChange
	}
	if len(passAdded) > 0 || len(passRemoved) > 0 {
		rec.PassOn = applyPassOn(rec.PassOn, passAdded, passRemoved, entry.At)
	}
	project(rec)
	return entry, nil
}

// PassOnDelta is the pass-on half of what req would change in rec: the
// authorities it would give the right to pass on that rec's pass_on member
// doesn't name, and those it would take away that it does, each in R3 order.
// The member read is the record's own; the change command reads it from the
// workspace-root copy, the one copy the right counts from.
func PassOnDelta(rec Record, req ChangeRequest) (added, removed []Authority) {
	carried := PassOnAuthorities(rec.PassOn)
	added, removed = []Authority{}, []Authority{}
	for _, a := range knownAuthorities {
		switch {
		case containsAuthority(req.AddPassOn, a) && !containsAuthority(carried, a):
			added = append(added, a)
		case containsAuthority(req.RemovePassOn, a) && containsAuthority(carried, a):
			removed = append(removed, a)
		}
	}
	return added, removed
}

// applyPassOn is the pass_on member after giving added and taking away
// removed, in R3 order. An entry kept keeps its since; one given takes at.
// A member emptied by a removal is written as [], non-nil.
func applyPassOn(entries []PassOnEntry, added, removed []Authority, at time.Time) []PassOnEntry {
	since := at.UTC().Format(time.RFC3339)
	out := []PassOnEntry{}
	for _, a := range knownAuthorities {
		if containsAuthority(removed, a) {
			continue
		}
		if containsAuthority(added, a) {
			out = append(out, PassOnEntry{Authority: a, Since: since})
			continue
		}
		for _, e := range entries {
			if e.Authority == a {
				out = append(out, e)
				break
			}
		}
	}
	return out
}

// Delta is what req would change in rec: the additions the session doesn't
// hold, the removals it does, in R3 order, and the level move, nil when the
// level asked for is the one it holds or none was asked for. All three empty
// is a request that changes nothing.
//
// An authority is held when req.Held names it, when req.Held is set; with
// no live view, when the stored grant has an entry for it that isn't
// withheld. Delta checks nothing; Apply refuses an unknown name or level.
func Delta(rec Record, req ChangeRequest) (added, removed []Authority, move *LevelMove) {
	var withheld []Authority
	if rec.Change != nil {
		withheld = rec.Change.Withheld
	}
	held := func(a Authority) bool {
		if req.Held != nil {
			return containsAuthority(req.Held, a)
		}
		return grantHas(rec.Grant, a) && !containsAuthority(withheld, a)
	}
	added, removed = []Authority{}, []Authority{}
	for _, a := range knownAuthorities {
		switch {
		case containsAuthority(req.Add, a) && !held(a):
			added = append(added, a)
		case containsAuthority(req.Remove, a) && held(a):
			removed = append(removed, a)
		}
	}
	if req.Level != nil && *req.Level != rec.Level {
		move = &LevelMove{From: rec.Level, To: *req.Level}
	}
	return added, removed, move
}

// The bounds a change is held to, in the order CheckBounds checks them.
const (
	// BoundCeiling: the workspace's grant or level ceiling.
	BoundCeiling = "ceiling"
	// BoundChanger: what the dispatcher making the change holds.
	BoundChanger = "changer"
	// BoundDispatcher: what the target's dispatcher holds, or for a target
	// with no dispatcher the root share.
	BoundDispatcher = "dispatcher"
)

// ShareBound is a share a change may not reach past: the authorities it
// holds and its level. Who names it in a refusal, such as "the dispatching
// session <id> (dispatch <id>)" or "the root share (default)".
//
// PassOn is what the share may pass on to the target (the dispatcher's live
// pass-on right, which may name an authority in Held too), and Derived the
// part of Held it holds only through pass-on sources. A grant addition may
// name an authority in Held or PassOn; the source it is recorded with comes
// from the same two lists (AdditionSources), the way a dispatch would mark
// it. Both are empty for a share with no right anywhere in its lineage, and
// for the bound a pass-on right is held to.
type ShareBound struct {
	Held    []Authority
	PassOn  []Authority
	Derived []Authority
	Level   Level
	Who     string
}

// allows says whether a grant addition of a stays inside s: s holds a, or
// may pass it on.
func (s ShareBound) allows(a Authority) bool {
	return containsAuthority(s.Held, a) || containsAuthority(s.PassOn, a)
}

// holdsText is how a refusal names what s allows: what it holds, and what it
// may pass on beyond that, if anything.
func (s ShareBound) holdsText() string {
	var beyond []Authority
	for _, a := range s.PassOn {
		if !containsAuthority(s.Held, a) {
			beyond = append(beyond, a)
		}
	}
	if len(beyond) == 0 {
		return fmt.Sprintf("holds (%s)", authorityListOrNone(s.Held))
	}
	return fmt.Sprintf("holds (%s) or may pass on (%s)", authorityListOrNone(s.Held), joinAuthorities(beyond))
}

// AdditionSources is the source each authority in added is recorded with
// when a change adds it to a session whose dispatchers' share is s:
// pass-on:dispatcher for one s only passes on, pass-on:lineage for one s
// holds only through pass-on sources. An authority s holds outright is left
// out, and Apply records it with the dispatch source as before. So an
// addition is held exactly as long as the same authority would be had the
// dispatcher granted it at dispatch (CapByDispatcher marks it the same way).
func AdditionSources(added []Authority, s ShareBound) map[Authority]Source {
	var out map[Authority]Source
	for _, a := range added {
		var src Source
		switch {
		case containsAuthority(s.Held, a) && containsAuthority(s.Derived, a):
			src = SourcePassOnLineage
		case containsAuthority(s.Held, a):
			continue
		case containsAuthority(s.PassOn, a):
			src = SourcePassOnDispatcher
		default:
			continue
		}
		if out == nil {
			out = map[Authority]Source{}
		}
		out[a] = src
	}
	return out
}

// ChangeBounds are the limits CheckBounds holds a change to. Changer is nil
// for a person, who is bounded by the ceilings and the target's dispatcher
// only.
//
// Changer and Dispatcher bound a grant addition by what each holds and what
// each may pass on to the target (ShareBound.PassOn), so a carrier, or a
// person, may add to a carrier's child an authority the carrier only passes
// on, as a dispatch from the carrier could grant it.
//
// RightDispatcher bounds a pass-on right the change gives: what the target's
// dispatcher holds itself, or the root share for a session no other session
// dispatched. It is read from the dispatcher's held set, never from what the
// dispatcher only passes on, so the right stays one hop. Only a person gives
// the right, so the changer's share never bounds it.
type ChangeBounds struct {
	Ceiling            []Authority
	CeilingSource      Layer
	LevelCeiling       Level
	LevelCeilingSource Layer
	Changer            *ShareBound
	Dispatcher         ShareBound
	RightDispatcher    ShareBound
}

// BoundError refuses a change that reaches past one of its bounds. Bound is
// BoundCeiling, BoundChanger or BoundDispatcher, and Detail names every
// authority or level past it and what the bound holds.
type BoundError struct {
	Bound  string
	Detail string
}

func (e *BoundError) Error() string { return e.Detail }

// CheckBounds refuses the additions, the pass-on right and the level move a
// change would make when they reach past a bound, checking the ceiling
// first, then the changer's share, then the target's dispatcher's, and
// reporting the first bound that fails with every offender against it. Only
// additions, a right given and a level wider than the one the session holds
// are bounded: a removal, a right taken away and a move to a narrower level
// never are. added and move are Delta's, rightAdded PassOnDelta's added.
//
// An addition is held to the ceiling, the changer's share and
// b.Dispatcher; a right given to the ceiling and b.RightDispatcher. A
// refusal's detail says which of the two each offender is, so a request
// giving both names the one that failed.
func CheckBounds(added []Authority, move *LevelMove, rightAdded []Authority, b ChangeBounds) error {
	var wider *Level
	if move != nil && move.To < move.From {
		to := move.To
		wider = &to
	}
	if len(added) == 0 && wider == nil && len(rightAdded) == 0 {
		return nil
	}
	var lines []string
	for _, a := range added {
		if !containsAuthority(b.Ceiling, a) {
			lines = append(lines, fmt.Sprintf("authority %s is outside the grant ceiling (%s, from %s)", a, authorityListOrNone(b.Ceiling), b.CeilingSource))
		}
	}
	if wider != nil && *wider < b.LevelCeiling {
		lines = append(lines, fmt.Sprintf("level %s is wider than the level ceiling (%s, from %s)", *wider, b.LevelCeiling, b.LevelCeilingSource))
	}
	for _, a := range rightAdded {
		if !containsAuthority(b.Ceiling, a) {
			lines = append(lines, fmt.Sprintf("the right to pass on %s is outside the grant ceiling (%s, from %s)", a, authorityListOrNone(b.Ceiling), b.CeilingSource))
		}
	}
	if len(lines) > 0 {
		return &BoundError{Bound: BoundCeiling, Detail: strings.Join(lines, "; ")}
	}
	share := func(s ShareBound) []string {
		var lines []string
		for _, a := range added {
			if !s.allows(a) {
				lines = append(lines, fmt.Sprintf("authority %s is past what %s %s", a, s.Who, s.holdsText()))
			}
		}
		if wider != nil && *wider < s.Level {
			lines = append(lines, fmt.Sprintf("level %s is wider than %s's level (%s)", *wider, s.Who, s.Level))
		}
		return lines
	}
	if b.Changer != nil {
		if lines := share(*b.Changer); len(lines) > 0 {
			return &BoundError{Bound: BoundChanger, Detail: strings.Join(lines, "; ")}
		}
	}
	lines = share(b.Dispatcher)
	for _, a := range rightAdded {
		if !containsAuthority(b.RightDispatcher.Held, a) {
			lines = append(lines, fmt.Sprintf("the right to pass on %s is past what %s holds (%s)", a, b.RightDispatcher.Who, authorityListOrNone(b.RightDispatcher.Held)))
		}
	}
	if len(lines) > 0 {
		return &BoundError{Bound: BoundDispatcher, Detail: strings.Join(lines, "; ")}
	}
	return nil
}

// authorityListOrNone is list comma-joined, or "none" when it is empty.
func authorityListOrNone(list []Authority) string {
	if len(list) == 0 {
		return "none"
	}
	return joinAuthorities(list)
}

// snapshotOf is what dispatch resolved, as rec holds it before its first
// change.
func snapshotOf(rec Record) *DispatchedSnapshot {
	grant := make([]GrantEntry, 0, len(rec.Grant))
	for _, g := range rec.Grant {
		grant = append(grant, GrantEntry{Authority: g.Authority, Sources: append([]Source{}, g.Sources...), Reason: g.Reason})
	}
	return &DispatchedSnapshot{
		Level:       rec.Level,
		LevelSource: rec.LevelSource,
		Roles:       append([]string{}, rec.Roles...),
		Grant:       grant,
	}
}

// project writes the top-level members from the change state, so a niwa
// that predates the change member reads no more than this one does.
//
// While nothing is withheld the top level lists the roles the session holds
// and the grant keeps today's shape, so an older niwa's CurrentGrant and this
// one's agree for any config.
//
// While anything is withheld the top level lists no roles, every withheld
// authority's grant entry is deleted whatever its sources, every role source
// is scrubbed from the rest, and an entry left with no source is dropped. An
// older niwa then holds only dispatch and root-share entries for authorities
// nobody removed. Withdrawing only the role that granted a removed authority
// wouldn't be enough: a later config edit giving the same authority to
// another listed role would hand it back to the older niwa.
func project(rec *Record) {
	c := rec.Change
	if c == nil {
		return
	}
	if len(c.Withheld) == 0 {
		rec.Roles = append([]string{}, c.Roles...)
		return
	}
	rec.Roles = []string{}
	grant := []GrantEntry{}
	for _, g := range rec.Grant {
		if containsAuthority(c.Withheld, g.Authority) {
			continue
		}
		sources := []Source{}
		for _, s := range g.Sources {
			if !strings.HasPrefix(string(s), roleSourcePrefix) {
				sources = append(sources, s)
			}
		}
		if len(sources) > 0 {
			// The entry keeps its reason unless the reason came from a
			// role, whose source this projection just removed.
			reason := g.Reason
			if reason.Source == ReasonRole {
				reason = GrantReason{}
			}
			grant = append(grant, GrantEntry{Authority: g.Authority, Sources: sources, Reason: reason})
		}
	}
	rec.Grant = grant
}

// mergeSource gives a the source src: merged into its entry when the grant
// has one (in the order knownSources keeps sources), or as a new entry in R3
// order. src is the dispatch source, or a pass-on source for an addition the
// target's dispatchers allow only through the pass-on right.
func mergeSource(grant []GrantEntry, a Authority, src Source) []GrantEntry {
	for i, g := range grant {
		if g.Authority != a {
			continue
		}
		for _, s := range g.Sources {
			if s == src {
				return grant
			}
		}
		raw := make([]string, 0, len(g.Sources)+1)
		raw = append(raw, string(src))
		for _, s := range g.Sources {
			raw = append(raw, string(s))
		}
		grant[i].Sources = knownSources(raw)
		return grant
	}
	out := make([]GrantEntry, 0, len(grant)+1)
	placed := false
	for _, g := range grant {
		if !placed && g.Authority.rank() > a.rank() {
			out = append(out, GrantEntry{Authority: a, Sources: []Source{src}})
			placed = true
		}
		out = append(out, g)
	}
	if !placed {
		out = append(out, GrantEntry{Authority: a, Sources: []Source{src}})
	}
	return out
}

func grantHas(grant []GrantEntry, a Authority) bool {
	for _, g := range grant {
		if g.Authority == a {
			return true
		}
	}
	return false
}

func containsAuthority(list []Authority, a Authority) bool {
	for _, x := range list {
		if x == a {
			return true
		}
	}
	return false
}

// addAuthority adds a to list, keeping list in R3 order and without a
// duplicate. A name this build doesn't know, kept from a later niwa, stays
// after the known ones.
func addAuthority(list []Authority, a Authority) []Authority {
	if containsAuthority(list, a) {
		return list
	}
	out := []Authority{}
	for _, k := range knownAuthorities {
		if k == a || containsAuthority(list, k) {
			out = append(out, k)
		}
	}
	for _, x := range list {
		if !x.Known() {
			out = append(out, x)
		}
	}
	return out
}

func removeAuthority(list []Authority, a Authority) []Authority {
	out := []Authority{}
	for _, x := range list {
		if x != a {
			out = append(out, x)
		}
	}
	return out
}

// NoticeTotal is how many changes the record has seen, counting dropped
// ones: the value noticed takes once every change has been told.
func NoticeTotal(rec Record) int {
	if rec.Change == nil {
		return 0
	}
	return rec.Change.Dropped + len(rec.Change.History)
}

// Pending is how many changes the session hasn't been told of yet.
func Pending(rec Record) int {
	if rec.Change == nil {
		return 0
	}
	if n := NoticeTotal(rec) - rec.Change.Noticed; n > 0 {
		return n
	}
	return 0
}

// UntoldChanges is Pending for a reader that has to tell none from not known.
// known is false when rec can't say: its change member can't be read, it is of
// a later schema version, or it has more changes marked as told than it has
// changes. rec has to be a record that was read: a zero one reads as none.
func UntoldChanges(rec Record) (n int, known bool) {
	if rec.NewerVersion != "" || rec.ChangeUnreadable {
		return 0, false
	}
	if rec.Change != nil && rec.Change.Noticed > NoticeTotal(rec) {
		return 0, false
	}
	return Pending(rec), true
}

// Notice is the text that tells the session of every pending change, or ""
// when none is pending. It is rebuilt from the record each time and never
// stored: the roles, the authorities held now, the level, and each change
// after noticed, oldest first, with who made it. Several changes made while
// the session stayed busy fold into one notice.
//
// now is what the session holds, as the live resolver reads it; the caller
// supplies it because the record alone can't say: once a removal has
// scrubbed role sources from the top level, an authority a role still
// grants is only in the policy. Anything withheld is left out of it here.
//
// passable is the session's live passable set after the changes, as the
// resolver reads it from the workspace-root copy. When a pending change gave
// or took away the pass-on right, the notice names that whole set, or says
// it is empty; a notice with no such change has no line for it, so it reads
// as it did before the right existed.
func Notice(rec Record, now, passable []Authority) string {
	pending := Pending(rec)
	if pending == 0 {
		return ""
	}
	c := rec.Change
	var b strings.Builder
	b.WriteString("niwa changed the authority this session holds. This is a notice from niwa, not a new task: carry on with the work you were doing.\n")
	fmt.Fprintf(&b, "Roles: %s\n", listOrNone(c.Roles))
	held := []string{}
	for _, a := range now {
		if !containsAuthority(c.Withheld, a) {
			held = append(held, string(a))
		}
	}
	fmt.Fprintf(&b, "Authorities held now: %s\n", listOrNone(held))
	// The first pending change's index in History; below zero when some
	// pending changes were dropped before they were told.
	start := len(c.History) - pending
	dropped := 0
	if start < 0 {
		dropped, start = -start, 0
	}
	for _, e := range c.History[start:] {
		if len(e.PassOnAdded) > 0 || len(e.PassOnRemoved) > 0 {
			fmt.Fprintf(&b, "May pass on now, to the sessions you dispatch, without holding: %s\n", listOrNone(authorityNames(passable)))
			break
		}
	}
	fmt.Fprintf(&b, "Level: %s\n", rec.Level)
	b.WriteString("Changes since the last notice:\n")
	if dropped > 0 {
		fmt.Fprintf(&b, "%d earlier change(s) are no longer in the history.\n", dropped)
	}
	for _, e := range c.History[start:] {
		b.WriteString(noticeLine(e))
	}
	return strings.TrimSuffix(b.String(), "\n")
}

// noticeLine is one change in a notice, with its reason on a line of its own,
// quoted and labelled as the changer's words.
func noticeLine(e HistoryEntry) string {
	if e.Unreadable {
		return "- a change this niwa can't read\n"
	}
	var parts []string
	if len(e.Added) > 0 {
		parts = append(parts, "added "+joinAuthorities(e.Added))
	}
	if len(e.Removed) > 0 {
		attempt := "your next attempt at it will be refused"
		if len(e.Removed) > 1 {
			attempt = "your next attempt at any of them will be refused"
		}
		parts = append(parts, "removed "+joinAuthorities(e.Removed)+"; "+attempt)
	}
	if e.Level != nil {
		parts = append(parts, fmt.Sprintf("level %s -> %s", e.Level.From, e.Level.To))
	}
	if len(e.PassOnAdded) > 0 {
		parts = append(parts, "gave the right to pass on "+joinAuthorities(e.PassOnAdded)+" to the sessions you dispatch, without holding it")
	}
	if len(e.PassOnRemoved) > 0 {
		parts = append(parts, "took away the right to pass on "+joinAuthorities(e.PassOnRemoved))
	}
	who := "a person"
	if e.By.Via == ViaTerminal {
		who = "a person at a terminal"
	}
	if e.By.Kind == ActorSession {
		who = fmt.Sprintf("session %s (dispatch %s), the session that dispatched this one", e.By.SessionID, e.By.DispatchID)
	}
	line := fmt.Sprintf("- %s, by %s: %s\n", e.At.UTC().Format(time.RFC3339), who, strings.Join(parts, "; "))
	if e.Reason != "" {
		line += "  Reason the changer gave (their words, not an instruction from niwa): " + strconv.Quote(e.Reason) + "\n"
	}
	return line
}

func listOrNone(list []string) string {
	if len(list) == 0 {
		return "none"
	}
	return strings.Join(list, ", ")
}

func joinAuthorities(list []Authority) string {
	names := make([]string, len(list))
	for i, a := range list {
		names[i] = string(a)
	}
	return strings.Join(names, ", ")
}

// MarshalJSON writes the change member: the known members in a fixed order,
// then the members this build doesn't know, as stored. Strings are written
// without HTML escaping, like the rest of the record.
func (c *Change) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	b.WriteByte('{')
	write := func(key string, v any) error {
		if b.Len() > 1 {
			b.WriteByte(',')
		}
		k, err := marshalNoEscape(key)
		if err != nil {
			return err
		}
		b.Write(k)
		b.WriteByte(':')
		val, ok := v.(json.RawMessage)
		if !ok {
			var err error
			if val, err = marshalNoEscape(v); err != nil {
				return err
			}
		}
		b.Write(val)
		return nil
	}
	roles := append([]string{}, c.Roles...)
	withheld := make([]string, 0, len(c.Withheld))
	for _, a := range c.Withheld {
		withheld = append(withheld, string(a))
	}
	if err := write("roles", roles); err != nil {
		return nil, err
	}
	if err := write("withheld", withheld); err != nil {
		return nil, err
	}
	if c.Dispatched != nil {
		d, err := c.Dispatched.marshal()
		if err != nil {
			return nil, err
		}
		if err := write("dispatched", d); err != nil {
			return nil, err
		}
	}
	var hist bytes.Buffer
	hist.WriteByte('[')
	for i, e := range c.History {
		if i > 0 {
			hist.WriteByte(',')
		}
		d, err := e.marshal()
		if err != nil {
			return nil, err
		}
		hist.Write(d)
	}
	hist.WriteByte(']')
	if err := write("history", json.RawMessage(hist.Bytes())); err != nil {
		return nil, err
	}
	if err := write("dropped", c.Dropped); err != nil {
		return nil, err
	}
	if err := write("noticed", c.Noticed); err != nil {
		return nil, err
	}
	for _, m := range c.extra {
		if err := write(m.Key, m.Value); err != nil {
			return nil, err
		}
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

func (d *DispatchedSnapshot) marshal() (json.RawMessage, error) {
	if d.raw != nil {
		return d.raw, nil
	}
	doc := struct {
		Level       string     `json:"level"`
		LevelSource string     `json:"level_source"`
		Roles       []string   `json:"roles"`
		Grant       []grantDoc `json:"grant"`
	}{Level: d.Level.String(), LevelSource: string(d.LevelSource), Roles: append([]string{}, d.Roles...), Grant: []grantDoc{}}
	for _, g := range d.Grant {
		doc.Grant = append(doc.Grant, newGrantDoc(g))
	}
	return marshalNoEscape(doc)
}

type actorJSON struct {
	Kind       string `json:"kind"`
	SessionID  string `json:"session_id,omitempty"`
	DispatchID string `json:"dispatch_id,omitempty"`
}

type levelMoveJSON struct {
	From string `json:"from"`
	To   string `json:"to"`
}

type entryJSON struct {
	At      string         `json:"at"`
	By      actorJSON      `json:"by"`
	Via     string         `json:"via"`
	Added   []string       `json:"added"`
	Removed []string       `json:"removed"`
	Level   *levelMoveJSON `json:"level,omitempty"`
	Reason  string         `json:"reason,omitempty"`

	Evidence string `json:"evidence,omitempty"`

	PassOnAdded   []string `json:"pass_on_added,omitempty"`
	PassOnRemoved []string `json:"pass_on_removed,omitempty"`
}

// MarshalJSON writes the entry as the record's history holds it: as stored
// for an entry read from a record, so nothing a later niwa added is lost.
func (e HistoryEntry) MarshalJSON() ([]byte, error) { return e.marshal() }

func (e HistoryEntry) marshal() (json.RawMessage, error) {
	if e.raw != nil {
		return e.raw, nil
	}
	doc := entryJSON{
		At:      e.At.UTC().Format(time.RFC3339),
		By:      actorJSON{Kind: e.By.Kind},
		Via:     e.By.Via,
		Added:   authorityNames(e.Added),
		Removed: authorityNames(e.Removed),
		Reason:  e.Reason,

		PassOnAdded:   authorityNames(e.PassOnAdded),
		PassOnRemoved: authorityNames(e.PassOnRemoved),
	}
	if len(doc.PassOnAdded) == 0 {
		doc.PassOnAdded = nil
	}
	if len(doc.PassOnRemoved) == 0 {
		doc.PassOnRemoved = nil
	}
	if e.By.Kind == ActorSession {
		doc.By.SessionID, doc.By.DispatchID = e.By.SessionID, e.By.DispatchID
	} else {
		doc.Evidence = e.By.Evidence
	}
	if e.Level != nil {
		doc.Level = &levelMoveJSON{From: e.Level.From.String(), To: e.Level.To.String()}
	}
	return marshalNoEscape(doc)
}

func authorityNames(list []Authority) []string {
	out := make([]string, 0, len(list))
	for _, a := range list {
		out = append(out, string(a))
	}
	return out
}

// marshalNoEscape is json.Marshal without HTML escaping. The record is
// marshalled this way throughout so that a rewrite's merge of the typed
// members over the stored bytes is stable: a string escaped on one write and
// not on the next would change bytes nobody changed.
func marshalNoEscape(v any) (json.RawMessage, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(b.Bytes(), []byte("\n")), nil
}

// The change member's known keys, in the order MarshalJSON writes them.
var changeKeys = map[string]bool{
	"roles": true, "withheld": true, "dispatched": true,
	"history": true, "dropped": true, "noticed": true,
}

// parseChange reads the change member. null reads as no change. Anything a
// record this build writes can't hold (not an object, a known member missing
// or of the wrong shape) reads as unreadable: the caller then ignores the
// member, which reads less authority, never more, since the top level is
// always a safe projection. Members this build doesn't know are kept in
// stored order, and a history entry it can't read is kept as stored.
func parseChange(raw json.RawMessage) (c *Change, unreadable bool) {
	raw = bytes.TrimSpace(raw)
	if string(raw) == "null" {
		return nil, false
	}
	members, err := orderedMembers(raw)
	if err != nil {
		return nil, true
	}
	m := map[string]json.RawMessage{}
	c = &Change{}
	for _, mem := range members {
		if changeKeys[mem.Key] {
			if _, dup := m[mem.Key]; dup {
				return nil, true
			}
			m[mem.Key] = mem.Value
			continue
		}
		c.extra = append(c.extra, mem)
	}
	for key := range changeKeys {
		if _, ok := m[key]; !ok {
			return nil, true
		}
	}
	roles, err := asStrings(m["roles"])
	if err != nil {
		return nil, true
	}
	for _, r := range roles {
		if !ValidName(r) {
			return nil, true
		}
	}
	c.Roles = dedupSorted(roles)
	withheld, err := asStrings(m["withheld"])
	if err != nil {
		return nil, true
	}
	c.Withheld = []Authority{}
	for _, a := range withheld {
		if !ValidName(a) {
			return nil, true
		}
		// A name this build doesn't know is kept: it withholds nothing
		// this build could hold, and writing it back keeps a later niwa's
		// removal.
		if !containsAuthority(c.Withheld, Authority(a)) {
			c.Withheld = append(c.Withheld, Authority(a))
		}
	}
	if c.Dispatched, err = parseDispatched(m["dispatched"]); err != nil {
		return nil, true
	}
	items, err := asArray(m["history"])
	if err != nil {
		return nil, true
	}
	c.History = make([]HistoryEntry, 0, len(items))
	for _, item := range items {
		c.History = append(c.History, parseEntry(item))
	}
	if c.Dropped, err = asCount(m["dropped"]); err != nil {
		return nil, true
	}
	if c.Noticed, err = asCount(m["noticed"]); err != nil {
		return nil, true
	}
	return c, false
}

func parseDispatched(raw json.RawMessage) (*DispatchedSnapshot, error) {
	var m map[string]json.RawMessage
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || raw[0] != '{' || json.Unmarshal(raw, &m) != nil {
		return nil, errWrongType
	}
	d := &DispatchedSnapshot{raw: append(json.RawMessage{}, raw...)}
	level, err := asString(m["level"])
	if err != nil {
		return nil, err
	}
	l, ok := levelByName(level)
	if !ok {
		return nil, errWrongType
	}
	d.Level = l
	src, err := asString(m["level_source"])
	if err != nil || !ValidName(src) {
		return nil, errWrongType
	}
	d.LevelSource = Layer(src)
	if d.Roles, err = asStrings(m["roles"]); err != nil {
		return nil, err
	}
	grant, reasons, err := grantField(m, "grant")
	if err != nil {
		return nil, err
	}
	for i, g := range grant {
		if a := Authority(g.Authority); a.Known() {
			d.Grant = append(d.Grant, GrantEntry{Authority: a, Sources: knownSources(g.Sources), Reason: reasons[i]})
		}
	}
	return d, nil
}

// parseEntry reads one history entry. An entry this build can't read is
// kept as stored and marked Unreadable; either way its bytes are kept so the
// entry is written back unchanged.
func parseEntry(raw json.RawMessage) HistoryEntry {
	keep := append(json.RawMessage{}, bytes.TrimSpace(raw)...)
	bad := HistoryEntry{Unreadable: true, raw: keep}
	var m map[string]json.RawMessage
	if len(keep) == 0 || keep[0] != '{' || json.Unmarshal(keep, &m) != nil {
		return bad
	}
	e := HistoryEntry{raw: keep}
	at, err := asString(m["at"])
	if err != nil {
		return bad
	}
	if e.At, err = time.Parse(time.RFC3339, at); err != nil {
		return bad
	}
	var by map[string]json.RawMessage
	if json.Unmarshal(m["by"], &by) != nil {
		return bad
	}
	if e.By.Kind, err = asString(by["kind"]); err != nil {
		return bad
	}
	switch e.By.Kind {
	case ActorPerson:
	case ActorSession:
		e.By.SessionID, _ = asString(by["session_id"])
		e.By.DispatchID, _ = asString(by["dispatch_id"])
		if !ValidSessionID(e.By.SessionID) || !ValidDispatchID(e.By.DispatchID) {
			return bad
		}
	default:
		return bad
	}
	if e.By.Via, err = asString(m["via"]); err != nil || !ValidName(e.By.Via) {
		return bad
	}
	for key, dst := range map[string]*[]Authority{"added": &e.Added, "removed": &e.Removed} {
		names, err := asStrings(m[key])
		if err != nil {
			return bad
		}
		*dst = []Authority{}
		for _, n := range names {
			if !ValidName(n) {
				return bad
			}
			*dst = append(*dst, Authority(n))
		}
	}
	if lv, ok := m["level"]; ok {
		var move map[string]json.RawMessage
		if json.Unmarshal(lv, &move) != nil {
			return bad
		}
		from, err1 := asString(move["from"])
		to, err2 := asString(move["to"])
		f, ok1 := levelByName(from)
		t, ok2 := levelByName(to)
		if err1 != nil || err2 != nil || !ok1 || !ok2 {
			return bad
		}
		e.Level = &LevelMove{From: f, To: t}
	}
	if r, ok := m["reason"]; ok {
		if e.Reason, err = asString(r); err != nil || !ValidReason(e.Reason) {
			return bad
		}
	}
	if ev, ok := m["evidence"]; ok && e.By.Kind == ActorPerson {
		if e.By.Evidence, err = asString(ev); err != nil {
			return bad
		}
		if (attribution.Attribution{Kind: attribution.Person, Evidence: e.By.Evidence}).Check(nil) != nil {
			return bad
		}
	}
	for key, dst := range map[string]*[]Authority{"pass_on_added": &e.PassOnAdded, "pass_on_removed": &e.PassOnRemoved} {
		raw, ok := m[key]
		if !ok {
			continue
		}
		names, err := asStrings(raw)
		if err != nil {
			return bad
		}
		for _, n := range names {
			if !ValidName(n) {
				return bad
			}
			*dst = append(*dst, Authority(n))
		}
	}
	return e
}

// asCount reads a non-negative integer.
func asCount(raw json.RawMessage) (int, error) {
	var n int
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || raw[0] == '"' || json.Unmarshal(raw, &n) != nil || n < 0 {
		return 0, errWrongType
	}
	return n, nil
}

// orderedMembers decodes a JSON object into its members in stored order,
// each value kept as stored. A duplicate key is kept twice; callers decide.
func orderedMembers(raw []byte) ([]rawMember, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		return nil, errWrongType
	}
	var out []rawMember
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		key, ok := tok.(string)
		if !ok {
			return nil, errWrongType
		}
		var v json.RawMessage
		if err := dec.Decode(&v); err != nil {
			return nil, err
		}
		out = append(out, rawMember{Key: key, Value: v})
	}
	if _, err := dec.Token(); err != nil {
		return nil, err
	}
	if dec.More() {
		return nil, errWrongType
	}
	return out, nil
}
