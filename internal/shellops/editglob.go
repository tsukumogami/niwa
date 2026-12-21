package shellops

import "strings"

// readEditGlobs turns on reading an in-place editor's glob operands as
// write targets, and BSD sed's -I as in-place. It is a variable only so the
// differential test can read lines as they were read before.
var readEditGlobs = true

// addEditWrite records an operand an in-place editor rewrites (sed -i, perl
// -i, gofmt -w). A literal one is a content write. A glob one names files
// known only once the shell expands it, so it joins the redirect glob
// targets the gate expands (Result.RedirectGlobs) and is checked as tee's
// glob operand is. A ~ prefix that can't be expanded is unresolved, as for
// any write operand. An operand known only at run time is left out, as
// rm "$f" is (writer).
func (c *classifier) addEditWrite(a arg, sc *scope, via string) {
	if !readEditGlobs {
		if a.literal {
			c.addContentWrite(a.val, sc, via)
		}
		return
	}
	switch {
	case a.tilde:
		c.tildeUnresolved(sc, pickVia(via, a.via))
	case a.literal:
		c.addContentWrite(a.val, sc, via)
	case a.glob && a.val != "" && !strings.Contains(a.val, NonLiteral):
		c.redirectGlobs = append(c.redirectGlobs, WriteTarget{Path: a.pattern(), Dir: sc.dirOrEmpty(), Via: pickVia(via, a.via)})
	case !a.glob && a.baseLit && strings.Contains(a.val, "/"):
		// "$D"/s.sh: the file name is known, its directory isn't.
		c.noteContentBase(a.base, pickVia(via, a.via))
	}
}

// addEditGlob records a glob word an in-place editor may rewrite the files
// of: a glob operand, or a glob in the script's or program's place, whose
// expansion may be several words, every one after the first a file.
func (c *classifier) addEditGlob(a arg, sc *scope, via string) {
	if !a.literal && !a.tilde {
		c.addEditWrite(a, sc, via)
	}
}
