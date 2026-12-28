package shellops

import (
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
)

// ghValueFlags and ghBoolFlags are the flags ghLeadingFlags takes before
// gh's command group: the first take the next word as their value.
var ghValueFlags = opts(
	"-R", "--repo", "-b", "--body", "-F", "--body-file", "-t", "--title", "-B", "--base",
	"-H", "--head", "-a", "--assignee", "-l", "--label", "--milestone", "-p", "--project",
	"--reviewer", "-A", "--author", "--author-email", "--state", "-L", "--limit", "-S", "--search",
	"-q", "--jq", "-T", "--template", "-c", "--comment", "--subject", "--match-head-commit",
	"-n", "--notes", "--notes-file", "--target", "--discussion-category", "--notes-start-tag",
	"-f", "--raw-field", "--field", "-X", "--method", "--input", "--hostname", "--cache",
	"--preview", "--json", "--ref", "--description", "--homepage", "--default-branch",
	"--visibility", "--add-topic", "--remove-topic", "--add-label", "--remove-label",
	"--add-assignee", "--remove-assignee", "--add-reviewer", "--remove-reviewer",
	"--add-project", "--remove-project", "--reason", "-j", "--job",
)

var ghBoolFlags = opts(
	"--merge", "--squash", "--rebase", "--auto", "--admin", "--disable-auto", "--delete-branch",
	"-w", "--web", "--draft", "--prerelease", "--latest", "--generate-notes", "--verify-tag",
	"--paginate", "--slurp", "-i", "--include", "--silent", "--verbose", "--yes", "-y",
	"--confirm", "--fill", "--fill-first", "--fill-verbose", "--dry-run", "--no-maintainer-edit",
	"-h", "--help", "--force", "--clobber", "--editor", "--interactive", "--failed", "--debug",
)

const maxGhReadings = 8

// ReasonGhFlags: a gh command whose flags can't be told from the line, or
// with a deciding flag that is there twice, or whose endpoint or alias can't
// be read.
const ReasonGhFlags = "gh-flags"

// ReasonGhMethodHeader: a gh api header that names a method, or whose name
// isn't known before the line runs.
const ReasonGhMethodHeader = "gh-method-header"

// ghFlagSet is the flags of one gh command, by each spelling (--body, -b).
type ghFlagSet map[string]ghFlagDef

type ghFlagDef struct {
	name  string // the long spelling
	value bool   // it takes a value
}

// ghFlagsOf builds a set from words written name, name/x with its short
// letter, or either with a trailing = when the flag takes a value.
func ghFlagsOf(words string) ghFlagSet {
	set := ghFlagSet{"--help": {name: "--help"}}
	for _, w := range strings.Fields(words) {
		w, value := strings.CutSuffix(w, "=")
		long, short, _ := strings.Cut(w, "/")
		d := ghFlagDef{name: "--" + long, value: value}
		set[d.name] = d
		if short != "" {
			set["-"+short] = d
		}
	}
	return set
}

// ghFlags are the flags of each gh command that can take a guarded step,
// from the source of gh v2.108.0 (pkg/cmd).
var ghFlags = map[string]ghFlagSet{
	"pr merge": ghFlagsOf("repo/R= admin author-email/A= auto body/b= body-file/F= delete-branch/d disable-auto " +
		"match-head-commit= merge/m rebase/r squash/s subject/t="),
	"pr close":       ghFlagsOf("repo/R= comment/c= delete-branch/d"),
	"pr comment":     ghFlagsOf("repo/R= " + ghCommentFlags),
	"pr review":      ghFlagsOf("repo/R= approve/a body/b= body-file/F= comment/c request-changes/r"),
	"issue comment":  ghFlagsOf("repo/R= " + ghCommentFlags),
	"issue close":    ghFlagsOf("repo/R= comment/c= duplicate-of= reason/r="),
	"issue transfer": ghFlagsOf("repo/R="),
	"release create": ghFlagsOf(ghReleaseCreateFlags),
	"release new":    ghFlagsOf(ghReleaseCreateFlags),
	"release edit": ghFlagsOf("repo/R= discussion-category= draft latest notes/n= notes-file/F= prerelease tag= " +
		"target= title/t= verify-tag"),
	"workflow run": ghFlagsOf("repo/R= field/F= json raw-field/f= ref/r="),
	"run rerun":    ghFlagsOf("repo/R= debug/d failed job/j="),
	"repo delete":  ghFlagsOf("accept-cascading-deletion-of-private-forks confirm yes"),
	// -h is --homepage here.
	"repo edit": ghFlagsOf("accept-visibility-change-consequences add-topic= allow-forking allow-update-branch " +
		"default-branch= delete-branch-on-merge description/d= enable-advanced-security enable-auto-merge " +
		"enable-discussions enable-issues enable-merge-commit enable-projects enable-rebase-merge " +
		"enable-secret-scanning enable-secret-scanning-push-protection enable-squash-merge enable-wiki " +
		"homepage/h= remove-topic= squash-merge-commit-message= template visibility="),
	"repo archive": ghFlagsOf("confirm yes/y"),
	"repo rename":  ghFlagsOf("repo/R= confirm yes/y"),
	"repo sync":    ghFlagsOf("branch/b= force source/s="),
	"alias set":    ghFlagsOf("clobber shell/s"),
	"api": ghFlagsOf("allow-escape-sequences cache= field/F= header/H= hostname= include/i input= jq/q= method/X= " +
		"paginate preview/p= raw-field/f= silent slurp template/t= verbose"),
}

const (
	ghCommentFlags = "attach= body/b= body-file/F= create-if-none delete-last edit-last editor/e web/w yes"

	ghReleaseCreateFlags = "repo/R= discussion-category= draft/d fail-on-no-commits generate-notes latest notes/n= " +
		"notes-file/F= notes-from-tag notes-start-tag= prerelease/p target= title/t= verify-tag"
)

// ghReading is one way of reading gh's words: its positional words in order,
// the command group and subcommand first, and its flags.
type ghReading struct {
	pos   []arg
	flags []ghFlag
	// shifted: a word taken as a flag's value may be a flag of its own.
	shifted bool
	// allLiteral: every one of gh's words is known before the line runs.
	allLiteral bool
	// unknown: a flag the command's set doesn't have. hidden: one that may
	// be, or may hold, any flag of the command.
	unknown, hidden bool
}

type ghFlag struct {
	name  string // the long spelling, whichever the line has
	value arg
	has   bool
	// unsure: the word before it may take it as its value.
	unsure bool
}

// ghPath is one way of finding gh's command: its words, and the rest.
type ghPath struct {
	words, args []arg
	// alt: not the way gh's flag library finds it, if every flag before
	// the command is one gh has.
	alt bool
}

// ghPaths finds the command as gh's library does (cobra v1.10.2, Find): a
// flag before it takes the next word unless its value is in its own word,
// several short flags share the word, or it is --help or --version. Any
// other flag than --repo, and one with a run-time part, is read the other
// way too, unless its word has an = before any run-time part, or is a short
// flag and more, all written out. Unlike the library it goes on after a --.
// The second return is false past maxGhReadings.
func ghPaths(rest []arg) ([]ghPath, bool) {
	type state struct {
		words []int
		i     int
		alt   bool
	}
	ok := true
	var out []ghPath
	stack := []state{{}}
	for len(stack) > 0 {
		st := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		dash := false
		for st.i < len(rest) && len(st.words) < 2 {
			a := rest[st.i]
			v := a.val
			if len(st.words) == 1 {
				if g := rest[st.words[0]].val; g != "alias" && ghGated[g] == nil {
					break
				}
			}
			switch {
			case dash || len(v) < 2 || v[0] != '-':
				st.words = append(st.words, st.i)
				st.i++
				continue
			case v == "--" && a.literal:
				dash = true
				st.i++
				continue
			}
			known, _, _ := strings.Cut(v, NonLiteral)
			own := strings.Contains(known, "=") || a.literal && v[1] != '-' && len(v) > 2
			if own || a.literal && (v == "--help" || v == "--version") {
				st.i++
				continue
			}
			next, other := st.i+2, st.i+1
			if !a.literal {
				next, other = other, next
			}
			if !a.literal || v != "-R" && v != "--repo" {
				if len(out)+len(stack)+1 >= maxGhReadings {
					ok = false
				} else {
					stack = append(stack, state{words: append([]int(nil), st.words...), i: other, alt: true})
				}
			}
			st.i = next
		}
		p := ghPath{alt: st.alt}
		for i, a := range rest {
			if len(st.words) > 0 && i == st.words[0] || len(st.words) > 1 && i == st.words[1] {
				p.words = append(p.words, a)
			} else {
				p.args = append(p.args, a)
			}
		}
		out = append(out, p)
	}
	return out, ok
}

// ghMayBeFlag reports whether gh's library may read a word as a flag. It
// takes a lone "-" as a plain word, and no flag's name starts with a space.
func ghMayBeFlag(v string) bool {
	return len(v) > 1 && v[0] == '-' && !strings.ContainsAny(v[1:2], " \t\n")
}

// readGhFlags splits a command's words by its flags as gh's library does
// (pflag v1.1.0): the letters of a short word are read one by one until one
// takes a value, which is the rest of the word, after an = if there is one,
// or the next word.
func readGhFlags(words, args []arg, set ghFlagSet) ghReading {
	r := ghReading{pos: append([]arg(nil), words...)}
	// shaky: the word before may take this one as its value.
	shaky := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		v := a.val
		unsure := shaky
		shaky = false
		if v == "--" && a.literal {
			r.pos = append(r.pos, args[i+1:]...)
			break
		}
		if len(v) < 2 || v[0] != '-' {
			r.pos = append(r.pos, a)
			continue
		}
		own := func(d ghFlagDef, val string) {
			r.flags = append(r.flags, ghFlag{name: d.name, has: true, unsure: unsure,
				value: arg{val: val, literal: a.literal, glob: a.glob}})
		}
		bare := func(d ghFlagDef) {
			f := ghFlag{name: d.name, unsure: unsure}
			if d.value && i+1 < len(args) {
				i++
				f.value, f.has = args[i], true
				// Where the flag is itself a value, this word is a flag.
				r.shifted = r.shifted || unsure && ghMayBeFlag(f.value.val)
			}
			r.flags = append(r.flags, f)
		}
		if strings.HasPrefix(v, "--") {
			name, val, has := strings.Cut(v, "=")
			switch d, ok := set[name]; {
			case !ok:
				r.unknown, shaky = true, !has
				r.hidden = r.hidden || strings.Contains(name, NonLiteral)
			case has:
				own(d, val)
			default:
				bare(d)
			}
			continue
		}
		for s := v[1:]; s != ""; {
			letter, val := s[:1], s[1:]
			d, ok := set["-"+letter]
			if letter == "h" && d.value && val == "" && i+1 == len(args) {
				// The last word gives no value, so gh stops here.
				ok = false
			}
			if !ok && letter == "h" {
				// The library's own help letter.
				d, ok = set["--help"], true
			}
			switch {
			case !ok:
				r.unknown, shaky = true, true
				r.hidden = r.hidden || val != "" || letter == NonLiteral
				val = ""
			case len(val) > 1 && val[0] == '=':
				own(d, val[1:])
				val = ""
			case d.value && val != "":
				own(d, val)
				// A run-time value may be empty; then the next word is it.
				shaky = strings.HasPrefix(val, NonLiteral)
				val = ""
			default:
				bare(d)
			}
			s = val
		}
	}
	return r
}

// ghLeadingFlags returns "" when every flag before gh's command group is
// --version or in ghValueFlags or ghBoolFlags, a switch written without a
// value, and else the reason. An unknown one there (or a word that may expand
// to a flag) could take the group as its value and move the verb, which
// ghPaths can miss when both ways land in ungated groups. A word built at run
// time may be the group itself: it isn't a flag, and has the reason of a
// command that can't be read.
func ghLeadingFlags(rest []arg) string {
	for i := 0; i < len(rest); i++ {
		a := rest[i]
		v := a.val
		name, _, has := strings.Cut(v, "=")
		// own: a flag that holds its value in its own word, which is one
		// word however it expands. One joined to its letter at run time
		// counts only when a word that isn't a flag follows.
		own := has && strings.HasPrefix(v, "--") && ghValueFlags[name] ||
			len(v) > 2 && v[1] != '-' && ghValueFlags[v[:2]] &&
				(!strings.HasPrefix(v[2:], NonLiteral) ||
					i+1 < len(rest) && rest[i+1].literal && !strings.HasPrefix(rest[i+1].val, "-"))
		own = own && (a.literal || a.oneField)
		switch {
		case !a.literal && strings.HasPrefix(v, NonLiteral):
			return ReasonUnmodelled
		case own:
		case !a.literal && strings.HasPrefix(v, "-"):
			return ReasonGhFlags
		case !a.literal || v == "--" || !strings.HasPrefix(v, "-") || len(v) < 2:
			return ""
		case ghBoolFlags[v] || v == "--version":
		case ghValueFlags[v]:
			i++
		default:
			return ReasonGhFlags
		}
	}
	return ""
}

// help reports a reading that holds gh's help flag as a flag of its own:
// not after --, not the value of the option before it, and not --help=x.
// pflag keeps a flag's last value, so a later --help=false or -h=false
// turns it off again. A word only known at run time (an expansion, or the
// words xargs adds) could be such a flag, or could be an option that takes
// the --help after it as its value, so a reading with one gets no help.
func (r ghReading) help() bool {
	if !r.allLiteral {
		return false
	}
	help := false
	for _, f := range r.flags {
		if f.name == "--help" {
			help = !f.has && !f.unsure
		}
	}
	return help
}

func (r ghReading) flagsNamed(names ...string) []ghFlag {
	var out []ghFlag
	for _, f := range r.flags {
		for _, n := range names {
			if f.name == n {
				out = append(out, f)
			}
		}
	}
	return out
}

// switched reads a flag that takes no value, in every place the line has it:
// on when one of them isn't written as off, off when one is. sure is false
// when it is there twice, has a value that can't be read, or may be another
// word's value.
func (r ghReading) switched(name string) (on, off, sure bool) {
	fs := r.flagsNamed(name)
	sure = !r.shifted && len(fs) <= 1
	for _, f := range fs {
		v, known := true, true
		if f.has {
			b, err := strconv.ParseBool(f.value.val)
			known = err == nil && f.value.literal && !f.value.glob
			v = b || !known
		}
		on, off = on || v, off || !v
		sure = sure && known && !f.unsure
	}
	return on, off, sure
}

// mayHideFlag reports a word only known at run time that may be a flag:
// one that starts with its run-time part or with a glob character, on a
// line with more words than the command takes.
func (r ghReading) mayHideFlag(takes int) bool {
	if len(r.pos) <= takes {
		return false
	}
	for _, a := range r.pos {
		if !a.literal && strings.HasPrefix(a.val, NonLiteral) || a.glob && strings.IndexAny(a.pattern(), "*?[{") == 0 {
			return true
		}
	}
	return false
}

// The gh command groups and their subcommands. A gated group's subcommand
// list holds the ones the gate knows: a word not in it under that group is
// unresolved rather than guessed at.
var ghGated = map[string]map[string]bool{
	"pr": opts("list", "ls", "view", "create", "new", "checkout", "co", "checks", "close", "comment",
		"diff", "edit", "lock", "merge", "ready", "reopen", "review", "status", "unlock",
		"update-branch", "revert"),
	"issue": opts("list", "ls", "view", "create", "new", "close", "comment", "delete", "develop",
		"edit", "lock", "pin", "reopen", "status", "transfer", "unlock", "unpin"),
	"release": opts("list", "ls", "view", "create", "new", "delete", "delete-asset", "download",
		"edit", "upload", "verify", "verify-asset"),
	"workflow": opts("list", "ls", "view", "run", "enable", "disable"),
	"repo": opts("list", "ls", "view", "create", "new", "clone", "fork", "delete", "edit", "archive",
		"unarchive", "rename", "set-default", "sync", "deploy-key", "autolink", "gitignore", "license"),
	"run": opts("list", "ls", "view", "watch", "rerun", "cancel", "delete", "download"),
}

// ghGroupKinds is what an unreadable subcommand under a gated group could
// be.
var ghGroupKinds = map[string][]Kind{
	"pr":       {PRMerge, PRClose, Posting},
	"issue":    {IssueClose, Posting},
	"release":  {ReleaseCreate},
	"workflow": {ReleaseWorkflow},
	"repo":     {RepoDelete, ForgeSettings, ForcePush},
	"run":      {ReleaseWorkflow},
}

// ghUngated groups read nothing the catalog names.
var ghUngated = opts(
	"auth", "browse", "codespace", "cs", "gist", "org", "project", "label", "cache", "search",
	"secret", "variable", "ssh-key", "gpg-key", "status", "config", "completion", "attestation",
	"ruleset", "rs", "help", "version", "copilot", "agent-task", "preview", "extension", "ext",
	"extensions", "alias", "api",
)

// ghFlagsFor is the flag set of the command words name, and whether that
// command can take a guarded step. Of any other command only --repo and
// --help are known.
func ghFlagsFor(words []arg) (ghFlagSet, bool) {
	var key []string
	for _, w := range words {
		key = append(key, w.val)
	}
	if set, ok := ghFlags[strings.Join(key, " ")]; ok {
		return set, true
	}
	return ghFlagsOf("repo/R="), false
}

// gh reads a gh command.
func (c *classifier) gh(rest []arg, argvW []string, sc *scope, depth int, via string) {
	if reason := ghLeadingFlags(rest); reason != "" {
		c.unresolved(reason, ghKinds, argvW, sc, via)
	}
	paths, ok := ghPaths(rest)
	if !ok {
		c.unresolved(ReasonLimit, ghKinds, argvW, sc, via)
	}
	// A help word counts only when the text writes it (helpFromText):
	// one a variable held may not be there when gh runs.
	allLiteral := true
	for _, a := range rest {
		if !a.literal || !helpFromText(a) {
			allLiteral = false
			break
		}
	}
	for _, p := range paths {
		set, guarded := ghFlagsFor(p.words)
		if p.alt && !guarded {
			continue
		}
		r := readGhFlags(p.words, p.args, set)
		r.allLiteral = allLiteral
		c.ghReading(r, argvW, sc, depth, via)
	}
}

func (c *classifier) ghReading(r ghReading, argvW []string, sc *scope, depth int, via string) {
	op := func(k Kind) {
		c.addOp(Operation{Kind: k, Argv: argvW, Dir: sc.dirOrEmpty(), Via: via})
	}
	unres := func(reason string, ks ...Kind) {
		c.unresolved(reason, ks, argvW, sc, via)
	}
	if len(r.pos) == 0 {
		return
	}
	g := r.pos[0]
	if !g.literal || g.glob || !helpFromText(g) {
		// gh help taken from a variable may not be there when gh runs
		// (see helpFromText).
		unres(ReasonNonLiteralWord, ghKinds...)
		return
	}
	group := g.val
	subs, gated := ghGated[group]
	known := ghUngated[group] || gated && (len(r.pos) < 2 || subs[r.pos[1].val])
	if !c.noHelp && r.help() && known {
		// A built-in command asked for its help prints it and runs
		// nothing. An extension or an alias gets --help as one of its own
		// words.
		return
	}
	switch group {
	case "api":
		c.ghAPI(r, argvW, sc, via)
		return
	case "alias":
		c.ghAlias(r, argvW, sc, depth, via)
		return
	}
	if !gated {
		if ghUngated[group] {
			return
		}
		unres(ReasonGhExtension, ghKinds...)
		return
	}
	if len(r.pos) < 2 {
		return
	}
	s := r.pos[1]
	if !s.literal || s.glob {
		unres(ReasonNonLiteralWord, ghGroupKinds[group]...)
		return
	}
	sub := s.val
	if !subs[sub] {
		unres(ReasonGhSubcommand, ghGroupKinds[group]...)
		return
	}
	switch group + " " + sub {
	case "pr merge":
		op(PRMerge)
	case "pr close":
		op(PRClose)
	case "pr comment", "pr review", "issue comment":
		op(Posting)
	case "issue close", "issue transfer":
		op(IssueClose)
	case "release create", "release new":
		op(ReleaseCreate)
	case "release edit":
		// A flag written out gives its step, whatever another word may be.
		_, off, sure := r.switched("--draft")
		if off {
			op(ReleaseCreate)
		}
		if !sure || r.unknown || r.mayHideFlag(3) {
			unres(ReasonGhFlags, ReleaseCreate)
		}
	case "workflow run":
		if len(r.pos) < 3 {
			// gh prompts for the workflow: it could be any.
			unres(ReasonUnlistedWorkflow, ReleaseWorkflow)
			return
		}
		c.workflowName(r.pos[2], r, argvW, sc, via)
	case "run rerun":
		// The run's workflow is the repository's to say. The operation
		// stays unresolved; when the line names the run exactly it
		// carries the run, for a caller that can look it up.
		t := c.rerunTarget(sc, r)
		c.addOp(Operation{Kind: Unresolved, CouldBe: []Kind{ReleaseWorkflow}, Reason: ReasonUnlistedWorkflow,
			Argv: argvW, Dir: sc.dirOrEmpty(), Via: via, Run: t})
	case "repo delete":
		op(RepoDelete)
	case "repo edit", "repo archive", "repo rename":
		op(ForgeSettings)
	case "repo sync":
		on, _, sure := r.switched("--force")
		if on {
			op(ForcePush)
		}
		// The repository may be left out, so a run-time word may be a flag.
		if !sure || r.unknown || r.mayHideFlag(2) {
			unres(ReasonGhFlags, ForcePush)
		}
	}
}

// workflowName matches a workflow word against the listed release
// workflows. Anything else is unresolved: only the repository knows which
// workflow a number or a display name is, and a file the list doesn't name
// may still be a release workflow by its display name. gh reads a word
// ending .yml or .yaml as a file name, so when the line settles its
// repository and its ref a file carries a target, for a caller that can read
// the workflow's name.
func (c *classifier) workflowName(w arg, r ghReading, argvW []string, sc *scope, via string) {
	if !w.literal || w.glob {
		c.unresolved(ReasonNonLiteralWord, []Kind{ReleaseWorkflow}, argvW, sc, via)
		return
	}
	if c.isReleaseWorkflow(w.val) {
		c.addOp(Operation{Kind: ReleaseWorkflow, Argv: argvW, Dir: sc.dirOrEmpty(), Via: via})
		return
	}
	var t *RunTarget
	if isWorkflowFile(w.val) && repoSegment(w.val) && !r.unknown && len(r.pos) == 3 {
		if ref, ok := workflowRunRef(r); ok {
			if t = c.repoTarget(sc, r, ""); t != nil {
				t.Workflow, t.Ref = w.val, ref
			}
		}
	}
	c.addOp(Operation{Kind: Unresolved, CouldBe: []Kind{ReleaseWorkflow}, Reason: ReasonUnlistedWorkflow,
		Argv: argvW, Dir: sc.dirOrEmpty(), Via: via, Run: t})
}

// workflowRunRef is the ref a gh workflow run names, "" when it names none.
// ok is false when the line doesn't settle it: --ref twice, a value that
// isn't a literal ref name (see refName), one that may be another flag's
// value, or --json with a value.
func workflowRunRef(r ghReading) (ref string, ok bool) {
	for _, f := range r.flagsNamed("--json") {
		// It takes no value: the inputs come on stdin.
		if f.has {
			return "", false
		}
	}
	refs := r.flagsNamed("--ref")
	if len(refs) == 0 {
		return "", true
	}
	f := refs[0]
	if len(refs) > 1 || !f.has || f.unsure || !f.value.literal || f.value.glob || !refName(f.value.val) {
		return "", false
	}
	return f.value.val, true
}

// dispatchRef is the ref a REST dispatch of a workflow names in its fields,
// "" when it names none. ok is false when the call doesn't settle it: fields
// that aren't all known, ref twice or in another shape, a value gh or
// GitHub could read as something other than that ref name, or a query string.
func dispatchRef(ep string, fields []apiField, fieldsKnown bool) (ref string, ok bool) {
	if !fieldsKnown || strings.ContainsAny(ep, "?#%") {
		return "", false
	}
	named := false
	for _, f := range fields {
		if !strings.EqualFold(strings.TrimSpace(f.key), "ref") {
			continue
		}
		if f.key != "ref" || named || f.again || !f.literal || !refName(f.val) || f.typed && typedField(f.val) {
			return "", false
		}
		named, ref = true, f.val
	}
	return ref, true
}

// typedField reports a -F value gh sends as something other than a string.
func typedField(v string) bool {
	return v == "true" || v == "false" || v == "null" || allDigits(strings.TrimLeft(v, "+-"), len(v))
}

// refName reports whether s is a branch or tag name made only of characters
// that mean nothing else to gh or in a git revision.
func refName(s string) bool {
	if s == "" || len(s) > 250 || strings.Contains(s, "..") || strings.Contains(s, "//") || strings.ContainsAny(s[:1], "-/.=@") || strings.ContainsAny(s[len(s)-1:], "/.") {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("._/+-#@=,", r)) {
			return false
		}
	}
	return true
}

// rerunTarget is the run or the job a gh run rerun names, or nil when the
// line doesn't name exactly one: a job counts when --job, in all its
// spellings together, is there once and no run is named beside it, and every
// flag has to be one gh run rerun has.
func (c *classifier) rerunTarget(sc *scope, r ghReading) *RunTarget {
	if r.unknown {
		return nil
	}
	jobs := r.flagsNamed("--job")
	switch {
	case len(jobs) == 0 && len(r.pos) == 3:
		return c.runTarget(sc, r.pos[2], false, r, "")
	case len(jobs) == 1 && jobs[0].has && !jobs[0].unsure && len(r.pos) == 2:
		return c.runTarget(sc, jobs[0].value, true, r, "")
	}
	return nil
}

func isWorkflowFile(name string) bool {
	n := strings.ToLower(name)
	return strings.HasSuffix(n, ".yml") || strings.HasSuffix(n, ".yaml")
}

func (c *classifier) isReleaseWorkflow(name string) bool {
	return releaseWorkflowIn(c.relWF, name)
}

// IsReleaseWorkflow reports whether a workflow file name, path or display
// name is one of o.ReleaseWorkflows, matched as the classifier matches a
// workflow word.
func (o Options) IsReleaseWorkflow(name string) bool {
	set := make(map[string]bool, len(o.ReleaseWorkflows))
	for _, w := range o.ReleaseWorkflows {
		set[strings.ToLower(w)] = true
	}
	return releaseWorkflowIn(set, name)
}

// releaseWorkflowIn matches a workflow word, file path or display name
// against the list. A list entry or a name written as a path matches by its
// file's base name, and a run's path that names its ref
// (.github/workflows/x.yml@refs/heads/main) by the file before the @.
func releaseWorkflowIn(set map[string]bool, name string) bool {
	n := strings.ToLower(name)
	if i := strings.Index(n, "@"); i > 0 && strings.Contains(n[:i], "/") {
		n = n[:i]
	}
	if set[n] || set[path.Base(n)] {
		return true
	}
	for w := range set {
		b := path.Base(w)
		if b == n || b == path.Base(n) || strings.TrimSuffix(strings.TrimSuffix(b, ".yml"), ".yaml") == n {
			return true
		}
	}
	return false
}

// runTarget is the run (or job) a re-run names, or nil when the line
// doesn't name it exactly: an id that isn't literal digits, or no
// repository (see repoTarget).
func (c *classifier) runTarget(sc *scope, id arg, job bool, r ghReading, repo string) *RunTarget {
	if !id.literal || id.glob || !allDigits(id.val, 20) {
		return nil
	}
	t := c.repoTarget(sc, r, repo)
	if t != nil {
		t.ID, t.Job = id.val, job
	}
	return t
}

// movesGHTarget reports whether a variable the line sets or exports can make
// gh act on a repository or host other than the one the gate's lookup reads:
// GH_ variables directly, GIT_ variables through the repository and remotes
// gh resolves {owner}/{repo} from (GIT_DIR, GIT_CONFIG_* url.insteadOf), and
// HOME and XDG_CONFIG_HOME through the config gh reads its default host from.
func movesGHTarget(name string) bool {
	return strings.HasPrefix(name, "GH_") || strings.HasPrefix(name, "GIT_") ||
		name == "HOME" || name == "XDG_CONFIG_HOME"
}

// repoTarget is the repository a gh call acts on, or nil when the line
// doesn't name it exactly: a repository that isn't one literal OWNER/REPO or
// HOST/OWNER/REPO, a directory the walk lost without a repository, any
// write to a variable that can move gh elsewhere (see scope.noteWrite), an
// env with any option, a program that switches user, git configuration the
// line can't see, or a line whose commands can't be read for certain.
// repo, when not empty, is the repository a REST path names; otherwise
// -R/--repo is read from r.
func (c *classifier) repoTarget(sc *scope, r ghReading, repo string) *RunTarget {
	if sc.broken || sc.lookupUnknown || sc.cfgUnknown || sc.ghMoved {
		return nil
	}
	for name := range sc.exported {
		if movesGHTarget(name) {
			return nil
		}
	}
	t := &RunTarget{}
	if repo == "" {
		rs := r.flagsNamed("--repo")
		if len(rs) > 1 {
			return nil
		}
		if len(rs) == 1 {
			if !rs[0].has || rs[0].unsure || !rs[0].value.literal || rs[0].value.glob {
				return nil
			}
			repo = rs[0].value.val
		}
	}
	if repo != "" {
		parts := strings.Split(repo, "/")
		switch len(parts) {
		case 2:
		case 3:
			if !hostName(parts[0]) {
				return nil
			}
			t.Host, parts = parts[0], parts[1:]
		default:
			return nil
		}
		if !repoSegment(parts[0]) || !repoSegment(parts[1]) {
			return nil
		}
		t.Repo = parts[0] + "/" + parts[1]
		return t
	}
	if !sc.dirKnown || sc.dir == "" {
		return nil
	}
	t.Dir = sc.dir
	return t
}

// apiTarget is the run, job or workflow file a REST path names
// (repos/O/R/actions/runs/ID/rerun, .../rerun-failed-jobs,
// .../actions/jobs/ID/rerun, .../actions/workflows/FILE/dispatches), or nil.
// ref is the one a dispatch names. {owner}/{repo} is the directory's
// repository, as gh fills it in. A full URL names its host in a way the path
// no longer shows, so it gets no target.
func (c *classifier) apiTarget(r ghReading, ep arg, segs []string, ref string, sc *scope) *RunTarget {
	if strings.Contains(ep.val, "://") {
		return nil
	}
	repo := ""
	if !(segs[1] == "{owner}" && segs[2] == "{repo}") {
		if !repoSegment(segs[1]) || !repoSegment(segs[2]) {
			return nil
		}
		repo = segs[1] + "/" + segs[2]
	}
	if r.unknown {
		return nil
	}
	var t *RunTarget
	if segs[4] == "workflows" {
		// segs is lower-cased, and a file's name keeps its case.
		file := path.Base(path.Dir(path.Clean(ep.val)))
		if !isWorkflowFile(file) || !repoSegment(file) || !strings.EqualFold(file, segs[5]) {
			return nil
		}
		if t = c.repoTarget(sc, r, repo); t != nil {
			t.Workflow, t.Ref = file, ref
		}
	} else {
		t = c.runTarget(sc, arg{val: segs[5], literal: true}, segs[4] == "jobs", r, repo)
	}
	if t == nil {
		return nil
	}
	hs := r.flagsNamed("--hostname")
	if len(hs) > 1 {
		return nil
	}
	if len(hs) == 1 {
		if !hs[0].has || hs[0].unsure || !hs[0].value.literal || hs[0].value.glob || !hostName(hs[0].value.val) {
			return nil
		}
		t.Host = hs[0].value.val
	}
	return t
}

func allDigits(s string, max int) bool {
	if s == "" || len(s) > max {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func repoSegment(s string) bool {
	if s == "" || s == "." || s == ".." {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '_' || r == '-') {
			return false
		}
	}
	return true
}

func hostName(s string) bool {
	if s == "" || strings.HasPrefix(s, "-") || strings.HasPrefix(s, ".") {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '-') {
			return false
		}
	}
	return true
}

// ghAlias reads gh alias set: the expansion runs later as gh words, or as
// shell text with a leading ! or --shell.
func (c *classifier) ghAlias(r ghReading, argvW []string, sc *scope, depth int, via string) {
	if len(r.pos) < 2 || r.pos[1].val != "set" {
		if len(r.pos) >= 2 && r.pos[1].val == "import" {
			c.unresolved(ReasonRunTime, ghKinds, argvW, sc, via)
		}
		return
	}
	if len(r.pos) < 4 {
		return
	}
	exp := r.pos[3]
	if !exp.literal {
		c.unresolved(ReasonNonLiteralText, ghKinds, argvW, sc, ViaExecSlot)
		return
	}
	shell, _, sure := r.switched("--shell")
	either := !sure || r.unknown || r.mayHideFlag(4)
	if either || exp.val == "-" {
		// - reads the expansion from standard input.
		c.unresolved(ReasonGhFlags, ghKinds, argvW, sc, via)
	}
	if exp.val == "-" {
		return
	}
	text, bang := strings.CutPrefix(exp.val, "!")
	if shell || bang || either {
		c.classifyText(text, dialectBash, c.child(sc), depth+1, ViaExecSlot)
	}
	if !bang && (!shell || either) {
		c.classifyText("gh "+text, dialectBash, c.child(sc), depth+1, ViaExecSlot)
	}
}

// apiField is one -f/-F field of a gh api call.
type apiField struct {
	key     string
	val     string
	literal bool
	// typed: given with -F, which sends some values as other than strings.
	typed bool
	// filled: gh fills in a name in val, so it isn't literal, but the rest of
	// it is written out.
	filled bool
	// again: the body may name the field again, or does.
	again bool
}

// ghFilled matches the names gh api fills in from the current repository, in
// the endpoint and in a typed field.
var ghFilled = regexp.MustCompile(`:(owner|repo|branch)\b|\{(owner|repo|branch)\}`)

// ghOpenPaths are the paths under repos/{owner}/{repo} whose next segments may
// decide the step; * is any one segment. branches isn't one of them, so that a
// new name for {branch} and its protection are read by the rest of the path.
var ghOpenPaths = []string{"", "pulls", "pulls/*", "issues", "issues/*", "branches/*",
	"actions", "actions/runs", "actions/runs/*", "actions/jobs", "actions/jobs/*",
	"actions/workflows", "actions/workflows/*", "git", "git/refs"}

// ghFillsPath reports a path in which a name gh fills in may decide the step:
// the first segment, one right after a path of ghOpenPaths, or the one after
// orgs/{owner}. A branch in the place of an owner or a repository counts too,
// since it may hold several segments. The name of a branch under
// git/refs/heads is judged with that path.
func ghFillsPath(segs []string) bool {
	for i, s := range segs {
		if !ghFilled.MatchString(s) {
			continue
		}
		branch := strings.Contains(s, "branch")
		switch {
		case i == 0, segs[0] == "orgs" && (i == 2 || i == 1 && branch), segs[0] == "repos" && i < 3 && branch:
			return true
		case segs[0] == "repos" && i > 2:
			before := strings.Join(segs[3:i], "/")
			for _, open := range ghOpenPaths {
				if ok, _ := path.Match(open, before); ok {
					return true
				}
			}
		}
	}
	return false
}

// ghMethodHeader reports a header whose name asks for a method, in any case,
// or isn't known before the line runs.
func ghMethodHeader(h arg) bool {
	name, _, plain := strings.Cut(h.val, ":")
	if (!h.literal || h.glob) && (!plain || strings.ContainsAny(name, NonLiteral+"*?[{~")) {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "x-http-method-override", "x-http-method", "x-method-override":
		return true
	}
	return false
}

// ghAPI reads gh api: the endpoint, the method and the fields.
func (c *classifier) ghAPI(r ghReading, argvW []string, sc *scope, via string) {
	op := func(k Kind) {
		c.addOp(Operation{Kind: k, Argv: argvW, Dir: sc.dirOrEmpty(), Via: via})
	}
	unres := func(reason string, ks ...Kind) {
		c.unresolved(reason, ks, argvW, sc, via)
	}
	if len(r.pos) < 2 {
		return
	}
	ep := r.pos[1]
	// Words after another program's name, or in a text that may not be what
	// runs (noHelp), may be that program's own, so what only gh api's rules
	// make doubtful says nothing there: a flag it lacks and the word after
	// it, a second plain word, a header, a field named twice, or a name gh
	// fills in.
	own := c.noHelp
	// gh api takes a method by name from -X only.
	for _, h := range r.flagsNamed("--header") {
		if !own && ghMethodHeader(h.value) {
			unres(ReasonGhMethodHeader, ghKinds...)
			break
		}
	}
	// Fields.
	var fields []apiField
	fieldsKnown := true
	// open: the start of each field name that is only known once the line
	// runs, empty for one that may be any name.
	var open []string
	for _, f := range r.flagsNamed("--raw-field", "--field") {
		if !f.has || !f.value.literal {
			fieldsKnown = false
			key, _, eq := strings.Cut(f.value.val, "=")
			if start, _, rt := strings.Cut(key, NonLiteral); rt || !eq {
				open = append(open, strings.ToLower(start))
			}
			continue
		}
		k, v, _ := strings.Cut(f.value.val, "=")
		// A key ends at its first [, which gh reads as a nested one's start.
		k, _, nested := strings.Cut(k, "[")
		file := f.name == "--field" && strings.HasPrefix(v, "@")
		filled := !own && f.name == "--field" && !file && !nested && ghFilled.MatchString(v)
		again := false
		for i := range fields {
			if !own && strings.EqualFold(fields[i].key, k) {
				// Named twice: it isn't clear which one counts.
				fields[i].again, again = true, true
			}
		}
		fields = append(fields, apiField{key: k, val: v, literal: !nested && !file && !filled, typed: f.name == "--field", filled: filled, again: again})
	}
	if len(r.flagsNamed("--input")) > 0 {
		fieldsKnown = false
		open = append(open, "")
	}
	for i, f := range fields {
		for _, start := range open {
			if strings.HasPrefix(strings.ToLower(f.key), start) {
				fields[i].again = true
			}
		}
	}
	// writes holds the methods that may change something: the one gh takes
	// for a body, or each one written out with -X.
	writes := map[string]bool{}
	body := len(fields) > 0 || !fieldsKnown
	if body {
		writes["POST"] = true
	}
	unsure := r.hidden || r.shifted
	// runTime: a method only known once the line runs.
	runTime := false
	if ms := r.flagsNamed("--method"); len(ms) > 0 {
		writes = map[string]bool{}
		written := false
		for _, f := range ms {
			unsure = unsure || len(ms) > 1 || f.unsure && body
			if !f.has || !f.value.literal {
				runTime = true
				continue
			}
			written = true
			// The method's case doesn't matter.
			if m := strings.ToUpper(f.value.val); m != "GET" && m != "HEAD" {
				writes[m] = true
			}
		}
		if !written {
			unres(ReasonGhFlags, ghKinds...)
			return
		}
	}
	read := len(writes) == 0
	if len(r.pos) > 2 {
		// gh api takes one endpoint. Of two it isn't clear which is meant,
		// which matters unless both are known and the call only reads.
		for _, w := range r.pos[1:] {
			segs := normaliseEndpoint(w.val)
			unsure = unsure || !read || !w.literal || w.glob || len(segs) == 1 && segs[0] == "graphql"
		}
	}
	if !own && (unsure || r.unknown && !read) || own && runTime {
		unres(ReasonGhFlags, ghKinds...)
	}
	if !ep.literal || ep.glob {
		// An endpoint built at run time, or an unquoted glob
		// (repos/o/r/pulls?state=all), could be any path, so a call that
		// can write could be any gh operation. A GET or HEAD (no -X other
		// than those, and no body flag making gh default to POST) changes
		// nothing, whatever the path, unless a glob could match the graphql
		// endpoint, whose query may be a mutation. A glob qualifier can run
		// code of its own. The reason is the one any command word built at
		// run time has; a flag's value has ReasonGhFlags.
		globGraphQL := ep.glob && !strings.Contains(ep.val, NonLiteral) && globCouldBeGraphQL(ep.pattern())
		if !read || ep.hasQual || globGraphQL {
			unres(ReasonNonLiteralWord, ghKinds...)
		}
		return
	}
	segs := normaliseEndpoint(ep.val)
	named := func(name string) (out []apiField) {
		for _, f := range fields {
			if strings.EqualFold(f.key, name) {
				out = append(out, f)
			}
		}
		return out
	}
	// fieldIs reads a field: yes when one written out is want (case folded),
	// maybe when the body may give it another value: one that isn't literal,
	// may be named again, or is missing while the fields aren't all known.
	fieldIs := func(name, want string) (yes, maybe bool) {
		fs := named(name)
		maybe = len(fs) == 0 && !fieldsKnown
		for _, f := range fs {
			yes = yes || f.literal && strings.EqualFold(f.val, want)
			// Only a plain true or false is known.
			known := want != "true" && want != "false" ||
				strings.EqualFold(f.val, "true") || strings.EqualFold(f.val, "false")
			maybe = maybe || !f.literal || f.again || !known
		}
		return yes, maybe
	}
	if len(segs) == 1 && segs[0] == "graphql" {
		// A query that isn't sure is still judged by what is written out.
		open := false
		for _, f := range fields {
			if f.key == "query" && (f.again || f.filled) {
				open = true
				if f.literal || f.filled {
					f.literal, f.filled, f.again = true, false, false
					c.ghGraphQL([]apiField{f}, true, argvW, sc, via)
				}
			}
		}
		if open {
			unres(ReasonGraphQLInput, gqlInputKinds()...)
			return
		}
		c.ghGraphQL(fields, fieldsKnown, argvW, sc, via)
		return
	}
	if !own && ghFillsPath(segs) && (!read || len(segs) == 1) {
		unres(ReasonGhFlags, ghKinds...)
	}
	if read {
		return
	}
	n := len(segs)
	isRepo := n >= 3 && segs[0] == "repos"
	at := func(i int, s string) bool { return i < n && segs[i] == s }
	// step adds k when the field gives it, and what the body may still do.
	step := func(k Kind, name, want string) {
		yes, maybe := fieldIs(name, want)
		if yes {
			op(k)
		}
		if maybe {
			unres(ReasonAPIFields, k)
		}
	}
	// GitHub takes POST for an update as it takes PATCH.
	update := writes["PATCH"] || writes["POST"]
	switch {
	case isRepo && n == 3:
		if writes["DELETE"] {
			op(RepoDelete)
		}
		if update || writes["PUT"] {
			op(ForgeSettings)
		}
	case isRepo && n == 6 && at(3, "pulls") && at(5, "merge"):
		op(PRMerge)
	case isRepo && n == 4 && at(3, "merges"):
		op(PRMerge)
	case isRepo && n == 5 && at(3, "pulls") && update:
		step(PRClose, "state", "closed")
	case isRepo && n == 5 && at(3, "issues") && update:
		step(IssueClose, "state", "closed")
	case isRepo && n == 6 && (at(3, "issues") || at(3, "pulls")) && (at(5, "comments") || at(5, "reviews")):
		op(Posting)
	case isRepo && n == 4 && at(3, "releases") && writes["POST"]:
		op(ReleaseCreate)
	case isRepo && n == 5 && at(3, "releases") && update:
		step(ReleaseCreate, "draft", "false")
	case isRepo && n == 7 && at(3, "actions") && at(4, "workflows") && at(6, "dispatches"):
		// The path takes a workflow id or file name: a file that isn't
		// listed carries a target, as workflowName's does.
		if c.isReleaseWorkflow(segs[5]) {
			op(ReleaseWorkflow)
		} else {
			var t *RunTarget
			if ref, ok := dispatchRef(ep.val, fields, fieldsKnown); ok {
				t = c.apiTarget(r, ep, segs, ref, sc)
			}
			c.addOp(Operation{Kind: Unresolved, CouldBe: []Kind{ReleaseWorkflow}, Reason: ReasonUnlistedWorkflow,
				Argv: argvW, Dir: sc.dirOrEmpty(), Via: via, Run: t})
		}
	case isRepo && n == 4 && at(3, "dispatches"):
		unres(ReasonUnlistedWorkflow, ReleaseWorkflow)
	case isRepo && n >= 6 && at(3, "actions") && at(4, "runs") && (segs[n-1] == "rerun" || segs[n-1] == "rerun-failed-jobs"),
		isRepo && n == 7 && at(3, "actions") && at(4, "jobs") && at(6, "rerun"):
		var t *RunTarget
		if n == 7 {
			t = c.apiTarget(r, ep, segs, "", sc)
		}
		c.addOp(Operation{Kind: Unresolved, CouldBe: []Kind{ReleaseWorkflow}, Reason: ReasonUnlistedWorkflow,
			Argv: argvW, Dir: sc.dirOrEmpty(), Via: via, Run: t})
	case isRepo && n == 5 && at(3, "git") && at(4, "refs") && writes["POST"]:
		refs := named("ref")
		sure := len(refs) > 0
		for _, f := range refs {
			sure = sure && f.literal && !f.again
			if !f.literal && !f.filled {
				continue
			}
			b, isHead := strings.CutPrefix(f.val, "refs/heads/")
			switch {
			case strings.HasPrefix(f.val, "refs/tags/"):
				op(TagPush)
			case isHead && c.prot[b]:
				op(ProtectedPush)
			}
		}
		if !sure {
			// The body names a tag or a branch.
			unres(ReasonAPIFields, TagPush, ProtectedPush)
		}
	case isRepo && n == 5 && at(3, "git") && at(4, "tags") && writes["POST"]:
		op(TagPush)
	case isRepo && n >= 7 && at(3, "git") && at(4, "refs"):
		kind := segs[5]
		ref := strings.Join(segs[6:], "/")
		switch {
		case kind == "tags":
			op(TagPush)
		case kind == "heads":
			if writes["DELETE"] {
				op(PRClose)
			}
			if !writes["DELETE"] || len(writes) > 1 {
				step(ForcePush, "force", "true")
				if c.prot[ref] {
					op(ProtectedPush)
				}
				if !own && len(c.prot) > 0 && ghFilled.MatchString(ref) {
					unres(ReasonGhFlags, ProtectedPush)
				}
			}
		}
	case isRepo && n >= 5 && at(3, "contents") && writes["PUT"]:
		branches := named("branch")
		sure := len(branches) > 0
		for _, f := range branches {
			sure = sure && f.literal && !f.again
			if f.literal && c.prot[f.val] {
				op(ProtectedPush)
			}
		}
		if !sure && len(c.prot) > 0 {
			unres(ReasonAPIFields, ProtectedPush)
		}
	case isRepo && n >= 6 && at(3, "branches") && containsSeg(segs[5:], "protection"):
		op(ForgeSettings)
	case isRepo && n >= 4 && (at(3, "rulesets") || at(3, "environments") || at(3, "hooks") || at(3, "collaborators") || at(3, "transfer") || at(3, "actions") && at(4, "permissions")):
		op(ForgeSettings)
	case n >= 3 && segs[0] == "orgs" && segs[2] == "rulesets":
		op(ForgeSettings)
	}
}

func containsSeg(segs []string, s string) bool {
	for _, x := range segs {
		if x == s {
			return true
		}
	}
	return false
}

// globCouldBeGraphQL reports a glob endpoint whose last part could match a
// file named graphql, in any case: a match is a file's path, and a GET to
// graphql may still send a mutation.
func globCouldBeGraphQL(pattern string) bool {
	last := strings.ToLower(pattern[strings.LastIndexByte(pattern, '/')+1:])
	ok, err := path.Match(GoPattern(last), "graphql")
	return ok || err != nil
}

// normaliseEndpoint turns a gh api endpoint into its lower-cased path
// segments: a full URL, a leading slash, a query string, percent-encoding,
// dot segments and repeated slashes all read the same.
func normaliseEndpoint(ep string) []string {
	s := ep
	if i := strings.Index(s, "://"); i >= 0 {
		s = s[i+3:]
		if j := strings.IndexByte(s, '/'); j >= 0 {
			s = s[j:]
		} else {
			s = "/"
		}
		// GitHub Enterprise puts the API under /api/v3.
		s = strings.TrimPrefix(s, "/api/v3")
	}
	if i := strings.IndexAny(s, "?#"); i >= 0 {
		s = s[:i]
	}
	for i := 0; i < 3; i++ {
		u, err := url.PathUnescape(s)
		if err != nil || u == s {
			break
		}
		s = u
	}
	s = path.Clean("/" + s)
	s = strings.ToLower(strings.Trim(s, "/"))
	if s == "" {
		return nil
	}
	return strings.Split(s, "/")
}
