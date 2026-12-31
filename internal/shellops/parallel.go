package shellops

import (
	"fmt"
	"math"
	"path"
	"regexp"
	"slices"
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
	plus   bool // --plus was given
	// header: --header was given, so a column's {name} is a replace
	// string. headerVal is its value, and foreign says an option takes the
	// names from a file, splits them another way than at tabs or may change
	// them (-d, whose use on ::: inputs the manual doesn't settle, and
	// --trim). names are
	// the names the line gives, when named says they were read (readNames).
	header    bool
	headerVal string
	foreign   bool
	names     []string
	named     bool
	// spread: an option changes how the inputs are dealt out (-N, -n, -X,
	// -a and the rest), so {2} may be any of them.
	spread bool
	// cuts split an input as -C, --csv and -d do. trim is --trim's value;
	// without one, columns (-C, --csv) have their blanks trimmed and other
	// inputs don't (see pieces).
	cuts    []func(string) []string
	columns bool
	trim    string
	// reps are the replace strings the options set, and moved the forms
	// whose own string they take the place of (-I X leaves {} alone).
	reps  []parallelRep
	moved map[string]bool
	// writes are the files the options have parallel write.
	writes []arg
	// elsewhere: the jobs may run in another directory than parallel does,
	// since an option names one or a machine, or reads more options from a
	// file (parallelMoves).
	elsewhere bool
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
// columns, or add an input source ahead of the ::: ones. -s and
// --max-chars imply -X unless -m or --xargs is given, and those spread too.
var parallelSpread = map[string]bool{
	"-N": true, "--max-replace-args": true, "--maxreplaceargs": true,
	"-n": true, "--max-args": true, "--maxargs": true,
	"-L": true, "-l": true, "--max-lines": true, "--maxlines": true,
	"-X": true, "-m": true, "--xargs": true,
	"-s": true, "--max-chars": true, "--maxchars": true,
	"-C": true, "--col-sep": true, "--colsep": true, "--csv": true,
	"-a": true, "--arg-file": true, "--argfile": true,
}

// parallelMoves are the options that may have the jobs run in another
// directory (see parallelLine.elsewhere).
var parallelMoves = opts("--work-dir", "--workdir", "--wd", "-W",
	"-S", "--sshlogin", "--sshloginfile", "--slf", "-J", "--profile")

// option records what giving opt changes besides its value.
func (p *parallelLine) option(opt string) {
	p.elsewhere = p.elsewhere || parallelMoves[opt]
	switch opt {
	case "-q", "--quote":
		p.quoted = true
	case "--plus":
		p.plus = true
	case "--header":
		p.header = true
	case "-C", "--col-sep", "--colsep", "--csv", "-a", "--arg-file", "--argfile",
		"-d", "--delimiter":
		// --trim does it too, for any value but n (parallelOptions).
		p.foreign = true
	}
	switch opt {
	case "--csv":
		p.cuts, p.columns = append(p.cuts, cutCSV), true
	case "-C", "--col-sep", "--colsep":
		p.columns = true
	}
	if parallelSpread[opt] {
		p.spread = true
	}
}

// parallelAnySep is what an input is cut at for a -C value Go can't read as
// a regular expression: the separators a list usually has.
var parallelAnySep = regexp.MustCompile(`[,;:|\s]+`)

// parallelCut returns how opt, with the value val, splits an input: -C at a
// regular expression, -d at a character, which may be written as an escape
// (\t, \x2c). It returns nil for an option that doesn't split one.
func parallelCut(opt, val string) func(string) []string {
	switch opt {
	case "-C", "--col-sep", "--colsep":
		re, err := regexp.Compile(val)
		if err != nil {
			re = parallelAnySep
		}
		return func(s string) []string { return re.Split(s, parallelInputLimit) }
	case "-d", "--delimiter":
		if v, err := strconv.Unquote(`"` + val + `"`); err == nil {
			val = v
		}
		if val == "" {
			return nil
		}
		return func(s string) []string { return strings.SplitN(s, val, parallelInputLimit) }
	}
	return nil
}

// cutCSV splits a --csv input at its commas, each field without its quotes.
func cutCSV(s string) []string {
	fields := strings.SplitN(s, ",", parallelInputLimit)
	for i, f := range fields {
		fields[i] = strings.Trim(f, `"`)
	}
	return fields
}

// pieces returns what parallel may make of the input in besides in itself:
// the parts the options cut it into, and, where parallel trims them, each
// without the blanks at its ends. There are at most parallelInputLimit, which with the
// input itself is more than a line is read with (plainJobs).
func (p *parallelLine) pieces(in string) []string {
	all, seen := []string{in}, map[string]bool{"": true, in: true}
	add := func(made []string) {
		for _, s := range made {
			if !seen[s] && len(all) <= parallelInputLimit {
				seen[s] = true
				all = append(all, s)
			}
		}
	}
	for _, cut := range p.cuts {
		for _, s := range all {
			add(cut(s))
		}
	}
	if p.trim != "n" && (p.trim != "" || p.columns) {
		for _, s := range all {
			add([]string{strings.TrimSpace(s)})
		}
	}
	return all[1:]
}

var (
	// parallelOwn are parallel's own replace strings: {}, {.}, {/}, {//}
	// and {/.}, alone or with an input's number ({2}, {-1/}), and {#} and
	// {%}.
	parallelOwn = regexp.MustCompile(`^\{(?:([-+]?[0-9]+)?(\.|//|/\.|/)?|([#%]))\}`)
	// parallelPlusName are the ones --plus adds that are written one way:
	// {..}, {/..}, {+/}, {+.} and their kin, and the names, {slot} and
	// {seq} with what follows them ({slot-1}) among them. Any may have an
	// input's number and a format.
	parallelPlusName = regexp.MustCompile(`^\{[-+]?[0-9]*(?:\.{2,3}|/\.{2,3}|\+/|\+\.{1,3}|choose_k|uniq|sshlogin|host|agrp|hgrp|(?:slot|seq)[^{}:]*)(:[^}]*)?\}`)
	// parallelPlusText are the ones that carry text of the line's: {%.gz},
	// {#re}, {/re/str}, {^str}, {,str}, {:-str}, {:pos:len}, and {##} and
	// {0#}. The text may hold a {.
	parallelPlusText = regexp.MustCompile(`^\{[-+]?[0-9]*[#%/^,:][^}]*\}`)
	// parallelJQ is --plus's jq string, which ends at its own %} and may
	// hold braces.
	parallelJQ = regexp.MustCompile(`(?s)^\{%jq:.*?%\}`)
	// parallelColumn is a column's name, spaces and all, alone or with a
	// path form or a format, for a line whose names niwa can't read.
	parallelColumn = regexp.MustCompile(`^\{[^{}]+\}`)
	// parallelColumnEnd is what follows a column's name that niwa read.
	parallelColumnEnd = regexp.MustCompile(`^(?://|/\.|/|\.)?(:[^}]*)?\}`)
	// parallelFormat is one of parallel's own strings with a printf format
	// after a colon ({:%6s}, {2/:%12s}, {#:%04d}), which needs no option.
	parallelFormat = regexp.MustCompile(`^\{([-+]?[0-9]+)?(\.|//|/\.|/|#|%)?:([^}]+)\}`)
	// parallelDirective is a format that is one printf directive: its
	// flags, width, precision and letter.
	parallelDirective = regexp.MustCompile(`^%([-+ 0#]*)([0-9]{0,3})(\.[0-9]{0,3})?([a-zA-Z])$`)
	// parallelColon are the --plus strings that read as a format too:
	// {:-str}, {:num} and {:pos:len}, which the manual gives to --plus.
	// The input's number is the first group.
	parallelColon = regexp.MustCompile(`^\{([-+]?[0-9]+)?:(?:-[^}%]*|[0-9]+(?::[0-9]+)?)\}`)
	// parallelNumbered are the --plus strings with an input's number.
	// Whether parallel fills those without --plus its manual doesn't say.
	// The shell's ranges ({1..10}) and --match's strings ({1.2}) aren't
	// among them.
	parallelNumbered = regexp.MustCompile(`^\{[-+]?[0-9]+(?:\.{2,3}|/\.{2,3}|\+/|\+\.{1,3}|[#%/^:][^{}]*)\}`)
	// parallelPadded are --plus's padded numbers, which only look like an
	// input's number with a --plus string.
	parallelPadded = regexp.MustCompile(`^\{0[#%]\}`)
	parallelDigits = regexp.MustCompile(`^[-+]?[0-9]+`)

	parallelExt = regexp.MustCompile(`\.[^/.]+$`)
)

// parallelPart is a piece of parallel's command: text it leaves alone, or
// a replace string (rep set), with the input's number (0 for none), the
// form of what fills it and the printf directive that formats it. For one
// --plus adds, or a column whose names niwa can't read, text is the string
// itself.
type parallelPart struct {
	text   string
	rep    bool
	num    int
	form   string
	format string
	// any: the string says nothing about its value, so its line is
	// unresolved (see opaque).
	any bool
}

// number reports whether parallel fills the part with a number (the job's
// or its slot's) rather than with anything from the input.
func (t parallelPart) number() bool { return t.form == "#" || t.form == "%" }

// jobNumber is what fills a part that is a number, for the first job: 1,
// as the part's directive writes it, without any blanks it pads with.
func (t parallelPart) jobNumber() string {
	m := parallelDirective.FindStringSubmatch(t.format)
	if m == nil {
		return "1"
	}
	flags, size, verb := m[1], m[2]+m[3], m[4]
	out := "1"
	switch verb {
	case "d", "i", "u":
		out = fmt.Sprintf("%"+flags+size+"d", 1)
	case "o", "x", "X", "b", "c":
		out = fmt.Sprintf("%"+flags+size+verb, 1)
	case "e", "E", "f", "F", "g", "G":
		out = fmt.Sprintf("%"+flags+size+verb, 1.0)
	case "s":
		if m[3] != "" {
			return t.cut(out)
		}
		// A string is padded with zeros too.
		out = fmt.Sprintf("%"+strings.Trim(flags, "+ #")+size+"d", 1)
	}
	return strings.TrimSpace(out)
}

// cut is the part of v the part's directive writes out: all of it, unless
// it is a %s with a precision. Padding isn't added.
func (t parallelPart) cut(v string) string {
	m := parallelDirective.FindStringSubmatch(t.format)
	if m == nil || m[4] != "s" || m[3] == "" {
		return v
	}
	// A precision with no digits is 0.
	n, _ := strconv.Atoi(m[3][1:])
	return v[:min(n, len(v))]
}

// split cuts text at the replace strings parallel fills on this line: the
// options' own, parallel's own, and those --plus and --header add. Braces
// that aren't one of them ({print}, ${OUT}, a{2,3}, {1..3}) are the
// command's.
func (p *parallelLine) split(text string) []parallelPart {
	var parts []parallelPart
	lit := 0
	for i := 0; i < len(text); {
		part, n := p.repAt(text[i:], i > 0 && text[i-1] == '$')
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
// match, and its length; 0 when s starts with none. dollar says a $ comes
// before s: ${name} and ${1:-x} are the shell's own, so a brace there is
// only a string parallel is known to fill.
func (p *parallelLine) repAt(s string, dollar bool) (parallelPart, int) {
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
	if f, k := p.formatAt(s, dollar); k > n {
		return f, k
	}
	longer := func(f parallelPart, k int) {
		if k > n {
			part, n = f, k
		}
	}
	longer(p.optionAt(s))
	if p.plus {
		if m := parallelPlusName.FindStringSubmatch(s); m != nil {
			longer(uncomputedPart(m[0], m[1]), len(m[0]))
		}
		if m := parallelPlusText.FindString(s); m != "" {
			// Only text with a % in it can be a format.
			format := m[strings.LastIndex(m, ":")+1 : len(m)-1]
			if !strings.Contains(m, ":") || !strings.Contains(format, "%") {
				format = ""
			} else {
				format = ":" + format
			}
			longer(uncomputedPart(m, format), len(m))
		}
	}
	if p.header {
		longer(p.columnAt(s, dollar))
	}
	// A jq string is --plus's, but under --header a name in its text is
	// filled all the same, so it is read whole there too.
	if p.plus || p.header {
		m := parallelJQ.FindString(s)
		longer(parallelPart{rep: true, form: "?", text: m}, len(m))
	}
	return part, n
}

// uncomputedPart is the replace string text, whose value niwa doesn't work
// out, with the format that follows its colon, if any. A format that isn't
// one directive holds text of its own, so it says nothing about the value.
func uncomputedPart(text, format string) parallelPart {
	t := parallelPart{rep: true, form: "?", text: text}
	if format != "" {
		t.format = format[1:]
		t.any = !parallelDirective.MatchString(t.format)
	}
	return t
}

// columnAt returns the column s starts with under --header, and its length;
// 0 when s starts with none. With the names read it is one of those; else
// any name may be one. After a $ such a name is taken for the shell's own
// without -q, where the quotes parallel puts around an input keep it from
// being read as code; under -q the input goes in bare ($ and a column that
// holds (cmd) is a command substitution), so it may be a column there too.
func (p *parallelLine) columnAt(s string, dollar bool) (parallelPart, int) {
	if !p.named {
		m := parallelColumn.FindString(s)
		if m == "" || dollar && !p.quoted {
			return parallelPart{}, 0
		}
		format := ""
		if c := strings.LastIndex(m, ":"); c >= 0 {
			format = m[c : len(m)-1]
		}
		return uncomputedPart(m, format), len(m)
	}
	best, n := parallelPart{}, 0
	for _, name := range p.names {
		rest, ok := strings.CutPrefix(s[1:], name)
		if !ok {
			continue
		}
		if m := parallelColumnEnd.FindStringSubmatch(rest); m != nil && 1+len(name)+len(m[0]) > n {
			best, n = uncomputedPart("", m[1]), 1+len(name)+len(m[0])
		}
	}
	return best, n
}

// readNames reads the columns' names under --header from the line's
// literal ::: sources, whose first words name them, split at tabs. named
// stays false when they can't be read: an input from a file or a pipe, a
// word niwa can't read, another separator than a tab, or a header that
// isn't the first line.
func (p *parallelLine) readNames(words []arg) {
	p.names, p.named = nil, false
	if !p.header || p.headerVal != ":" || p.foreign {
		return
	}
	var names []string
	in, first := false, false
	for _, a := range words {
		switch {
		case a.literal && parallelSeparator(a.val):
			if strings.HasPrefix(a.val, "::::") {
				return
			}
			in, first = true, true
		case !in:
		case !a.literal:
			return
		case first:
			first = false
			for _, name := range append(strings.Split(a.val, "\t"), a.val) {
				if name != "" {
					names = append(names, name)
				}
			}
		}
	}
	p.names, p.named = names, in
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
// input's number, makes of one of parallel's own, and its length; 0 when s
// starts with none. One whose format is a single directive is read as the
// string it formats. For any other, and for a numbered --plus string
// without --plus, which the manual doesn't settle, the part says nothing
// about its value.
func (p *parallelLine) formatAt(s string, dollar bool) (parallelPart, int) {
	if m := parallelFormat.FindStringSubmatch(s); m != nil {
		colon := parallelColon.FindStringSubmatch(s)
		switch {
		case p.plus && (colon != nil || m[2] == "#" || m[2] == "%" ||
			strings.HasPrefix(m[2], "/") && strings.Contains(m[3], "/")):
			// --plus reads these as its own ({:num}, {%regexp}, {/re/str}).
			return parallelPart{}, 0
		case parallelDirective.MatchString(m[3]):
			t := parallelPart{rep: true, num: inputNumber(m[1]), form: m[2], format: m[3]}
			if m[1] == "" && !p.stands(m[2]) {
				// An option moved the string it formats.
				t.form = "?"
			}
			return t, len(m[0])
		case dollar, !p.plus && colon != nil && colon[1] == "":
			return parallelPart{}, 0
		}
		return parallelPart{rep: true, form: "?", text: m[0], any: true}, len(m[0])
	}
	if !p.plus && !dollar && !parallelPadded.MatchString(s) {
		if m := parallelNumbered.FindString(s); m != "" {
			return parallelPart{rep: true, form: "?", text: m, any: true}, len(m)
		}
	}
	return parallelPart{}, 0
}

// optionAt returns the string s starts with that an input's number or a
// format makes of one an option set, which may have them when it starts
// with a {, and its length; 0 when s starts with none. niwa doesn't work
// out its value.
func (p *parallelLine) optionAt(s string) (parallelPart, int) {
	best, n := parallelPart{}, 0
	num := len(parallelDigits.FindString(s[1:]))
	for _, r := range p.reps {
		inner, ok := strings.CutPrefix(r.text, "{")
		inner, closed := strings.CutSuffix(inner, "}")
		if !ok || inner == "" {
			continue
		}
		for _, skip := range []int{0, num} {
			rest, ok := strings.CutPrefix(s[1+skip:], inner)
			if !ok {
				continue
			}
			k, format := 1+skip+len(inner), ""
			if closed {
				m := parallelColumnEnd.FindStringSubmatch(rest)
				if m == nil || rest[0] != ':' && rest[0] != '}' {
					continue
				}
				k, format = k+len(m[0]), m[1]
			}
			if k > n {
				best, n = uncomputedPart("", format), k
			}
		}
	}
	return best, n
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
	for _, in := range inputs {
		for _, v := range p.pieces(in.val) {
			if len(inputs) >= parallelInputLimit {
				over = true
				break
			}
			inputs = append(inputs, parallelInputWord{val: v, src: in.src})
		}
	}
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
// job's number and its slot are the first job's (see jobNumber).
func (t parallelPart) fill(j parallelJob) []arg {
	if t.number() {
		return []arg{{val: t.jobNumber(), literal: true}}
	}
	if t.form == "?" && j.raw != nil {
		return []arg{{val: t.cut(j.raw.val), literal: true}}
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
			a.val = t.cut(v)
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
	return joinWords(split, func(t parallelPart) []arg { return t.fill(j) })
}

// joinWords is fillWord with each replace string filled as fill says, nil
// for one it can't read.
func joinWords(split []parallelPart, fill func(parallelPart) []arg) []arg {
	out := []arg{{literal: true}}
	for _, t := range split {
		vals := []arg{{val: t.text, literal: true}}
		if t.rep {
			if vals = fill(t); vals == nil {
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
// from standard input (see matchWritten), where a find of the paths in from
// prints them, with the paths it starts at in from. Inputs the
// line gives itself (::: and its kin) leave standard input unread, and so does
// a line with no command.
func (c *classifier) parallelWritesInput(words []arg, p *parallelLine, from *stdin, sc *scope, depth int, via string) inputWrites {
	for _, a := range words {
		if a.literal && parallelSeparator(a.val) {
			return inputWrites{}
		}
	}
	p.readNames(words)
	in := parallelSource{from: from.findPaths, found: true, many: p.spread}
	return c.parallelWritesMatch(words, p, in, func(parallelPart) []arg { return []arg{matchArg} }, sc, depth, via)
}

// parallelGlobWrites records the glob inputs after ::: that the command
// writes: parallel rm ::: .niwa/* removes what the glob matches. The command
// is probed for each source that holds one, with the match as that source's
// input (globJobs). A glob is a write target for the gate to expand, as a
// for loop's is (forItemWrites).
func (c *classifier) parallelGlobWrites(words []arg, p *parallelLine, sc *scope, depth int, via string) {
	cmd, sep, sources := words, "", 0
	// spread: an input may be in any numbered string's place.
	spread := p.spread
	globs, literals := map[int][]arg{}, map[int][]arg{}
	for i, a := range words {
		switch {
		case a.literal && parallelSeparator(a.val):
			if sep == "" {
				cmd = words[:i]
			}
			sep = a.val
			if sep == ":::" || sep == ":::+" {
				sources++
			}
		case sep == "":
		case sep == "::::" || sep == "::::+":
			// Each file is a source, and a glob may be several.
			sources++
			spread = spread || !a.literal
		case a.literal:
			literals[sources] = append(literals[sources], a)
		case a.glob:
			globs[sources] = append(globs[sources], a)
		default:
			spread = true
		}
	}
	if len(globs) == 0 {
		return
	}
	p.readNames(words)
	for src := 1; src <= sources; src++ {
		if len(globs[src]) == 0 {
			continue
		}
		jobs := []parallelJob{{vals: []arg{matchArg}, any: true}}
		if !spread {
			jobs = globJobs(src, sources, literals)
		}
		var writes inputWrites
		for _, job := range jobs {
			fill := func(t parallelPart) []arg {
				if t.form == "?" {
					return []arg{matchArg}
				}
				// Any part of the match's path counts as the match.
				return parallelPart{rep: true, num: t.num}.fill(job)
			}
			w := c.parallelWritesMatch(cmd, p, parallelSource{from: globs[src], many: spread || sources > 1}, fill, sc, depth, via)
			writes.nameIn = append(writes.nameIn, w.nameIn...)
			if w.always {
				writes.always = true
				break
			}
		}
		c.addInputs(writes, func() {
			for _, g := range globs[src] {
				c.addWrite(g.val, sc, via)
			}
		})
	}
}

// ownCopy reports whether cmd, parallel's command as written, copies each
// input itself into a directory under its own name, which is all a
// WriteTarget's NameOwn may stand for: cp or gcp, by any path or after
// command, with only the options ownCopyOption allows, {} as its one
// source, and a literal destination ending in /{/} that holds no other
// replace string. One quoted word is read the same way, when it is plain
// words with nothing the shell would expand or treat specially. The line's
// options must leave each input whole and its own replace strings alone: no
// -d, -C, --csv or kin, no -N or other spread, no replace-string option, no
// --header, and nothing that may move the job or read options from a file.
// The caller checks the sources and the environment.
func (p *parallelLine) ownCopy(cmd []arg) bool {
	if p.spread || p.foreign || p.columns || len(p.cuts) > 0 || len(p.reps) > 0 || p.header || p.elsewhere || p.trim != "" {
		return false
	}
	words := cmd
	if len(cmd) == 1 && cmd[0].literal && strings.Contains(cmd[0].val, " ") {
		if p.quoted || strings.ContainsAny(cmd[0].val, "'\"\\$`;&|<>()*?[]~#=!%\t\n") {
			return false
		}
		words = nil
		for _, f := range strings.Split(cmd[0].val, " ") {
			if f != "" {
				words = append(words, arg{val: f, literal: true})
			}
		}
	}
	for _, a := range words {
		if !a.literal || a.glob {
			return false
		}
	}
	if len(words) > 0 && words[0].val == "command" {
		words = words[1:]
	}
	if len(words) < 3 {
		return false
	}
	if b := path.Base(words[0].val); b != "cp" && b != "gcp" {
		return false
	}
	src, dst := words[len(words)-2].val, words[len(words)-1].val
	dir, ok := strings.CutSuffix(dst, "/{/}")
	if src != "{}" || !ok || strings.ContainsAny(dir, "{}") {
		return false
	}
	for _, o := range words[1 : len(words)-2] {
		if !ownCopyOption(o.val) {
			return false
		}
	}
	return true
}

// ownCopyOption reports whether a cp option leaves a copy of one source as
// the file the destination names, with that source's content: recursion,
// preserving, dereferencing, overwrite and verbosity choices, alone or
// grouped. Others, -t, -T, --parents, -S and --suffix, -b, -l, -s and the
// rest, name another file or write a link, and an option with a value
// isn't read.
func ownCopyOption(o string) bool {
	switch o {
	case "--recursive", "--archive", "--force", "--no-clobber", "--verbose", "--interactive",
		"--dereference", "--no-dereference", "--update", "--one-file-system", "--preserve":
		return true
	}
	if len(o) < 2 || o[0] != '-' || o[1] == '-' {
		return false
	}
	return strings.Trim(o[1:], "rRapfnviLPHdux") == ""
}

// copyDeclarers are the builtins that can define or export a function by
// name: bash's export -f, declare -f and typeset -f, and zsh's functions.
var copyDeclarers = map[string]bool{
	"export": true, "declare": true, "typeset": true, "local": true, "readonly": true,
	"functions": true,
}

// redefinesCopy reports whether f defines a function named cp or gcp, by any
// path, or runs a builtin that may define or export one: export, declare,
// typeset, local or readonly given an option holding f, or zsh's functions,
// naming cp or gcp or a word that isn't literal. A cp then may be the
// function, so it isn't taken for the copy ownCopy describes. It reads the
// whole text, wherever the definition is.
func redefinesCopy(f *syntax.File) bool {
	isCopy := func(s string) bool {
		b := path.Base(s)
		return b == "cp" || b == "gcp"
	}
	// names reads a declarer's words: options, then names, each literal or
	// not. It reports whether one names a copy, once an option holds f or
	// the builtin is functions.
	names := func(builtin string, words []*syntax.Word) bool {
		fn := builtin == "functions"
		var named []*syntax.Word
		for _, w := range words {
			if v := w.Lit(); len(v) > 1 && (v[0] == '-' || v[0] == '+') {
				fn = fn || strings.Contains(v[1:], "f")
				continue
			}
			named = append(named, w)
		}
		if !fn {
			return false
		}
		for _, w := range named {
			v := w.Lit()
			if v == "" || isCopy(strings.SplitN(v, "=", 2)[0]) {
				return true
			}
		}
		return false
	}
	found := false
	syntax.Walk(f, func(n syntax.Node) bool {
		switch n := n.(type) {
		case *syntax.FuncDecl:
			if n.Name != nil && isCopy(n.Name.Value) {
				found = true
			}
			for _, name := range n.Names {
				found = found || isCopy(name.Value)
			}
		case *syntax.DeclClause:
			if n.Variant == nil {
				break
			}
			var words []*syntax.Word
			for _, a := range n.Args {
				switch {
				case a.Name != nil:
					words = append(words, &syntax.Word{Parts: []syntax.WordPart{&syntax.Lit{Value: a.Name.Value}}})
				case a.Value != nil:
					words = append(words, a.Value)
				}
			}
			found = found || names(n.Variant.Value, words)
		case *syntax.CallExpr:
			if len(n.Args) > 0 {
				if b := n.Args[0].Lit(); copyDeclarers[b] {
					found = found || names(b, n.Args[1:])
				}
			}
		}
		return !found
	})
	return found
}

// parallelSource is where the inputs a command is probed for come from: the
// globs after a :::, or, with found, the paths a find on the left of the pipe
// starts at, under any depth of which they may be. many says a job may get
// more than one input in {}'s place: there are several sources, or the
// line spreads them.
type parallelSource struct {
	from  []arg
	found bool
	many  bool
}

// globJobLimit bounds how many combinations of the other sources' literal
// inputs a glob input is probed with. A source past it is left unread,
// which reads more lines as writing the glob, not fewer.
const globJobLimit = 64

// globJobs returns the jobs to probe source src's globs with: the match as
// its input, and one literal input from each other source, or one not read
// for a source with none.
func globJobs(src, sources int, literals map[int][]arg) []parallelJob {
	first := make([]arg, sources)
	for i := range first {
		first[i] = runtimeArg
	}
	first[src-1] = matchArg
	jobs := []parallelJob{{vals: first}}
	for other := 1; other <= sources; other++ {
		lits := literals[other]
		if other == src || len(lits) == 0 || len(jobs)*len(lits) > globJobLimit {
			continue
		}
		var next []parallelJob
		for _, j := range jobs {
			for _, v := range lits {
				vals := append([]arg(nil), j.vals...)
				vals[other-1] = v
				next = append(next, parallelJob{vals: vals})
			}
		}
		jobs = next
	}
	return jobs
}

// parallelWritesMatch reports how the command cmd writes the match,
// with each replace string, or the end of a command with none, filled as
// fill says and a number filled with 1. It is read word by word, the match
// where the string is, so an option attached to it (-t{}, --log-file={})
// keeps its name; and, without -q, as the shell text parallel makes of the
// words, where a quoted command is more than one word.
//
// A name in a directory the command gives (out/{/}) may not be the match (see
// namedWrites). Where nothing says, a command given word by word the names a
// find prints is taken to write them, and any other isn't.
func (c *classifier) parallelWritesMatch(cmd []arg, p *parallelLine, in parallelSource, fill func(parallelPart) []arg, sc *scope, depth int, via string) inputWrites {
	var out inputWrites
	if len(cmd) == 0 {
		return out
	}
	own := !in.many && !parallelEnvSet(sc) && !c.copyRedefined && p.ownCopy(cmd)
	probeFor := func(unless bool, walk func(sub *classifier)) {
		if c.tripped {
			return
		}
		w := c.namedWrites(c.probeMatch(func(sub *classifier) {
			sub.ownCopy = own
			walk(sub)
		}).writes, in, unless, sc)
		out.always = out.always || w.always
		out.nameIn = append(out.nameIn, w.nameIn...)
	}
	probeArgv := func(argv []arg) {
		probeFor(in.found, func(sub *classifier) { sub.dispatch(argv, nil, sub.copy(sc), depth, via, nil) })
	}
	end := parallelPart{rep: true}
	var probe []arg
	var raw []string
	replaced, literal := false, true
	for _, a := range cmd {
		literal = literal && a.literal
		raw = append(raw, a.val)
		if a.literal {
			if split := p.split(a.val); hasRep(split) {
				replaced = true
				probe = append(probe, fillMatched(namedIn(split, fill), fill)...)
				continue
			}
		}
		probe = append(probe, a)
	}
	if !replaced {
		probe = append(probe, fill(end)...)
	}
	probeArgv(probe)
	if own := p.dollarsAsWritten(cmd); own != nil {
		var plain []arg
		replaced = false
		for _, a := range cmd {
			if a.literal {
				if split := own.split(a.val); hasRep(split) {
					replaced = true
					plain = append(plain, fillMatched(namedIn(split, fill), fill)...)
					continue
				}
			}
			plain = append(plain, a)
		}
		if !replaced {
			plain = append(plain, fill(end)...)
		}
		probeArgv(plain)
		return out
	}
	if p.quoted || !literal {
		return out
	}
	parts := p.split(strings.Join(raw, " "))
	if !hasRep(parts) {
		parts = append(parts, parallelPart{text: " "}, end)
	}
	text := joinParts(namedIn(parts, fill), func(t parallelPart) string {
		if t.number() {
			return "1"
		}
		var out []string
		for _, v := range fill(t) {
			if v.literal {
				out = append(out, v.val)
			} else {
				out = append(out, parallelInput)
			}
		}
		return strings.Join(out, " ")
	})
	probeFor(false, func(sub *classifier) {
		sub.shellTextArg(arg{val: text, literal: true}, sub.copy(sc), depth, ViaShellText)
	})
	return out
}

// nameMatch stands, beside findMatch, for an input's name in a directory the
// command gives, and bareMatch for one with no directory; nameStem ends either
// for a name without its extension. dirMatch stands for the directory an
// input is in. bareMatch and dirMatch hold findMatch, so they count as the
// match wherever nothing looks for them.
const (
	nameMatch = "niwa-find-name-1d3f7a"
	bareMatch = findMatch + "-name"
	nameStem  = "-stem"
	dirMatch  = findMatch + "-dir"
)

// standIns finds the names above, and the mark of a loop's item or range
// (forItemPaths), in a path.
var standIns = regexp.MustCompile(findMatch + "(-(item|range-)[0-9]+-|-name|-dir)?(" + nameStem + ")?|" + nameMatch + "(" + nameStem + ")?")

// WithoutStandIns returns p, a write target's path, as a person can read it:
// UnknownPart in place of each name the classifier made up for one known only
// at run time, and the directory alone for the files parallel makes in it.
func WithoutStandIns(p string) string {
	return standIns.ReplaceAllLiteralString(strings.TrimSuffix(p, "/"+parallelDirEntry), UnknownPart)
}

// nameStrings turns a path's placeholders back into the replace strings
// WriteTarget.Name holds.
var nameStrings = strings.NewReplacer(nameMatch+nameStem, "{/.}", nameMatch, "{/}")

// namedIn fills, where fill gives the match, {/} and {/.} with nameMatch
// right after a / and with bareMatch at the start of a word, and {//} with
// dirMatch.
func namedIn(parts []parallelPart, fill func(parallelPart) []arg) []parallelPart {
	out := slices.Clone(parts)
	for i, t := range parts {
		if !t.rep || t.form != "/" && t.form != "/." && t.form != "//" {
			continue
		}
		vals := fill(t)
		if t.form == "//" {
			if len(vals) == 1 && vals[0].val == findMatch {
				out[i] = parallelPart{text: dirMatch}
			}
			continue
		}
		if i > 0 && parts[i-1].rep || !slices.ContainsFunc(vals, func(a arg) bool { return strings.Contains(a.val, findMatch) }) {
			continue
		}
		word, stem := "", ""
		if i > 0 {
			word = parts[i-1].text
			word = word[strings.LastIndexAny(word, " \t\n")+1:]
		}
		if t.form == "/." {
			stem = nameStem
		}
		switch {
		case word == "":
			out[i] = parallelPart{text: bareMatch + stem}
		case strings.HasSuffix(word, "/"):
			out[i] = parallelPart{text: nameMatch + stem}
		}
	}
	return out
}

// namedWrites reads the targets a probe wrote. One holding the match is the
// input. One holding only its name, in a directory the command gives
// (out/{/}), is recorded as a file of that directory, and unless the gate
// finds the directory harmless it is more: rm repo/{/} removes a protected
// path when that is what the input is called. The names a glob gives are
// known there, and those a find prints aren't, so it is then the input.
// Where the directory isn't one the gate can look at, or the target may not be
// in it, unless says whether it counts as the input.
func (c *classifier) namedWrites(probed []WriteTarget, in parallelSource, unless bool, sc *scope) inputWrites {
	var out inputWrites
	for _, w := range probed {
		if w.NameIn != "" {
			// An input of a parallel the command itself runs.
			switch {
			case w.Name != "" || !strings.Contains(w.Path, findMatch):
			case strings.Contains(w.NameIn, findMatch):
				out.always = out.always || unless
			default:
				out.nameIn = append(out.nameIn, nameTarget{dir: w.NameIn, own: w.NameOwn, suffix: w.NameSuffix})
			}
			continue
		}
		p := strings.Replace(w.Path, bareMatch, nameMatch, 1)
		if strings.Contains(p, findMatch) {
			out.always = true
			continue
		}
		at := strings.Index(p, nameMatch)
		if at < 0 {
			continue
		}
		dir, rest := p[:at], p[at:]
		if !path.IsAbs(dir) && strings.Contains(w.Dir, findMatch) {
			got := c.namedAfterCd(w, dir, rest, in, unless)
			out.always = out.always || got.always
			out.nameIn = append(out.nameIn, got.nameIn...)
			continue
		}
		// moved: the file may not be one in dir, which the command is run
		// somewhere else than the line's plain cds lead, or goes up from.
		moved := w.elsewhere && !path.IsAbs(dir) || strings.Contains(rest+"/", "/../")
		w.Path, w.elsewhere = p, false
		if !c.recordName(w) {
			return out
		}
		t := nameTarget{dir: dir}
		if !path.IsAbs(dir) {
			t.dir = strings.TrimSuffix(w.Dir, "/") + "/" + dir
		}
		t.own = w.ownName && rest == nameMatch
		var suffixes []string
		if in.found {
			suffixes = foundSuffixes(rest)
		} else {
			t.name = nameStrings.Replace(rest)
		}
		switch {
		case in.found && dir == "":
			// On its own a name counts as the input wherever it is.
			out.always = true
		case moved && unless:
			out.always = true
		case !plainDir(dir) || sc.dirOrEmpty() == "" || w.Dir == "" && !path.IsAbs(dir):
			out.always = out.always || unless
		case !in.found:
			out.nameIn = append(out.nameIn, t)
		default:
			// One target for each name the path holds: any of them may be
			// protected.
			for _, s := range suffixes {
				t.suffix = s
				out.nameIn = append(out.nameIn, t)
			}
		}
	}
	return out
}

// foundSuffixes returns WriteTarget.NameSuffix for each name rest writes,
// where rest is the path from a name a find prints ({/}) or its stem
// ({/.}). Each component of rest that holds the name is one name, and its
// suffix is the plain text after the name, or its stem, there. A component
// with text before the name, or with other text the walk filled in, gives
// an empty suffix, as does one the name ends.
func foundSuffixes(rest string) []string {
	var out []string
	for _, comp := range strings.Split(rest, "/") {
		at := strings.Index(comp, nameMatch)
		if at < 0 {
			if strings.Contains(comp, "niwa-find-") {
				out = append(out, "")
			}
			continue
		}
		before, after := comp[:at], strings.TrimPrefix(comp[at+len(nameMatch):], nameStem)
		if before != "" || !plainDir(after) || strings.Contains(after, "niwa-find-") {
			out = append(out, "")
			continue
		}
		out = append(out, after)
	}
	return out
}

// namedAfterCd is namedWrites for a name, rest, in the relative directory dir
// after a cd into the input (cd {}) or its directory (cd {//}), which w.Dir
// holds. The directory is worked out from the one that holds the input, which
// is known for a glob whose own directory holds no glob. The inputs a find
// prints may be at any depth, so there the name is only read as a file where
// the find starts. Wherever the input is, its name in the directory that
// holds it is the input.
func (c *classifier) namedAfterCd(w WriteTarget, dir, rest string, in parallelSource, unless bool) inputWrites {
	at := strings.Index(w.Dir, findMatch)
	before, after := w.Dir[:at], w.Dir[at+len(findMatch):]
	// rel is the directory from the one that holds the input, with nameMatch
	// for the input itself.
	rel := nameMatch
	if tail, ok := strings.CutPrefix(after, strings.TrimPrefix(dirMatch, findMatch)); ok {
		rel, after = ".", tail
	}
	if after != "" && after[0] != '/' {
		return inputWrites{always: unless}
	}
	rel = path.Join(rel, "."+after, dir)
	end := strings.TrimPrefix(strings.TrimPrefix(rest, nameMatch), nameStem)
	if rel == "." && (end == "" || end[0] == '/') {
		unless = true
	}
	inside := rel == nameMatch || strings.HasPrefix(rel, nameMatch+"/")
	var out inputWrites
	for _, a := range in.from {
		if !a.literal && !a.glob {
			continue
		}
		holder := a.val
		if !in.found {
			holder = path.Dir(path.Clean(a.val))
		}
		known := !in.found && !inside && plainDir(holder) && plainDir(dir)
		if !plainDir(holder) {
			parts := strings.Split(holder, "/")
			for i, s := range parts {
				if !plainDir(s) {
					parts[i] = nameMatch
				}
			}
			holder = strings.Join(parts, "/")
		}
		if !path.IsAbs(holder) {
			holder = path.Join(before, holder)
		}
		d := path.Join(holder, rel)
		if !c.recordName(WriteTarget{Path: d + "/" + rest, Dir: ".", Via: w.Via, HomeVar: w.HomeVar}) {
			return out
		}
		if known {
			out.nameIn = append(out.nameIn, nameTarget{dir: d, name: nameStrings.Replace(rest)})
		} else {
			out.always = out.always || unless
		}
	}
	return out
}

// recordName records a write to a file an input's name gives, and reports
// whether the budget still holds.
func (c *classifier) recordName(w WriteTarget) bool {
	if !c.step() || !c.grow(0, len(w.Path)+len(w.Dir)) {
		return false
	}
	c.writes = append(c.writes, w)
	return true
}

// plainDir reports whether the directory s names itself however a shell
// reads it: it holds no glob, expansion or quote.
func plainDir(s string) bool { return !strings.ContainsAny(s, "*?[]{}()<>|&;$`~^!#\\\"'\n") }

// fillMatched returns the words split becomes with its replace strings
// filled as fill says, and a number with 1. A word that is the match alone
// is matchArg.
func fillMatched(split []parallelPart, fill func(parallelPart) []arg) []arg {
	out := joinWords(split, func(t parallelPart) []arg {
		if t.number() {
			return []arg{{val: "1", literal: true}}
		}
		return fill(t)
	})
	for i, a := range out {
		if a.literal && a.val == findMatch {
			out[i] = matchArg
		}
	}
	return out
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
	p.readNames(words)
	parts := p.split(strings.Join(raw, " "))
	if !hasRep(parts) {
		parts = append(parts, parallelPart{text: " "}, parallelPart{rep: true})
	}
	// A job or slot number needs no quoting, so it may stand anywhere.
	markers := 0
	marked := joinParts(parts, func(t parallelPart) string {
		if t.number() {
			return t.jobNumber()
		}
		markers++
		return parallelMarker
	})
	if placed, parsed := parallelPlaced(marked, markers); !parsed {
		c.unresolved(ReasonUnparseable, c.catalog(), argvW, sc, via)
	} else if !placed {
		why := ReasonParallelQuoted
		if p.header && !p.named && slices.ContainsFunc(parts, func(t parallelPart) bool { return t.form == "?" && t.text != "" }) {
			// awk '{print}': the quotes are the program's own, and only
			// the names the gate can't read make its braces a column.
			why = ReasonParallelNames
		}
		c.unresolved(why, c.catalog(), argvW, sc, via)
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
				return t.jobNumber()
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
// only at run time, and once with each job's literal inputs in place. Names
// after a $ that may not be columns are read both ways (dollarsAsWritten).
func (c *classifier) parallelWords(words []arg, p *parallelLine, argvW []string, sc *scope, depth int, via string) {
	p.readNames(words)
	c.parallelWordsAs(words, p, argvW, sc, depth, via)
	if own := p.dollarsAsWritten(words); own != nil {
		c.parallelWordsAs(words, own, argvW, sc, depth, via)
	}
}

// dollarsAsWritten returns p reading ${name} as the command's own, or nil
// when that changes nothing in the command. Under -q with the names unread,
// such a name is a column only if the header has it (columnAt). If it isn't
// one, the word stays as the line writes it, and an input no other string
// takes goes at the end.
func (p *parallelLine) dollarsAsWritten(words []arg) *parallelLine {
	if !p.header || p.named || !p.quoted {
		return nil
	}
	own := *p
	own.quoted = false
	for _, a := range words {
		if !a.literal {
			continue
		}
		if parallelSeparator(a.val) {
			break
		}
		if !slices.Equal(p.split(a.val), own.split(a.val)) {
			return &own
		}
	}
	return nil
}

// parallelWordsAs is parallelWords for one reading of the names after a $.
func (c *classifier) parallelWordsAs(words []arg, p *parallelLine, argvW []string, sc *scope, depth int, via string) {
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
	last := runtimeArg
	if len(jobs) == 0 || over {
		// Inputs niwa doesn't read are in no job above.
		last = c.runtimeWord()
		for k, split := range parts {
			if hasRep(split) && c.opts.fillUnknown {
				text := ""
				for _, t := range split {
					if t.rep {
						t.text = UnknownPart
					}
					text += t.text
				}
				cmd[k] = arg{val: text, literal: true, base: path.Base(text), baseLit: true}
			}
		}
	}
	if len(cmd) == 1 && cmd[0].literal && strings.ContainsAny(cmd[0].val, " ;|&") {
		c.shellTextArg(cmd[0], sc, depth, ViaShellText)
		return
	}
	// With a replace string in the command the input goes into the words
	// that hold it, and nothing is added at the end.
	if !replaced {
		cmd = append(cmd, last)
	}
	c.dispatch(cmd, nil, sc, depth, via, nil)
}

// shellQuoteWord quotes s as one shell word, as parallel quotes an input.
func shellQuoteWord(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
