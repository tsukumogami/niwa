package shellops

import (
	"path"
	"reflect"
	"regexp"
	"slices"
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
	// line starts in. It is as the line's cd commands give it, not cleaned.
	Dir string
	// Home: the word started with an unquoted ~/.
	Home bool
	// Names, for a copy's destination, are the names its sources get under
	// Path when Path is a directory, "" for one the line doesn't give.
	Names []string
	// Contents: a source ends in a slash, so a copy into the directory Path
	// may put what the source holds straight there.
	Contents bool
	// Entry: the command changes the name itself, so a link there is removed
	// or replaced and not followed.
	Entry bool
	// Up: a cd before the command has a .. in it, even where a later one, or
	// Path, starts from the root.
	Up bool
}

// LiftLine reads text as a line a role may lift a write on: one simple
// command from a closed list, with its redirects, or a redirect alone, after
// any number of literal "cd DIR &&" parts, as bash and zsh both parse it. It
// returns every path that command writes, or stop, the few words that say
// what kept the line off the list.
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
	ran, several := 0, stopSeveral
	for _, c := range res.Commands {
		if len(c.Argv) > 0 && c.Argv[0] != "cd" {
			if ran++; ran == 1 && c.Argv[0] == "mkdir" {
				several = stopMkdir
			}
		}
	}
	if ran > 1 {
		return nil, several
	}
	for i, lang := range []syntax.LangVariant{syntax.LangZsh, syntax.LangBash} {
		f, err := parse(text, lang)
		if err != nil {
			return nil, "a line niwa can't read"
		}
		if len(f.Stmts) != 1 {
			return nil, several
		}
		l := liftLine{dir: "."}
		if stop := l.stmt(f.Stmts[0]); stop == stopSeveral {
			return nil, several
		} else if stop != "" {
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
	stopMkdir   = "more than one command (run mkdir on its own first)"
	stopSubst   = "a substitution"
	stopVar     = "a variable other than $X or ${X}"
	stopGlob    = "a glob (name the files)"
	stopWord    = "a target not spelled out"
	stopSource  = "a source not spelled out"
	stopWrites  = "a second write"
	stopForm    = "a form not on the list"
	stopFormat  = "a printf format other than %s, %b, %q or %%"
	stopDash    = "no -- (put -- before the variable)"
)

// liftLine reads one parse of a line.
type liftLine struct {
	// dir is the directory the next command runs in, and up says a cd there
	// has a .. in it.
	dir string
	up  bool
	// entry is the command's own (see liftCommand).
	entry   bool
	targets []LiftTarget
}

func (l *liftLine) stmt(s *syntax.Stmt) string {
	if !foreground(s) {
		return stopSeveral
	}
	switch cmd := s.Cmd.(type) {
	case nil:
		if stop := plainWords(s); stop != "" {
			return stop
		}
		return l.redirect(s.Redirs)
	case *syntax.CallExpr:
		if len(cmd.Assigns) > 0 {
			return "an assignment"
		}
		if stop := plainWords(s); stop != "" {
			return stop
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

// leads reports whether s is made only of literal cd commands joined by &&,
// and follows them.
func (l *liftLine) leads(s *syntax.Stmt) bool {
	if !foreground(s) || len(s.Redirs) > 0 {
		return false
	}
	switch cmd := s.Cmd.(type) {
	case *syntax.BinaryCmd:
		return cmd.Op == syntax.AndStmt && l.leads(cmd.X) && l.leads(cmd.Y)
	case *syntax.CallExpr:
		if len(cmd.Assigns) > 0 || len(cmd.Args) != 2 {
			return false
		}
		name, named := literalWord(cmd.Args[0])
		dir, ok := literalWord(cmd.Args[1])
		if !named || name != "cd" || !ok || dir == "" || strings.HasPrefix(dir, "-") {
			return false
		}
		l.dir = under(l.dir, dir)
		l.up = l.up || slices.Contains(strings.Split(dir, "/"), "..")
		return true
	}
	return false
}

// under is p read from dir. It isn't cleaned, so a .. in it stays there for
// the caller to see.
func under(dir, p string) string {
	if path.IsAbs(p) {
		return p
	}
	return strings.TrimSuffix(dir, "/") + "/" + p
}

// plainWords returns what stops a lift when something in s may run a command
// or assign a variable while its words are read, here documents included: a
// substitution, or a variable in any form but a plain $X or ${X}, since a
// shell may run code to work out the rest of one.
func plainWords(s *syntax.Stmt) string {
	stop := ""
	syntax.Walk(s, func(n syntax.Node) bool {
		switch x := n.(type) {
		case *syntax.CmdSubst, *syntax.ProcSubst, *syntax.ArithmExp:
			stop = stopSubst
		case *syntax.Word:
			if !plainParams(x.Parts) {
				stop = stopVar
			}
		case *syntax.DblQuoted:
			if !plainParams(x.Parts) {
				stop = stopVar
			}
		}
		return stop == ""
	})
	return stop
}

// plainParams reports whether every variable among parts is a plain $X or
// ${X}, and none is followed by text zsh reads as its subscript or modifier
// ($X[1], $X:h).
func plainParams(parts []syntax.WordPart) bool {
	for i, p := range parts {
		x, ok := p.(*syntax.ParamExp)
		if !ok {
			continue
		}
		if !plainParam(x) {
			return false
		}
		if i+1 == len(parts) || !x.Short {
			continue
		}
		l, ok := parts[i+1].(*syntax.Lit)
		if !ok {
			continue
		}
		if strings.HasPrefix(l.Value, "[") || len(l.Value) > 1 && l.Value[0] == ':' && (l.Value[1] == '&' || l.Value[1]|0x20 >= 'a' && l.Value[1]|0x20 <= 'z') {
			return false
		}
	}
	return true
}

// plainParam reports whether x is $X or ${X}, with nothing else between the
// braces.
func plainParam(x *syntax.ParamExp) bool {
	if x.Param == nil || x.Index != nil {
		return false
	}
	if x.Short {
		return x.Param.Pos().Offset() == x.Dollar.Offset()+1 && x.End().Offset() == x.Param.End().Offset()
	}
	return x.Param.Pos().Offset() == x.Dollar.Offset()+2 && x.Rbrace.Offset() == x.Param.End().Offset()
}

// liftCommand is how a listed program is read.
type liftCommand struct {
	// flags are the options it may carry: single letters, none taking a
	// value, before its operands.
	flags string
	// mode: the first operand is a mode (chmod). copies: the last operand is
	// the destination of the others.
	mode, copies bool
	// entry: it removes or replaces the name it's given, so a link there isn't
	// followed.
	entry bool
	// recursive are the flags that copy directories or keep links, so they
	// are for one source only. value is a flag that takes the next word.
	recursive, value string
}

// liftCommands are the programs a role lifts a write by, each under this
// name only.
var liftCommands = map[string]liftCommand{
	"tee":     {flags: "a"},
	"touch":   {},
	"mkdir":   {flags: "p"},
	"rm":      {flags: "frR", entry: true},
	"rmdir":   {entry: true},
	"chmod":   {flags: "R", mode: true},
	"cp":      {flags: "pfvrRa", copies: true, recursive: "rRa"},
	"mv":      {flags: "fv", copies: true, entry: true},
	"install": {flags: "vm", copies: true, entry: true, value: "m"},
	"ln":      {flags: "sfv", copies: true, entry: true},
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

// dashMode is a mode that starts with a dash, which chmod reads as one and
// niwa's list as options.
var dashMode = regexp.MustCompile(`^-[rwxXst]{1,6}$`)

// printfFormat is a format whose only conversions are %s, %b, %q and %%.
var printfFormat = regexp.MustCompile(`^([^%]|%[sbq%])*$`)

func (l *liftLine) call(args []*syntax.Word, rs []*syntax.Redirect) string {
	name := args[0].Lit()
	if liftRedirects[name] {
		for i, w := range args[1:] {
			if readsCode(w) {
				return stopForm
			}
			if name != "printf" || i > 0 {
				continue
			}
			// printf -v assigns a variable, and zsh works out a number an
			// argument gives as arithmetic, which may run code.
			v, ok := formatWord(w)
			if ok && strings.HasPrefix(v, "-") {
				return stopForm
			}
			if !ok || !printfFormat.MatchString(v) {
				return stopFormat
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
	l.entry = c.entry
	operands, seen, ended, stop := c.options(name, args[1:])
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
		if s.glob {
			return stopGlob
		}
		if !s.fixed {
			return stopWord
		}
		l.targets = append(l.targets, l.target(s))
	}
	return ""
}

// options splits the args of the program name into the options before the
// operands, each letter one of c's, and the operands. seen holds the letters
// given, and ended says whether -- came before the operands.
func (c liftCommand) options(name string, args []*syntax.Word) (operands []*syntax.Word, seen string, ended bool, stop string) {
	i := 0
	for ; i < len(args); i++ {
		v, ok := literalWord(args[i])
		if !ok || !strings.HasPrefix(v, "-") || v == "-" {
			break
		}
		if v == "--" {
			return args[i+1:], seen, true, ""
		}
		if c.mode && dashMode.MatchString(v) {
			return nil, "", false, "the mode " + v + " (write chmod a" + v + ")"
		}
		for k := 1; k < len(v); k++ {
			if strings.IndexByte(c.flags, v[k]) < 0 {
				return nil, "", false, shownOption(name, v, k)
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
		if s := readWord(w); s.fixed && !s.home && strings.HasPrefix(s.text, "-") {
			return nil, "", false, "an option after an operand"
		}
	}
	return args[i:], seen, false, ""
}

// copy reads a copy's operands: one or more sources and a destination. It
// takes only the forms that can't write one file through a link made for
// another: the sources are one fixed or one quoted word, or several fixed
// words, no two of one name. Several may not be copied recursively. What mv
// moves is removed from where it was, so its sources are targets too.
func (l *liftLine) copy(name string, c liftCommand, operands []*syntax.Word, seen string, ended bool) string {
	if len(operands) < 2 {
		return stopForm
	}
	for _, w := range operands {
		if readWord(w).glob {
			return stopGlob
		}
	}
	dest := readWord(operands[len(operands)-1])
	if !dest.fixed || dest.text == "" {
		return stopWord
	}
	to := l.target(dest)
	words := operands[:len(operands)-1]
	several := len(words) > 1
	names := map[string]bool{}
	for _, w := range words {
		s := readWord(w)
		if s.one && !s.fixed && !several && name != "mv" {
			// "$SRC", one file whichever it is, unless it holds an option.
			if s.dash && !ended {
				return stopDash
			}
			to.Names = append(to.Names, "")
			continue
		}
		if !s.fixed {
			return stopSource
		}
		if several {
			if strings.ContainsAny(seen, c.recursive) {
				return "-R, -r or -a with several files"
			}
			// ln makes links, so it takes one source.
			if name == "ln" {
				return "several files to link"
			}
			// A name that isn't plain ASCII may be another's to the file
			// system though the two fold apart here.
			n := foldName(path.Base(s.text))
			if names[n] || strings.ContainsFunc(n, func(r rune) bool { return r >= utf8.RuneSelf }) {
				return "files that may share a name"
			}
			names[n] = true
		}
		if name == "mv" {
			l.targets = append(l.targets, l.target(s))
		}
		to.Names = append(to.Names, path.Base(s.text))
		to.Contents = to.Contents || strings.HasSuffix(s.text, "/")
	}
	l.targets = append(l.targets, to)
	return ""
}

func (l *liftLine) target(s liftWord) LiftTarget {
	return LiftTarget{Path: s.text, Dir: l.dir, Home: s.home, Entry: l.entry, Up: l.up}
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
		if s.glob {
			return stopGlob
		}
		if !s.fixed || s.text == "" {
			return stopWord
		}
		l.targets = append(l.targets, l.target(s))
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

// shownOption names the option of the program name at letter k of the word v,
// with nothing that may be a value: a letter after the first may be part of
// one, and so may a long name that isn't in copyLongOptions. A program that
// table leaves out has none niwa could tell from another.
func shownOption(name, v string, k int) string {
	if strings.HasPrefix(v, "--") {
		if _, listed := copyLongOptions[name]; !listed {
			return "a long option"
		}
		long, _, _ := strings.Cut(v, "=")
		if known := copyLongOption(name, long); known != "" {
			return "the option " + known
		}
		return "a long option niwa doesn't know"
	}
	if k > 1 {
		return "an option in " + v[:2] + "…"
	}
	return "the option " + clip(v[:2])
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

// formatWord is literalWord for printf's format, which may also be one
// double-quoted word of literal text with backslashes in it. They stay in
// the text returned: a shell drops one only before $, `, " or \, so the
// conversions and a leading dash read the same with it there.
func formatWord(w *syntax.Word) (string, bool) {
	if len(w.Parts) == 1 {
		if p, ok := w.Parts[0].(*syntax.DblQuoted); ok && !p.Dollar {
			var b strings.Builder
			for _, q := range p.Parts {
				l, ok := q.(*syntax.Lit)
				if !ok {
					return "", false
				}
				b.WriteString(l.Value)
			}
			return b.String(), true
		}
	}
	return literalWord(w)
}

// liftWord is one word of a lifted line.
type liftWord struct {
	// text is the word's value where fixed says it is known, after ~/ when
	// home is set.
	text string
	// fixed: the word is text, whatever the shell holds. home: it started
	// with an unquoted ~/. escaped: a backslash quoted part of it. glob: the
	// word holds an unquoted *, ? or [, which a shell may expand. one: the word is one word, whatever its variables hold ("$SRC"). dash:
	// that word's first character could be a dash.
	fixed, home, escaped, glob, one, dash bool
}

// shellRead are the characters, besides a glob's, that a shell may
// read as more than themselves in an unquoted word.
const shellRead = "{}()~^#"

func readWord(w *syntax.Word) liftWord {
	var b strings.Builder
	var out liftWord
	if len(w.Parts) == 0 {
		return liftWord{}
	}
	if holdsGlob(w) {
		return liftWord{glob: true}
	}
	if len(w.Parts) == 1 {
		if p, ok := w.Parts[0].(*syntax.DblQuoted); ok && !p.Dollar && oneField(p.Parts) {
			// A backslash may join a line starting with a dash.
			out.one, out.dash = true, true
			if len(p.Parts) > 0 {
				l, ok := p.Parts[0].(*syntax.Lit)
				out.dash = !ok || l.Value == "" || strings.ContainsAny(l.Value[:1], `-\`)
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

// holdsGlob reports whether w holds an unquoted *, ? or [.
func holdsGlob(w *syntax.Word) bool {
	for _, p := range w.Parts {
		l, ok := p.(*syntax.Lit)
		if !ok {
			continue
		}
		for k := 0; k < len(l.Value); k++ {
			if l.Value[k] == '\\' {
				k++
			} else if strings.IndexByte("*?[", l.Value[k]) >= 0 {
				return true
			}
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
			if !plainParam(x) || x.Param.Value == "@" {
				return false
			}
		default:
			return false
		}
	}
	return true
}
