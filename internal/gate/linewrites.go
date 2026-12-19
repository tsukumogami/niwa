package gate

import (
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/tsukumogami/niwa/internal/shellops"
)

// lineWrites is what one command line writes, for deciding whether a role can
// lift one of its writes. The gate decides before any of the line runs, so a
// path another command on it puts a link at can't be resolved yet, and a
// later write there could land anywhere. A write the line makes once, at a
// path nothing else on it writes, has no such link.
type lineWrites struct {
	ws []shellops.WriteTarget
	// forms are each target's paths, folded: as written and with every
	// symlink resolved. Nil for one the gate can't place. A glob target
	// gives the directory before its first glob component.
	forms [][]string
	// links is set when a command on the line may leave a link somewhere.
	links bool
	// unlisted is set when one may leave a link at a path that isn't in ws.
	unlisted bool
}

func newLineWrites(ws []shellops.WriteTarget, cmds []shellops.Command, env PathEnv) *lineWrites {
	l := &lineWrites{ws: ws, forms: make([][]string, len(ws))}
	for i, w := range ws {
		l.forms[i] = writtenForms(w, env)
	}
	// A command alone on the line has nothing to write through what it
	// leaves, unless it copies two files to one name.
	alone := len(cmds) == 1 && !cmds[0].Again
	for _, c := range cmds {
		known := len(ws) == 1 && !ws[0].Again && !c.Again && c.Argv[len(c.Argv)-1] == ws[0].Path
		listed := c.ListsWrites(known)
		if c.MakesLinks() || !listed {
			l.links = true
		}
		if !alone && !listed || c.CopiesCollide() {
			l.unlisted = true
		}
	}
	return l
}

// reason says why no role lifts target i on this line, or is empty.
func (l *lineWrites) reason(i int) string {
	if l.ws[i].Again {
		return reasonGateWriteSameLine
	}
	for j := range l.ws {
		if j == i {
			continue
		}
		if l.forms[j] == nil || l.forms[i] == nil {
			if l.links {
				return reasonGateWriteUnlisted
			}
			continue
		}
		if l.meet(i, j) {
			return reasonGateWriteSameLine
		}
	}
	if l.unlisted {
		return reasonGateWriteUnlisted
	}
	return ""
}

// meet reports whether target i is at or inside target j in any of their
// forms. Two paths that aren't plain ASCII may be one name to the file system
// though their bytes differ, so they count as meeting. Two globs in one
// directory meet only on a line that may leave a link.
func (l *lineWrites) meet(i, j int) bool {
	globs := hasGlob(l.ws[i].Path) && hasGlob(l.ws[j].Path)
	for _, p := range l.forms[i] {
		for _, q := range l.forms[j] {
			if p == q && (!globs || l.links) {
				return true
			}
			if p != q && strings.HasPrefix(p, strings.TrimSuffix(q, "/")+"/") {
				return true
			}
			if !ascii(p) && !ascii(q) {
				return true
			}
		}
	}
	return false
}

func ascii(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

// writtenForms returns the paths lineWrites compares for w.
func writtenForms(w shellops.WriteTarget, env PathEnv) []string {
	p := w.Path
	if p == "" || strings.Contains(p, shellops.NonLiteral) || climbs(p) {
		return nil
	}
	if !filepath.IsAbs(p) {
		cwd := env.Cwd
		switch {
		case w.Dir == "":
			cwd = ""
		case filepath.IsAbs(w.Dir):
			cwd = w.Dir
		case cwd != "":
			cwd = filepath.Join(cwd, w.Dir)
		}
		if cwd == "" || !filepath.IsAbs(cwd) {
			return nil
		}
		p = cwd + string(filepath.Separator) + p
	}
	if hasGlob(p) {
		cs := strings.Split(p, string(filepath.Separator))
		for j, c := range cs {
			if hasGlob(c) {
				p = strings.Join(cs[:j], string(filepath.Separator))
				break
			}
		}
	}
	out := []string{foldPath(filepath.Clean(p))}
	if r := foldPath(resolvePath(p)); r != out[0] {
		out = append(out, r)
	}
	return out
}

func foldPath(p string) string {
	return "/" + strings.Join(splitFold(p), "/")
}

// climbs reports whether p has a .. after a name. What that names depends on
// whether the name is a link, which cleaning the path can't tell.
func climbs(p string) bool {
	named := false
	for _, c := range strings.Split(filepath.ToSlash(p), "/") {
		switch c {
		case "", ".":
		case "..":
			if named {
				return true
			}
		default:
			named = true
		}
	}
	return false
}
