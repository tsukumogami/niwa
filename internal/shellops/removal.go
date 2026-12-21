package shellops

import (
	"path"
	"strings"
)

// lineFacts holds what the walk saw anywhere on the line, in any scope:
// every scope of one Classify shares it.
type lineFacts struct {
	// lookupWritten: the line wrote a variable that changes which program a
	// command name runs (runLookup), or one the walker can't name.
	lookupWritten bool
	// qualified: a command's word ends in a zsh glob qualifier list.
	qualified bool
}

// runLookup names the variables whose value changes which program or text a
// command name runs: PATH and zsh's path array, zsh's tables of functions,
// aliases and hashed commands, and bash's alias and hashed-command tables.
var runLookup = map[string]bool{
	"PATH": true, "path": true,
	"functions": true, "aliases": true, "galiases": true, "saliases": true, "commands": true,
	"BASH_ALIASES": true, "BASH_CMDS": true,
}

// noLinkCommands are the commands a line may run beside a removal and still
// be read as removing by name (Result.RemovalByName): each is known to make
// no link and to run nothing the line names. printf and read are left out,
// since they can set a variable (printf -v PATH). A wrapper (command, env,
// sudo) counts only with the command it runs, which is a command of the line
// too.
var noLinkCommands = map[string]bool{
	"rm": true, "rmdir": true, "unlink": true,
	"echo": true, "true": true, "false": true, ":": true, "test": true, "[": true,
	"cd": true, "pushd": true, "popd": true, "pwd": true, "ls": true, "cat": true,
	"mkdir": true, "touch": true, "wc": true, "head": true, "tail": true, "sleep": true,
	"date": true, "exit": true, "set": true,
	"command": true, "env": true, "sudo": true, "nice": true, "nohup": true,
}

// systemDirs are the directories a command named by a path may be in and
// still be the system's own program.
var systemDirs = map[string]bool{"/bin": true, "/usr/bin": true, "/sbin": true, "/usr/sbin": true}

// removalByName reports whether rm, rmdir and unlink on the line are the
// system's and the line makes no link they could be given: the line defines
// no function, writes no variable that changes which program a name runs and
// gives no word a glob qualifier, whose pattern reaches the gate without it
// (lineFacts), and every command on it is one noLinkCommands names, given by
// its bare name or from a system directory, with no PATH= word. Anything
// else may be another rm, or may make the link a removal goes through.
func removalByName(cmds []Command, facts *lineFacts, funcs int) bool {
	if facts == nil || facts.lookupWritten || facts.qualified || funcs > 0 {
		return false
	}
	for _, c := range cmds {
		if len(c.Argv) == 0 {
			continue
		}
		if c.Rewritable {
			return false
		}
		name := c.Argv[0]
		if strings.Contains(name, NonLiteral) {
			return false
		}
		if strings.Contains(name, "/") && !systemDirs[path.Dir(path.Clean(name))] {
			return false
		}
		if !noLinkCommands[strings.ToLower(path.Base(name))] {
			return false
		}
		for _, w := range append(append([]string(nil), c.Assigns...), c.Argv[1:]...) {
			n, _, ok := strings.Cut(w, "=")
			if ok && (n == "" || runLookup[n] || strings.Contains(n, NonLiteral)) {
				return false
			}
		}
	}
	return true
}
