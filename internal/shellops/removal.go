package shellops

import (
	"path"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// lineFacts holds what the walk saw anywhere on the line, in any scope:
// every scope of one Classify shares it.
type lineFacts struct {
	// lookupWritten: the line wrote a variable that changes which program a
	// command name runs (runLookup), or one the walker can't name.
	lookupWritten bool
	// qualified: a command's word ends in a zsh glob qualifier list.
	qualified bool
	// altered holds the variables an attribute may keep from storing what
	// the line assigns them, and alteredAny says it may be any of them
	// (noteAltered).
	altered    map[string]bool
	alteredAny bool
}

// noteAltered reads f for declarations that change what a later assignment
// to a name stores: an attribute that rewrites the value (-l, -u, -i and
// zsh's padding), or readonly on a name f assigns more than once, whose
// later assignments fail. It goes by the text alone, wherever the
// declaration stands, as one in a function runs at the call. A tied pair
// (zsh's typeset -T) and a name that isn't plain text may be any name. The
// options that change nothing about a value stored whole are -a, -A, -f,
// -g, -p, -t and -x; an -n is a nameref, which seals the scope.
func (l *lineFacts) noteAltered(f *syntax.File) {
	assigned := map[string]int{}
	var fixed []string
	alter := func(name string) {
		if l.altered == nil {
			l.altered = map[string]bool{}
		}
		l.altered[name] = true
	}
	syntax.Walk(f, func(n syntax.Node) bool {
		switch x := n.(type) {
		case *syntax.Assign:
			if x.Name != nil && !x.Naked {
				assigned[x.Name.Value]++
			}
		case *syntax.DeclClause:
			rewrites, reads := false, x.Variant != nil && x.Variant.Value == "readonly"
			for _, a := range x.Args {
				if a.Name != nil || a.Value == nil {
					continue
				}
				o := a.Value.Lit()
				if len(o) < 2 || o[0] != '-' && o[0] != '+' {
					continue
				}
				reads = reads || strings.Contains(o, "r")
				rewrites = rewrites || strings.Trim(o[1:], "aAfgnprtx") != ""
				l.alteredAny = l.alteredAny || strings.Contains(o, "T")
			}
			if !rewrites && !reads {
				break
			}
			for _, a := range x.Args {
				switch {
				case a.Name == nil:
					if a.Value != nil {
						if o := a.Value.Lit(); o == "" || o[0] != '-' && o[0] != '+' {
							l.alteredAny = true
						}
					}
				case rewrites:
					alter(a.Name.Value)
				default:
					fixed = append(fixed, a.Name.Value)
				}
			}
		}
		return true
	})
	for _, name := range fixed {
		if assigned[name] > 1 {
			alter(name)
		}
	}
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
// its bare name or from a system directory, with no PATH= word and no set
// that may write the path array or a lookup option (setChangesLookup).
// Anything else may be another rm, or may make the link a removal goes
// through.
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
		if setChangesLookup(c.Argv) {
			return false
		}
	}
	return true
}

// setChangesLookup reports whether argv is a set (by itself or after
// command or builtin) that may write zsh's path array or turn on an option
// that changes what a name or a glob means: an -A or +A (set -A path ...),
// an -o or +o whose name setSafeName doesn't know to be harmless, or a word
// the walker can't read where an option may be. Like a PATH= word, either
// may make a removal's rm another program, or its glob reach through a link.
func setChangesLookup(argv []string) bool {
	i := 0
	for i < len(argv) && (argv[i] == "command" || argv[i] == "builtin") {
		i++
	}
	if i >= len(argv) || argv[i] != "set" {
		return false
	}
	words := argv[i+1:]
	for j := 0; j < len(words); j++ {
		v := words[j]
		if strings.Contains(v, NonLiteral) {
			return true
		}
		if v == "--" || v == "-" || len(v) < 2 || v[0] != '-' && v[0] != '+' {
			return false
		}
		for k := 1; k < len(v); k++ {
			switch v[k] {
			case 'A':
				return true
			case 'o':
				name := v[k+1:]
				if name == "" {
					if j+1 >= len(words) {
						return false
					}
					j++
					name = words[j]
				}
				if strings.Contains(name, NonLiteral) || !setSafeName(name) {
					return true
				}
				k = len(v)
			}
		}
	}
	return false
}
