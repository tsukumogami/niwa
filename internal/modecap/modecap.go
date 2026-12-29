// Package modecap holds the rule that a dispatched worker's permission mode
// is always within its dispatcher's.
//
// The caller finds the dispatchers and says what mode each one runs in. A
// dispatcher whose mode isn't known counts as Default, and the caller of this
// package decides which those are, by setting Dispatcher.Unknown: nothing here
// can tell. A dispatcher left out of the list limits nothing, so a session
// that might be one has to be passed as unknown rather than dropped.
//
// Two more things are the caller's to do, or a worker can still end up wider
// than its dispatcher:
//   - A worker launched with no mode takes whatever its own settings name. When
//     Permits accepts "", launch it in Default explicitly unless Bypass is
//     permitted.
//   - An agent whose sandbox isn't one of these modes can't be compared. Start
//     it only when Bypass is permitted.
//
// The package only compares. It reads no environment, file or terminal, and it
// prints nothing: what to refuse, what to narrow and what to say about it are
// the caller's.
package modecap

import "slices"

// The modes callers name. Default is also what a launch with no mode counts
// as, and Bypass is the one every other mode is within.
const (
	Default = "default"
	Bypass  = "bypassPermissions"

	plan        = "plan"
	acceptEdits = "acceptEdits"
)

// ordered are the modes that compare with each other, the strictest first.
// auto and dontAsk aren't here: each allows and refuses things the others
// don't, so neither is wider or narrower than acceptEdits or default.
var ordered = []string{plan, Default, acceptEdits, Bypass}

// Ordered reports whether mode has a place in the order the modes compare in.
func Ordered(mode string) bool {
	return slices.Contains(ordered, mode)
}

// within reports whether a worker in child may be started by a session in
// dispatcher. Every mode is within itself and within bypassPermissions, plan
// is within every mode, and the ordered modes keep their order. Anything
// else, including a mode niwa doesn't know, is within bypassPermissions only.
// "" is the agent's own default, for either.
func within(child, dispatcher string) bool {
	if child == "" {
		child = Default
	}
	if dispatcher == "" {
		dispatcher = Default
	}
	if dispatcher == Bypass || child == dispatcher || child == plan {
		return true
	}
	c, d := slices.Index(ordered, child), slices.Index(ordered, dispatcher)
	return c >= 0 && d >= 0 && c <= d
}

// Dispatcher is one permission mode of a dispatcher a worker is held to. A
// dispatcher with more than one, such as the mode it was launched with and the
// one it was last seen in, is passed once for each.
type Dispatcher struct {
	// Mode is the mode, "" for a launch that passed none.
	Mode string
	// Unknown says the caller has no mode for it. It then counts as Default,
	// whatever Mode holds.
	Unknown bool
}

// held is the mode a worker is compared with.
func (d Dispatcher) held() string {
	if d.Unknown || d.Mode == "" {
		return Default
	}
	return d.Mode
}

// Permits reports whether every dispatcher's mode has mode within it. The order
// is plan, default, acceptEdits, bypassPermissions, the strictest first. Any
// other mode, auto and dontAsk included, has only itself and plan within it, and
// is within itself and bypassPermissions. "" counts as default. With no
// dispatcher, every mode is permitted.
func Permits(dispatchers []Dispatcher, mode string) bool {
	for _, d := range dispatchers {
		if !within(mode, d.held()) {
			return false
		}
	}
	return true
}

// Widest is the mode a worker gets when what it would have had isn't
// permitted: the dispatcher's own, or, with two dispatchers, the one of
// theirs that is within the other. Two that don't compare, such as auto and
// acceptEdits, leave plan, the only mode within both. It is for a mode Permits
// refused, so there is a dispatcher; with none it gives plan too.
func Widest(dispatchers []Dispatcher) string {
	for _, d := range dispatchers {
		if Permits(dispatchers, d.held()) {
			return d.held()
		}
	}
	return plan
}
