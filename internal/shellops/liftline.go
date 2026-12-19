package shellops

import (
	"path"
	"reflect"
	"regexp"
	"strings"
	"unicode/utf8"

	"mvdan.cc/sh/v3/syntax"
)

// LiftTarget is one path a command LiftLine accepts writes, removes or
// changes.
type LiftTarget struct {
	// Path is the word's value, after ~/ when Home is set.
	Path string
	// Dir is the directory a relative Path is under, "." being the one the
	// line starts in.
	Dir string
	// Home: the word started with an unquoted ~/.
	Home bool
	// Glob: Path is a glob the shell expands.
	Glob bool
	// Option: a match of the glob starting with - would be read as an
	// option.
	Option bool
	// Into: the copy's destination is a directory, or the line makes it one.
	Into bool
	// Sources are what a copy puts at the target, where the line says.
	Sources []LiftSource
}

// LiftSource is one source of a copy. A glob's Path is relative to Dir.
type LiftSource struct {
	Path         string
	Dir          string
	Glob, Option bool
}

// LiftLine reads text as a line a role may lift a write on: one simple
// command from a closed list, with its redirects, or a redirect alone, after
// any number of literal "cd DIR &&" and "mkdir -p PATH... &&" parts, as bash
// and zsh both parse it. It returns every path that command writes, or stop,
// the few words that say what kept the line off the list.
//
// The list is closed because the gate decides before any of a line runs, and
// knows only some of the paths a program can write: an option or a program
// it doesn't name could write a path the role's entries don't cover. So the
// command is read here by its own grammar, not from the classification,
// and the caller checks every path returned. res is text's classification,
// which must hold nothing unresolved.
func LiftLine(text string, res Result) (targets []LiftTarget, stop string) {
	for _, o := range res.Operations {
		if o.Kind == Unresolved {
			return nil, "a command niwa can't read"
		}
	}
	// A wrapper, a shell's -c text or xargs has the command it runs recorded
	// beside its own.
	ran := 0
	for _, c := range res.Commands {
		if len(c.Argv) > 0 && c.Argv[0] != "cd" && c.Argv[0] != "mkdir" {
			ran++
		}
	}
	if ran > 1 {
		return nil, stopSeveral
	}
	for i, lang := range []syntax.LangVariant{syntax.LangZsh, syntax.LangBash} {
		f, err := parse(text, lang)
		if err != nil {
			return nil, "a line niwa can't read"
		}
		if len(f.Stmts) != 1 {
			return nil, stopSeveral
		}
		l := liftLine{dir: "."}
		if stop := l.stmt(f.Stmts[0]); stop != "" {
			return nil, stop
		}
		if i > 0 && !reflect.DeepEqual(l.targets, targets) {
			return nil, "a line bash and zsh read apart"
		}
		targets = l.targets
	}
	return targets, ""
}

const (
	stopSeveral = "more than one command"
	stopWord    = "a target not spelled out"
	stopSource  = "a source not spelled out"
	stopWrites  = "a second write"
	stopForm    = "a form not on the list"
	stopDash    = "no -- (put -- before the variable)"
)

// liftLine reads one parse of a line.
type liftLine struct {
	// dir is the directory the next command runs in; made are the paths the
	// line's mkdir -p parts make, joined to the directory they ran in.
	dir     string
	made    []string
	targets []LiftTarget
}

func (l *liftLine) stmt(s *syntax.Stmt) string {
	if !foreground(s) {
		return stopSeveral
	}
	switch cmd := s.Cmd.(type) {
	case nil:
		if !plainWords(s) {
			return "a substitution"
		}
		return l.redirect(s.Redirs)
	case *syntax.CallExpr:
		if len(cmd.Assigns) > 0 {
			return "an assignment"
		}
		if !plainWords(s) {
			return "a substitution"
		}
		return l.call(cmd.Args, s.Redirs)
	case *syntax.BinaryCmd:
		if cmd.Op != syntax.AndStmt || len(s.Redirs) > 0 || !l.leads(cmd.X) {
			return stopSeveral
		}
		return l.stmt(cmd.Y)
	}
	return stopSeveral
}

func foreground(s *syntax.Stmt) bool {
	return !s.Negated && !s.Background && !s.Coprocess && !s.Disown
}

// leads reports whether s is made only of literal cd and mkdir -p commands
// joined by &&, and follows them.
func (l *liftLine) leads(s *syntax.Stmt) bool {
	if !foreground(s) || len(s.Redirs) > 0 {
		return false
	}
	switch cmd := s.Cmd.(type) {
	case *syntax.BinaryCmd:
		return cmd.Op == syntax.AndStmt && l.leads(cmd.X) && l.leads(cmd.Y)
	case *syntax.CallExpr:
		if len(cmd.Assigns) > 0 {
			return false
		}
		words := make([]string, len(cmd.Args))
		for i, a := range cmd.Args {
			w, ok := literalWord(a)
			if !ok || w == "" {
				return false
			}
			words[i] = w
		}
		var operands []string
		switch {
		case len(words) == 2 && words[0] == "cd":
			operands = words[1:]
		case len(words) > 2 && words[0] == "mkdir" && words[1] == "-p":
			operands = words[2:]
		default:
			return false
		}
		for _, o := range operands {
			if strings.HasPrefix(o, "-") {
				return false
			}
		}
		if words[0] == "cd" {
			l.dir = under(l.dir, words[1])
			return true
		}
		for _, o := range operands {
			l.made = append(l.made, under(l.dir, o))
		}
		return true
	}
	return false
}

func under(dir, p string) string {
	if path.IsAbs(p) {
		return path.Clean(p)
	}
	return path.Join(dir, p)
}

// plainWords reports whether nothing in s runs a command or assigns a
// variable while its words are read, here documents included.
func plainWords(s *syntax.Stmt) bool {
	ok := true
	syntax.Walk(s, func(n syntax.Node) bool {
		switch x := n.(type) {
		case *syntax.CmdSubst, *syntax.ProcSubst, *syntax.ArithmExp:
			ok = false
		case *syntax.ParamExp:
			// ${X@P} runs what X holds.
			if x.Flags != nil || x.Exp != nil && (x.Exp.Op == syntax.AssignUnset || x.Exp.Op == syntax.AssignUnsetOrNull || x.Exp.Op == syntax.OtherParamOps) {
				ok = false
			}
		}
		return ok
	})
	return ok
}

// liftCommand is how a listed program is read.
type liftCommand struct {
	// flags are the options it may carry: single letters, none taking a
	// value, before its operands.
	flags string
	// globs: an operand may be a glob.
	globs bool
	// mode: the first operand is a mode (chmod). copies: the last operand is
	// the destination of the others.
	mode, copies bool
	// recursive are the flags that copy directories or keep links, so they
	// are for one source only. value is a flag that takes the next word.
	recursive, value string
}

// liftCommands are the programs a role lifts a write by, each under this
// name only.
var liftCommands = map[string]liftCommand{
	"tee":     {flags: "a", globs: true},
	"touch":   {},
	"mkdir":   {flags: "p"},
	"rm":      {flags: "frR", globs: true},
	"rmdir":   {globs: true},
	"chmod":   {flags: "R", globs: true, mode: true},
	"cp":      {flags: "pfvrRa", copies: true, recursive: "rRa"},
	"mv":      {flags: "fv", copies: true},
	"install": {flags: "vm", copies: true, value: "m"},
	"ln":      {flags: "sfv", copies: true},
}

// liftRedirects are the programs, writing no file themselves, whose output a
// role lifts a redirect of.
var liftRedirects = map[string]bool{
	"echo": true, "printf": true, "cat": true, "jq": true, "head": true,
	"tail": true, "cut": true, "tr": true, "grep": true,
}

// chmodMode is a mode of octal digits, or a symbolic one that can't be taken
// for an option or a file.
var chmodMode = regexp.MustCompile(`^([0-7]{1,4}|([ugoa]+[-+=]|\+)[rwxXstugo]*([-+=][rwxXstugo]*)*(,[ugoa]*([-+=][rwxXstugo]*)+)*)$`)

func (l *liftLine) call(args []*syntax.Word, rs []*syntax.Redirect) string {
	name := args[0].Lit()
	if liftRedirects[name] {
		for i, w := range args[1:] {
			if readsCode(w) {
				return stopForm
			}
			// printf -v assigns a variable.
			if v, ok := literalWord(w); name == "printf" && i == 0 && (!ok || strings.HasPrefix(v, "-")) {
				return stopForm
			}
		}
		return l.redirect(rs)
	}
	c, ok := liftCommands[name]
	if !ok {
		return "the program " + shown(args[0])
	}
	for _, r := range rs {
		if out, ok := redirects(r); out {
			return stopWrites
		} else if !ok {
			return stopForm
		}
	}
	operands, seen, ended, stop := c.options(args[1:])
	if stop != "" {
		return stop
	}
	switch {
	case c.copies:
		return l.copy(name, c, operands, seen, ended)
	case c.mode:
		if len(operands) == 0 {
			return stopForm
		}
		if m, ok := literalWord(operands[0]); !ok || !chmodMode.MatchString(m) {
			return "a mode niwa can't read"
		}
		operands = operands[1:]
	}
	if len(operands) == 0 {
		return stopForm
	}
	for _, w := range operands {
		s := readWord(w)
		switch {
		case s.fixed:
		case s.glob && c.globs:
		default:
			return stopWord
		}
		l.targets = append(l.targets, l.target(s, ended))
	}
	return ""
}

// options splits args into the options before the operands, each letter one
// of c's, and the operands. seen holds the letters given, and ended says
// whether -- came before the operands.
func (c liftCommand) options(args []*syntax.Word) (operands []*syntax.Word, seen string, ended bool, stop string) {
	i := 0
	for ; i < len(args); i++ {
		v, ok := literalWord(args[i])
		if !ok || !strings.HasPrefix(v, "-") || v == "-" {
			break
		}
		if v == "--" {
			return args[i+1:], seen, true, ""
		}
		for k := 1; k < len(v); k++ {
			if strings.IndexByte(c.flags, v[k]) < 0 {
				return nil, "", false, "the option " + shownOption(v, k)
			}
			seen += v[k : k+1]
			if strings.IndexByte(c.value, v[k]) < 0 {
				continue
			}
			// Its value is the next word, one word whatever it holds.
			if i++; k+1 < len(v) || i == len(args) {
				return nil, "", false, "a value joined to -" + v[k:k+1]
			}
			if s := readWord(args[i]); !s.fixed && !s.one {
				return nil, "", false, "a mode niwa can't read"
			}
		}
	}
	for _, w := range args[i:] {
		if s := readWord(w); (s.fixed || s.glob) && !s.home && strings.HasPrefix(s.text, "-") {
			return nil, "", false, "an option after an operand"
		}
	}
	return args[i:], seen, false, ""
}

// copy reads a copy's operands: one or more sources and a destination. It
// takes only the forms that can't write one file through a link made for
// another: the sources are one fixed or one quoted word, or several that
// each are a fixed word, no two of one name, or a glob in its last component
// only that can't match an option. A glob counts as several. Several may not
// be copied recursively or with their links kept. What mv moves is removed
// from where it was, so its sources are targets too.
func (l *liftLine) copy(name string, c liftCommand, operands []*syntax.Word, seen string, ended bool) string {
	if len(operands) < 2 {
		return stopForm
	}
	dest := readWord(operands[len(operands)-1])
	if !dest.fixed || dest.text == "" {
		return stopWord
	}
	to := l.target(dest, ended)
	words := operands[:len(operands)-1]
	several := len(words) > 1
	names := map[string]bool{}
	for _, w := range words {
		s := readWord(w)
		if s.one && !several && name != "mv" {
			// "$SRC", one file whichever it is, unless it holds an option.
			if s.dash && !ended {
				return stopDash
			}
			continue
		}
		dir, last := path.Split(s.text)
		if !s.fixed && (!s.glob || last == "" || strings.ContainsAny(dir, "*?[]")) {
			return stopSource
		}
		if several || s.glob {
			if strings.ContainsAny(seen, c.recursive) && c.recursive != "" {
				return "-R, -r or -a with several files"
			}
			// ln makes links, so it takes one source.
			if name == "ln" {
				return "several files to link"
			}
		}
		from := l.target(s, ended)
		if from.Option && several {
			return "no -- before a glob"
		}
		if several && (!s.glob || name == "mv") {
			// A copy that follows links leaves plain files, so a name a
			// glob and another source give is safe; a moved link is kept.
			// A name that isn't plain ASCII may be another's to the file
			// system though the two fold apart here.
			n := foldName(path.Base(s.text))
			if s.glob || names[n] || strings.ContainsFunc(n, func(r rune) bool { return r >= utf8.RuneSelf }) {
				return "files that may share a name"
			}
			names[n] = true
		}
		if name == "mv" {
			l.targets = append(l.targets, from)
		}
		to.Sources = append(to.Sources, LiftSource{Path: from.Path, Dir: from.Dir, Glob: from.Glob, Option: from.Option})
	}
	to.Into = several || strings.HasSuffix(dest.text, "/")
	for _, m := range l.made {
		if !dest.home && m == under(l.dir, dest.text) {
			to.Into = true
		}
	}
	l.targets = append(l.targets, to)
	return ""
}

func (l *liftLine) target(s liftWord, ended bool) LiftTarget {
	return LiftTarget{
		Path: s.text, Dir: l.dir, Home: s.home, Glob: s.glob,
		Option: s.glob && !ended && strings.ContainsAny(s.text[:1], "*?["),
	}
}

// redirect reads the redirects of a command that writes nothing itself: just
// one to a file.
func (l *liftLine) redirect(rs []*syntax.Redirect) string {
	n := 0
	for _, r := range rs {
		out, ok := redirects(r)
		if !out {
			if !ok {
				return stopForm
			}
			continue
		}
		if n++; n > 1 {
			return stopWrites
		}
		if !ok {
			return stopForm
		}
		s := readWord(r.Word)
		if !s.fixed || s.text == "" {
			return stopWord
		}
		l.targets = append(l.targets, l.target(s, true))
	}
	if n == 0 {
		return stopForm
	}
	return ""
}

// redirects reports whether r writes a file, and whether it is one of the
// redirects a lifted line may hold: standard output to a file, output joined
// to standard output or error, or input.
func redirects(r *syntax.Redirect) (out, ok bool) {
	fd := ""
	if r.N != nil {
		fd = r.N.Value
	}
	switch r.Op {
	case syntax.Hdoc, syntax.DashHdoc, syntax.WordHdoc:
		return false, true
	case syntax.RdrIn, syntax.DplIn:
		return false, r.Word != nil && !holdsBrace(r.Word) && !readsCode(r.Word)
	case syntax.DplOut:
		if v := r.Word.Lit(); v == "1" || v == "2" {
			return false, fd == "" || fd == "1" || fd == "2"
		}
		return true, false
	case syntax.RdrOut, syntax.AppOut, syntax.RdrClob:
		return true, r.Word != nil && (fd == "" || fd == "1")
	}
	return true, false
}

// shown is a word as a reason names it: short, and plain text only.
func shown(w *syntax.Word) string {
	v, ok := literalWord(w)
	if !ok || v == "" {
		return "niwa can't read"
	}
	return clip(v)
}

// shownOption is the option at letter k of v, with no value.
func shownOption(v string, k int) string {
	if strings.HasPrefix(v, "--") {
		v, _, _ = strings.Cut(v, "=")
		return clip(v)
	}
	return clip("-" + v[k:k+1])
}

func clip(v string) string {
	const most = 24
	for i := 0; i < len(v); i++ {
		if v[i] <= ' ' || v[i] >= 0x7f {
			return "niwa can't read"
		}
	}
	if len(v) > most {
		return v[:most-3] + "..."
	}
	return v
}

// literalWord returns the text of a word made only of literal and plainly
// quoted literal parts, with no glob, brace, tilde or backslash the shell
// would read.
func literalWord(w *syntax.Word) (string, bool) {
	s := readWord(w)
	if !s.fixed || s.home || s.escaped {
		return "", false
	}
	return s.text, true
}

// liftWord is one word of a lifted line.
type liftWord struct {
	// text is the word's value where fixed or glob says it is known, after
	// ~/ when home is set.
	text string
	// fixed: the word is text, whatever the shell holds. home: it started
	// with an unquoted ~/. escaped: a backslash quoted part of it. glob: the
	// word is text, whose only expansion is a glob bash and zsh read alike.
	// one: the word is one word, whatever its variables hold ("$SRC"). dash:
	// that word's first character could be a dash.
	fixed, home, escaped, glob, one, dash bool
}

// shellRead are the characters, besides a plain glob's, that a shell may
// read as more than themselves in an unquoted word.
const shellRead = "{}()~^#"

func readWord(w *syntax.Word) liftWord {
	var b strings.Builder
	var out liftWord
	if len(w.Parts) == 0 {
		return liftWord{}
	}
	if len(w.Parts) == 1 {
		switch p := w.Parts[0].(type) {
		case *syntax.Lit:
			// zsh's ** crosses directories.
			if strings.ContainsAny(p.Value, "*?[") && !strings.ContainsAny(p.Value, shellRead+"\\") && !strings.Contains(p.Value, "**") && !strings.HasPrefix(p.Value, "=") {
				return liftWord{text: p.Value, glob: true}
			}
		case *syntax.DblQuoted:
			if !p.Dollar && oneField(p.Parts) {
				// A backslash may join a line starting with a dash.
				out.one, out.dash = true, true
				if len(p.Parts) > 0 {
					l, ok := p.Parts[0].(*syntax.Lit)
					out.dash = !ok || l.Value == "" || strings.ContainsAny(l.Value[:1], `-\`)
				}
			}
		}
	}
	for i, p := range w.Parts {
		switch p := p.(type) {
		case *syntax.Lit:
			v := p.Value
			if i == 0 {
				if rest, ok := strings.CutPrefix(v, "~/"); ok {
					v, out.home = rest, true
				} else if strings.HasPrefix(v, "=") {
					return liftWord{one: out.one}
				}
			}
			for k := 0; k < len(v); k++ {
				if v[k] == '\\' {
					if k++; k == len(v) || v[k] == '\n' {
						return liftWord{}
					}
					out.escaped = true
				} else if strings.IndexByte("*?[]"+shellRead, v[k]) >= 0 {
					return liftWord{}
				}
				b.WriteByte(v[k])
			}
		case *syntax.SglQuoted:
			if p.Dollar {
				return liftWord{}
			}
			b.WriteString(p.Value)
		case *syntax.DblQuoted:
			if p.Dollar {
				return liftWord{}
			}
			for _, q := range p.Parts {
				l, ok := q.(*syntax.Lit)
				if !ok || strings.Contains(l.Value, "\\") {
					return liftWord{one: out.one, dash: out.dash}
				}
				b.WriteString(l.Value)
			}
		default:
			return liftWord{}
		}
	}
	out.fixed, out.text = true, b.String()
	return out
}

// readsCode reports whether w holds an unquoted parenthesis, which zsh may
// read as a glob qualifier that runs code.
func readsCode(w *syntax.Word) bool {
	for _, p := range w.Parts {
		switch p := p.(type) {
		case *syntax.Lit:
			if strings.ContainsAny(p.Value, "()") {
				return true
			}
		case *syntax.SglQuoted, *syntax.DblQuoted, *syntax.ParamExp, *syntax.BraceExp:
		default:
			return true
		}
	}
	return false
}

// holdsBrace reports whether w holds an unquoted brace.
func holdsBrace(w *syntax.Word) bool {
	for _, p := range w.Parts {
		if l, ok := p.(*syntax.Lit); ok && strings.Contains(l.Value, "{") {
			return true
		}
	}
	return false
}

// oneField reports whether a double-quoted word made of parts is one word
// whatever its variables hold: each is a plain $X or ${X}, and not $@.
func oneField(parts []syntax.WordPart) bool {
	for _, p := range parts {
		switch x := p.(type) {
		case *syntax.Lit:
		case *syntax.ParamExp:
			if x.Param == nil || x.Param.Value == "@" || x.Index != nil {
				return false
			}
			// ${X} with nothing else between the braces.
			if !x.Short && (x.Param.Pos().Offset() != x.Dollar.Offset()+2 || x.Rbrace.Offset() != x.Param.End().Offset()) {
				return false
			}
		default:
			return false
		}
	}
	return true
}
