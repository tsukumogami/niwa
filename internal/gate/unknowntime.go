package gate

import (
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/tsukumogami/niwa/internal/shellops"
)

// unreadNames is what stands for UnknownNameWrites' answer when it has none:
// one gate-write for a line that names a protected folder and isn't plainly
// read-only, and nothing for any other. It uses the first reading, res, and
// the line's text, so what stopped the longer work can't stop it too.
func unreadNames(text, cwd string, res shellops.Result) (ops []shellops.Operation) {
	refused := []shellops.Operation{{Kind: shellops.GateWrite, Reason: ReasonNamesUnread}}
	defer func() {
		if recover() != nil {
			ops = refused
		}
	}()
	if (namesProtected(text) || insideProtected(cwd)) && !plainRead(text, res) {
		return refused
	}
	return nil
}

// insideProtected reports whether dir, as written or with links resolved, is
// in a .niwa directory, or is a .claude directory. A .niwa directory's open
// directories are left out as in unknownName.
func insideProtected(dir string) bool {
	written, resolved, ok := pathReadings(".", dir)
	if !ok {
		return false
	}
	for _, q := range append(resolved, written) {
		cs := splitFold(q)
		for i, c := range cs {
			if c == fNiwa && (i+1 == len(cs) || !openNiwaDir(cs[i+1])) || c == fClaude && i+1 == len(cs) {
				return true
			}
		}
	}
	return false
}

// expansion is a variable or a special parameter as a line writes it.
var expansion = regexp.MustCompile(`\$\{[^{}]*\}|\$\w+|\$[@*#?!$-]`)

// namesProtected reports whether text names a .niwa directory, other than by a
// path into one of its open directories, or a .claude directory, by itself or
// with what may be a settings file in it. It reads the text alone: a folder
// built from parts, or behind a variable, isn't named, and one a quoted word
// only mentions is.
func namesProtected(text string) bool {
	text = foldKey(strings.NewReplacer(`"`, "", `'`, "", `\`, "").Replace(expansion.ReplaceAllString(text, shellops.UnknownPart)))
	// Both take a placeholder of the caller's choosing, so any name may be
	// one there.
	filled := strings.Contains(text, foldKey("xargs")) || strings.Contains(text, foldKey("parallel"))
	for _, folder := range []string{fNiwa, fClaude} {
		for at := 0; ; {
			i := strings.Index(text[at:], folder)
			if i < 0 {
				break
			}
			before, after := text[:at+i], text[at+i+len(folder):]
			at += i + len(folder)
			if r, _ := utf8.DecodeLastRuneInString(before); before != "" && namePart(r) {
				continue
			}
			if r, _ := utf8.DecodeRuneInString(after); after != "" && namePart(r) {
				continue
			}
			if end := strings.IndexAny(after, " \t\r\n;&|<>()`"); end >= 0 {
				if after[end] == '`' {
					end++ // what a substitution gives is part of the word
				}
				after = after[:end]
			}
			after = strings.TrimLeft(after, "/")
			if after == "" {
				return true
			}
			below := path.Clean(after)
			first, _, deeper := strings.Cut(below, "/")
			switch {
			case below == ".":
				return true
			case first == "..":
			case folder == fNiwa:
				if !openNiwaDir(first) {
					return true
				}
			case !deeper && (filled || settingsLike(first)):
				return true
			}
		}
	}
	return false
}

func namePart(r rune) bool {
	return r == '.' || r == '-' || r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r)
}

// settingsLike is isSettings and mayBeSettings for a folded word of the
// line's text, where every character no plain name has may stand for anything.
func settingsLike(word string) bool {
	word = strings.Map(func(r rune) rune {
		if namePart(r) {
			return r
		}
		return rune(shellops.UnknownPart[0])
	}, word)
	if !strings.Contains(word, shellops.UnknownPart) {
		return isSettings(word)
	}
	return mayBeSettings(word)
}

// plainReads are the commands plainRead knows: none writes a file, or runs a
// program, under any option.
var plainReads = map[string]bool{
	"cat": true, "cd": true, "cmp": true, "cut": true, "diff": true, "echo": true,
	"egrep": true, "fgrep": true, "grep": true, "head": true, "jq": true, "ls": true,
	"pwd": true, "readlink": true, "realpath": true, "stat": true, "tail": true,
	"test": true, "tr": true, "true": true, "wc": true,
}

// quietRedirect is a redirect that writes no file.
var quietRedirect = regexp.MustCompile(`(?:&>>?|>>?)\s*/dev/null([\s;&|]|$)|>&[0-9-]([\s;&|]|$)`)

// plainRead reports whether the line is plain commands (shellops.PlainCalls:
// no substitution, function, loop or assignment), each one of plainReads by
// its bare name, with no redirect that could write a file.
func plainRead(text string, res shellops.Result) bool {
	if len(res.RedirectGlobs) > 0 || len(res.Commands) == 0 || strings.Contains(quietRedirect.ReplaceAllString(text, "$1$2"), ">") {
		return false
	}
	for _, w := range res.Writes {
		if filepath.Clean(w.Path) != "/dev/null" {
			return false
		}
	}
	for _, c := range res.Commands {
		if len(c.Argv) == 0 || !plainReads[c.Argv[0]] {
			return false
		}
	}
	return shellops.PlainCalls(text)
}
