package gate

import (
	"regexp"
	"slices"

	"github.com/tsukumogami/niwa/internal/shellops"
)

// secretKind says which of the files a read is refused for a path names.
type secretKind int

const (
	// notSecret is any other file.
	notSecret secretKind = iota
	// secretSettings is one of Claude Code's settings files, or niwa's
	// .niwa/launch-settings.json. Both hold secrets under env.
	secretSettings
	// secretServers is an .mcp.json, whose servers can hold one in an env
	// value, a header, an argument or an address.
	secretServers
)

// The reasons a secret-read operation carries (shellops.Operation.Reason).
const (
	ReasonReadSettings = "settings-read"
	ReasonReadServers  = "servers-read"
)

// secretFileOf says which kind of file word names, read in the directory dir
// ("" when the walker lost track of it).
type secretFileOf func(word shellops.ReadWord, dir string, env PathEnv) secretKind

// secretReadFile is the secretFileOf the gate uses. It is the one place that
// knows where these files are. It names none yet, so no read is refused.
func secretReadFile(shellops.ReadWord, string, PathEnv) secretKind { return notSecret }

// plainKey is a jq filter that prints one key: .hooks.
var plainKey = regexp.MustCompile(`^\.[A-Za-z_][A-Za-z0-9_]*$`)

// namesOnly reports whether filter is one of the jq filters let through for a
// file of this kind: those that print key names, and for settings one plain
// key other than env.
func (k secretKind) namesOnly(filter string) bool {
	switch k {
	case secretSettings:
		return filter == "keys" || filter == ".env | keys" || filter != ".env" && plainKey.MatchString(filter)
	case secretServers:
		return filter == "keys" || filter == ".mcpServers | keys"
	}
	return false
}

// allowedRead reports whether cmd is a read let through for a file of kind k:
// jq, one filter namesOnly takes, and one file, with every word literal and
// nothing assigned in front.
func allowedRead(cmd shellops.Command, k secretKind) bool {
	return len(cmd.Argv) == 3 && cmd.Argv[0] == "jq" && len(cmd.Assigns) == 0 &&
		!slices.Contains(cmd.Argv, shellops.NonLiteral) && k.namesOnly(cmd.Argv[1])
}

// SecretReads returns a secret-read operation when a command of the line
// prints a file that can hold a secret in a way allowedRead doesn't take. The
// first one found is enough, since nothing lifts it.
func SecretReads(res shellops.Result, env PathEnv) []shellops.Operation {
	return secretReads(res, env, secretReadFile)
}

func secretReads(res shellops.Result, env PathEnv, fileOf secretFileOf) []shellops.Operation {
	for _, cmd := range slices.Concat(res.Commands, res.Reads) {
		for _, w := range shellops.ReadWords(cmd) {
			if k := fileOf(w, cmd.Dir, env); k != notSecret && !allowedRead(cmd, k) {
				return []shellops.Operation{secretReadOp(k, w.Path, cmd.Dir, cmd.Via, env)}
			}
		}
	}
	return nil
}

// SecretFileRead is SecretReads for a tool that prints the file at p whole.
// A path starting with ~ is checked expanded and as given.
func SecretFileRead(p string, env PathEnv) []shellops.Operation {
	return secretFileRead(p, env, secretReadFile)
}

func secretFileRead(p string, env PathEnv, fileOf secretFileOf) []shellops.Operation {
	words := []string{p}
	if expanded, known := ExpandTilde(p, env); known && expanded != p {
		words = append(words, expanded)
	}
	for _, w := range words {
		if k := fileOf(shellops.ReadWord{Path: w}, env.Cwd, env); k != notSecret {
			return []shellops.Operation{secretReadOp(k, p, "", "", env)}
		}
	}
	return nil
}

func secretReadOp(k secretKind, p, dir, via string, env PathEnv) shellops.Operation {
	op := shellops.Operation{Kind: shellops.SecretRead, Dir: dir, Via: via, Shown: ShownPath(p, env), Reason: ReasonReadSettings}
	if k == secretServers {
		op.Reason = ReasonReadServers
	}
	return op
}

// secretReadReason is a secret-read's reason, with its path's mark.
func secretReadReason(op *shellops.Operation) string {
	if op.Reason == ReasonReadServers {
		return reasonServersRead
	}
	return reasonSettingsRead
}
