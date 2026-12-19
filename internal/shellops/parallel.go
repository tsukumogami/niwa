package shellops

import (
	"math"
	"path"
	"regexp"
	"strconv"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// parallelLine is what parallelOptions reads from a GNU parallel line.
type parallelLine struct {
	// cmd is the index of the command's first word. It means something
	// only when found is set: an option niwa can't read may take the next
	// word or leave it, so the command can't be told after one.
	cmd   int
	found bool
	// why is the first reason the line is unresolved for, or "". The
	// command is read all the same when found is set.
	why string
	// quoted: -q or --quote was given.
	quoted bool
	// plus: --plus was given. columns: --header or an option that splits
	// inputs into columns was, so a {name} is a replace string.
	plus, columns bool
	// spread: an option changes how the inputs are dealt out (-N, -n, -X,
	// -a and the rest), so {2} may be any of them.
	spread bool
	// reps are the replace strings the options set, and moved the forms
	// whose own string they take the place of (-I X leaves {} alone).
	reps  []parallelRep
	moved map[string]bool
	// writes are the files the options have parallel write.
	writes []arg
}

// parallelRep is a replace string and what fills it (see parallelForm).
type parallelRep struct{ text, form string }

// note records why the line is unresolved, keeping the first reason.
func (p *parallelLine) note(reason string) {
	if p.why == "" {
		p.why = reason
	}
}

// parallelForm says what each replace-string option's string is filled
// with, written as the inside of parallel's own string: "" is the input,
// "." the input without its extension, "/" its base name, "//" its
// directory, "/." its base name without the extension, "#" the job number
// and "%" the job slot. "?" is something niwa doesn't compute.
var parallelForm = map[string]string{
	"-I": "", "-i": "", "--replace": "",
	"-U": ".", "--extensionreplace": ".", "--er": ".",
	"--basenamereplace": "/", "--bnr": "/",
	"--basenameextensionreplace": "/.", "--bner": "/.",
	"--dirnamereplace": "//", "--dnr": "//",
	"--seqreplace": "#", "--slotreplace": "%",
	"--rpl": "?",
}

// parallelSpread are the options that change which input a numbered
// replace string is: they give a job several inputs, split one into
// columns, or add an input source ahead of the ::: ones.
var parallelSpread = map[string]bool{
	"-N": true, "--max-replace-args": true, "--maxreplaceargs": true,
	"-n": true, "--max-args": true, "--maxargs": true,
	"-L": true, "-l": true, "--max-lines": true, "--maxlines": true,
	"-X": true, "-m": true, "--xargs": true,
	"-C": true, "--col-sep": true, "--colsep": true, "--csv": true,
	"-a": true, "--arg-file": true, "--argfile": true,
}

// option records what giving opt changes besides its value.
func (p *parallelLine) option(opt string) {
	switch opt {
	case "-q", "--quote":
		p.quoted = true
	case "--plus":
		p.plus = true
	case "--header", "-C", "--col-sep", "--colsep", "--csv":
		p.columns = true
	}
	if parallelSpread[opt] {
		p.spread = true
	}
}

var (
	// parallelOwn are parallel's own replace strings: {}, {.}, {/}, {//}
	// and {/.}, alone or with an input's number ({2}, {-1/}), and {#} and
	// {%}.
	parallelOwn = regexp.MustCompile(`^\{(?:([-+]?[0-9]+)?(\.|//|/\.|/)?|([#%]))\}`)
	// parallelPlus are the ones --plus adds: those that start, after any
	// input number, with punctuation ({..}, {+/}, {%.gz}, {:-x}, {##},
	// {0#}), whose text may hold a {, and the names, {slot} and {seq} with
	// what follows them ({slot-1}) among them.
	parallelPlus = regexp.MustCompile(`^\{(?:[-+]?[0-9]*[#%/^,:.+][^}]*|choose_k|uniq|sshlogin|host|agrp|hgrp|(?:slot|seq)[^{}]*)\}`)
	// parallelJQ is --plus's jq string, which ends at its own %} and may
	// hold braces.
	parallelJQ = regexp.MustCompile(`(?s)^\{%jq:.*?%\}`)
	// parallelColumn is a column's name, spaces and all, alone or with one
	// of the path forms.
	parallelColumn = regexp.MustCompile(`^\{[^{}]+\}`)
	// parallelFormat is one of parallel's own strings with a printf format
	// after a colon ({:%6s}, {2/:%12s}, {#:%04d}), which needs no option.
	parallelFormat = regexp.MustCompile(`^\{([-+]?[0-9]+)?(\.|//|/\.|/|#|%)?:([^}]+)\}`)
	// parallelWhole is a format that writes out the whole of its value
	// and nothing else but padding.
	parallelWhole = regexp.MustCompile(`^%[-+ 0#]*[0-9]*(?:s|(?:\.[0-9]+)?[diouxXeEfgG])$`)
	// parallelPlusColon are the --plus strings that read as a format too:
	// {:-str}, {:num} and {:pos:len}, which the manual gives to --plus.
	parallelPlusColon = regexp.MustCompile(`^\{:(?:-[^}%]*|[0-9]+(?::[0-9]+)?)\}`)
	// parallelNumbered are the --plus strings with an input's number.
	// Whether parallel fills those without --plus its manual doesn't say.
	parallelNumbered = regexp.MustCompile(`^\{[-+]?[0-9]+[#%/^:.+][^{}]*\}`)
	// parallelSettled are the braces parallelNumbered matches that the
	// manual does settle: the shell's ranges ({1..10}), --match's strings
	// ({1.2}), and --plus's padded numbers ({0#}, {0%}).
	parallelSettled = regexp.MustCompile(`^\{(?:[-+]?[0-9]+\.\.[-+]?[0-9]+(?:\.\.[-+]?[0-9]+)?|[0-9]+\.[0-9]+|0[#%])\}`)

	parallelExt = regexp.MustCompile(`\.[^/.]+$`)
)

// parallelPart is a piece of parallel's command: text it leaves alone, or
// a replace string (rep set), with the input's number (0 for none) and the
// form of what fills it. For one --plus or columns add, text is the string
// itself.
type parallelPart struct {
	text string
	rep  bool
	num  int
	form string
	// any: the string says nothing about its value, so its line is
	// unresolved (see opaque).
	any bool
}

// number reports whether parallel fills the part with a number (the job's
// or its slot's) rather than with anything from the input.
func (t parallelPart) number() bool { return t.form == "#" || t.form == "%" }

// split cuts text at the replace strings parallel fills on this line: the
// options' own, parallel's own, and those --plus and columns add. Braces
// that aren't one of them ({print}, ${OUT}, a{2,3}) are the command's.
func (p *parallelLine) split(text string) []parallelPart {
	var parts []parallelPart
	lit := 0
	for i := 0; i < len(text); {
		part, n := p.repAt(text[i:])
		if n == 0 {
			i++
			continue
		}
		if lit < i {
			parts = append(parts, parallelPart{text: text[lit:i]})
		}
		parts = append(parts, part)
		i += n
		lit = i
	}
	if lit < len(text) {
		parts = append(parts, parallelPart{text: text[lit:]})
	}
	return parts
}

// repAt returns the replace string s starts with, the longest when several
// match, and its length; 0 when s starts with none.
func (p *parallelLine) repAt(s string) (parallelPart, int) {
	part, n := parallelPart{rep: true}, 0
	for _, r := range p.reps {
		if len(r.text) > n && strings.HasPrefix(s, r.text) {
			part.form, n = r.form, len(r.text)
		}
	}
	if s[0] != '{' {
		return part, n
	}
	if m := parallelOwn.FindStringSubmatch(s); m != nil && len(m[0]) > n {
		form := m[2] + m[3]
		if m[1] != "" || !p.moved[form] {
			return parallelPart{rep: true, num: inputNumber(m[1]), form: form}, len(m[0])
		}
	}
	if f, k := p.formatAt(s); k > n {
		return f, k
	}
	var more []*regexp.Regexp
	if p.plus {
		more = append(more, parallelPlus)
	}
	if p.columns {
		more = append(more, parallelColumn)
	}
	// A jq string is --plus's, but beside a column option a name in its
	// text is filled all the same, so it is read whole there too.
	if p.plus || p.columns {
		more = append(more, parallelJQ)
	}
	for _, re := range more {
		if m := re.FindString(s); len(m) > n {
			part.form, part.text, n = "?", m, len(m)
			// A --plus string or a column's name may have a format too.
			if c := strings.LastIndex(m, ":"); c >= 0 {
				format := m[c+1 : len(m)-1]
				part.any = strings.Contains(format, "%") && !parallelWhole.MatchString(format)
			}
		}
	}
	return part, n
}

// inputNumber is the input's number a replace string names: 0 for none,
// and one no input has for zero or a number too long to read.
func inputNumber(s string) int {
	if s == "" {
		return 0
	}
	num, err := strconv.Atoi(s)
	if err != nil || num == 0 {
		return math.MaxInt
	}
	return num
}

// formatAt returns the string s starts with that a printf format, or an
// input's number, makes of another replace string, and its length; 0 when
// s starts with none. One whose format writes out the whole value is read
// as the string it formats: the padding isn't. For any other, and for a
// numbered --plus string without --plus, which the manual doesn't settle,
// the part says nothing about its value.
func (p *parallelLine) formatAt(s string) (parallelPart, int) {
	unread := func(text string) (parallelPart, int) {
		return parallelPart{rep: true, form: "?", text: text, any: true}, len(text)
	}
	if m := parallelFormat.FindStringSubmatch(s); m != nil {
		number := m[2] == "#" || m[2] == "%"
		switch {
		case p.plus && (number || !strings.Contains(m[3], "%")):
			// --plus reads these as its own ({%regexp}, {:num}).
			return parallelPart{}, 0
		case parallelPlusColon.MatchString(s):
			return parallelPart{}, 0
		case !parallelWhole.MatchString(m[3]), m[1] == "" && !p.stands(m[2]):
			return unread(m[0])
		}
		return parallelPart{rep: true, num: inputNumber(m[1]), form: m[2]}, len(m[0])
	}
	if !p.plus && !parallelSettled.MatchString(s) {
		if m := parallelNumbered.FindString(s); m != "" {
			return unread(m)
		}
	}
	// A string an option names in braces may have a number and a format.
	for _, r := range p.reps {
		if len(r.text) < 3 || r.text[0] != '{' || r.text[len(r.text)-1] != '}' {
			continue
		}
		rest := strings.TrimLeft(s[1:], "+-0123456789")
		rest, ok := strings.CutPrefix(rest, r.text[1:len(r.text)-1])
		if !ok || rest == "" || rest[0] != ':' && rest[0] != '}' {
			continue
		}
		if end := strings.IndexByte(rest, '}'); end >= 0 {
			return unread(s[:len(s)-len(rest)+end+1])
		}
	}
	return parallelPart{}, 0
}

// stands reports whether parallel's own string for form is still {form}:
// no option gave the form another.
func (p *parallelLine) stands(form string) bool {
	if !p.moved[form] {
		return true
	}
	for _, r := range p.reps {
		if r.form == form && r.text == "{"+form+"}" {
			return true
		}
	}
	return false
}

// opaque reports whether parts hold a replace string that says nothing
// about its value: a jq program or a format, which can make any text, a
// name that isn't a plain word, or a form the manual doesn't settle.
func opaque(parts []parallelPart) bool {
	for _, t := range parts {
		if t.any {
			return true
		}
		if t.rep && t.form == "?" && t.text != "" &&
			(strings.HasPrefix(t.text, "{%jq:") || strings.ContainsAny(t.text[1:], " \t\n;|&$`<>()'\"\\{")) {
			return true
		}
	}
	return false
}

// uncomputed reports whether parts hold a replace string whose value niwa
// doesn't work out.
func uncomputed(parts []parallelPart) bool {
	for _, t := range parts {
		if t.rep && t.form == "?" {
			return true
		}
	}
	return false
}

// hasRep reports whether parts hold a replace string.
func hasRep(parts []parallelPart) bool {
	for _, t := range parts {
		if t.rep {
			return true
		}
	}
	return false
}

// joinParts writes parts out, each replace string as fill gives it.
func joinParts(parts []parallelPart, fill func(parallelPart) string) string {
	var b strings.Builder
	for _, t := range parts {
		if t.rep {
			b.WriteString(fill(t))
		} else {
			b.WriteString(t.text)
		}
	}
	return b.String()
}

// parallelInputWord is a literal ::: input, and the number of its source.
type parallelInputWord struct {
	val string
	src int
}

// parallelInputs reads the literal values of parallel's ::: input groups
// (not the :::: files, whose lines it can't read), up to
// parallelInputLimit. sources is how many input sources the line names:
// each ::: group is one, and each file after a :::: is one. known is
// false when a word niwa can't read is among them, since it may expand to
// several. over is whether there are more literal inputs than the limit.
func parallelInputs(rest []arg) (in []parallelInputWord, sources int, known, over bool) {
	known = true
	sep := ""
	for _, a := range rest {
		switch {
		case a.literal && parallelSeparator(a.val):
			sep = a.val
			if sep == ":::" || sep == ":::+" {
				sources++
			}
		case sep == "":
		case !a.literal:
			known = false
		case sep == "::::" || sep == "::::+":
			sources++
		case len(in) == parallelInputLimit:
			over = true
		default:
			in = append(in, parallelInputWord{val: a.val, src: sources})
		}
	}
	return in, sources, known, over
}

// parallelInputLimit bounds how many literal inputs, and how many
// combinations of them, a line is read with; a line with more is
// unresolved.
const parallelInputLimit = 512

// parallelJob is the input of one job parallel runs: one word from each
// source, runtimeArg where niwa can't read it.
type parallelJob struct {
	vals []arg
	// any: vals holds one input, which any numbered string may be.
	any bool
	// raw, when set, is the input that stands as given for every replace
	// string niwa doesn't compute.
	raw *arg
}

// parallelJobs returns the jobs to read a line's command with, and whether
// there are more than the gate reads, which makes the line unresolved.
// When the command holds a replace string niwa doesn't compute (unc), each
// job is there again with each of its literal inputs as that string's
// value: the value is made from an input, so a target it names is seen.
func (p *parallelLine) parallelJobs(words []arg, unc bool) (jobs []parallelJob, over bool) {
	jobs, over = p.plainJobs(words)
	if !unc {
		return jobs, over
	}
	var raws []parallelJob
	for _, j := range jobs {
		for k := range j.vals {
			if !j.vals[k].literal {
				continue
			}
			if len(raws) == parallelInputLimit {
				return append(jobs, raws...), true
			}
			r := j
			r.raw = &j.vals[k]
			raws = append(raws, r)
		}
	}
	return append(jobs, raws...), over
}

// plainJobs returns every combination of the literal inputs, one from each
// source. When that is more than parallelInputLimit it is one job for each
// input, with the rest unread, and over is set; when an option deals the
// inputs out another way, or the sources can't be told apart, it is one
// job for each input, wherever it goes.
func (p *parallelLine) plainJobs(words []arg) (jobs []parallelJob, over bool) {
	inputs, sources, known, over := parallelInputs(words)
	if p.spread || !known {
		for _, in := range inputs {
			jobs = append(jobs, parallelJob{vals: []arg{{val: in.val, literal: true}}, any: true})
		}
		return jobs, over
	}
	if len(inputs) == 0 {
		return nil, over
	}
	unread := make([]arg, sources)
	bySource := make([][]arg, sources)
	for i := range unread {
		unread[i] = runtimeArg
	}
	for _, in := range inputs {
		bySource[in.src-1] = append(bySource[in.src-1], arg{val: in.val, literal: true})
	}
	with := func(vals []arg, src int, v arg) []arg {
		vals = append([]arg(nil), vals...)
		vals[src] = v
		return vals
	}
	jobs = []parallelJob{{vals: unread}}
	for src, vals := range bySource {
		if len(vals) == 0 {
			continue
		}
		if len(jobs)*len(vals) > parallelInputLimit {
			jobs = nil
			for _, in := range inputs {
				jobs = append(jobs, parallelJob{vals: with(unread, in.src-1, arg{val: in.val, literal: true})})
			}
			return jobs, true
		}
		var next []parallelJob
		for _, j := range jobs {
			for _, v := range vals {
				next = append(next, parallelJob{vals: with(j.vals, src, v)})
			}
		}
		jobs = next
	}
	return jobs, over
}

// fill returns the words parallel puts in the replace string t for job j:
// one for a numbered string, and one from each source for the rest. For a
// value niwa doesn't compute it returns j's raw input, or nil. For a number
// no source has it returns an empty list: parallel puts nothing there. A
// job's number and its slot are 1, as the first job's are.
func (t parallelPart) fill(j parallelJob) []arg {
	if t.number() {
		return []arg{{val: "1", literal: true}}
	}
	if t.form == "?" && j.raw != nil {
		return []arg{*j.raw}
	}
	vals := j.vals
	if t.num != 0 && !j.any {
		n := t.num
		if n < 0 {
			n += len(vals) + 1
		}
		if n < 1 || n > len(vals) {
			return []arg{}
		}
		vals = vals[n-1 : n]
	}
	var out []arg
	for _, a := range vals {
		if a.literal {
			v, ok := t.value(a.val)
			if !ok {
				return nil
			}
			a.val = v
		}
		out = append(out, a)
	}
	return out
}

// value is what t's form makes of the input in, or false for a form niwa
// doesn't compute.
func (t parallelPart) value(in string) (string, bool) {
	base := in[strings.LastIndex(in, "/")+1:]
	switch t.form {
	case "":
		return in, true
	case ".":
		return parallelExt.ReplaceAllString(in, ""), true
	case "/":
		return base, true
	case "/.":
		return parallelExt.ReplaceAllString(base, ""), true
	case "//":
		return path.Dir(in), true
	}
	return "", false
}

// fillWord returns the words split becomes for job j: a string filled with
// several inputs ends one word and starts the next. A word with a part
// niwa can't read is runtimeArg.
func fillWord(split []parallelPart, j parallelJob) []arg {
	out := []arg{{literal: true}}
	for _, t := range split {
		vals := []arg{{val: t.text, literal: true}}
		if t.rep {
			if vals = t.fill(j); vals == nil {
				vals = []arg{runtimeArg}
			}
		}
		for k, v := range vals {
			if k > 0 {
				out = append(out, arg{literal: true})
			}
			last := &out[len(out)-1]
			if !v.literal || !last.literal {
				*last = runtimeArg
				continue
			}
			last.val += v.val
		}
	}
	return out
}

// parallelMarker stands for an input in the text parallelPlaced parses: a
// plain word, so a quoted input can take its place wherever it's found.
const parallelMarker = "__niwa_parallel_input__"

// parallelPlaced reports whether each of the n markers in text stands in
// an unquoted word, where the quotes parallel puts around an input are the
// shell's to read. Anywhere else they aren't: inside the text's own
// quotes, after a backslash, in a here-document or a comment, in backquotes
// (whose end is looked for before the quotes are read), or in a parameter
// or arithmetic expansion. parsed is false when neither shell grammar
// reads text.
func parallelPlaced(text string, n int) (placed, parsed bool) {
	for _, lang := range []syntax.LangVariant{syntax.LangBash, syntax.LangZsh} {
		f, err := parse(text, lang)
		if err != nil {
			continue
		}
		parsed = true
		if unquotedMarkers(f) != n {
			return false, true
		}
	}
	return parsed, parsed
}

// unquotedMarkers counts the markers in f's unquoted words. It counts only
// those it finds there, so a marker in a node it doesn't know (a name, a
// comment) is left out, and the caller's count doesn't match.
func unquotedMarkers(f *syntax.File) int {
	// quoted is set inside double quotes, until a command substitution
	// starts the reading afresh. dead is set for good.
	type context struct{ quoted, dead bool }
	stack := []context{{}}
	dead := map[syntax.Node]bool{}
	found := 0
	syntax.Walk(f, func(n syntax.Node) bool {
		if n == nil {
			stack = stack[:len(stack)-1]
			return true
		}
		ctx := stack[len(stack)-1]
		if dead[n] {
			ctx.dead = true
		}
		switch n := n.(type) {
		case *syntax.DblQuoted:
			ctx.quoted = true
		case *syntax.CmdSubst:
			ctx.quoted = false
			ctx.dead = ctx.dead || n.Backquotes
		case *syntax.ProcSubst:
			ctx.quoted = false
		case *syntax.ParamExp, *syntax.ArithmExp, *syntax.ArithmCmd,
			*syntax.LetClause, *syntax.CStyleLoop, *syntax.ExtGlob:
			ctx.dead = true
		case *syntax.Assign:
			if n.Index != nil {
				dead[n.Index] = true
			}
		case *syntax.ArrayElem:
			if n.Index != nil {
				dead[n.Index] = true
			}
		case *syntax.Redirect:
			if n.Hdoc != nil {
				dead[n.Word], dead[n.Hdoc] = true, true
			}
		case *syntax.Word:
			if ctx.quoted || ctx.dead {
				break
			}
			for _, part := range n.Parts {
				if lit, ok := part.(*syntax.Lit); ok {
					found += unescapedMarkers(lit.Value)
				}
			}
		}
		stack = append(stack, ctx)
		return true
	})
	return found
}

// unescapedMarkers counts the markers in s that no backslash escapes.
func unescapedMarkers(s string) int {
	count := 0
	for {
		i := strings.Index(s, parallelMarker)
		if i < 0 {
			return count
		}
		if before := s[:i]; (len(before)-len(strings.TrimRight(before, `\`)))%2 == 0 {
			count++
		}
		s = s[i+len(parallelMarker):]
	}
}

// parallelInput is the word parallel's input is read as where it fills a
// replace string, or is added at the end: parallel quotes each input, so it
// is one word whose value is known only at run time.
const parallelInput = `"$__niwa_parallel_input"`

// parallelWritesInput reports whether the command writes the names it gets
// from standard input: its words, with the match where a replace string is,
// or at the end without one (see matchWritten). The match goes where the
// string is, so an option attached to it (-t{}, --log-file={}) keeps its
// name. Inputs the line gives itself (::: and its kin) leave standard input
// unread, and so does a line with no command.
func (c *classifier) parallelWritesInput(words []arg, p *parallelLine, sc *scope, depth int, via string) bool {
	var probe []arg
	replaced := false
	for _, a := range words {
		if a.literal && parallelSeparator(a.val) {
			return false
		}
		if a.literal {
			if split := p.split(a.val); hasRep(split) {
				replaced = true
				a = arg{val: joinParts(split, matchFill), literal: true}
				if a.val == findMatch {
					a = matchArg
				}
			}
		}
		probe = append(probe, a)
	}
	if len(probe) == 0 {
		return false
	}
	if !replaced {
		probe = append(probe, matchArg)
	}
	return c.matchWritten(probe, sc, depth, via)
}

// matchFill fills a replace string with the matched file, or with 1 when it
// is a number.
func matchFill(t parallelPart) string {
	if t.number() {
		return "1"
	}
	return findMatch
}

// parallelShellText reads the command parallel runs without -q: its words
// joined with spaces, every replace string filled with parallelInput (or
// parallelInput added at the end when there are none), read as the shell
// text parallel gives the shell, and again with each literal input. Text
// where an input's own quoting meets the command's is unresolved, and is
// still read.
func (c *classifier) parallelShellText(words []arg, p *parallelLine, argvW []string, sc *scope, depth int, via string) {
	var raw []string
	for _, a := range words {
		if a.literal && parallelSeparator(a.val) {
			break
		}
		if !a.literal {
			c.unresolved(ReasonNonLiteralText, c.catalog(), argvW, sc, via)
			return
		}
		raw = append(raw, a.val)
	}
	if len(raw) == 0 {
		// parallel reads whole commands from stdin.
		c.unresolved(ReasonRunTime, c.catalog(), argvW, sc, via)
		return
	}
	parts := p.split(strings.Join(raw, " "))
	if !hasRep(parts) {
		parts = append(parts, parallelPart{text: " "}, parallelPart{rep: true})
	}
	// A job or slot number needs no quoting, so it may stand anywhere.
	markers := 0
	marked := joinParts(parts, func(t parallelPart) string {
		if t.number() {
			return "1"
		}
		markers++
		return parallelMarker
	})
	if placed, parsed := parallelPlaced(marked, markers); !parsed {
		c.unresolved(ReasonUnparseable, c.catalog(), argvW, sc, via)
	} else if !placed {
		c.unresolved(ReasonParallelQuoted, c.catalog(), argvW, sc, via)
	}
	if opaque(parts) {
		c.unresolved(ReasonNonLiteralText, c.catalog(), argvW, sc, via)
	}
	// Jobs often come out as the same text; each text is read once.
	seen := map[string]bool{}
	read := func(fill func(parallelPart) string) {
		text := joinParts(parts, fill)
		if !seen[text] {
			seen[text] = true
			c.shellTextArg(arg{val: text, literal: true}, sc, depth, ViaShellText)
		}
	}
	read(func(parallelPart) string { return parallelInput })
	// Each job's inputs are quoted into the text where the replace strings
	// are: read the text once with each, so a writer's target is seen.
	jobs, over := p.parallelJobs(words, uncomputed(parts))
	if over {
		c.unresolved(ReasonParallelInputs, c.catalog(), argvW, sc, via)
	}
	for _, j := range jobs {
		read(func(t parallelPart) string {
			if t.number() {
				// Unquoted: it may stand inside the text's own quotes.
				return "1"
			}
			var out []string
			vals := t.fill(j)
			if vals == nil {
				return parallelInput
			}
			for _, v := range vals {
				if v.literal {
					out = append(out, shellQuoteWord(v.val))
				} else {
					out = append(out, parallelInput)
				}
			}
			return strings.Join(out, " ")
		})
	}
}

// parallelWords reads the command parallel runs under -q, where each word
// stays one argument: once with every word holding a replace string known
// only at run time, and once with each job's literal inputs in place.
func (c *classifier) parallelWords(words []arg, p *parallelLine, argvW []string, sc *scope, depth int, via string) {
	var cmd []arg
	var parts [][]parallelPart
	replaced, unc, hidden := false, false, false
	for _, a := range words {
		if a.literal && parallelSeparator(a.val) {
			break
		}
		var split []parallelPart
		if a.literal {
			if split = p.split(a.val); hasRep(split) {
				a, replaced = runtimeArg, true
				unc = unc || uncomputed(split)
				hidden = hidden || opaque(split)
			}
		}
		cmd = append(cmd, a)
		parts = append(parts, split)
	}
	if len(cmd) == 0 {
		// parallel reads whole commands from stdin.
		c.unresolved(ReasonRunTime, c.catalog(), argvW, sc, via)
		return
	}
	if hidden {
		c.unresolved(ReasonNonLiteralText, c.catalog(), argvW, sc, via)
	}
	jobs, over := p.parallelJobs(words, unc)
	if over {
		c.unresolved(ReasonParallelInputs, c.catalog(), argvW, sc, via)
	}
	for _, j := range jobs {
		var one []arg
		for k, split := range parts {
			if hasRep(split) {
				one = append(one, fillWord(split, j)...)
			} else {
				one = append(one, cmd[k])
			}
		}
		if !replaced {
			one = append(one, j.vals...)
		}
		c.dispatch(one, nil, sc, depth, via, nil)
	}
	if len(cmd) == 1 && cmd[0].literal && strings.ContainsAny(cmd[0].val, " ;|&") {
		c.shellTextArg(cmd[0], sc, depth, ViaShellText)
		return
	}
	// With a replace string in the command the input goes into the words
	// that hold it, and nothing is added at the end.
	if !replaced {
		cmd = append(cmd, runtimeArg)
	}
	c.dispatch(cmd, nil, sc, depth, via, nil)
}

// shellQuoteWord quotes s as one shell word, as parallel quotes an input.
func shellQuoteWord(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
