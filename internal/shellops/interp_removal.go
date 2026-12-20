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
	bare := blankStrings(family, code)
	if argvFirst.MatchString(code) || shellStart.MatchString(code) {
		return true
	}
	switch family {
	case "python":
		return pyRemoval(bare)
	case "js":
		return jsRemoval(code, bare)
	case "ruby":
		return rbCall.MatchString(bare) || execStart.MatchString(code)
	case "perl":
		return perlRemoval(bare) || execStart.MatchString(code)
	case "php":
		return callNotMethod(bare, phpCall) || execStart.MatchString(code)
	case "lua":
		return luaCall.MatchString(bare)
	}
	return false
}

func pyRemoval(bare string) bool {
	if pyModCall.MatchString(bare) {
		return true
	}
	for _, m := range pyModAlias.FindAllStringSubmatch(bare, -1) {
		if regexp.MustCompile(`(?:^|[^\w.])` + m[1] + `\s*\.\s*(?:remove|unlink|rmdir|removedirs|rename|renames|replace|rmtree|move)\s*\(`).MatchString(bare) {
			return true
		}
	}
	for _, m := range pyFromImport.FindAllStringSubmatch(bare, -1) {
		for _, n := range importedNames(m[1], " as ", pyModNames) {
			if bareCall(bare, n) {
				return true
			}
		}
	}
	for _, loc := range pyPathCall.FindAllStringIndex(bare, -1) {
		if end := closingParen(bare, loc[1]); end > 0 && pyPathMethod.MatchString(bare[end:]) {
			return true
		}
	}
	for _, m := range pyPathBound.FindAllStringSubmatch(bare, -1) {
		if regexp.MustCompile(`(?:^|[^\w.])` + m[1] + `\s*\.\s*(?:unlink|rmdir|rename|replace)\s*\(`).MatchString(bare) {
			return true
		}
	}
	return false
}

func jsRemoval(code, bare string) bool {
	if jsFsCall.MatchString(bare) || jsRequireCall.MatchString(code) {
		return true
	}
	for _, m := range jsFsAlias.FindAllStringSubmatch(code, -1) {
		alias := m[1] + m[2]
		if regexp.MustCompile(`(?:^|[^\w.$])` + regexp.QuoteMeta(alias) + `\s*\.\s*(?:promises\s*\.\s*)?(?:rm|rmSync|rmdir|rmdirSync|unlink|unlinkSync|rename|renameSync)\s*\(`).MatchString(bare) {
			return true
		}
	}
	for _, m := range jsFsPicked.FindAllStringSubmatch(code, -1) {
		list := strings.ReplaceAll(m[1]+m[2], ":", " as ")
		for _, n := range importedNames(list, " as ", jsFsNames) {
			if bareCall(bare, n) {
				return true
			}
		}
	}
	return false
}

// perlRemoval: a builtin or File::Path call, not a method (->unlink), a
// variable ($unlink), a hash key (unlink => 1) or another package's sub.
func perlRemoval(bare string) bool {
	for _, loc := range plCall.FindAllStringIndex(bare, -1) {
		before := strings.TrimRight(bare[:loc[0]], " \t")
		if strings.HasSuffix(before, "->") || strings.HasSuffix(before, "$") || strings.HasSuffix(before, "@") ||
			strings.HasSuffix(before, "%") || strings.HasSuffix(before, "&") || strings.HasSuffix(before, "{") {
			continue
		}
		if strings.HasSuffix(before, "::") && !strings.HasSuffix(before, "File::Path::") {
			continue
		}
		if strings.HasPrefix(strings.TrimLeft(bare[loc[1]:], " \t"), "=>") {
			continue
		}
		return true
	}
	return false
}

// callNotMethod reports a match of re not reached as a method or static
// call (->name, ::name) or a variable ($name).
func callNotMethod(bare string, re *regexp.Regexp) bool {
	for _, loc := range re.FindAllStringIndex(bare, -1) {
		before := strings.TrimRight(bare[:loc[0]], " \t")
		if strings.HasSuffix(before, "->") || strings.HasSuffix(before, "::") || strings.HasSuffix(before, "$") {
			continue
		}
		return true
	}
	return false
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

// bareCall reports a call of name on its own, not as a method or property.
func bareCall(bare, name string) bool {
	return regexp.MustCompile(`(?:^|[^\w.$])` + regexp.QuoteMeta(name) + `\s*\(`).MatchString(bare)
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
