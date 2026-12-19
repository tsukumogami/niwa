package gate

import "strings"

// CommandWords is niwa's command tree as the parsed bind-root check reads
// it: the words cobra resolves to a subcommand, each a name or an alias.
type CommandWords struct {
	// Top is every top-level subcommand's words, the authority command's
	// left out.
	Top []string
	// Authority is the authority command's words.
	Authority []string
	// AuthoritySubs is every subcommand of authority's words, bind-root's
	// included; the check leaves bind-root out itself.
	AuthoritySubs []string
}

// NiwaCommandWords returns niwa's command tree. The cli package sets it to a
// walk of its cobra tree, read when it is called, so a subcommand added
// later is in it. Unset, or with a set left empty, the check knows no
// subcommand words and treats every word as it always has.
var NiwaCommandWords func() CommandWords

// niwaWordSets is CommandWords as case-folded sets.
type niwaWordSets struct {
	top, authority, authoritySubs map[string]bool
}

// niwaWords is NiwaCommandWords as sets, case folded, with bind-root out of
// the authority subcommands and any word that is also authority's out of
// the top level, so neither can fix a path away from bind-root. With no
// tree, every set is empty.
func niwaWords() niwaWordSets {
	s := niwaWordSets{top: map[string]bool{}, authority: map[string]bool{}, authoritySubs: map[string]bool{}}
	if NiwaCommandWords == nil {
		return s
	}
	w := NiwaCommandWords()
	for _, a := range w.Authority {
		s.authority[strings.ToLower(a)] = true
	}
	for _, t := range w.Top {
		if lt := strings.ToLower(t); lt != "" && !s.authority[lt] && lt != bindRootWord {
			s.top[lt] = true
		}
	}
	for _, a := range w.AuthoritySubs {
		if la := strings.ToLower(a); la != "" && la != bindRootWord && !s.authority[la] {
			s.authoritySubs[la] = true
		}
	}
	return s
}
