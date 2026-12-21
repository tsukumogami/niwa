package shellops

import "strings"

// readGlobGroups turns on matchPattern's reading of qualifiers and groups.
// It is a variable only so the differential test can read words as they
// were read before.
var readGlobGroups = true

// matchPattern returns a glob word as the pattern a matcher reads (arg.pat).
// path.Match knows * ? and [...] only, and takes a ( as itself, so a word
// whose parentheses the shell reads as glob syntax would match no name, and
// gi?(.) would never be git. So before quoted glob characters are escaped,
// every group is read as a star, with the operator character before it:
//
//   - bash's extended glob ?(x) *(x) +(x) @(x) !(x), and a zsh group (a|b),
//     anywhere in the word. Within one path component a star matches all
//     the group could, and more; neither shell lets a group match across a
//     slash.
//   - a trailing zsh qualifier list, gi?(.) or *.o(N). By default it only
//     filters what the pattern before it matches, so gi?(.) may be git as
//     gi? may. But under NO_BARE_GLOB_QUAL, KSH_GLOB or sh emulation, which
//     a user's startup files may set, the same parentheses are a group, and
//     GH_TOK(EN) is GH_TOKEN. A star covers both readings, where dropping
//     the list would miss the second. Code in the list is read by
//     globQualifiers.
//
// A ( with no matching ) is left as it stands. Under zsh's grammar the
// EXTENDED_GLOB operators are read first (widenZshExtended).
func matchPattern(v string, active []bool, zsh bool) string {
	if len(active) != len(v) {
		return escapeQuotedGlob(v, active)
	}
	if zsh && readZshExtendedGlob {
		v, active = widenZshExtended(v, active)
	}
	if readGlobGroups {
		v, active = widenGroups(v, active)
	}
	return escapeQuotedGlob(v, active)
}

// widenGroups replaces each active parenthesised group in v, and an active
// ? * + @ or ! right before it, with an active *.
func widenGroups(v string, active []bool) (string, []bool) {
	if !strings.Contains(v, "(") {
		return v, active
	}
	b := make([]byte, 0, len(v))
	act := make([]bool, 0, len(v))
	for i := 0; i < len(v); i++ {
		if active[i] && v[i] == '(' {
			if end := groupEnd(v, active, i); end > 0 {
				if n := len(b); n > 0 && act[n-1] && strings.IndexByte("?*+@!", b[n-1]) >= 0 {
					b, act = b[:n-1], act[:n-1]
				}
				b, act = append(b, '*'), append(act, true)
				i = end
				continue
			}
		}
		b, act = append(b, v[i]), append(act, active[i])
	}
	return string(b), act
}

// groupEnd returns the index of the active ) closing the active ( at open,
// or -1.
func groupEnd(v string, active []bool, open int) int {
	depth := 0
	for i := open; i < len(v); i++ {
		if !active[i] {
			continue
		}
		switch v[i] {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}
