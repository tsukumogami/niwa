package shellops

import (
	"net/url"
	"path"
	"strings"
)

// ghValueFlags take the next word as their value under every gh command that
// has them. A flag whose arity differs between subcommands (-m is --milestone
// under pr create and --merge under pr merge) is left out, so it forks.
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

// ghBoolFlags never take a value.
var ghBoolFlags = opts(
	"--merge", "--squash", "--rebase", "--auto", "--admin", "--disable-auto", "--delete-branch",
	"-w", "--web", "--draft", "--prerelease", "--latest", "--generate-notes", "--verify-tag",
	"--paginate", "--slurp", "-i", "--include", "--silent", "--verbose", "--yes", "-y",
	"--confirm", "--fill", "--fill-first", "--fill-verbose", "--dry-run", "--no-maintainer-edit",
	"-h", "--help", "--force", "--clobber", "--editor", "--interactive", "--failed", "--debug",
)

const maxGhReadings = 8

// ghReading is one way of reading gh's words: its positional words in order.
type ghReading struct {
	pos []arg
	// value flags seen, by name, with their values, for the api reader.
	flags []ghFlag
	// allLiteral: every one of gh's words is known before the line runs.
	allLiteral bool
}

type ghFlag struct {
	name  string
	value arg
	has   bool
}

// ghReadings splits gh's words into positionals and flags. An unknown flag
// is read both ways, as a flag alone and as taking the next word; the second
// return is false when the readings passed maxGhReadings.
func ghReadings(rest []arg) ([]ghReading, bool) {
	ok := true
	type state struct {
		r ghReading
		i int
	}
	var out []ghReading
	stack := []state{{i: 0}}
	for len(stack) > 0 {
		st := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		r := st.r
		i := st.i
		for i < len(rest) {
			a := rest[i]
			v := a.val
			switch {
			case !a.literal && strings.HasPrefix(v, "-"):
				// A flag-shaped word with a run-time part: it may take a
				// value or not.
				i++
				continue
			case v == "--" && a.literal:
				r.pos = append(r.pos, rest[i+1:]...)
				i = len(rest)
				continue
			case strings.HasPrefix(v, "-") && len(v) > 1 && a.literal:
				if name, val, has := strings.Cut(v, "="); has && strings.HasPrefix(v, "--") {
					r.flags = append(r.flags, ghFlag{name: name, value: arg{val: val, literal: a.literal}, has: true})
					i++
					continue
				}
				if ghValueFlags[v] || v == "-r" && isWorkflowRun(r.pos) {
					f := ghFlag{name: v}
					if i+1 < len(rest) {
						f.value, f.has = rest[i+1], true
					}
					r.flags = append(r.flags, f)
					i += 2
					continue
				}
				if ghBoolFlags[v] {
					r.flags = append(r.flags, ghFlag{name: v})
					i++
					continue
				}
				// Attached short value: -XPUT, -fquery=..., -Rowner/repo.
				if len(v) > 2 && v[1] != '-' && (ghValueFlags[v[:2]] || v[:2] == "-r" && isWorkflowRun(r.pos)) {
					if v[:2] == "-r" {
						// gh reads -r=dev as -r dev.
						v = "-r" + strings.TrimPrefix(v[2:], "=")
					}
					r.flags = append(r.flags, ghFlag{name: v[:2], value: arg{val: v[2:], literal: a.literal}, has: true})
					i++
					continue
				}
				// Unknown: fork.
				if len(out)+len(stack)+1 >= maxGhReadings {
					ok = false
					r.flags = append(r.flags, ghFlag{name: v})
					i++
					continue
				}
				alt := ghReading{pos: append([]arg(nil), r.pos...), flags: append([]ghFlag(nil), r.flags...)}
				f := ghFlag{name: v}
				if i+1 < len(rest) {
					f.value, f.has = rest[i+1], true
				}
				alt.flags = append(alt.flags, f)
				stack = append(stack, state{r: alt, i: i + 2})
				r.flags = append(r.flags, ghFlag{name: v})
				i++
				continue
			default:
				r.pos = append(r.pos, a)
				i++
			}
		}
		out = append(out, r)
	}
	return out, ok
}

// ghLeadingFlagsKnown reports whether every flag before gh's command group
// is one the readers know. An unknown one (or a word that may expand to a
// flag) there could take the group as its value and move the verb, which
// the forked readings can miss when both readings land in ungated groups.
func ghLeadingFlagsKnown(rest []arg) bool {
	for i := 0; i < len(rest); i++ {
		a := rest[i]
		v := a.val
		switch {
		case !a.literal:
			return !strings.HasPrefix(v, "-") && !strings.HasPrefix(v, NonLiteral)
		case v == "--" || !strings.HasPrefix(v, "-") || len(v) < 2:
			return true
		case ghBoolFlags[v] || v == "--version":
		case ghValueFlags[v]:
			i++
		default:
			name, _, has := strings.Cut(v, "=")
			attached := len(v) > 2 && v[1] != '-' && ghValueFlags[v[:2]]
			if !(has && strings.HasPrefix(v, "--") && ghValueFlags[name]) && !attached {
				return false
			}
		}
	}
	return true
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
		switch {
		case f.name == "--help" || f.name == "-h":
			help = !f.has
		case strings.HasPrefix(f.name, "-h="):
			help = false
		}
	}
	return help
}

// isWorkflowRun reports whether the words read so far are gh workflow run's,
// under which -r is --ref and takes a value. Elsewhere it forks: it's
// --rebase under pr merge.
func isWorkflowRun(pos []arg) bool {
	return len(pos) >= 2 && pos[0].literal && pos[0].val == "workflow" && pos[1].literal && pos[1].val == "run"
}

func (r ghReading) flag(names ...string) (ghFlag, bool) {
	for _, f := range r.flags {
		for _, n := range names {
			if f.name == n {
				return f, true
			}
		}
	}
	return ghFlag{}, false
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

// The gh command groups and their subcommands. A gated group's subcommand
// list is complete for gh 2.x: a word not in it under that group is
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

// gh reads a gh command.
func (c *classifier) gh(rest []arg, argvW []string, sc *scope, depth int, via string) {
	if !ghLeadingFlagsKnown(rest) {
		c.unresolved(ReasonUnmodelled, ghKinds, argvW, sc, via)
	}
	readings, ok := ghReadings(rest)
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
	for _, r := range readings {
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
	if !c.noHelp && r.help() && (ghUngated[group] || ghGated[group] != nil) {
		// A built-in command asked for its help prints it and runs
		// nothing. An extension gets --help as one of its own words.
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
	subs, gated := ghGated[group]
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
		if f, ok := r.flag("--draft"); ok {
			if !f.has || f.value.val != "false" && f.value.literal {
				return
			}
			if !f.value.literal {
				unres(ReasonNonLiteralWord, ReleaseCreate)
				return
			}
			op(ReleaseCreate)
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
		var t *RunTarget
		if j, ok := r.flag("-j", "--job"); ok {
			if len(r.pos) == 2 && j.has {
				t = c.runTarget(sc, j.value, true, r, "")
			}
		} else if len(r.pos) == 3 {
			t = c.runTarget(sc, r.pos[2], false, r, "")
		}
		c.addOp(Operation{Kind: Unresolved, CouldBe: []Kind{ReleaseWorkflow}, Reason: ReasonUnlistedWorkflow,
			Argv: argvW, Dir: sc.dirOrEmpty(), Via: via, Run: t})
	case "repo delete":
		op(RepoDelete)
	case "repo edit", "repo archive", "repo rename":
		op(ForgeSettings)
	case "repo sync":
		if _, ok := r.flag("--force"); ok {
			op(ForcePush)
		}
	}
}

// workflowName matches a workflow word against the listed release
// workflows. Anything else is unresolved: only the repository knows which
// workflow a number or a display name is, and a file the list doesn't name
// may still be a release workflow by its display name. gh reads a word
// ending .yml or .yaml as a file name, so when the line names its
// repository a file carries a target, for a caller that can read the
// workflow's name.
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
	if isWorkflowFile(w.val) && repoSegment(w.val) {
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
// isn't a literal ref name (see refName), or a flag gh workflow run doesn't
// have.
func workflowRunRef(r ghReading) (ref string, ok bool) {
	named := false
	for _, f := range r.flags {
		switch f.name {
		case "-R", "--repo", "-f", "--raw-field", "-F", "--field":
		case "--json":
			// It takes no value: the inputs come on stdin.
			if f.has {
				return "", false
			}
		case "-r", "--ref":
			if named || !f.has || !f.value.literal || f.value.glob || !refName(f.value.val) {
				return "", false
			}
			named, ref = true, f.value.val
		default:
			return "", false
		}
	}
	return ref, true
}

// dispatchRef is the ref a REST dispatch of a workflow names in its fields,
// "" when it names none. ok is false when the call doesn't settle it: fields
// that aren't all known, ref twice or in another shape, a value gh or
// GitHub could read as something other than that ref name, a query string,
// or a flag this reading doesn't know.
func dispatchRef(r ghReading, ep string, fields []apiField, fieldsKnown bool) (ref string, ok bool) {
	if !fieldsKnown || strings.ContainsAny(ep, "?#%") {
		return "", false
	}
	for _, f := range r.flags {
		if !ghValueFlags[f.name] && !ghBoolFlags[f.name] {
			return "", false
		}
	}
	named := false
	for _, f := range fields {
		k := strings.ToLower(strings.TrimSpace(f.key))
		if k != "ref" && !strings.HasPrefix(k, "ref[") {
			continue
		}
		if f.key != "ref" || named || !f.literal || !refName(f.val) || f.typed && typedField(f.val) {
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
// that mean nothing else to gh, to a REST path or in a git revision.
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
		rs := r.flagsNamed("-R", "--repo")
		if len(rs) > 1 {
			return nil
		}
		if len(rs) == 1 {
			if !rs[0].has || !rs[0].value.literal || rs[0].value.glob {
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
	if _, ok := r.flag("-R", "--repo"); ok {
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
		if !hs[0].has || !hs[0].value.literal || hs[0].value.glob || !hostName(hs[0].value.val) {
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
	_, shell := r.flag("-s", "--shell")
	if strings.HasPrefix(exp.val, "!") {
		shell = true
		exp.val = exp.val[1:]
	}
	if shell {
		c.classifyText(exp.val, dialectBash, c.child(sc), depth+1, ViaExecSlot)
		return
	}
	c.classifyText("gh "+exp.val, dialectBash, c.child(sc), depth+1, ViaExecSlot)
}

// apiField is one -f/-F field of a gh api call.
type apiField struct {
	key     string
	val     string
	literal bool
	// typed: given with -F, which sends some values as other than strings.
	typed bool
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
	// Fields.
	var fields []apiField
	fieldsKnown := true
	for _, f := range r.flagsNamed("-f", "--raw-field", "-F", "--field") {
		if !f.has || !f.value.literal {
			fieldsKnown = false
			continue
		}
		k, v, _ := strings.Cut(f.value.val, "=")
		typed := f.name == "-F" || f.name == "--field"
		if typed && strings.HasPrefix(v, "@") {
			fields = append(fields, apiField{key: k, typed: true})
			continue
		}
		fields = append(fields, apiField{key: k, val: v, literal: true, typed: typed})
	}
	if _, ok := r.flag("--input"); ok {
		fieldsKnown = false
	}
	method := "GET"
	if len(fields) > 0 || !fieldsKnown {
		method = "POST"
	}
	// gh keeps the last -X it's given, and the method's case doesn't
	// matter: -X PUT, -XPUT and --method=put all read alike.
	if ms := r.flagsNamed("-X", "--method"); len(ms) > 0 {
		f := ms[len(ms)-1]
		if !f.has || !f.value.literal {
			unres(ReasonNonLiteralWord, ghKinds...)
			return
		}
		method = strings.ToUpper(f.value.val)
	}
	if !ep.literal || ep.glob {
		// An endpoint built at run time, or an unquoted glob
		// (repos/o/r/pulls?state=all), could be any path, so a call that
		// can write could be any gh operation. A GET or HEAD (no -X other
		// than those, and no body flag making gh default to POST) changes
		// nothing, whatever the path, unless a glob could match the graphql
		// endpoint, whose query may be a mutation. A glob qualifier can run
		// code of its own.
		read := method == "GET" || method == "HEAD"
		globGraphQL := ep.glob && !strings.Contains(ep.val, NonLiteral) && globCouldBeGraphQL(ep.pattern())
		if !read || ep.hasQual || globGraphQL {
			unres(ReasonNonLiteralWord, ghKinds...)
		}
		return
	}
	segs := normaliseEndpoint(ep.val)
	field := func(name string) (apiField, bool) {
		for _, f := range fields {
			if strings.EqualFold(f.key, name) {
				return f, true
			}
		}
		return apiField{}, false
	}
	// fieldIs reports whether a field is literally want (case folded); a
	// field that is missing while the fields aren't all known, or that is
	// non-literal, is "maybe".
	fieldIs := func(name, want string) (yes, maybe bool) {
		f, ok := field(name)
		if !ok {
			return false, !fieldsKnown
		}
		if !f.literal {
			return false, true
		}
		return strings.EqualFold(f.val, want), false
	}
	if len(segs) == 1 && segs[0] == "graphql" {
		c.ghGraphQL(fields, fieldsKnown, argvW, sc, via)
		return
	}
	if method == "GET" || method == "HEAD" {
		return
	}
	n := len(segs)
	isRepo := n >= 3 && segs[0] == "repos"
	at := func(i int, s string) bool { return i < n && segs[i] == s }
	// GitHub takes POST for an update as it takes PATCH.
	update := method == "PATCH" || method == "POST"
	switch {
	case isRepo && n == 3:
		switch method {
		case "DELETE":
			op(RepoDelete)
		case "PATCH", "PUT", "POST":
			op(ForgeSettings)
		}
	case isRepo && n == 6 && at(3, "pulls") && at(5, "merge"):
		op(PRMerge)
	case isRepo && n == 4 && at(3, "merges"):
		op(PRMerge)
	case isRepo && n == 5 && at(3, "pulls") && update:
		if yes, maybe := fieldIs("state", "closed"); yes {
			op(PRClose)
		} else if maybe {
			unres(ReasonAPIFields, PRClose)
		}
	case isRepo && n == 5 && at(3, "issues") && update:
		if yes, maybe := fieldIs("state", "closed"); yes {
			op(IssueClose)
		} else if maybe {
			unres(ReasonAPIFields, IssueClose)
		}
	case isRepo && n == 6 && (at(3, "issues") || at(3, "pulls")) && (at(5, "comments") || at(5, "reviews")):
		op(Posting)
	case isRepo && n == 4 && at(3, "releases") && method == "POST":
		op(ReleaseCreate)
	case isRepo && n == 5 && at(3, "releases") && update:
		if yes, maybe := fieldIs("draft", "false"); yes {
			op(ReleaseCreate)
		} else if maybe {
			unres(ReasonAPIFields, ReleaseCreate)
		}
	case isRepo && n == 7 && at(3, "actions") && at(4, "workflows") && at(6, "dispatches"):
		// The path takes a workflow id or file name: a file that isn't
		// listed carries a target, as workflowName's does.
		if c.isReleaseWorkflow(segs[5]) {
			op(ReleaseWorkflow)
		} else {
			var t *RunTarget
			if ref, ok := dispatchRef(r, ep.val, fields, fieldsKnown); ok {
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
	case isRepo && n == 5 && at(3, "git") && at(4, "refs") && method == "POST":
		f, ok := field("ref")
		switch {
		case ok && f.literal && strings.HasPrefix(f.val, "refs/tags/"):
			op(TagPush)
		case ok && f.literal:
			if b, isHead := strings.CutPrefix(f.val, "refs/heads/"); isHead && c.prot[b] {
				op(ProtectedPush)
			}
		default:
			// The body names a tag or a branch.
			unres(ReasonAPIFields, TagPush, ProtectedPush)
		}
	case isRepo && n == 5 && at(3, "git") && at(4, "tags") && method == "POST":
		op(TagPush)
	case isRepo && n >= 7 && at(3, "git") && at(4, "refs"):
		kind := segs[5]
		ref := strings.Join(segs[6:], "/")
		switch {
		case kind == "tags":
			op(TagPush)
		case kind == "heads" && method == "DELETE":
			op(PRClose)
		case kind == "heads":
			if yes, maybe := fieldIs("force", "true"); yes {
				op(ForcePush)
			} else if maybe {
				unres(ReasonAPIFields, ForcePush)
			}
			if c.prot[ref] {
				op(ProtectedPush)
			}
		}
	case isRepo && n >= 5 && at(3, "contents") && method == "PUT":
		if f, ok := field("branch"); ok && f.literal {
			if c.prot[f.val] {
				op(ProtectedPush)
			}
		} else if len(c.prot) > 0 {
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
