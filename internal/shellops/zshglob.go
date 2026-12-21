package shellops

import "strings"

// readZshExtendedGlob turns on matchPattern's reading of zsh's EXTENDED_GLOB
// operators. It is a variable only so the differential test can read words
// as they were read before.
var readZshExtendedGlob = true

// widenZshExtended rewrites the zsh EXTENDED_GLOB operators in a glob word,
// which a user's startup files may turn on, as wildcards a matcher reads.
// Each reading matches all the operator could and more, as a group read as
// a star does, so a word never reads narrower than zsh could expand it:
//
//   - ^x, anything but x, binds tighter than a slash, so the ^ and the rest
//     of its path component become a star: .claude/^x is .claude/*, and
//     gi^x is gi*.
//   - x~y, x but not y, has the lowest precedence of all, so the word reads
//     as x: .claude/settings.json~x names .claude/settings.json.
//   - x# and x##, zero or more and one or more x, make the piece before them
//     (a character, a bracket expression or a group) a star. A group holding
//     a slash, as in (*/)#, matches any run of directories, which zsh's
//     manual gives as the meaning of **/, so it is read as **/.
//   - A globbing flag (#...) that changes what matches (i and l for case, a
//     for approximate matching, and any flag not listed below) makes the
//     rest of its path component a star and every later component a star:
//     .claude/(#a1)settingz.json is .claude/*. (#cN,M) repeats the piece
//     before it as # does. b, B, m, M, s, e, u and U change no match and are
//     dropped. (#q...) is a qualifier, which widenGroups reads.
//
// A group's own contents are left for widenGroups, which reads the group as
// a star whatever is in it. A ~ at the start of a word is tilde expansion,
// and a # with nothing before it to repeat is an error to zsh, so both are
// left as they stand.
func widenZshExtended(v string, active []bool) (string, []bool) {
	if !strings.ContainsAny(v, "^~#") {
		return v, active
	}
	b := make([]byte, 0, len(v)+3)
	act := make([]bool, 0, len(v)+3)
	star := func(s string) {
		b = append(b, s...)
		for range len(s) {
			act = append(act, true)
		}
	}
	copyRun := func(from, to int) {
		b = append(b, v[from:to]...)
		act = append(act, active[from:to]...)
	}
	// piece is where the last piece # could repeat starts in b, or -1.
	piece := -1
	for i := 0; i < len(v); i++ {
		if !active[i] {
			piece = len(b)
			copyRun(i, i+1)
			continue
		}
		switch v[i] {
		case '(':
			end := groupEnd(v, active, i)
			if end < 0 {
				break
			}
			if i+1 < end && active[i+1] && v[i+1] == '#' {
				switch flags := v[i+2 : end]; {
				case strings.IndexByte(flags, 'q') >= 0:
					piece = -1
					copyRun(i, end+1)
				case widensMatch(flags):
					star("*")
					if j := indexActive(v, active, end+1, '/'); j >= 0 {
						for _, c := range strings.Split(v[j+1:], "/") {
							star("/")
							if c != "" {
								star("*")
							}
						}
					}
					return string(b), act
				case strings.IndexByte(flags, 'c') >= 0:
					if piece >= 0 {
						b, act = b[:piece], act[:piece]
					}
					star("*")
					piece = -1
				}
				i = end
				continue
			}
			if j := end + 1; j < len(v) && active[j] && v[j] == '#' {
				if hasActive(v[i+1:end], active[i+1:end], '/') {
					star("**/")
					if v[end-1] != '/' {
						star("*")
					}
				} else {
					star("*")
				}
				i = j
				if i+1 < len(v) && active[i+1] && v[i+1] == '#' {
					i++
				}
				piece = -1
				continue
			}
			piece = len(b)
			copyRun(i, end+1)
			i = end
			continue
		case '[':
			if end := activeBracketEnd(v, active, i); end > 0 {
				piece = len(b)
				copyRun(i, end+1)
				i = end
				continue
			}
		case '~':
			if i > 0 {
				return string(b), act
			}
		case '^':
			star("*")
			if j := indexActive(v, active, i+1, '/'); j >= 0 {
				i = j - 1
			} else {
				i = len(v)
			}
			piece = -1
			continue
		case '#':
			if piece >= 0 {
				b, act = b[:piece], act[:piece]
				star("*")
				if i+1 < len(v) && active[i+1] && v[i+1] == '#' {
					i++
				}
				piece = -1
				continue
			}
		case '/':
			copyRun(i, i+1)
			piece = -1
			continue
		}
		piece = len(b)
		copyRun(i, i+1)
	}
	return string(b), act
}

// widensMatch reports a globbing flag list holding a flag that changes what
// a pattern matches: any letter other than the ones that only capture (b,
// B, m, M), anchor (s, e), choose the character set (u, U) or repeat (c,
// which widenZshExtended reads as #).
func widensMatch(flags string) bool {
	for i := 0; i < len(flags); i++ {
		c := flags[i]
		if (c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z') && strings.IndexByte("bBmMseuUc", c) < 0 {
			return true
		}
	}
	return false
}

// hasActive reports an active c in s.
func hasActive(s string, active []bool, c byte) bool {
	return indexActive(s, active, 0, c) >= 0
}

// indexActive returns the index of the first active c in v at or after
// from, or -1.
func indexActive(v string, active []bool, from int, c byte) int {
	for i := from; i < len(v); i++ {
		if active[i] && v[i] == c {
			return i
		}
	}
	return -1
}

// activeBracketEnd is bracketEnd for a word's value and its active mask
// rather than an escaped pattern: it returns the index of the active ]
// closing the bracket expression at open, or -1.
func activeBracketEnd(v string, active []bool, open int) int {
	i := open + 1
	if i < len(v) && (v[i] == '!' || v[i] == '^') {
		i++
	}
	if i < len(v) && v[i] == ']' {
		i++
	}
	for ; i < len(v); i++ {
		if !active[i] {
			continue
		}
		switch {
		case v[i] == '[' && i+1 < len(v) && strings.IndexByte(":=.", v[i+1]) >= 0:
			if j := strings.Index(v[i+2:], string(v[i+1])+"]"); j >= 0 {
				i += 2 + j + 1
			}
		case v[i] == ']':
			return i
		}
	}
	return -1
}
