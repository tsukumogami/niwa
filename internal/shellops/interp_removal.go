package shellops

import (
	"regexp"
	"strings"
)

// removalVia is the via the path words of code in family are recorded with:
// ViaInterpreterRemoval when the code makes a qualified removal or rename
// call (removalCall), and ViaInterpreterCode otherwise. The gate counts a
// bare directory word only under the first.
func removalVia(family, code string) string {
	if removalCall(family, code) {
		return ViaInterpreterRemoval
	}
	return ViaInterpreterCode
}

// Qualified removal and rename calls, matched on the code with its strings
// and comments blanked (blankStrings), so a method or a word that only shares
// a name (l.remove, 'x'.replace, h.delete, delete o.a, move = 1, a string
// saying "remove") doesn't match.
var (
	// Python: os. and shutil., under their own names or an alias; a name
	// from os or shutil imported on its own; a pathlib Path, or a name
	// bound from one, followed by a removal or rename method.
	pyModCall    = regexp.MustCompile(`\b(?:os|shutil)\s*\.\s*(?:remove|unlink|rmdir|removedirs|rename|renames|replace|rmtree|move)\s*\(`)
	pyModAlias   = regexp.MustCompile(`\bimport\s+(?:os|shutil)\s+as\s+([A-Za-z_]\w*)`)
	pyFromImport = regexp.MustCompile(`\bfrom\s+(?:os|shutil)\s+import\s+\(?([\w\s,]+)`)
	pyPathCall   = regexp.MustCompile(`\b(?:pathlib\s*\.\s*)?Path\s*\(`)
	pyPathBound  = regexp.MustCompile(`\b([A-Za-z_]\w*)\s*=\s*(?:pathlib\s*\.\s*)?Path\s*\(`)
	pyPathMethod = regexp.MustCompile(`^\s*\.\s*(?:unlink|rmdir|rename|replace)\s*\(`)
	pyModNames   = names("remove", "unlink", "rmdir", "removedirs", "rename", "renames", "replace", "rmtree", "move")

	// Node: fs. and fsPromises. (fs.promises. too), require('fs') called
	// directly, a name bound from require or import of fs, and a name
	// destructured from it.
	jsFsCall      = regexp.MustCompile(`\b(?:fs|fsPromises|fs\s*\.\s*promises)\s*\.\s*(?:rm|rmSync|rmdir|rmdirSync|unlink|unlinkSync|rename|renameSync)\s*\(`)
	jsRequireCall = regexp.MustCompile(`\brequire\s*\(\s*['"](?:node:)?fs(?:/promises)?['"]\s*\)\s*\.\s*(?:rm|rmSync|rmdir|rmdirSync|unlink|unlinkSync|rename|renameSync)\s*\(`)
	jsFsAlias     = regexp.MustCompile(`\b(?:const|let|var)\s+([A-Za-z_$][\w$]*)\s*=\s*require\s*\(\s*['"](?:node:)?fs(?:/promises)?['"]\s*\)|\bimport\s+(?:\*\s+as\s+)?([A-Za-z_$][\w$]*)\s+from\s+['"](?:node:)?fs(?:/promises)?['"]`)
	jsFsPicked    = regexp.MustCompile(`\{([^}]*)\}\s*=\s*require\s*\(\s*['"](?:node:)?fs(?:/promises)?['"]\s*\)|\bimport\s*\{([^}]*)\}\s*from\s*['"](?:node:)?fs(?:/promises)?['"]`)
	jsFsNames     = names("rm", "rmSync", "rmdir", "rmdirSync", "unlink", "unlinkSync", "rename", "renameSync")

	// Ruby: FileUtils' removals and mv, File's and Dir's.
	rbCall = regexp.MustCompile(`\bFileUtils\s*(?:\.|::)\s*(?:rm|rm_r|rm_rf|rm_f|mv|remove_\w+)\b|\bFile\s*(?:\.|::)\s*(?:delete|unlink|rename)\b|\bDir\s*(?:\.|::)\s*(?:rmdir|delete|unlink)\b`)

	// Perl's builtins and File::Path's, called with or without parens; PHP's
	// functions; Lua's os.
	plCall  = regexp.MustCompile(`\b(?:unlink|rmdir|rename|remove_tree|rmtree)\b`)
	phpCall = regexp.MustCompile(`\b(?:unlink|rmdir|rename)\s*\(`)
	luaCall = regexp.MustCompile(`\bos\s*\.\s*(?:remove|rename)\s*\(`)

	// rm or mv as a process's first word: the first quoted element of a
	// list or call (['rm', ...], system('mv', ...)), the start of a string
	// handed to system, os.system, subprocess, exec and the like, or of a
	// backtick or qx string. Read on the code as written, strings and all.
	argvFirst  = regexp.MustCompile(`[\[(]\s*['"](?:rm|mv)['"]\s*[,\])]`)
	shellStart = regexp.MustCompile(`\b(?:system|popen|exec|execSync|spawn|spawnSync|run|call|check_call|check_output|Popen|getoutput|getstatusoutput|shell_exec|passthru|proc_open)\s*\(\s*\[?\s*['"]\s*(?:rm|mv)\s`)
	execStart  = regexp.MustCompile("(?:`|\\bqx\\s*\\W)\\s*(?:rm|mv)\\s")
)

func names(ns ...string) map[string]bool {
	m := map[string]bool{}
	for _, n := range ns {
		m[n] = true
	}
	return m
}

// removalCall reports whether code in family makes a qualified call that
// removes or renames a file or a directory.
func removalCall(family, code string) bool {
	found, _ := removalScan(family, code)
	return found
}

// removalWords returns the quoted ., .. and plain words (quotedDirWord) that
// code in family's qualified removal or rename calls take as whole
// arguments: a string standing as an argument of the call itself (or as an
// element of a list given as one), the string a pathlib Path(...) receiving
// the call is made from, an element after a quoted argv rm or mv, and a word
// after rm or mv at the start of a string handed to a shell. A string nested
// in another expression in the call (f.split('.')) or anywhere outside it
// doesn't count.
func removalWords(family, code string) []string {
	_, words := removalScan(family, code)
	return words
}

// removalScan finds code's qualified removal and rename calls (the matches
// above, read on blankStrings' copy, whose offsets are the code's) and the
// words they take, as removalCall and removalWords answer.
func removalScan(family, code string) (bool, []string) {
	s := &removalScanner{code: code, bare: blankStrings(family, code), seen: map[string]bool{}}
	s.argv()
	switch family {
	case "python":
		s.python()
	case "js":
		s.js()
	case "ruby":
		s.calls(rbCall, nil)
		s.exec()
	case "perl":
		s.calls(plCall, perlNotCall)
		s.exec()
	case "php":
		s.calls(phpCall, methodOrVar)
		s.exec()
	case "lua":
		s.calls(luaCall, nil)
	}
	return s.found, s.words
}

type removalScanner struct {
	code, bare string
	found      bool
	words      []string
	seen       map[string]bool
}

func (s *removalScanner) word(w string) {
	if quotedDirWord.MatchString(w) && !s.seen[w] {
		s.seen[w] = true
		s.words = append(s.words, w)
	}
}

// calls takes the arguments of each match of re on the blanked code that
// skip doesn't rule out; a match ends at the call's ( or its name.
func (s *removalScanner) calls(re *regexp.Regexp, skip func(bare string, loc []int) bool) {
	for _, loc := range re.FindAllStringIndex(s.bare, -1) {
		if skip == nil || !skip(s.bare, loc) {
			s.after(loc[1])
		}
	}
}

// after takes the arguments of a call whose name, or its (, ends at i: up to
// the matching ), or for a call made without parentheses (Ruby, Perl), up
// to the end of the statement.
func (s *removalScanner) after(i int) {
	if i > 0 && s.bare[i-1] == '(' {
		s.args(i, s.closeOf(i, '(', ')'))
		return
	}
	j := i
	for j < len(s.bare) && (s.bare[j] == ' ' || s.bare[j] == '\t') {
		j++
	}
	if j < len(s.bare) && s.bare[j] == '(' {
		s.args(j+1, s.closeOf(j+1, '(', ')'))
		return
	}
	end, depth := j, 0
	for ; end < len(s.bare); end++ {
		c := s.bare[end]
		if depth == 0 && (c == ';' || c == '\n' || c == ')' || c == '}') {
			break
		}
		switch c {
		case '(', '{':
			depth++
		case ')', '}':
			depth--
		}
	}
	s.args(j, end)
}

// closeOf returns the index of the close that matches the open before i on
// the blanked code, or the code's end.
func (s *removalScanner) closeOf(i int, open, close byte) int {
	depth := 1
	for j := i; j < len(s.bare); j++ {
		switch s.bare[j] {
		case open:
			depth++
		case close:
			depth--
			if depth == 0 {
				return j
			}
		}
	}
	return len(s.bare)
}

// args marks a qualified call and takes each whole argument in code[from:to]
// that is a quoted word: the arguments split at the commas and brackets the
// call's own level holds, so a list's elements count and a string inside a
// nested call or expression doesn't.
func (s *removalScanner) args(from, to int) {
	s.found = true
	to = min(to, len(s.bare))
	depth, start := 0, from
	for j := from; j <= to; j++ {
		if j == to || depth == 0 && strings.IndexByte(",[]", s.bare[j]) >= 0 {
			if start < j {
				s.arg(s.code[start:j])
			}
			start = j + 1
			continue
		}
		switch s.bare[j] {
		case '(', '{':
			depth++
		case ')', '}':
			depth--
		}
	}
}

// keywordArg is a Python or Ruby keyword argument's name, before its value.
var keywordArg = regexp.MustCompile(`^[A-Za-z_]\w*\s*[=:]\s*`)

// arg takes one argument when it is a quoted word and nothing else, after a
// keyword's name and a Python string prefix.
func (s *removalScanner) arg(a string) {
	t := strings.TrimSpace(a)
	if m := keywordArg.FindString(t); m != "" && !strings.HasPrefix(t[len(m):], "=") && !strings.HasPrefix(t[len(m):], ":") {
		t = t[len(m):]
	}
	if len(t) > 2 && strings.IndexByte("rRbBuU", t[0]) >= 0 && (t[1] == '\'' || t[1] == '"') {
		t = t[1:]
	}
	if len(t) >= 2 && strings.IndexByte("'\"`", t[0]) >= 0 && t[len(t)-1] == t[0] {
		s.word(t[1 : len(t)-1])
	}
}

// argv takes the elements after a quoted argv rm or mv, read on the code as
// written: ['rm', '-rf', 'repo'] or system('mv', 'tests', ...).
func (s *removalScanner) argv() {
	for _, loc := range argvFirst.FindAllStringIndex(s.code, -1) {
		open, close := byte('('), byte(')')
		if s.code[loc[0]] == '[' {
			open, close = '[', ']'
		}
		s.args(loc[1]-1, s.closeOf(loc[0]+1, open, close))
	}
	for _, loc := range shellStart.FindAllStringIndex(s.code, -1) {
		q := strings.LastIndexAny(s.code[loc[0]:loc[1]], `'"`)
		s.shellWords(loc[1], s.code[loc[0]+q])
	}
}

// exec takes the words after rm or mv at the start of a backtick or qx
// string.
func (s *removalScanner) exec() {
	pairs := map[byte]byte{'(': ')', '[': ']', '{': '}', '<': '>'}
	for _, loc := range execStart.FindAllStringIndex(s.code, -1) {
		m := s.code[loc[0]:loc[1]]
		delim := byte('`')
		if m[0] != '`' {
			d := strings.TrimLeft(m[2:], " \t")
			delim = d[0]
			if c, ok := pairs[delim]; ok {
				delim = c
			}
		}
		s.shellWords(loc[1], delim)
	}
}

// shellWords marks a qualified call and takes the words of the shell line
// from i, just past rm or mv, to the closing quote: each that isn't an
// option, up to the first shell operator.
func (s *removalScanner) shellWords(i int, quote byte) {
	s.found = true
	end := i
	for end < len(s.code) && s.code[end] != quote {
		if s.code[end] == '\\' {
			end++
		}
		end++
	}
	for _, w := range strings.Fields(s.code[i:min(end, len(s.code))]) {
		if strings.ContainsAny(w, ";&|<>") {
			break
		}
		if !strings.HasPrefix(w, "-") {
			s.word(strings.Trim(w, `'"`))
		}
	}
}

func (s *removalScanner) python() {
	s.calls(pyModCall, nil)
	for _, m := range pyModAlias.FindAllStringSubmatch(s.bare, -1) {
		s.calls(regexp.MustCompile(`(?:^|[^\w.])`+regexp.QuoteMeta(m[1])+`\s*\.\s*(?:remove|unlink|rmdir|removedirs|rename|renames|replace|rmtree|move)\s*\(`), nil)
	}
	for _, m := range pyFromImport.FindAllStringSubmatch(s.bare, -1) {
		for _, n := range importedNames(m[1], " as ", pyModNames) {
			s.calls(bareCallRe(n), nil)
		}
	}
	for _, loc := range pyPathCall.FindAllStringIndex(s.bare, -1) {
		end := closingParen(s.bare, loc[1])
		if end <= 0 {
			continue
		}
		if m := pyPathMethod.FindStringIndex(s.bare[end:]); m != nil {
			s.args(loc[1], end-1)
			s.after(end + m[1])
		}
	}
	for _, m := range pyPathBound.FindAllStringSubmatch(s.bare, -1) {
		s.calls(regexp.MustCompile(`(?:^|[^\w.])`+regexp.QuoteMeta(m[1])+`\s*\.\s*(?:unlink|rmdir|rename|replace)\s*\(`), nil)
	}
}

func (s *removalScanner) js() {
	s.calls(jsFsCall, nil)
	// require('fs') holds a string, which the blanked copy has lost, so it
	// is matched on the code; the offsets are the same.
	for _, loc := range jsRequireCall.FindAllStringIndex(s.code, -1) {
		s.after(loc[1])
	}
	for _, m := range jsFsAlias.FindAllStringSubmatch(s.code, -1) {
		alias := m[1] + m[2]
		s.calls(regexp.MustCompile(`(?:^|[^\w.$])`+regexp.QuoteMeta(alias)+`\s*\.\s*(?:promises\s*\.\s*)?(?:rm|rmSync|rmdir|rmdirSync|unlink|unlinkSync|rename|renameSync)\s*\(`), nil)
	}
	for _, m := range jsFsPicked.FindAllStringSubmatch(s.code, -1) {
		list := strings.ReplaceAll(m[1]+m[2], ":", " as ")
		for _, n := range importedNames(list, " as ", jsFsNames) {
			s.calls(bareCallRe(n), nil)
		}
	}
}

// perlNotCall rules out a builtin or File::Path name that isn't a call: a
// method (->unlink), a variable ($unlink), a hash key (unlink => 1) or
// another package's sub.
func perlNotCall(bare string, loc []int) bool {
	before := strings.TrimRight(bare[:loc[0]], " \t")
	for _, suf := range []string{"->", "$", "@", "%", "&", "{"} {
		if strings.HasSuffix(before, suf) {
			return true
		}
	}
	if strings.HasSuffix(before, "::") && !strings.HasSuffix(before, "File::Path::") {
		return true
	}
	return strings.HasPrefix(strings.TrimLeft(bare[loc[1]:], " \t"), "=>")
}

// methodOrVar rules out a name reached as a method or static call (->name,
// ::name) or a variable ($name).
func methodOrVar(bare string, loc []int) bool {
	before := strings.TrimRight(bare[:loc[0]], " \t")
	return strings.HasSuffix(before, "->") || strings.HasSuffix(before, "::") || strings.HasSuffix(before, "$")
}

// importedNames returns the names a comma-separated import list binds for
// the names in want: each item's own name, or its alias after sep.
func importedNames(list, sep string, want map[string]bool) []string {
	var out []string
	for _, item := range strings.Split(list, ",") {
		item = strings.TrimSpace(item)
		name, alias, ok := strings.Cut(item, sep)
		name = strings.TrimSpace(name)
		if !want[name] {
			continue
		}
		if ok {
			name = strings.TrimSpace(alias)
		}
		if identRe.MatchString(name) && identRe.FindString(name) == name {
			out = append(out, name)
		}
	}
	return out
}

// bareCallRe matches a call of name on its own, not as a method or
// property, up to its (.
func bareCallRe(name string) *regexp.Regexp {
	return regexp.MustCompile(`(?:^|[^\w.$])` + regexp.QuoteMeta(name) + `\s*\(`)
}

// closingParen returns the index just past the ) that closes the ( before
// i, or -1.
func closingParen(s string, i int) int {
	depth := 1
	for j := i; j < len(s); j++ {
		switch s[j] {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return j + 1
			}
		}
	}
	return -1
}

// blankStrings returns code with its comments and the contents of its
// strings replaced by spaces, the quotes kept, by the family's lexSpec. A
// string whose contents are code (a Python f-string, Ruby's "#{}", Perl's
// "@{[]}", a JS template) is kept as it is.
func blankStrings(family, code string) string {
	spec := lexSpecs[family]
	b := []byte(code)
	blank := func(from, to int) {
		for k := from; k < to && k < len(b); k++ {
			if b[k] != '\n' {
				b[k] = ' '
			}
		}
	}
	n := len(code)
	i := 0
outer:
	for i < n {
		if spec.longBr && strings.HasPrefix(code[i:], "--[[") {
			j := strings.Index(code[i+4:], "]]")
			if j < 0 {
				blank(i, n)
				break
			}
			blank(i, i+4+j+2)
			i += 4 + j + 2
			continue
		}
		for _, lc := range spec.line {
			if strings.HasPrefix(code[i:], lc) {
				j := i
				for j < n && code[j] != '\n' {
					j++
				}
				blank(i, j)
				i = j
				continue outer
			}
		}
		for k, bo := range spec.blockOpen {
			if strings.HasPrefix(code[i:], bo) {
				j := strings.Index(code[i+len(bo):], spec.blockClose[k])
				if j < 0 {
					blank(i, n)
					break outer
				}
				end := i + len(bo) + j + len(spec.blockClose[k])
				blank(i, end)
				i = end
				continue outer
			}
		}
		if spec.longBr && strings.HasPrefix(code[i:], "[[") {
			j := strings.Index(code[i+2:], "]]")
			if j < 0 {
				blank(i+2, n)
				break
			}
			blank(i+2, i+2+j)
			i += 2 + j + 2
			continue
		}
		fstr := family == "python" && i > 0 && (code[i-1] == 'f' || code[i-1] == 'F')
		if spec.triple && (strings.HasPrefix(code[i:], `"""`) || strings.HasPrefix(code[i:], `'''`)) {
			j := strings.Index(code[i+3:], code[i:i+3])
			end := n
			if j >= 0 {
				end = i + 3 + j
			}
			if !fstr {
				blank(i+3, end)
			}
			i = end + 3
			continue
		}
		ch := code[i]
		if strings.IndexByte(spec.quotes, ch) >= 0 {
			j := i + 1
			for j < n && code[j] != ch {
				if code[j] == '\\' && j+1 < n {
					j += 2
					continue
				}
				if code[j] == '\n' && family == "python" {
					break
				}
				j++
			}
			body := code[i+1 : min(j, n)]
			keep := fstr || family == "ruby" && ch == '"' && strings.Contains(body, "#{") || family == "perl" && ch == '"' && strings.Contains(body, "@{[")
			if !keep {
				blank(i+1, j)
			}
			i = j + 1
			continue
		}
		i++
	}
	return string(b)
}

// quotedDirWord matches a quoted word with no slash that could name a
// directory under the working directory: a name of letters, digits, ., _
// and -, not starting with -, or . and .. themselves.
var quotedDirWord = regexp.MustCompile(`^(?:\.|\.\.|[A-Za-z0-9_][A-Za-z0-9._-]*)$`)
