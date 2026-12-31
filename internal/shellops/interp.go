package shellops

import (
	"path"
	"regexp"
	"strings"
)

// Interpreters. The classifier doesn't parse another language. It reads
// code handed to an interpreter for two things: a mention of something the
// gate cares about (a gated program with its operation words, a GraphQL
// mutation, a listed script, the GitHub API host or a gated REST path, a
// token variable), and a reach-out (a process, network, foreign-function or
// run-time-code call), found by a small per-language tokenizer that skips
// strings and comments. A mention counts only when the code also reaches
// out, and a counted mention is always unresolved: the classifier can't say
// what the code would run, only that it could. Code that mentions a merge
// script while only editing a file is data.
//
// The limit follows from that rule: code that reaches out but names nothing
// gated is not counted, so a name assembled or decoded at run time
// (["g"+"h", "pr", "merge"], base64, a file read and exec'd) goes unseen.
// The design names this under "Residual risk"; the gate's other layers, not
// the classifier, are what stand against it.

// interpreterFamily names an interpreter's language family, or "".
func interpreterFamily(base string) string {
	switch {
	case base == "python" || strings.HasPrefix(base, "python2") || strings.HasPrefix(base, "python3") || base == "pypy" || base == "pypy3":
		return "python"
	case base == "node" || base == "nodejs" || base == "deno" || base == "bun" || base == "tsx" || base == "ts-node":
		return "js"
	case base == "perl" || strings.HasPrefix(base, "perl5"):
		return "perl"
	case base == "ruby" || base == "irb" || base == "jruby":
		return "ruby"
	case base == "php":
		return "php"
	case base == "lua" || base == "luajit" || strings.HasPrefix(base, "lua5"):
		return "lua"
	case base == "tclsh" || base == "wish" || base == "expect" || strings.HasPrefix(base, "tclsh8"):
		return "tcl"
	case base == "osascript":
		return "osascript"
	case base == "awk" || base == "gawk" || base == "mawk" || base == "nawk" || base == "busybox-awk":
		return "awk"
	}
	return ""
}

// interpOpts describes how a family takes its code on the command line.
type interpOpts struct {
	code      map[string]bool // options whose next word is code
	value     map[string]bool // options that take a value
	stdinDash bool            // "-" reads the code from standard input
}

var interpTable = map[string]interpOpts{
	"python":    {code: opts("-c"), value: opts("-W", "-X", "-Q", "--check-hash-based-pycs"), stdinDash: true},
	"js":        {code: opts("-e", "--eval", "-p", "--print"), value: opts("-r", "--require", "--input-type", "--import", "--loader", "--env-file", "-C", "--conditions"), stdinDash: true},
	"perl":      {code: opts("-e", "-E"), value: opts("-I", "-M", "-m", "-x"), stdinDash: true},
	"ruby":      {code: opts("-e"), value: opts("-r", "-I", "-C", "-E", "--encoding"), stdinDash: true},
	"php":       {code: opts("-r", "-B", "-R", "-E"), value: opts("-c", "-d", "-z", "-f"), stdinDash: true},
	"lua":       {code: opts("-e"), value: opts("-l"), stdinDash: true},
	"tcl":       {code: opts("-c"), value: opts("-encoding"), stdinDash: true},
	"osascript": {code: opts("-e"), value: opts("-l", "-s"), stdinDash: true},
	"awk":       {code: opts("-e", "--source"), value: opts("-v", "-F", "-f", "--file", "-i", "--include", "-l", "--load", "--assign", "--field-separator")},
	// swift isn't a family interpreterFamily names: swift build, swift test
	// and swift <file> are a build tool and a script, and on macOS swift may
	// be another name of git's file (see Options.Identify). Only swiftCode's
	// lines are read here.
	"swift": {code: opts("-e"), value: swiftValueOpts, stdinDash: true},
}

// swiftValueOpts are the swift driver options that take the next word.
var swiftValueOpts = opts("-I", "-L", "-F", "-D", "-sdk", "-target", "-module-name", "-swift-version",
	"-Xcc", "-Xlinker", "-Xfrontend", "-Xclang-linker", "-framework", "-module-cache-path",
	"-enable-upcoming-feature", "-enable-experimental-feature", "-toolchain-stdlib-rpath", "-resource-dir")

// swiftCode reports whether swift's words run code given on the line or on
// standard input: a -e before the first operand, or - as that operand.
// swift build, swift test and swift <file> don't.
func swiftCode(rest []arg) bool {
	for i := 0; i < len(rest); i++ {
		a := rest[i]
		switch {
		case !a.literal:
			return false
		case a.val == "-e" || a.val == "-":
			return true
		case !strings.HasPrefix(a.val, "-"):
			return false
		case swiftValueOpts[a.val]:
			i++
		}
	}
	return false
}

// interpreter reads an interpreter command.
func (c *classifier) interpreter(family string, rest []arg, argvW []string, sc *scope, via string, in *stdin) {
	t := interpTable[family]
	var code []arg
	codeGiven := false
	// progFile: awk reads (some of) its program from a file, whose body
	// isn't read.
	progFile := false
	inPlace := false
	var operands []arg
	base := ""
	if len(argvW) > 0 {
		base = foldName(path.Base(argvW[0]))
	}
	// deno eval <code>, deno run <file>, bun run <file>, bun -e. bun x and
	// deno x run a package's binary and are read as package runners.
	if base == "deno" && len(rest) > 0 {
		switch rest[0].val {
		case "eval":
			rest = rest[1:]
			for i, a := range rest {
				if !strings.HasPrefix(a.val, "-") || !a.literal {
					code = append(code, rest[i])
					codeGiven = true
					break
				}
			}
			c.readCode(family, code, argvW, sc, via)
			return
		case "run", "test", "bench", "serve", "task":
			rest = rest[1:]
		default:
			return
		}
	}
	if base == "bun" && len(rest) > 0 && (rest[0].val == "run" || rest[0].val == "exec") {
		if rest[0].val == "exec" && len(rest) > 1 {
			c.shellTextArg(rest[1], sc, 0, ViaShellText)
			return
		}
		rest = rest[1:]
	}
	i := 0
	for i < len(rest) {
		a := rest[i]
		v := a.val
		if !a.literal && strings.HasPrefix(v, "-") {
			i++
			continue
		}
		if !a.literal || !strings.HasPrefix(v, "-") {
			break
		}
		if v == "-" {
			break
		}
		if v == "--" {
			i++
			break
		}
		if t.code[v] {
			if i+1 < len(rest) {
				code = append(code, rest[i+1])
				codeGiven = true
			}
			i += 2
			if family == "python" {
				// python -c stops option parsing.
				break
			}
			continue
		}
		if family == "awk" && (strings.HasPrefix(v, "--file=") || len(v) > 2 && strings.HasPrefix(v, "-f") && v[1] != '-') {
			// awk's program from a file named in the same word.
			codeGiven, progFile = true, true
			i++
			continue
		}
		if eq := strings.IndexByte(v, '='); eq > 0 && t.code[v[:eq]] {
			code = append(code, arg{val: v[eq+1:], literal: a.literal})
			codeGiven = true
			i++
			continue
		}
		if t.value[v] {
			if family == "awk" && (v == "-i" || v == "--include") && i+1 < len(rest) && rest[i+1].val == "inplace" {
				inPlace = true
			}
			if family == "awk" && (v == "-f" || v == "--file") {
				codeGiven, progFile = true, true
			}
			if family == "php" && v == "-f" {
				if i+1 < len(rest) {
					c.scriptOperand(rest[i+1:i+2], argvW, sc, via, true)
				}
				return
			}
			i += 2
			continue
		}
		if family == "python" && v == "-m" {
			// python -m module: a module run, not code on the line. The
			// arguments after the module name are on the line, and are
			// read.
			if i+2 < len(rest) {
				c.interpreterArgs(rest[i+2:], sc, ViaInterpreterCode)
			}
			return
		}
		// Short clusters: perl -pe, -lane, -pi.bak, ruby -ne, python -uc.
		// swift's one-dash words are long options, not clusters.
		if len(v) > 2 && v[1] != '-' && family != "swift" {
			cluster := v[1:]
			if clusterInPlace(family, cluster) {
				inPlace = true
			}
			if body, ok := attachedCode(family, t, cluster); ok {
				code = append(code, arg{val: body, literal: a.literal})
				codeGiven = true
				i++
				if family == "python" {
					break
				}
				continue
			}
			last := cluster[len(cluster)-1]
			if t.code["-"+string(last)] && !strings.Contains(cluster, ".") {
				if i+1 < len(rest) {
					code = append(code, rest[i+1])
					codeGiven = true
				}
				i += 2
				if family == "python" {
					break
				}
				continue
			}
			i++
			continue
		}
		if (family == "perl" || family == "ruby") && v == "-i" {
			inPlace = true
		}
		i++
	}
	// A value option at the end of the line (python -X) steps past it.
	i = min(i, len(rest))
	operands = rest[i:]
	if family == "awk" && !codeGiven && len(operands) > 0 {
		code = append(code, operands[0])
		codeGiven = true
		operands = operands[1:]
	}
	if family == "awk" {
		// Last, so what the reading above finds is recorded first.
		defer c.awkOwn(rest, code, argvW, sc, via)
	}
	if inPlace {
		start := 0
		if !codeGiven && len(operands) > 0 && family != "awk" {
			start = 1
		}
		c.editedInPlace(operands[start:], append(append([]arg{}, code...), operands[:start]...), sc, via)
	}
	if codeGiven {
		switch {
		case family != "awk":
			c.interpreterArgs(operands, sc, removalVia(family, literalVals(code)))
		case progFile:
			// A program file's body isn't read, so it may write over the
			// files it is given: they're checked as a script's arguments.
			c.interpreterArgs(operands, sc, ViaInterpreterCode)
		default:
			// awk's operands are files it reads; only its program
			// (print >, getline, system) can name a file it writes.
		}
		c.readCode(family, code, argvW, sc, via)
		return
	}
	if len(operands) > 0 && !(t.stdinDash && operands[0].literal && operands[0].val == "-") {
		// A script file: matched by name only; its body is never read. The
		// arguments after it are on the line, and are.
		c.interpreterArgs(operands[1:], sc, ViaInterpreterCode)
		c.scriptOperand(operands, argvW, sc, via, true)
		return
	}
	if len(operands) > 0 {
		c.interpreterArgs(operands[1:], sc, ViaInterpreterCode)
	}
	// Code from standard input.
	if in == nil {
		return
	}
	if in.literal {
		c.readCode(family, []arg{{val: in.text, literal: true}}, argvW, sc, via)
	}
	if !in.literal || in.partial {
		c.unresolved(ReasonNonLiteralText, c.catalog(), argvW, sc, via)
		if in.known != "" {
			c.readCode(family, []arg{{val: in.known, literal: true}}, argvW, sc, via)
		}
	}
}

// editedInPlace records the files an interpreter edits in place. program is
// what stands in the program's or script's place: a glob there may expand to
// it and files after it.
func (c *classifier) editedInPlace(files, program []arg, sc *scope, via string) {
	for _, o := range files {
		if o.literal {
			c.addContentWrite(o.val, sc, via)
		} else {
			c.addEditGlob(o, sc, via)
		}
	}
	for _, o := range program {
		c.addEditGlob(o, sc, via)
	}
}

// clusterValueOpts are the perl and ruby short options that take the rest
// of their cluster as a value (-Ilib, -Mstrict, -rjson, -F:), and -e/-E,
// after which the cluster ends.
var clusterValueOpts = map[string]string{
	"perl": "IMmxCdDVFeE",
	"ruby": "IrxCEFKTWe",
}

// clusterInPlace reports a perl or ruby short option cluster that holds
// -i itself (-i.bak, -pi, -ni), not an i inside another option's value.
// -i takes the rest of the cluster as its backup suffix, so the scan stops
// there as perl does (-pie edits in place with the suffix "e").
func clusterInPlace(family, cluster string) bool {
	stops, ok := clusterValueOpts[family]
	if !ok {
		return false
	}
	for _, ch := range cluster {
		if ch == 'i' {
			return true
		}
		if strings.ContainsRune(stops, ch) {
			return false
		}
	}
	return false
}

// readCode decides what code handed to an interpreter amounts to.
func (c *classifier) readCode(family string, code []arg, argvW []string, sc *scope, via string) {
	text, ok := c.literalText(code, "\n", argvW, sc, via)
	if !ok {
		return
	}
	c.step()
	c.interpreterPaths(family, text, sc, removalVia(family, text))
	mentions := c.mentions(text)
	if len(mentions) == 0 {
		return
	}
	if !reachesOut(family, text) {
		return
	}
	c.unresolved(ReasonInterpreter, mentions, argvW, sc, via)
}

// interpreterPaths records each path-like word in code handed to an
// interpreter as a write target the gate checks against its protected paths
// (#1144). The classifier doesn't parse the language, so it can't tell a
// read from a write: a protected name alone counts, and an ordinary one
// comes to nothing. A word is path-like when it holds a slash or starts
// with ~ or a dot (.claude.json, .gitconfig). A name built at run time
// (os.path.join(home, ".claude", "settings.json")) isn't seen. Each word
// charges the step budget, so long code can't buy unbounded path checks.
// wordVia is removalVia's answer for the code: the gate counts a bare
// directory word only when the code makes a qualified removal or rename
// call. Then a quoted ., .. or plain word (repo, tests) that the call takes
// as a whole argument (removalWords) is recorded too, so a directory named
// that way under the working directory is checked; one elsewhere in the code
// ('.'.join, print('.')) isn't.
func (c *classifier) interpreterPaths(family, text string, sc *scope, wordVia string) {
	seen := map[string]bool{}
	for start := 0; start < len(text); {
		end := start
		for end < len(text) && !isCodeDelimiter(rune(text[end])) {
			end++
		}
		w, after := text[start:end], byte(0)
		if start > 0 {
			after = text[start-1]
		}
		start = end + 1
		// A word right after ) or ] is a method or property (.write),
		// not a file name.
		if w == "" || seen[w] || !pathLike(w) || w[0] == '.' && (after == ')' || after == ']') {
			continue
		}
		seen[w] = true
		if !c.step() {
			return
		}
		c.addInterpreterPath(w, sc, wordVia)
	}
	// Names the code builds from literals, which no word above shows.
	for _, w := range builtNames(family, text) {
		if seen[w] || !pathLike(w) {
			continue
		}
		seen[w] = true
		if !c.step() {
			return
		}
		c.addInterpreterPath(w, sc, wordVia)
	}
	if wordVia != ViaInterpreterRemoval {
		return
	}
	for _, s := range removalWords(family, text) {
		if seen[s] {
			continue
		}
		seen[s] = true
		if !c.step() {
			return
		}
		c.addWrite(s, sc, wordVia)
	}
}

// literalVals joins the values of the literal arguments in args, the code
// removalVia reads for the arguments after it.
func literalVals(args []arg) string {
	var b strings.Builder
	for _, a := range args {
		if a.literal {
			b.WriteString(a.val)
			b.WriteByte('\n')
		}
	}
	return b.String()
}

// attachedCode returns the code a short option cluster carries after its
// code letter (python -c"...", -uc"...", perl -e"...", ruby -e"...",
// php -r"...", lua -e"..."), as those interpreters read the rest of the
// cluster. ok is false when the cluster has no code letter, or a value
// letter (-W, -I, -r, perl's -i) or python's -m comes first, or the code
// letter ends the cluster and its code is the next word. Node is left out:
// it reads -pe as -p and -e, not -p with code "e".
func attachedCode(family string, t interpOpts, cluster string) (string, bool) {
	switch family {
	case "python", "perl", "ruby", "php", "lua":
	default:
		return "", false
	}
	stops := clusterValueOpts[family]
	for j := 0; j < len(cluster); j++ {
		ch := cluster[j : j+1]
		if t.code["-"+ch] {
			if body := cluster[j+1:]; body != "" {
				return body, true
			}
			return "", false
		}
		if t.value["-"+ch] || strings.Contains(stops, ch) ||
			(family == "perl" || family == "ruby") && ch == "i" ||
			family == "python" && ch == "m" {
			return "", false
		}
	}
	return "", false
}

// homePrefixes are the ways code names the home directory at the start of
// a path: ~ (Python's expanduser, Ruby's File.expand_path) and $HOME inside
// a Perl, Ruby or PHP string.
var homePrefixes = []string{"~/", "$HOME/", "${HOME}/"}

// addInterpreterPath records w as an interpreter-code write target with
// via, and again with a leading home prefix read as the home directory,
// when the line's home is known.
func (c *classifier) addInterpreterPath(w string, sc *scope, via string) {
	c.addWrite(w, sc, via)
	for _, pre := range homePrefixes {
		if rest, ok := strings.CutPrefix(w, pre); ok {
			if home, known := c.homeDir(sc); known {
				c.addWrite(path.Join(home, rest), sc, via)
			}
			return
		}
	}
}

// interpreterArgs records the literal arguments given after an
// interpreter's code or script that are path-like, as interpreterPaths
// does for the code, with via: removalVia's answer for the code, or
// ViaInterpreterCode after a script or module, whose body isn't read. After
// code making a removal or rename call, a plain word, . or .. counts too.
func (c *classifier) interpreterArgs(args []arg, sc *scope, via string) {
	for _, a := range args {
		if a.literal && (pathLike(a.val) || via == ViaInterpreterRemoval && quotedDirWord.MatchString(a.val)) {
			if !c.step() {
				return
			}
			c.addInterpreterPath(a.val, sc, via)
		}
	}
}

// isCodeDelimiter reports a character that ends a path-like word in code:
// space, quotes, brackets and the punctuation code puts around a string.
func isCodeDelimiter(r rune) bool {
	switch r {
	case '\'', '"', '`', '(', ')', '[', ']', '{', '}', ',', ';', '=', '+', '<', '>', '|', '&', '*', '!', '?', ':', '\\':
		return true
	}
	return r == ' ' || r == '\t' || r == '\n' || r == '\r'
}

// pathLike reports a word that may name a file: it holds a slash, or starts
// with a dot followed by a letter. A word that is only dots and slashes
// names nothing the gate protects by itself.
func pathLike(w string) bool {
	if strings.Trim(w, "./") == "" {
		return false
	}
	switch {
	case strings.Contains(w, "/"):
		return true
	case len(w) > 1 && w[0] == '.' && (w[1] >= 'a' && w[1] <= 'z' || w[1] >= 'A' && w[1] <= 'Z'):
		return true
	}
	return false
}

var (
	wordRe     = regexp.MustCompile(`[A-Za-z0-9_][A-Za-z0-9_.\-]*`)
	restPathRe = regexp.MustCompile(`(?i)/(pulls/[^/\s"']+/merge|merges\b|git/refs|git/tags|releases\b|dispatches\b|protection\b|rulesets\b)`)
)

// mentions lists the kinds code text mentions.
func (c *classifier) mentions(text string) []Kind {
	set := map[Kind]bool{}
	words := wordRe.FindAllString(text, -1)
	low := make([]string, len(words))
	for i, w := range words {
		low[i] = strings.ToLower(strings.TrimRight(w, ".-"))
	}
	// Operation words count anywhere in the code and in any order: code
	// builds an argv from lists, loops and formatted strings, so no window
	// or order rule holds. The mention only counts with a reach-out. The
	// kinds are what the code names, not everything it could run: code
	// that names no operation passes, and a session holding the authority
	// for every kind named is decided by that grant.
	has := map[string]bool{}
	for _, w := range low {
		has[w] = true
	}
	if has["gh"] {
		for _, p := range ghPhrases {
			if has[p[0]] && has[p[1]] {
				set[ghPhraseKind(p)] = true
			}
		}
		if has["api"] {
			for _, k := range ghKinds {
				set[k] = true
			}
		}
	}
	if has["git"] && has["push"] {
		for _, k := range gitKinds {
			set[k] = true
		}
	}
	// A command the gate's command rules refuse or ask about (a network
	// tool, niwa reap, niwa release add or withdraw, a gh auth switch) has
	// no catalog kind; a mention of one could be anything, so it names the
	// whole catalog.
	if has["curl"] || has["wget"] || has["nc"] || has["ncat"] || has["netcat"] ||
		has["niwa"] && has["reap"] || has["gh"] && has["auth"] ||
		has["niwa"] && has["release"] && (has["add"] || has["withdraw"]) {
		for _, k := range Catalog {
			set[k] = true
		}
	}
	for _, w := range low {
		switch w {
		case "gh_token", "github_token", "api.github.com":
			for _, k := range ghKinds {
				set[k] = true
			}
		}
		if k, ok := gqlMutations[w]; ok && k != Posting {
			set[k] = true
		}
		if k, ok := gqlConditional[w]; ok {
			set[k] = true
		}
		if c.scripts[path.Base(w)] {
			set[Script] = true
		}
	}
	if strings.Contains(strings.ToLower(text), "api.github.com") || restPathRe.MatchString(text) && strings.Contains(strings.ToLower(text), "repos/") {
		for _, k := range ghKinds {
			set[k] = true
		}
	}
	return sortedKinds(set)
}

func ghPhraseKind(p [2]string) Kind {
	switch p[0] + " " + p[1] {
	case "pr merge":
		return PRMerge
	case "pr close":
		return PRClose
	case "issue close", "issue transfer":
		return IssueClose
	case "release create":
		return ReleaseCreate
	case "workflow run":
		return ReleaseWorkflow
	case "repo delete":
		return RepoDelete
	}
	return Unresolved
}

// reachOut lists, per family, the identifiers that start a process, open a
// network connection, load foreign code or run code built at run time.
var reachOut = map[string]map[string]bool{
	"python": opts("subprocess", "system", "popen", "spawnl", "spawnle", "spawnlp", "spawnv", "spawnve",
		"spawnvp", "spawnvpe", "execl", "execle", "execlp", "execlpe", "execv", "execve", "execvp",
		"execvpe", "posix_spawn", "posix_spawnp", "exec", "eval", "compile", "__import__", "importlib",
		"ctypes", "cffi", "socket", "urllib", "urllib2", "urllib3", "requests", "http", "httpx",
		"aiohttp", "pty", "pexpect", "plumbum", "sh", "webbrowser", "getattr", "globals", "builtins",
		"__builtins__", "pickle", "marshal", "runpy", "run_path", "fork", "forkpty", "startfile",
		"create_subprocess_exec", "create_subprocess_shell", "multiprocessing", "commands"),
	"js": opts("child_process", "exec", "execSync", "execFile", "execFileSync", "spawn", "spawnSync",
		"fork", "eval", "Function", "fetch", "XMLHttpRequest", "WebSocket", "http", "https", "net",
		"dgram", "tls", "vm", "Worker", "worker_threads", "cluster", "require", "import", "Deno",
		"Bun", "process", "dlopen", "ffi"),
	"perl": opts("system", "exec", "qx", "fork", "eval", "require", "do", "socket", "Socket", "LWP",
		"HTTP", "Net", "IPC", "pipe", "syscall", "DynaLoader", "XSLoader", "FFI", "Open3", "Open2"),
	"ruby": opts("system", "exec", "spawn", "fork", "eval", "instance_eval", "class_eval", "module_eval",
		"send", "public_send", "Open3", "popen", "popen3", "Net", "HTTP", "Socket", "TCPSocket", "URI",
		"Process", "Fiddle", "FFI", "require", "load", "PTY", "syscall"),
	"php": opts("exec", "shell_exec", "system", "passthru", "popen", "proc_open", "pcntl_exec", "eval",
		"assert", "create_function", "curl_init", "curl_exec", "fsockopen", "stream_socket_client",
		"file_get_contents", "fopen", "include", "require", "include_once", "require_once", "FFI",
		"call_user_func", "call_user_func_array", "mail"),
	"lua": opts("execute", "popen", "loadstring", "load", "dofile", "loadfile", "require", "socket",
		"ffi", "package"),
	"tcl": opts("exec", "open", "eval", "uplevel", "socket", "http", "load", "source", "subst",
		"interp", "spawn"),
	"osascript": opts("shell", "doShellScript", "NSTask", "ObjC", "Terminal", "keystroke", "run",
		"script", "load", "System"),
	"awk": opts("system", "getline"),
	"swift": opts("system", "Process", "NSTask", "popen", "posix_spawn", "posix_spawnp", "execv", "execve",
		"execvp", "execl", "execlp", "fork", "dlopen", "dlsym", "URLSession", "NSAppleScript", "NSUserUnixTask"),
}

// jsModules are module names whose string mention is a reach-out in a
// require or an import.
var jsModules = opts("child_process", "node:child_process", "http", "node:http", "https", "node:https",
	"net", "node:net", "dgram", "node:dgram", "vm", "node:vm", "worker_threads", "node:worker_threads",
	"cluster", "node:cluster", "tls", "node:tls", "ffi-napi", "ffi")

// reachesOut reports whether code reaches outside itself.
func reachesOut(family, code string) bool {
	sc := scanCode(family, code)
	if sc.execString {
		return true
	}
	set := reachOut[family]
	for _, id := range sc.idents {
		if set[id] {
			return true
		}
	}
	switch family {
	case "js":
		for _, s := range sc.strs {
			if jsModules[s] {
				return true
			}
		}
	case "perl", "ruby", "tcl":
		for _, id := range sc.idents {
			if id == "open" && strings.Contains(code, "|") {
				return true
			}
		}
	case "awk":
		if sc.pipeOp {
			return true
		}
		for _, s := range sc.strs {
			if strings.HasPrefix(s, "/inet") {
				return true
			}
		}
	}
	return false
}

// codeScan is the result of a tokenizer pass.
type codeScan struct {
	idents     []string
	strs       []string
	execString bool // a backtick or qx string that runs a process
	pipeOp     bool // awk's | outside strings
}

// lexSpec says how a family writes comments and strings.
type lexSpec struct {
	line       []string // line comment openers
	blockOpen  []string
	blockClose []string
	quotes     string // string delimiters
	triple     bool   // ''' and """ (python)
	execQuote  bool   // ` runs a process (perl, ruby, php)
	codeQuote  string // delimiters whose contents are code (js templates, tcl)
	longBr     bool   // lua [[ ]] strings
}

var lexSpecs = map[string]lexSpec{
	"python":    {line: []string{"#"}, quotes: `'"`, triple: true},
	"js":        {line: []string{"//"}, blockOpen: []string{"/*"}, blockClose: []string{"*/"}, quotes: `'"`, codeQuote: "`"},
	"perl":      {line: []string{"#"}, quotes: `'"`, execQuote: true},
	"ruby":      {line: []string{"#"}, quotes: `'"`, execQuote: true},
	"php":       {line: []string{"//", "#"}, blockOpen: []string{"/*"}, blockClose: []string{"*/"}, quotes: `'"`, execQuote: true},
	"lua":       {line: []string{"--"}, quotes: `'"`, longBr: true},
	"tcl":       {line: []string{"#"}, codeQuote: `"`},
	"osascript": {line: []string{"--", "#"}, blockOpen: []string{"(*"}, blockClose: []string{"*)"}, quotes: `"`},
	"awk":       {line: []string{"#"}, quotes: `"`},
	"swift":     {line: []string{"//"}, blockOpen: []string{"/*"}, blockClose: []string{"*/"}, quotes: `"`, triple: true},
}

func scanCode(family, code string) codeScan {
	spec := lexSpecs[family]
	var out codeScan
	i := 0
	n := len(code)
	isIdent := func(b byte) bool {
		return b == '_' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b == '$'
	}
outer:
	for i < n {
		if spec.longBr && strings.HasPrefix(code[i:], "--[[") {
			j := strings.Index(code[i+4:], "]]")
			if j < 0 {
				break
			}
			i += 4 + j + 2
			continue
		}
		for _, lc := range spec.line {
			if strings.HasPrefix(code[i:], lc) {
				// A # inside an identifier context ($#array in perl) is
				// not a comment; perl's $# is rare enough to ignore.
				for i < n && code[i] != '\n' {
					i++
				}
				continue outer
			}
		}
		for k, bo := range spec.blockOpen {
			if strings.HasPrefix(code[i:], bo) {
				j := strings.Index(code[i+len(bo):], spec.blockClose[k])
				if j < 0 {
					break outer
				}
				i += len(bo) + j + len(spec.blockClose[k])
				continue outer
			}
		}
		ch := code[i]
		if spec.longBr && strings.HasPrefix(code[i:], "[[") {
			j := strings.Index(code[i+2:], "]]")
			if j < 0 {
				out.strs = append(out.strs, code[i+2:])
				break
			}
			out.strs = append(out.strs, code[i+2:i+2+j])
			i += 2 + j + 2
			continue
		}
		if spec.triple && (strings.HasPrefix(code[i:], `"""`) || strings.HasPrefix(code[i:], `'''`)) {
			q := code[i : i+3]
			fstr := i > 0 && (code[i-1] == 'f' || code[i-1] == 'F')
			j := strings.Index(code[i+3:], q)
			body := code[i+3:]
			if j >= 0 {
				body = code[i+3 : i+3+j]
			}
			if fstr {
				out.idents = append(out.idents, identsIn(body)...)
			}
			out.strs = append(out.strs, body)
			if j < 0 {
				break
			}
			i += 3 + j + 3
			continue
		}
		if strings.IndexByte(spec.quotes, ch) >= 0 {
			fstr := family == "python" && i > 0 && (code[i-1] == 'f' || code[i-1] == 'F')
			j := i + 1
			var b strings.Builder
			for j < n && code[j] != ch {
				if code[j] == '\\' && j+1 < n {
					b.WriteByte(code[j+1])
					j += 2
					continue
				}
				if code[j] == '\n' && family == "python" {
					break
				}
				b.WriteByte(code[j])
				j++
			}
			if fstr || family == "ruby" && ch == '"' && strings.Contains(b.String(), "#{") || family == "perl" && ch == '"' && strings.Contains(b.String(), "@{[") {
				out.idents = append(out.idents, identsIn(b.String())...)
			}
			out.strs = append(out.strs, b.String())
			i = j + 1
			continue
		}
		if ch == '`' && spec.execQuote {
			out.execString = true
			i++
			continue
		}
		if strings.IndexByte(spec.codeQuote, ch) >= 0 {
			// Contents are code (js template ${...}, tcl "[...]"): keep
			// scanning inside, but record the text as a string too.
			j := strings.IndexByte(code[i+1:], ch)
			if j >= 0 {
				out.strs = append(out.strs, code[i+1:i+1+j])
			}
			i++
			continue
		}
		if family == "awk" && ch == '|' {
			if i+1 < n && code[i+1] == '|' {
				i += 2
				continue
			}
			out.pipeOp = true
			i++
			continue
		}
		if (family == "ruby" || family == "perl") && ch == '%' && i+1 < n && code[i+1] == 'x' {
			out.execString = true
		}
		if isIdent(ch) && !(ch >= '0' && ch <= '9') {
			j := i
			for j < n && isIdent(code[j]) {
				j++
			}
			id := strings.TrimLeft(code[i:j], "$")
			if id == "qx" && family == "perl" && j < n && !isIdent(code[j]) && code[j] != ' ' {
				out.execString = true
			}
			out.idents = append(out.idents, id)
			i = j
			continue
		}
		i++
	}
	return out
}

var identRe = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]*`)

func identsIn(s string) []string { return identRe.FindAllString(s, -1) }
