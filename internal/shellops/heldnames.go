package shellops

import "sort"

// heldLog notes when a scope of the line took a name into held, so that
// dropHeld can leave out scopes that can't hold the name. A pipeline nests a
// scope for each of its stages, and a climb through all of them at every
// assignment would cost the square of its length. The log changes no result.
type heldLog struct {
	seq  int
	last map[string][]heldAt // by name; under "" for any name
}

// maxHeldFree is how many names a scope keeps a mark for (scope.heldFree). A
// line may use a name of its own in every stage, and a mark for each of them
// in each scope would grow with the square of the line. Without a mark
// dropHeld only climbs further.
const maxHeldFree = 8

// onDropHeld, when a test sets it, is called for each scope dropHeld goes
// through and, with stop, for the one it stops at.
var onDropHeld func(p *scope, name string, stop bool)

// heldAt is one time a scope depth scopes down took the name.
type heldAt struct{ seq, depth int }

// note records that a scope at depth took name. An earlier entry as deep or
// deeper is dropped: the new one answers every later question about it. So
// depths grow with seq, and the first entry is the least deep there ever was.
func (l *heldLog) note(name string, depth int) {
	l.seq++
	if l.last == nil {
		l.last = map[string][]heldAt{}
	}
	for _, n := range []string{name, ""} {
		at := l.last[n]
		for len(at) > 0 && at[len(at)-1].depth >= depth {
			at = at[:len(at)-1]
		}
		l.last[n] = append(at, heldAt{l.seq, depth})
	}
}

// since reports whether a scope at depth or above it may have taken name
// after seq.
func (l *heldLog) since(name string, seq, depth int) bool {
	at := l.last[name]
	i := sort.Search(len(at), func(i int) bool { return at[i].seq > seq })
	return i < len(at) && at[i].depth <= depth
}

// keepUnknown makes name, just forgotten, one of s.held.
func (s *scope) keepUnknown(name string) {
	if s.held == nil {
		s.held = map[string]bool{}
	}
	s.held[name] = true
	s.heldLog.note(name, s.depth)
}

// dropHeld takes name, or with "" every name, out of held, here and in the
// scopes around s: it may have been written anew, so its value is no longer
// one judged elsewhere. It goes no further out than the outermost scope that
// ever took the name, and stops earlier at a scope with a mark for the name
// (heldFree) where neither that scope nor one around it took it since. A
// scope takes a name in keepUnknown alone, or starts with it as a copy of the
// scope around it; a copy starts without marks, so it is always gone through.
func (s *scope) dropHeld(name string) {
	if s == nil || len(s.heldLog.last[name]) == 0 {
		if s != nil && onDropHeld != nil {
			onDropHeld(s, name, true)
		}
		return // no scope of the line ever took it
	}
	least := s.heldLog.last[name][0].depth
	for p := s; p != nil; p = p.up {
		if p.depth < least {
			if onDropHeld != nil {
				onDropHeld(p, name, true)
			}
			return
		}
		if seq, ok := p.heldFree[name]; ok && !p.heldLog.since(name, seq, p.depth) {
			if onDropHeld != nil {
				onDropHeld(p, name, true)
			}
			return
		}
		if onDropHeld != nil {
			onDropHeld(p, name, false)
		}
		if name == "" {
			p.held = nil
		}
		delete(p.held, name)
		if p.heldFree == nil {
			p.heldFree = map[string]int{}
		}
		if _, ok := p.heldFree[name]; ok || len(p.heldFree) < maxHeldFree {
			p.heldFree[name] = p.heldLog.seq
		}
	}
}
