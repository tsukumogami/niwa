package shellops

import (
	"path"
	"strconv"
	"strings"
)

// Names built from string literals (#1471). interpreterPaths reads the
// words written whole in the code; builtNames adds the names code puts
// together from literals, which no word shows: a literal whose escapes
// spell the name ("\x2eclaude"), literals joined by the language's
// concatenation ('.cla' + 'ude/settings.json'), a path-join call's literal
// arguments (os.path.join('.claude', 'settings.json'), File.join,
// Path('.claude', 'settings.json')), and a separator join of a literal list
// ('/'.join([...]), [...].join('/'), Perl's join and PHP's implode). A name
// any piece of which is a variable, a call or a formatted string isn't
// built, nor is one decoded at run time (bytes.fromhex, base64).

// builtTok is one token of the literal scan.
type builtTok struct {
	kind byte   // 's' literal, 'i' identifier, 'o' concatenation, 'p' punctuation
	val  string // the literal's value, the identifier, or the character
	esc  bool   // a literal whose value differs from its text (escapes)
}

// concatOps are each family's concatenation operators between literals;
// adjacent says two literals side by side join (Python, awk).
var concatOps = map[string]struct {
	ops      []string
	adjacent bool
}{
	"python": {ops: []string{"+"}, adjacent: true},
	"js":     {ops: []string{"+"}},
	"ruby":   {ops: []string{"+"}},
	"perl":   {ops: []string{"."}},
	"php":    {ops: []string{"."}},
	"lua":    {ops: []string{".."}},
	"awk":    {adjacent: true},
	"swift":  {ops: []string{"+"}},
}

// pathJoins are the calls whose literal arguments are joined with /, by
// family. Perl's join and PHP's join and implode take the separator first
// (sepJoins).
var pathJoins = map[string]map[string]bool{
	"python": opts("join", "joinpath", "Path", "PurePath", "PosixPath"),
	"js":     opts("join", "resolve"),
	"ruby":   opts("join"),
	"lua":    opts(),
}

var sepJoins = map[string]map[string]bool{
	"perl": opts("join"),
	"php":  opts("join", "implode"),
}

// builtNames returns the names code builds from literals, as listed above.
func builtNames(family, text string) []string {
	toks := builtTokens(family, text)
	var out []string
	add := func(s string) {
		if s != "" {
			out = append(out, s)
		}
	}
	for i := 0; i < len(toks); i++ {
		t := toks[i]
		switch t.kind {
		case 's':
			if i > 0 && (toks[i-1].kind == 'o' || toks[i-1].kind == 's' && concatOps[family].adjacent) {
				// The tail of a longer chain, read from its start.
				continue
			}
			v, n, ok := literalChain(family, toks, i)
			if ok && (n > 1 || t.esc) {
				add(v)
			}
			// 'sep'.join([...]): Python's separator join of a list.
			if family == "python" && ok && i+n+3 < len(toks) && toks[i+n].kind == 'p' && toks[i+n].val == "." &&
				toks[i+n+1].kind == 'i' && toks[i+n+1].val == "join" && toks[i+n+2].val == "(" {
				if items, ok := literalList(family, toks, i+n+3, "[", "]"); ok {
					add(strings.Join(items, v))
				}
			}
		case 'i':
			if i+1 >= len(toks) || toks[i+1].val != "(" {
				continue
			}
			if pathJoins[family][t.val] {
				if args, ok := literalArgs(family, toks, i+2); ok && len(args) > 1 {
					add(path.Join(args...))
				}
			}
			if sepJoins[family][t.val] {
				args, ok := literalArgs(family, toks, i+2)
				if !ok && family == "php" {
					// implode('/', [...])
					args, ok = phpImplode(family, toks, i+2)
				}
				if ok && len(args) > 2 {
					add(strings.Join(args[1:], args[0]))
				}
			}
		case 'p':
			// [...].join('sep'): JavaScript's and Ruby's separator join.
			if t.val != "[" || family != "js" && family != "ruby" {
				continue
			}
			items, ok := literalList(family, toks, i, "[", "]")
			if !ok {
				continue
			}
			j := i + 1 + 2*len(items)
			if j+4 < len(toks) && toks[j].val == "." && toks[j+1].val == "join" && toks[j+2].val == "(" {
				if sep, n, ok := literalChain(family, toks, j+3); ok && j+3+n < len(toks) && toks[j+3+n].val == ")" {
					add(strings.Join(items, sep))
				}
			}
		}
	}
	return out
}

// literalChain reads the literals joined by concatenation from toks[i]: its
// value, how many tokens it spans, and whether it is a chain at all. A chain
// whose last literal is followed by a method call or an index (.upper(),
// [0]) isn't a plain value.
func literalChain(family string, toks []builtTok, i int) (string, int, bool) {
	if i >= len(toks) || toks[i].kind != 's' {
		return "", 0, false
	}
	var b strings.Builder
	b.WriteString(toks[i].val)
	j := i + 1
	for j < len(toks) {
		switch {
		case toks[j].kind == 'o' && j+1 < len(toks) && toks[j+1].kind == 's':
			b.WriteString(toks[j+1].val)
			j += 2
			continue
		case toks[j].kind == 's' && concatOps[family].adjacent:
			b.WriteString(toks[j].val)
			j++
			continue
		case toks[j].kind == 'o':
			// Concatenated with something that isn't a literal.
			return "", 0, false
		}
		break
	}
	if j < len(toks) && toks[j].kind == 'p' && (toks[j].val == "[" || toks[j].val == "." && family != "python" && family != "js" && family != "ruby") {
		return "", 0, false
	}
	return b.String(), j - i, true
}

// literalArgs reads a call's arguments from toks[i], each a literal chain,
// up to the closing parenthesis.
func literalArgs(family string, toks []builtTok, i int) ([]string, bool) {
	var args []string
	for i < len(toks) {
		v, n, ok := literalChain(family, toks, i)
		if !ok {
			return nil, false
		}
		args = append(args, v)
		i += n
		if i >= len(toks) {
			return nil, false
		}
		switch toks[i].val {
		case ")":
			return args, true
		case ",":
			i++
		default:
			return nil, false
		}
	}
	return nil, false
}

// literalList reads a bracketed list of single literals at toks[i].
func literalList(family string, toks []builtTok, i int, open, close string) ([]string, bool) {
	if i >= len(toks) || toks[i].val != open {
		return nil, false
	}
	var items []string
	for j := i + 1; j+1 < len(toks); j += 2 {
		if toks[j].kind != 's' {
			return nil, false
		}
		items = append(items, toks[j].val)
		switch toks[j+1].val {
		case close:
			return items, true
		case ",":
		default:
			return nil, false
		}
	}
	return nil, false
}

// phpImplode reads implode('sep', [...]) from its first argument.
func phpImplode(family string, toks []builtTok, i int) ([]string, bool) {
	sep, n, ok := literalChain(family, toks, i)
	if !ok || i+n >= len(toks) || toks[i+n].val != "," {
		return nil, false
	}
	items, ok := literalList(family, toks, i+n+1, "[", "]")
	if !ok {
		return nil, false
	}
	return append([]string{sep}, items...), true
}

// builtTokens scans code for literals, identifiers, concatenation and the
// punctuation around calls, skipping comments as scanCode does. A literal
// with interpolation (an f-string's braces, Ruby's #{}, a $ in a Perl or
// PHP double-quoted string) is punctuation: its value isn't known.
func builtTokens(family, text string) []builtTok {
	spec := lexSpecs[family]
	ops := concatOps[family].ops
	var toks []builtTok
	n := len(text)
	isIdent := func(b byte) bool {
		return b == '_' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9'
	}
outer:
	for i := 0; i < n; {
		for _, lc := range spec.line {
			if strings.HasPrefix(text[i:], lc) && !(family == "lua" && strings.HasPrefix(text[i:], "--[[")) {
				for i < n && text[i] != '\n' {
					i++
				}
				continue outer
			}
		}
		for k, bo := range spec.blockOpen {
			if strings.HasPrefix(text[i:], bo) {
				j := strings.Index(text[i+len(bo):], spec.blockClose[k])
				if j < 0 {
					break outer
				}
				i += len(bo) + j + len(spec.blockClose[k])
				continue outer
			}
		}
		ch := text[i]
		if strings.IndexByte(spec.quotes, ch) >= 0 || family == "js" && ch == '`' {
			q := string(ch)
			if spec.triple && strings.HasPrefix(text[i:], strings.Repeat(q, 3)) {
				q = strings.Repeat(q, 3)
			}
			prefix := ""
			if len(toks) > 0 && toks[len(toks)-1].kind == 'i' && i > 0 && isIdent(text[i-1]) && family == "python" {
				// A string prefix: r, b, f, u and their pairs.
				if p := strings.ToLower(toks[len(toks)-1].val); len(p) <= 2 && strings.Trim(p, "rbfu") == "" {
					prefix = p
					toks = toks[:len(toks)-1]
				}
			}
			j := i + len(q)
			for j < n && !strings.HasPrefix(text[j:], q) {
				if text[j] == '\\' && j+1 < n {
					j++
				}
				j++
			}
			body := text[i+len(q) : min(j, n)]
			i = min(j+len(q), n)
			val, dynamic := literalValue(family, ch, prefix, body)
			if dynamic {
				toks = append(toks, builtTok{kind: 'p', val: "?"})
				continue
			}
			toks = append(toks, builtTok{kind: 's', val: val, esc: val != body})
			continue
		}
		for _, op := range ops {
			if strings.HasPrefix(text[i:], op) && !(op == "." && strings.HasPrefix(text[i:], "..")) && !(op == "+" && strings.HasPrefix(text[i:], "+=")) {
				toks = append(toks, builtTok{kind: 'o', val: op})
				i += len(op)
				continue outer
			}
		}
		switch {
		case ch == ' ' || ch == '\t' || ch == '\r' || ch == '\n' || ch == '\\' && i+1 < n && text[i+1] == '\n':
			i++
		case isIdent(ch) && !(ch >= '0' && ch <= '9'):
			j := i
			for j < n && isIdent(text[j]) {
				j++
			}
			toks = append(toks, builtTok{kind: 'i', val: text[i:j]})
			i = j
		case ch == '$' || ch == '@':
			// A Perl, PHP or Ruby variable: its name isn't a call.
			j := i + 1
			for j < n && isIdent(text[j]) {
				j++
			}
			toks = append(toks, builtTok{kind: 'p', val: "$"})
			i = j
		default:
			toks = append(toks, builtTok{kind: 'p', val: string(ch)})
			i++
		}
	}
	return toks
}

// literalValue decodes a literal's body as its family reads it, and says
// whether its value depends on run time (interpolation).
func literalValue(family string, quote byte, prefix, body string) (string, bool) {
	switch {
	case strings.Contains(prefix, "f") && strings.Contains(body, "{"):
		return "", true
	case family == "js" && quote == '`' && strings.Contains(body, "${"):
		return "", true
	case family == "ruby" && quote == '"' && strings.Contains(body, "#{"):
		return "", true
	case (family == "perl" || family == "php") && quote == '"' && strings.ContainsAny(body, "$@"):
		return "", true
	}
	raw := strings.Contains(prefix, "r") || quote == '\'' && (family == "perl" || family == "ruby" || family == "php")
	if raw {
		if quote == '\'' && !strings.Contains(prefix, "r") {
			// Only \\ and \' are escapes here.
			return strings.NewReplacer(`\\`, `\`, `\'`, `'`).Replace(body), false
		}
		return body, false
	}
	return unescapeLiteral(family, body), false
}

// unescapeLiteral decodes the escapes the families share: \xHH and \x{H..},
// \uHHHH, \u{H..} and \UHHHHHHHH, octal \ooo (decimal \ddd in Lua), and a
// backslash before any other character, which stands for that character.
func unescapeLiteral(family, s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' || i+1 >= len(s) {
			b.WriteByte(s[i])
			continue
		}
		i++
		c := s[i]
		hex := func(max int) (rune, int, bool) {
			if i+1 < len(s) && s[i+1] == '{' {
				end := strings.IndexByte(s[i+1:], '}')
				if end < 2 {
					return 0, 0, false
				}
				v, err := strconv.ParseUint(s[i+2:i+1+end], 16, 32)
				return rune(v), end + 1, err == nil
			}
			j := i + 1
			for j < len(s) && j-i-1 < max && strings.IndexByte("0123456789abcdefABCDEF", s[j]) >= 0 {
				j++
			}
			if j == i+1 {
				return 0, 0, false
			}
			v, _ := strconv.ParseUint(s[i+1:j], 16, 32)
			return rune(v), j - i - 1, true
		}
		switch {
		case c == 'x':
			if r, k, ok := hex(2); ok {
				b.WriteRune(r)
				i += k
				continue
			}
		case c == 'u':
			if r, k, ok := hex(4); ok {
				b.WriteRune(r)
				i += k
				continue
			}
		case c == 'U':
			if r, k, ok := hex(8); ok {
				b.WriteRune(r)
				i += k
				continue
			}
		case c >= '0' && c <= '9':
			base, digits := 8, "01234567"
			if family == "lua" {
				base, digits = 10, "0123456789"
			}
			j := i
			for j < len(s) && j-i < 3 && strings.IndexByte(digits, s[j]) >= 0 {
				j++
			}
			if j > i {
				v, _ := strconv.ParseUint(s[i:j], base, 32)
				b.WriteRune(rune(v))
				i = j - 1
				continue
			}
		case c == 'n':
			b.WriteByte('\n')
			continue
		case c == 't':
			b.WriteByte('\t')
			continue
		}
		b.WriteByte(c)
	}
	return b.String()
}
