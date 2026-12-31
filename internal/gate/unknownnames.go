package gate

import (
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/tsukumogami/niwa/internal/shellops"
)

// unknownNamesStarted, when a test sets it, is called where
// UnknownNameWrites starts its work, as lineDirsStarted is.
var unknownNamesStarted func()

// UnknownNameWrites is another reading of a line, made after ResolveWrites has
// given its answer. It returns a gate-write for each write in a .niwa
// directory, and each write that may be to a settings file of a .claude
// directory, whose name holds a part known only at run time (unknownName). A
// path whose directory is known only at run time isn't one: the gate can't
// see what it names.
//
// As with LineDirWrites, the operations are only ever added to the line's
// others. When the work isn't done within limit or gives up, what is added is
// unreadNames' answer, from the text and res, what ClassifyLine read from text
// and opts. When it panics, that is failedNames' answer.
func UnknownNameWrites(text string, opts shellops.Options, res shellops.Result, env PathEnv, limit time.Duration) []shellops.Operation {
	if limit <= 0 {
		return unreadNames(text, opts.Cwd, res)
	}
	type answer struct {
		ops          []shellops.Operation
		read, failed bool
	}
	done := make(chan answer, 1)
	var stop atomic.Bool
	opts.Stop = &stop
	go func() {
		var a answer
		defer func() {
			if recover() != nil {
				a = answer{failed: true}
			}
			done <- a
		}()
		if unknownNamesStarted != nil {
			unknownNamesStarted()
		}
		switch u := shellops.ClassifyUnknown(text, opts); {
		case shellops.Unread(u) && !shellops.Unread(res):
			a.failed = true
		case !gaveUp(u, res):
			a = answer{ops: judgeUnknownNames(u, env), read: true}
		}
	}()
	timer := time.NewTimer(limit)
	defer timer.Stop()
	select {
	case a := <-done:
		if a.read {
			return a.ops
		}
		if a.failed {
			return failedNames(text, opts.Cwd, res)
		}
	case <-timer.C:
		stop.Store(true) // the work ends at its next step
	}
	return unreadNames(text, opts.Cwd, res)
}

// unknownParts matches what can give a line a part known only at run time: an
// expansion, a pattern or a brace in a word, or a program that fills in names
// it reads. The brace that opens a function's body has a space behind it.
var unknownParts = regexp.MustCompile("(?i)[$`*?\\[]|\\{\\S|,\\S*\\}|xargs|parallel|\\bfd(find)?\\b")

// unquoted takes out of a text what parts a word without being in it: a
// backslash with the end of its line, quotes and other backslashes.
var unquoted = strings.NewReplacer("\\\n", "", `"`, "", `'`, "", `\`, "")

// failedNames is UnknownNameWrites' answer when its work panics: that of
// unreadNames, or else one gate-write for a line that may have a part known
// only at run time (unknownParts) and isn't plainly read-only. Any other line
// has no such name to judge.
func failedNames(text, cwd string, res shellops.Result) []shellops.Operation {
	if ops := unreadNames(text, cwd, res); len(ops) > 0 {
		return ops
	}
	if !unknownParts.MatchString(unquoted.Replace(text)) || plainRead(text, res) {
		return nil
	}
	return []shellops.Operation{{Kind: shellops.GateWrite, Reason: ReasonLineFailed}}
}

// gaveUp reports whether u, ClassifyUnknown's reading, stopped at a limit or a
// panic that the first reading, res, didn't.
func gaveUp(u, res shellops.Result) bool {
	stopped := func(r shellops.Result) bool {
		return slices.ContainsFunc(r.Operations, func(o shellops.Operation) bool {
			return o.Kind == shellops.Unresolved && (o.Reason == shellops.ReasonLimit || o.Reason == shellops.ReasonUnparseable)
		})
	}
	return stopped(u) && !stopped(res)
}

func judgeUnknownNames(res shellops.Result, env PathEnv) []shellops.Operation {
	var out []shellops.Operation
	asked := map[shellops.WriteTarget]bool{}
	for _, w := range append(append([]shellops.WriteTarget(nil), res.Writes...), LineGlobWrites(res)...) {
		if w = unknownNameIn(w); asked[w] || !strings.Contains(w.Path+w.Dir, shellops.UnknownPart) || shellops.IsInterpreterVia(w.Via) {
			continue
		}
		asked[w] = true
		if unknownNameWrite(w, env) {
			p := w.Path
			if !strings.Contains(p, shellops.UnknownPart) {
				// The unknown part is in the folder.
				p = joinRaw(w.Dir, p)
			}
			out = append(out, shellops.Operation{Kind: shellops.GateWrite, Via: w.Via, Shown: ShownPath(p, env), Reason: ReasonUnknownName})
		}
	}
	return out
}

// unknownNameIn returns w, or, where w puts a loop's glob item in another
// directory (WriteTarget.NameRel) and the item's names can't be read, the
// write there: the item holds a part known only at run time, or is expanded in
// a directory that is, and then each of its wildcards is such a part.
func unknownNameIn(w shellops.WriteTarget) shellops.WriteTarget {
	if !w.NameRel || w.NameIn == "" {
		return w
	}
	name := w.Path
	if !strings.Contains(name, shellops.UnknownPart) {
		if w.Dir != "" || filepath.IsAbs(name) {
			return w
		}
		name = strings.NewReplacer("*", shellops.UnknownPart, "?", shellops.UnknownPart, "[", shellops.UnknownPart).Replace(name)
	}
	return shellops.WriteTarget{Path: strings.TrimSuffix(w.NameIn, "/") + "/" + name, Dir: w.Dir, Via: w.Via}
}

// unknownNameWrite judges w as the shell would place it: from its own
// directory, as written and with links resolved. A relative path whose
// directory isn't known is judged by its own text. One that starts with the
// unknown part and goes on below it ("$D/x") is in a folder known only at run
// time, wherever the shell is.
func unknownNameWrite(w shellops.WriteTarget, env PathEnv) bool {
	p := w.Path
	if strings.HasPrefix(p, shellops.UnknownPart) && strings.Contains(p, "/") {
		return false
	}
	if expanded, ok := ExpandTilde(p, env); ok {
		p = expanded
	}
	written, resolved, ok := pathReadings(p, w.Dir)
	if !ok {
		return unknownName(splitFold(filepath.Clean(p)))
	}
	for _, q := range append(resolved, written) {
		if unknownName(splitFold(q)) {
			return true
		}
	}
	return false
}

// unknownName reports whether cs, a path's folded components, name something
// in a .niwa directory, or what could be a settings file directly in a
// .claude directory, with a part known only at run time in the name. What is
// in one of a .niwa directory's open directories (openNiwaDir) is judged as a
// path of its own: a checkout's own file isn't niwa's, and one in a .niwa or
// .claude directory of that checkout is.
func unknownName(cs []string) bool {
	unknown := func(c string) bool { return strings.Contains(c, shellops.UnknownPart) }
	for i, c := range cs {
		switch rest := cs[i+1:]; {
		case unknown(c):
			return false
		case len(rest) == 0:
			return false
		case c == fNiwa && openNiwaDir(rest[0]):
			return unknownName(rest[1:])
		case c == fNiwa:
			for _, r := range rest {
				if unknown(r) {
					return true
				}
			}
			return false
		case c == fClaude && len(rest) == 1 && unknown(rest[0]):
			return mayBeSettings(rest[0])
		}
	}
	return false
}

// mayBeSettings reports whether c, a name with a part known only at run time,
// could be a name isSettings knows by what is known of its start and its end.
func mayBeSettings(c string) bool {
	open := shellops.UnknownPart + "*?[]{}\\"
	pre, post := c[:strings.IndexAny(c, open)], c[strings.LastIndexAny(c, open)+1:]
	return (strings.HasPrefix(fSettings, pre) || strings.HasPrefix(pre, fSettings)) &&
		(strings.HasSuffix(fJSON, post) || strings.HasSuffix(post, fJSON)) ||
		strings.HasPrefix(fRemoteSettings, pre) && strings.HasSuffix(fRemoteSettings, post)
}
