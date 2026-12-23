package authority

// CurrentGrant is what rec's dispatch holds under the policy as it stands
// now, rather than the list dispatch froze into the record:
//
//   - every role the record names grants what the role declares now, so a
//     widened role adds to it and a narrowed or removed one takes away;
//   - every authority granted with --grant (source dispatch) stays;
//   - every authority the root share gave (source root-share:<origin>)
//     stays while the watch root share (WatchRootShare) still grants it, so
//     a narrowed root share reaches a session niwa watch started but a
//     widened one adds nothing, and a review recorded under the old ceilings
//     default holds nothing from it once no [authority.root] is declared;
//   - each of them is kept only inside the current grant ceiling and, when
//     cap is not nil, inside what the dispatcher holds now;
//   - an authority given through a dispatcher's pass-on right (source
//     pass-on:dispatcher) is kept only while cap passes it on (cap.PassOn),
//     whether or not the dispatcher also holds it,
//     and one given onward from such an authority (source pass-on:lineage)
//     only while cap holds it. With a nil cap neither is ever held.
//
// Each entry carries one reason by ReasonInputs.For: a reason the record
// stores as given on the dispatch itself, else the reason the first of the
// entry's roles gives now (Policy.RoleReasons), else none. A role's reason
// resolves live, so a successor dispatched under the same role reads the
// role's current reason with nothing carried; a reason never changes which
// entries are held.
//
// A nil cap is a dispatch with no dispatcher, which only the ceiling limits.
// Entries are in R3 order with dispatch first and then roles by name, as
// Resolve writes them. A record in a later schema version holds nothing, and
// stored entries this build can't hold grant nothing.
//
// A record niwa authority change changed (rec.Change set) reads its roles
// from the change member, which lists every role the session holds even
// while the top level lists none, and holds nothing it withholds, whatever
// the source. Without the member the function reads the top level exactly
// as it always has.
func CurrentGrant(p Policy, rec Record, cap *DispatcherCap) []GrantEntry {
	out := []GrantEntry{}
	if rec.NewerVersion != "" {
		return out
	}
	ceiling := map[Authority]bool{}
	for _, a := range EffectivePolicy(p).GrantCeiling {
		ceiling[a] = true
	}
	capHeld, capPassOn := map[Authority]bool{}, map[Authority]bool{}
	if cap != nil {
		for _, a := range cap.Held {
			capHeld[a] = true
		}
		for _, a := range cap.PassOn {
			capPassOn[a] = true
		}
	}
	// keeps says whether a source of a is held now: every source only inside
	// the ceiling; a pass-on source only with a dispatcher to confirm it,
	// pass-on:dispatcher while the dispatcher passes a on and
	// pass-on:lineage while it holds a; every other source inside what the
	// dispatcher holds, or anywhere with no dispatcher.
	keeps := func(a Authority, s Source) bool {
		if !ceiling[a] {
			return false
		}
		switch s {
		case SourcePassOnDispatcher:
			return cap != nil && capPassOn[a]
		case SourcePassOnLineage:
			return cap != nil && capHeld[a]
		}
		return cap == nil || capHeld[a]
	}

	sources := map[Authority][]Source{}
	add := func(a Authority, s Source) {
		if !keeps(a, s) {
			return
		}
		for _, have := range sources[a] {
			if have == s {
				return
			}
		}
		sources[a] = append(sources[a], s)
	}
	rootGrant := map[Authority]bool{}
	for _, a := range WatchRootShare(p).Grant {
		rootGrant[a] = true
	}
	for _, g := range rec.Grant {
		for _, s := range g.Sources {
			if s == SourceDispatch || isPassOnSource(s) || (isRootShareSource(string(s)) && rootGrant[g.Authority]) {
				add(g.Authority, s)
			}
		}
	}
	roles := rec.Roles
	withheld := map[Authority]bool{}
	if rec.Change != nil {
		roles = rec.Change.Roles
		for _, a := range rec.Change.Withheld {
			withheld[a] = true
		}
	}
	for _, role := range dedupSorted(roles) {
		for _, a := range p.Roles[role] {
			add(a, RoleSource(role))
		}
	}

	reasons := ReasonInputs{Dispatch: dispatchReasons(rec.Grant), Roles: p.RoleReasons}
	for _, a := range knownAuthorities {
		if len(sources[a]) > 0 && !withheld[a] {
			g := GrantEntry{Authority: a, Sources: sources[a]}
			g.Reason = reasons.For(g)
			out = append(out, g)
		}
	}
	return out
}

// dispatchReasons are the reasons rec stores as given on the dispatch
// itself. A stored role reason is left out: CurrentGrant reads the role's
// reason as the policy gives it now, as it reads the role's grant.
func dispatchReasons(grant []GrantEntry) map[Authority]string {
	out := map[Authority]string{}
	for _, g := range grant {
		if g.Reason.Given() && g.Reason.Source == ReasonDispatch {
			out[g.Authority] = g.Reason.Text
		}
	}
	return out
}

// RecordedHeld is what rec's dispatch holds by its record alone, with no cap
// from its dispatchers: the stored grant's authorities, plus every authority
// p gives the roles the change member lists, minus what is withheld, in R3
// order. An entry whose only sources are pass-on sources is never held by
// the record alone: only a live dispatcher can confirm it. The never-wider
// check falls back to it when it can't establish a dispatch's dispatchers. A changed record's top level stops listing role
// sources once anything is withheld, so the stored grant alone would drop
// what the session holds through its roles; without the change member this is
// the stored grant's authorities, as it always was.
func RecordedHeld(p Policy, rec Record) []Authority {
	held := map[Authority]bool{}
	for _, g := range rec.Grant {
		for _, s := range g.Sources {
			if !isPassOnSource(s) {
				held[g.Authority] = true
			}
		}
	}
	if rec.Change != nil {
		for _, role := range rec.Change.Roles {
			for _, a := range p.Roles[role] {
				held[a] = true
			}
		}
		for _, a := range rec.Change.Withheld {
			delete(held, a)
		}
	}
	out := []Authority{}
	for _, a := range knownAuthorities {
		if held[a] {
			out = append(out, a)
		}
	}
	return out
}

// DerivedAuthorities names the authorities a resolved grant holds only
// through pass-on sources, in grant order: what a child given them onward
// records as pass-on:lineage.
func DerivedAuthorities(grant []GrantEntry) []Authority {
	var out []Authority
	for _, g := range grant {
		derived := len(g.Sources) > 0
		for _, s := range g.Sources {
			if !isPassOnSource(s) {
				derived = false
			}
		}
		if derived {
			out = append(out, g.Authority)
		}
	}
	return out
}
