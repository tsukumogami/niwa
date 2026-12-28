package shellops

import (
	"sort"
	"strconv"
	"strings"
)

// gitSubcommands lists the git subcommands that run nothing the catalog
// names beyond what this file reads. Any other subcommand word is unresolved:
// it may be an alias from a config file the classifier can't see. git's
// object-repacking subcommand is left out on purpose: internal/mirror's guard
// keeps its name to niwa dissociate's source, and reading it as unresolved
// costs only a prompt for a command sessions rarely run.
var gitSubcommands = opts(
	"add", "am", "annotate", "apply", "archive", "bisect", "blame", "branch", "bundle", "cat-file",
	"check-attr", "check-ignore", "check-mailmap", "check-ref-format", "checkout", "checkout-index",
	"cherry", "cherry-pick", "citool", "clean", "clone", "column", "commit", "commit-graph",
	"commit-tree", "config", "count-objects", "credential", "describe", "diagnose", "diff",
	"diff-files", "diff-index", "diff-tree", "difftool", "fetch", "fetch-pack", "filter-branch",
	"fmt-merge-msg", "for-each-ref", "for-each-repo", "format-patch", "fsck", "gc", "get-tar-commit-id",
	"grep", "gui", "hash-object", "help", "index-pack", "init", "instaweb", "interpret-trailers",
	"lfs", "log", "ls-files", "ls-remote", "ls-tree", "mailinfo", "mailsplit", "maintenance",
	"merge", "merge-base", "merge-file", "merge-index", "merge-tree", "mergetool", "mktag", "mktree",
	"multi-pack-index", "mv", "name-rev", "notes", "pack-objects", "pack-refs", "prune",
	"prune-packed", "pull", "push", "range-diff", "read-tree", "rebase", "reflog", "remote",
	"replace", "request-pull", "rerere", "reset", "restore", "rev-list", "rev-parse",
	"revert", "rm", "send-email", "shortlog", "show", "show-branch", "show-index", "show-ref",
	"sparse-checkout", "stash", "status", "stripspace", "submodule", "switch", "symbolic-ref",
	"tag", "unpack-file", "unpack-objects", "update-index", "update-ref", "update-server-info",
	"var", "verify-commit", "verify-pack", "verify-tag", "version", "whatchanged", "worktree",
	"write-tree", "backfill", "replay", "refs", "last-modified",
)

// gitGlobalValue are git's own options that take the next word.
var gitGlobalValue = opts("-C", "-c", "--git-dir", "--work-tree", "--namespace", "--super-prefix", "--list-cmds", "--attr-source")

// gitGlobalBool are git's own options that take no value. --exec-path with
// no value only prints the directory.
var gitGlobalBool = opts(
	"-v", "--version", "-h", "--help", "-p", "--paginate", "-P", "--no-pager", "--no-replace-objects",
	"--no-lazy-fetch", "--no-optional-locks", "--no-advice", "--bare", "--literal-pathspecs",
	"--glob-pathspecs", "--noglob-pathspecs", "--icase-pathspecs", "--exec-path", "--html-path",
	"--man-path", "--info-path",
)

// gitGlobalAttached reports one of gitGlobalValue's long options with its
// value attached (--git-dir=..., --work-tree=...).
func gitGlobalAttached(v string) bool {
	name, _, ok := strings.Cut(v, "=")
	return ok && strings.HasPrefix(name, "--") && gitGlobalValue[name]
}

// gitCommandKey reports a config key whose value git runs as a command.
func gitCommandKey(key string) bool {
	k := strings.ToLower(key)
	switch k {
	case "core.pager", "core.editor", "core.sshcommand", "core.fsmonitor", "core.hookspath",
		"core.askpass", "core.gitproxy", "gpg.program", "gpg.ssh.program", "gpg.x509.program",
		"sequence.editor", "diff.external", "credential.helper", "sendemail.sendmailcmd",
		"sendemail.smtpserver", "uploadpack.packobjectshook", "ssh.variant", "merge.tool", "diff.tool",
		"web.browser", "instaweb.httpd", "pager.log", "pager.diff", "pager.show":
		return true
	}
	switch {
	case strings.HasPrefix(k, "filter.") && (strings.HasSuffix(k, ".clean") || strings.HasSuffix(k, ".smudge") || strings.HasSuffix(k, ".process")),
		strings.HasSuffix(k, ".textconv"),
		strings.HasPrefix(k, "credential.") && strings.HasSuffix(k, ".helper"),
		strings.HasPrefix(k, "difftool.") && strings.HasSuffix(k, ".cmd"),
		strings.HasPrefix(k, "mergetool.") && strings.HasSuffix(k, ".cmd"),
		strings.HasPrefix(k, "merge.") && strings.HasSuffix(k, ".driver"),
		strings.HasPrefix(k, "diff.") && strings.HasSuffix(k, ".command"),
		strings.HasPrefix(k, "pager."),
		strings.HasPrefix(k, "browser.") && strings.HasSuffix(k, ".cmd"),
		strings.HasPrefix(k, "man.") && strings.HasSuffix(k, ".cmd"),
		strings.HasPrefix(k, "remote.") && (strings.HasSuffix(k, ".receivepack") || strings.HasSuffix(k, ".uploadpack") || strings.HasSuffix(k, ".vcs")),
		strings.HasPrefix(k, "hook.") && strings.HasSuffix(k, ".command"):
		return true
	}
	return false
}

// gitInvocation is git's state after its own options.
type gitInvocation struct {
	cfg        map[string]arg // -c and GIT_CONFIG_* keys, lower-cased
	cfgUnknown bool           // a non-literal key
	dir        *scope
	takes      takesDir // for ClassifyTakes
}

// gitConfigPairs reads the GIT_CONFIG_KEY_n / GIT_CONFIG_VALUE_n pairs git
// sees. git reads them only when GIT_CONFIG_COUNT is in its environment,
// for n from 0 below the count, in that order, so a later index wins. A
// variable reaches git only when exported or prefix-assigned: a pair or
// count git can't see is ignored, and never makes an alias known. A count
// or key the walker can't read leaves the configuration unknown.
func (c *classifier) gitConfigPairs(inv *gitInvocation, sc *scope, depth int, argvW []string) {
	count, ok := sc.gitCfg["GIT_CONFIG_COUNT"]
	if !ok || !sc.exported["GIT_CONFIG_COUNT"] {
		return
	}
	n, err := strconv.Atoi(count)
	if count == NonLiteral || err != nil || n < 0 {
		// git refuses a count that isn't a number; whether the command
		// runs at all is unknown here.
		inv.cfgUnknown = true
		return
	}
	var idx []int
	for k := range sc.gitCfg {
		s, found := strings.CutPrefix(k, "GIT_CONFIG_KEY_")
		if !found || !sc.exported[k] {
			continue
		}
		if i, err := strconv.Atoi(s); err == nil && i >= 0 && i < n && strconv.Itoa(i) == s {
			idx = append(idx, i)
		}
	}
	sort.Ints(idx)
	for _, i := range idx {
		s := strconv.Itoa(i)
		key := sc.gitCfg["GIT_CONFIG_KEY_"+s]
		val, ok := sc.gitCfg["GIT_CONFIG_VALUE_"+s]
		if key == NonLiteral || !ok || !sc.exported["GIT_CONFIG_VALUE_"+s] {
			// git refuses a key with no value, and an unknown key could
			// be anything.
			inv.cfgUnknown = true
			continue
		}
		c.gitConfig(inv, key, arg{val: val, literal: val != NonLiteral}, depth, argvW)
	}
	if len(idx) < n {
		// An index below the count not set on the line comes from the
		// environment the walker can't see; git refuses a missing one.
		inv.cfgUnknown = true
	}
}

// gitRm records the paths git rm deletes from the work tree. --cached
// removes them from the index only, and -n (--dry-run) removes nothing.
// git's option parser takes options among the paths up to --, and short
// options in clusters (-rn). A path or option known only at run time, or a
// pathspec file, is left out as rm's is (writer).
func (c *classifier) gitRm(args []arg, sc *scope, via string) {
	var paths []arg
	options := true
	for j := 0; j < len(args); j++ {
		a := args[j]
		switch {
		case !options:
			paths = append(paths, a)
		case !a.literal:
		case a.val == "--":
			options = false
		case a.val == "--cached", a.val == "--dry-run":
			return
		case strings.HasPrefix(a.val, "--pathspec-from-file"):
			if !strings.Contains(a.val, "=") {
				j++
			}
		case strings.HasPrefix(a.val, "--"):
		case strings.HasPrefix(a.val, "-") && a.val != "-":
			if strings.Contains(a.val[1:], "n") {
				return
			}
		default:
			paths = append(paths, a)
		}
	}
	// As for rm "$f": a target known only at run time isn't recorded.
	c.addLiteralWrites(paths, sc, via)
}

// git reads a git command.
func (c *classifier) git(rest []arg, argvW []string, sc *scope, depth int, via string) {
	inv := gitInvocation{cfg: map[string]arg{}, dir: c.copy(sc), cfgUnknown: sc.cfgUnknown}
	c.gitConfigPairs(&inv, sc, depth, argvW)
	if _, ok := sc.gitCfg["GIT_CONFIG_PARAMETERS"]; ok {
		// git's own quoting ('key'='value', values with spaces and
		// escaped quotes) isn't parsed here: any value set on the line or
		// exported leaves the configuration unknown.
		inv.cfgUnknown = true
	}
	rest = c.takesWords(rest)
	i := 0
	for i < len(rest) {
		a := rest[i]
		v := a.val
		if !a.literal {
			if strings.HasPrefix(v, "-") || strings.HasPrefix(v, NonLiteral) {
				// A word that may expand to an option: -c can set an alias
				// that runs a shell command, and a value option moves the
				// subcommand.
				c.unresolved(ReasonUnmodelled, c.catalog(), argvW, inv.dir, via)
				return
			}
			break
		}
		if !strings.HasPrefix(v, "-") {
			break
		}
		switch {
		case v == "-c" && i+1 < len(rest):
			kv := rest[i+1]
			k, val, _ := strings.Cut(kv.val, "=")
			if strings.Contains(k, NonLiteral) {
				inv.cfgUnknown = true
			} else {
				c.gitConfig(&inv, k, arg{val: val, literal: kv.literal}, depth, argvW)
			}
			i += 2
		case v == "-C" && i+1 < len(rest):
			// git -C - names a directory called -, not OLDPWD, so the
			// previous directory isn't read (prefixOld).
			c.cd([]arg{{val: "cd", literal: true}, rest[i+1]}, inv.dir, false, true)
			c.takesMove(&inv, rest[i+1])
			i += 2
		case v == "--config-env" || strings.HasPrefix(v, "--config-env="):
			// --config-env=<key>=<VAR> sets key from the variable VAR, whose
			// value the walker may not hold: the configuration is unknown.
			inv.cfgUnknown = true
			if v == "--config-env" {
				i++
			}
			i++
		case gitGlobalValue[v]:
			i += 2
		case gitGlobalBool[v] || gitGlobalAttached(v):
			i++
		default:
			// An option git's parser has that the walker doesn't model
			// (--exec-path=DIR runs git-<sub> from DIR), or one git
			// doesn't have: either may take the next word and move the
			// subcommand.
			c.unresolved(ReasonUnmodelled, c.catalog(), argvW, inv.dir, via)
			return
		}
	}
	if i >= len(rest) {
		return
	}
	sub := rest[i]
	args := rest[i+1:]
	dsc := inv.dir
	if !sub.literal || sub.glob || !helpFromText(sub) {
		// A help subcommand taken from a variable may not be there
		// when git runs (see helpFromText).
		c.unresolved(ReasonNonLiteralWord, gitKinds, argvW, dsc, via)
		return
	}
	name := sub.val
	if inv.cfgUnknown {
		// Configuration the walker can't read may set any key, an alias
		// for this name among them: what inv.cfg holds isn't the last word.
		c.unresolved(ReasonGitConfig, c.catalog(), argvW, dsc, ViaExecSlot)
		if !gitSubcommands[name] {
			return
		}
	}
	// git ignores an alias named after a built-in subcommand: the
	// built-in runs.
	if al, ok := inv.cfg["alias."+strings.ToLower(name)]; ok && !gitSubcommands[name] {
		if !al.literal {
			c.unresolved(ReasonNonLiteralText, c.catalog(), argvW, dsc, ViaExecSlot)
			return
		}
		text := "git " + al.val
		if strings.HasPrefix(al.val, "!") {
			text = al.val[1:]
		}
		// A ! alias is handed to sh as it stands: exact. git splits any
		// other alias itself.
		c.classifyJoined(text, args, strings.HasPrefix(al.val, "!"), dialectBash, c.child(dsc), depth+1, ViaExecSlot)
		return
	}
	if !gitSubcommands[name] {
		c.unresolved(ReasonGitSubcommand, gitKinds, argvW, dsc, via)
		return
	}
	if !c.noHelp && gitHelp(args) {
		return
	}
	c.gitTakes(name, args, &inv, via)
	// Of the text git runs from its options, only rebase -x is handed to
	// sh as it stands (exactShellTextArg). filter-branch evals its filters
	// in its own shell's environment, difftool and mergetool -x get the
	// file names, fetch's --upload-pack gets the repository and grep -O
	// the matches: those walk with help off (shellTextArg).
	switch name {
	case "checkout", "restore":
		c.gitPathWrites(name, args, dsc)
	case "rm":
		c.gitRm(args, dsc, via)
	case "push":
		c.gitPush(args, &inv, argvW, dsc, via)
	case "tag":
		c.gitTag(args, sc)
	case "rebase":
		for j := 0; j < len(args); j++ {
			if (args[j].val == "-x" || args[j].val == "--exec") && j+1 < len(args) {
				c.exactShellTextArg(args[j+1], dsc, depth, ViaExecSlot)
				j++
			} else if strings.HasPrefix(args[j].val, "--exec=") {
				c.exactShellTextArg(arg{val: strings.TrimPrefix(args[j].val, "--exec="), literal: args[j].literal}, dsc, depth, ViaExecSlot)
			} else if strings.HasPrefix(args[j].val, "-x") && len(args[j].val) > 2 {
				c.exactShellTextArg(arg{val: args[j].val[2:], literal: args[j].literal}, dsc, depth, ViaExecSlot)
			}
		}
	case "submodule":
		for j := 0; j < len(args); j++ {
			if args[j].val == "foreach" {
				c.joinedText(args[j+1:], argvW, dsc, depth, ViaExecSlot)
				break
			}
		}
	case "bisect":
		if len(args) > 1 && args[0].val == "run" {
			c.dispatch(args[1:], nil, dsc, depth, ViaExecSlot, nil)
		}
	case "for-each-repo":
		c.gitForEachRepo(rest[:i], args, argvW, dsc, depth)
	case "filter-branch":
		for j := 0; j < len(args); j++ {
			v := args[j].val
			// --setup is eval'd before the filters, as they are.
			if (v == "--setup" || strings.HasPrefix(v, "--") && strings.HasSuffix(v, "-filter")) && j+1 < len(args) {
				c.shellTextArg(args[j+1], dsc, depth, ViaExecSlot)
				j++
			}
		}
	case "difftool", "mergetool":
		for j := 0; j < len(args); j++ {
			v := args[j].val
			if (v == "-x" || v == "--extcmd") && j+1 < len(args) {
				c.shellTextArg(args[j+1], dsc, depth, ViaExecSlot)
				j++
			} else if strings.HasPrefix(v, "--extcmd=") {
				c.shellTextArg(arg{val: strings.TrimPrefix(v, "--extcmd="), literal: args[j].literal}, dsc, depth, ViaExecSlot)
			}
		}
	case "config":
		c.gitConfigCommand(args, argvW, dsc, depth)
	case "fetch", "pull", "clone", "ls-remote", "archive":
		// pull passes these options to fetch, so it reads them too. -u is
		// the upload-pack only for clone and ls-remote; fetch's -u is
		// --update-head-ok.
		shortU := name == "clone" || name == "ls-remote"
		for j := 0; j < len(args); j++ {
			v, lit := args[j].val, args[j].literal
			switch {
			case (v == "--upload-pack" || v == "--exec" || (shortU && v == "-u")) && j+1 < len(args):
				c.shellTextArg(args[j+1], dsc, depth, ViaExecSlot)
				j++
			case strings.HasPrefix(v, "--upload-pack=") || strings.HasPrefix(v, "--exec="):
				_, cmd, _ := strings.Cut(v, "=")
				c.shellTextArg(arg{val: cmd, literal: lit}, dsc, depth, ViaExecSlot)
			case shortU && strings.HasPrefix(v, "-u") && len(v) > 2:
				c.shellTextArg(arg{val: v[2:], literal: lit}, dsc, depth, ViaExecSlot)
			}
		}
	case "grep":
		// -O and --open-files-in-pager take the pager only attached.
		for _, a := range args {
			if strings.HasPrefix(a.val, "-O") && len(a.val) > 2 {
				c.shellTextArg(arg{val: a.val[2:], literal: a.literal}, dsc, depth, ViaExecSlot)
			} else if strings.HasPrefix(a.val, "--open-files-in-pager=") {
				_, cmd, _ := strings.Cut(a.val, "=")
				c.shellTextArg(arg{val: cmd, literal: a.literal}, dsc, depth, ViaExecSlot)
			}
		}
	}
}

// gitForEachRepo reads git for-each-repo, which runs `git <arguments>` in
// each repository a configuration key lists. The words after its own
// options are read as that git command, with the global options given
// before for-each-repo (they reach every run, -c through the environment)
// but -C, in a directory the walker doesn't know.
func (c *classifier) gitForEachRepo(globals, args []arg, argvW []string, dsc *scope, depth int) {
	j := 0
options:
	for ; j < len(args); j++ {
		a := args[j]
		v := a.val
		switch {
		case !a.literal:
			if strings.HasPrefix(v, "-") || strings.HasPrefix(v, NonLiteral) {
				// It may be an option taking the next word.
				c.unresolved(ReasonUnmodelled, c.catalog(), argvW, dsc, ViaExecSlot)
				return
			}
			break options
		case v == "--":
			j++
			break options
		case v == "--keep-going" || v == "--no-keep-going" || strings.HasPrefix(v, "--config="):
		case v == "--config":
			j++
		case strings.HasPrefix(v, "-"):
			c.unresolved(ReasonUnmodelled, c.catalog(), argvW, dsc, ViaExecSlot)
			return
		default:
			break options
		}
	}
	if j >= len(args) {
		return
	}
	// The command is a new copy of the line's words at every level
	// (git for-each-repo git for-each-repo ...): it is charged in full, as
	// a container command's reading is.
	if !c.charge(len(globals) + len(args) - j + 1) {
		return
	}
	words := []arg{{val: "git", literal: true}}
	for k := 0; k < len(globals); k++ {
		if globals[k].literal && globals[k].val == "-C" {
			k++
			continue
		}
		words = append(words, globals[k])
	}
	words = append(words, args[j:]...)
	rsc := c.child(dsc)
	rsc.dirKnown = false
	c.dispatch(words, nil, rsc, depth, ViaExecSlot, nil)
}

// gitConfig records one configuration key for this git run and reads a key
// git runs as a command.
func (c *classifier) gitConfig(inv *gitInvocation, key string, val arg, depth int, argvW []string) {
	k := strings.ToLower(key)
	inv.cfg[k] = val
	if strings.HasPrefix(k, "alias.") {
		return // read when the alias is used
	}
	if gitIncludeKey(k) {
		// The included file may set any key, an alias or a command key
		// among them: the configuration is unknown.
		inv.cfgUnknown = true
		return
	}
	if gitCommandKey(k) {
		if !val.literal {
			c.unresolved(ReasonNonLiteralText, c.catalog(), argvW, inv.dir, ViaExecSlot)
			return
		}
		if gitExactKey(k) {
			c.classifyExact(val.val, dialectBash, c.child(inv.dir), depth+1, ViaExecSlot)
		} else {
			c.classifyText(val.val, dialectBash, c.child(inv.dir), depth+1, ViaExecSlot)
		}
	}
}

// gitExactKey reports the command keys git hands to sh as written:
// core.pager and core.sshCommand. Every other command key gets text git
// adds to or substitutes into (filter.*.clean %f, merge.*.driver %O %A %B,
// a hook's arguments), so it walks with help off.
func gitExactKey(k string) bool {
	k = strings.ToLower(k)
	return k == "core.pager" || k == "core.sshcommand"
}

// gitHelp reports a built-in subcommand asked for its help, which prints
// it and runs nothing. git turns `git <sub> --help` into `git help <sub>`,
// and a lone -h prints the usage. Only those two forms count. A --help past
// the first word isn't always help: ls-remote stops reading options at its
// first operand and runs --upload-pack, legacy git config takes it as a
// value pattern and writes the key, and bisect run and submodule foreach
// hand it to the command they run.
func gitHelp(args []arg) bool {
	if len(args) == 0 {
		return false
	}
	first := args[0]
	return first.literal && helpFromText(first) && (first.val == "--help" || len(args) == 1 && first.val == "-h")
}

// helpFromText reports a word that isn't a help word taken from a
// variable. A help word counts only when the text writes it: a value a
// variable held may not be there when the command runs (git resets
// GIT_PREFIX, su - clears the environment, an alias's own text can assign
// the name before the word is expanded).
func helpFromText(a arg) bool {
	if a.via != ViaAssignment {
		return true
	}
	v := a.val
	return !(v == "help" || v == "-h" || v == "--help" || strings.HasPrefix(v, "-h=") || strings.HasPrefix(v, "--help="))
}

// gitIncludeKey reports include.path and includeIf.<condition>.path, which
// make git read another configuration file.
func gitIncludeKey(k string) bool {
	k = strings.ToLower(k)
	return k == "include.path" || strings.HasPrefix(k, "includeif.") && strings.HasSuffix(k, ".path")
}

// gitConfigCommand reads git config writing a key git later runs as a
// command or an alias.
func (c *classifier) gitConfigCommand(args []arg, argvW []string, sc *scope, depth int) {
	var pos []arg
	for j := 0; j < len(args); j++ {
		v := args[j].val
		if strings.HasPrefix(v, "-") && args[j].literal {
			if v == "-f" || v == "--file" || v == "--blob" || v == "--type" || v == "--default" || v == "--comment" || v == "--value" {
				j++
			}
			continue
		}
		pos = append(pos, args[j])
	}
	if len(pos) > 0 && (pos[0].val == "set" || pos[0].val == "unset" || pos[0].val == "get" || pos[0].val == "list") {
		if pos[0].val != "set" {
			return
		}
		pos = pos[1:]
	}
	if len(pos) < 2 {
		return
	}
	key := strings.ToLower(pos[0].val)
	if !pos[0].literal {
		c.unresolved(ReasonNonLiteralText, c.catalog(), argvW, sc, ViaExecSlot)
		return
	}
	val := pos[1]
	switch {
	case strings.HasPrefix(key, "alias."):
		if !val.literal {
			c.unresolved(ReasonNonLiteralText, c.catalog(), argvW, sc, ViaExecSlot)
			return
		}
		if strings.HasPrefix(val.val, "!") {
			// sh runs a ! alias as written; git splits any other
			// alias itself.
			c.classifyExact(val.val[1:], dialectBash, c.child(sc), depth+1, ViaExecSlot)
		} else {
			c.classifyText("git "+val.val, dialectBash, c.child(sc), depth+1, ViaExecSlot)
		}
	case gitCommandKey(key) && gitExactKey(key):
		c.exactShellTextArg(val, sc, depth, ViaExecSlot)
	case gitCommandKey(key):
		c.shellTextArg(val, sc, depth, ViaExecSlot)
	case gitIncludeKey(key):
		// Every later git reads a file the walker can't.
		c.unresolved(ReasonGitConfig, c.catalog(), argvW, sc, ViaExecSlot)
	case key == "push.followtags" && val.literal && isTrue(val.val):
		// Every later push in any session sends tags: report it now.
		c.addOp(Operation{Kind: TagPush, Argv: argvW, Dir: sc.dirOrEmpty(), Via: ViaExecSlot})
	}
}

func isTrue(v string) bool {
	switch strings.ToLower(v) {
	case "true", "yes", "on", "1", "":
		return true
	}
	return false
}

// gitTag records the tags a git tag command creates, so a later push of the
// same bare name in the line is a tag push.
func (c *classifier) gitTag(args []arg, sc *scope) {
	valueOpts := opts("-m", "--message", "-F", "--file", "-u", "--local-user", "--cleanup", "--sort", "--format", "--contains", "--no-contains", "--merged", "--no-merged", "--points-at", "-n", "--color", "--column", "--trailer")
	listing := false
	for j := 0; j < len(args); j++ {
		a := args[j]
		v := a.val
		if a.literal && strings.HasPrefix(v, "-") {
			switch v {
			case "-l", "--list", "-d", "--delete", "-v", "--verify":
				listing = true
			}
			if valueOpts[v] {
				j++
			}
			continue
		}
		if !listing && a.literal {
			sc.tags[v] = true
			return
		}
		return
	}
}

// gitPush reads git push's options and refspecs.
func (c *classifier) gitPush(args []arg, inv *gitInvocation, argvW []string, sc *scope, via string) {
	op := func(k Kind) {
		c.addOp(Operation{Kind: k, Argv: argvW, Dir: sc.dirOrEmpty(), Via: via})
	}
	valueOpts := opts("-o", "--push-option", "--repo", "--receive-pack", "--exec", "--signed-x")
	var pos []arg
	del := false
	followTags := false
	if v, ok := inv.cfg["push.followtags"]; ok {
		if !v.literal || isTrue(v.val) {
			followTags = true
		}
	}
	for j := 0; j < len(args); j++ {
		a := args[j]
		v := a.val
		if !a.literal && (strings.HasPrefix(v, "-") || strings.HasPrefix(v, NonLiteral)) {
			// A word that may expand to an option (--force, --delete,
			// --mirror): the push could be anything git push does. A
			// word that only starts non-literal could also be the remote
			// or a refspec, so it's read as one too.
			c.unresolved(ReasonRefspec, gitKinds, argvW, sc, via)
			if strings.HasPrefix(v, "-") {
				continue
			}
		}
		if !a.literal || !strings.HasPrefix(v, "-") || v == "-" {
			pos = append(pos, a)
			continue
		}
		if v == "--" {
			pos = append(pos, args[j+1:]...)
			break
		}
		switch {
		case v == "--tags":
			op(TagPush)
		case v == "--follow-tags":
			followTags = true
		case v == "--no-follow-tags":
			followTags = false
		case v == "--mirror":
			op(TagPush)
			op(ForcePush)
			op(PRClose)
			if len(c.prot) > 0 {
				op(ProtectedPush) // every branch, the protected ones too
			}
		case v == "--all" || v == "--branches":
			if len(c.prot) > 0 {
				op(ProtectedPush)
			}
		case v == "--prune":
			op(PRClose)
		case v == "-d" || v == "--delete":
			del = true
		case v == "-f" || v == "--force" || v == "--force-with-lease" || strings.HasPrefix(v, "--force-with-lease=") || v == "--force-if-includes":
			op(ForcePush)
		case valueOpts[v]:
			j++
		case strings.HasPrefix(v, "--") && strings.Contains(v, "="):
		case !strings.HasPrefix(v, "--") && len(v) > 2:
			// Combined short flags: -uf, -fd.
			for _, ch := range v[1:] {
				switch ch {
				case 'f':
					op(ForcePush)
				case 'd':
					del = true
				}
			}
		}
	}
	if followTags {
		op(TagPush)
	}
	if len(pos) == 0 {
		// The current branch, by push.default. The gate reads a HEAD
		// target as a branch push and gives it no operation; it never
		// looks HEAD up.
		c.refs = append(c.refs, RefTarget{Name: "HEAD", Dir: sc.dirOrEmpty(), Via: via})
		return
	}
	remote := pos[0]
	remoteName := ""
	if remote.literal {
		remoteName = remote.val
	}
	specs := pos[1:]
	if len(specs) == 0 {
		c.refs = append(c.refs, RefTarget{Name: "HEAD", Remote: remoteName, Dir: sc.dirOrEmpty(), Via: via, Delete: del})
		if del {
			op(PRClose)
		}
		return
	}
	for _, s := range specs {
		if !s.literal || s.glob && strings.ContainsAny(s.val, "*?[") && !strings.Contains(s.val, "refs/") {
			c.unresolved(ReasonRefspec, gitKinds, argvW, sc, via)
			continue
		}
		spec := s.val
		if strings.HasPrefix(spec, "+") {
			op(ForcePush)
			spec = spec[1:]
		}
		if spec == ":" {
			// The matching branches, every branch both sides have, as
			// --all reads them.
			if len(c.prot) > 0 {
				op(ProtectedPush)
			}
			continue
		}
		src, dst, hasColon := strings.Cut(spec, ":")
		isDelete := del || (hasColon && src == "")
		if !hasColon {
			dst = src
		}
		if dst == "" {
			continue
		}
		if strings.Contains(dst, "*") && !strings.HasPrefix(dst, "refs/heads/") && !strings.HasPrefix(dst, "refs/tags/") {
			c.wildcardPush(dst, isDelete, op)
			continue
		}
		switch {
		case strings.HasPrefix(dst, "refs/tags/"):
			op(TagPush)
		case strings.HasPrefix(dst, "refs/heads/"):
			b := strings.TrimPrefix(dst, "refs/heads/")
			if isDelete {
				op(PRClose)
			}
			if c.protMatch(b) {
				op(ProtectedPush)
			}
		case strings.HasPrefix(dst, "refs/"):
			// refs/notes, refs/pull and the like: not gated.
		default:
			// A name the line tagged may still be a branch here, so a
			// protected one is checked too.
			protected := c.protMatch(dst)
			if protected {
				op(ProtectedPush)
			}
			if sc.tags[dst] || src != dst && sc.tags[src] && !hasColon {
				op(TagPush)
				continue
			}
			if isDelete {
				op(PRClose)
			}
			name := dst
			if dst == "HEAD" || src == "HEAD" && !hasColon {
				name = "HEAD"
			}
			if !protected {
				c.refs = append(c.refs, RefTarget{Name: name, Remote: remoteName, Dir: sc.dirOrEmpty(), Delete: isDelete, Via: via})
			}
		}
	}
}

// protMatch reports a push destination branch that is protected, or, for a
// wildcard refspec's destination (refs/heads/*:refs/heads/*), one whose
// pattern could match a protected branch. git's * matches any text, a
// slash included; a destination with more than one, which git refuses, is
// taken to match any.
func (c *classifier) protMatch(b string) bool {
	if !strings.Contains(b, "*") {
		return c.prot[b]
	}
	for p := range c.prot {
		if refPatternMatch(b, p) {
			return true
		}
	}
	return false
}

// refPatternMatch reports whether a refspec pattern matches name: its one
// * stands for any text, a slash included. A pattern with more than one *,
// which git refuses, is taken to match any name.
func refPatternMatch(pattern, name string) bool {
	pre, suf, _ := strings.Cut(pattern, "*")
	if strings.Contains(suf, "*") {
		return true
	}
	return len(name) >= len(pre)+len(suf) && strings.HasPrefix(name, pre) && strings.HasSuffix(name, suf)
}

// wildcardPush reads a wildcard destination outside refs/heads/ and
// refs/tags/ (refs/*:refs/*, *:*). git matches a pattern against whole ref
// names, so one whose fixed start fits refs/heads/ or refs/tags/ pushes
// branches or tags as --mirror does: a protected branch it can match is a
// protected push, and any tag a tag push. The tag reading doesn't depend
// on whether any branch is protected. A bare pattern (ma*:ma*) is checked
// against the protected names too. refs/notes/* and the like stay ungated.
func (c *classifier) wildcardPush(dst string, isDelete bool, op func(Kind)) {
	pre, _, _ := strings.Cut(dst, "*")
	covers := func(space string) bool {
		return strings.HasPrefix(space, pre) || strings.HasPrefix(pre, space)
	}
	if covers("refs/tags/") {
		op(TagPush)
	}
	for p := range c.prot {
		if covers("refs/heads/") && refPatternMatch(dst, "refs/heads/"+p) || refPatternMatch(dst, p) {
			op(ProtectedPush)
			break
		}
	}
	if isDelete && covers("refs/heads/") {
		op(PRClose)
	}
}
