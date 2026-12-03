package observe

// Class is what the watcher calls a session at one pass, under the name the
// record carries.
type Class string

// State is the koto-derived state a class lines up with. The breadcrumbs work
// derives four of them from koto; the watcher never reads koto, and the
// breadcrumbs side never reads the watcher's record, so this table is the
// only place the two meet.
type State string

// Would is a would-have action: what acting work would do about a session in
// a class, recorded as a value. There is no code behind any of them. The
// watcher acts on nothing, and these exist so the record can be judged
// against what acting on it would have done.
type Would string

// The classes, by the names the design's class list gives them. The two
// turn-ended splits carry the split's name after the class's.
const (
	ClassWorking          Class = "working"
	ClassPermissionPrompt Class = "waiting on a permission prompt"
	ClassQuestionDialog   Class = "waiting on a question dialog"
	ClassTurnEndedAsked   Class = "turn ended waiting on someone, asked"
	ClassTurnEndedIdle    Class = "turn ended waiting on someone, idle"
	ClassFinished         Class = "finished"
	ClassUsageLimit       Class = "stopped by a usage limit"
	ClassFailedRequest    Class = "stopped by a failed request"
	ClassStoppedOnPurpose Class = "stopped on purpose"
	ClassRetired          Class = "retired by the runner"
	ClassProcessDied      Class = "process died"
	ClassGone             Class = "gone"
	ClassCantTell         Class = "can't tell"

	// The two classes a session niwa didn't dispatch can get (the design's
	// Decision 5). Such a session is asked only whether it waits on a
	// person, and classed no further.
	ClassWaitingOnPerson    Class = "waiting on a person"
	ClassNotWaitingOnPerson Class = "not waiting on a person"
)

// The koto-derived states. A can't tell reading lines up with none of them,
// and the record says unknown.
const (
	StateWorking State = "working"
	StatePrompt  State = "stopped at a prompt for a person"
	StateIdle    State = "idle"
	StateStopped State = "stopped"
	StateNone    State = ""
)

// The would-have actions, a closed list.
const (
	WouldLeaveAlone    Would = "leave-alone"
	WouldUnstickDialog Would = "unstick-dialog"
	WouldBringBack     Would = "bring-back"
	WouldForget        Would = "forget"
)

// classRow is one line of the class table.
type classRow struct {
	class Class
	state State
	would Would
}

// classTable is the one table of classes, each with its koto-derived state
// and its would-have action, in the order the design lists them. The record,
// the help and the docs cite it; the design test holds it to the design's
// two tables and to Decision 5 for the last two rows.
var classTable = []classRow{
	{ClassWorking, StateWorking, WouldLeaveAlone},
	{ClassPermissionPrompt, StatePrompt, WouldUnstickDialog},
	{ClassQuestionDialog, StatePrompt, WouldUnstickDialog},
	{ClassTurnEndedAsked, StateIdle, WouldLeaveAlone},
	{ClassTurnEndedIdle, StateIdle, WouldLeaveAlone},
	{ClassFinished, StateStopped, WouldForget},
	{ClassUsageLimit, StateStopped, WouldBringBack},
	{ClassFailedRequest, StateStopped, WouldBringBack},
	{ClassStoppedOnPurpose, StateStopped, WouldLeaveAlone},
	{ClassRetired, StateStopped, WouldLeaveAlone},
	{ClassProcessDied, StateStopped, WouldBringBack},
	{ClassGone, StateStopped, WouldForget},
	{ClassCantTell, StateNone, WouldLeaveAlone},
	{ClassWaitingOnPerson, StatePrompt, WouldLeaveAlone},
	{ClassNotWaitingOnPerson, StateNone, WouldLeaveAlone},
}

// unwatchedClasses are the classes only a session niwa didn't dispatch gets.
// Every other class is a dispatched session's, from the design's Decision 2.
var unwatchedClasses = map[Class]bool{
	ClassWaitingOnPerson:    true,
	ClassNotWaitingOnPerson: true,
}

// DispatchedClasses lists the classes a dispatched session can get, in table
// order: every class but the two of a session niwa didn't dispatch.
func DispatchedClasses() []Class {
	var out []Class
	for _, r := range classTable {
		if !unwatchedClasses[r.class] {
			out = append(out, r.class)
		}
	}
	return out
}

// woulds is the closed list of would-have actions, in the design's order.
var woulds = []Would{WouldLeaveAlone, WouldUnstickDialog, WouldBringBack, WouldForget}

// Classes lists every class in table order.
func Classes() []Class {
	out := make([]Class, len(classTable))
	for i, r := range classTable {
		out[i] = r.class
	}
	return out
}

// Woulds lists the closed set of would-have actions.
func Woulds() []Would { return append([]Would(nil), woulds...) }

func (c Class) row() (classRow, bool) {
	for _, r := range classTable {
		if r.class == c {
			return r, true
		}
	}
	return classRow{}, false
}

// Known reports whether c is in the class table.
func (c Class) Known() bool {
	_, ok := c.row()
	return ok
}

// State is the koto-derived state c lines up with; StateNone for can't tell
// and for anything outside the table.
func (c Class) State() State {
	r, _ := c.row()
	return r.state
}

// Would is c's would-have action. Anything outside the table would be left
// alone, the action that does nothing.
func (c Class) Would() Would {
	r, ok := c.row()
	if !ok {
		return WouldLeaveAlone
	}
	return r.would
}

// String is the state's name for a person: StateNone reads as unknown.
func (s State) String() string {
	if s == StateNone {
		return "unknown"
	}
	return string(s)
}
