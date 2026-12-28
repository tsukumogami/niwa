package gate

import (
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/tsukumogami/niwa/internal/shellops"
)

const (
	// pathMark stands in a gate-write's reason for the path it is about:
	// ShownPath's text where a session reads the reason, noPath in the log.
	pathMark = "{path}"
	// noPath stands for the path in the verdict log, which holds none of the
	// command's text, and where the refusal has no path to show.
	noPath = "this path"
	// unknownShown stands for a part of a path known only at run time.
	unknownShown = "$..."

	// A shown path longer than shownHead+shownTail+3 bytes keeps its start
	// and its end, which names the file, with ... between them.
	shownHead = 20
	shownTail = 49
	// maxShown is the longest ShownPath answer, its quotes included.
	maxShown = shownHead + 3 + shownTail + 2
)

// holdsSome is Operation.Holds for a folder that holds protected files the
// gate has no single name for.
const holdsSome = "files the gate protects"

// ShownPath returns p, a path a command or an edit tool writes, as a refusal
// shows it: in double quotes, every part known only at run time as $..., the
// home directory as ~, what doesn't print and a double quote as ?, and a long
// path cut in the middle, with an unknown part left in sight if it had one.
// It is at most maxShown bytes.
func ShownPath(p string, env PathEnv) string {
	if home := filepath.Clean(env.Home); filepath.IsAbs(home) && home != "/" {
		if rest, ok := strings.CutPrefix(p, home); ok && (rest == "" || rest[0] == '/') {
			p = "~" + rest
		}
	}
	p = strings.ReplaceAll(shellops.WithoutStandIns(p), shellops.NonLiteral, shellops.UnknownPart)
	for strings.Contains(p, shellops.UnknownPart+shellops.UnknownPart) {
		p = strings.ReplaceAll(p, shellops.UnknownPart+shellops.UnknownPart, shellops.UnknownPart)
	}
	parts := strings.Split(p, shellops.UnknownPart)
	for i := range parts {
		parts[i] = strings.ReplaceAll(cleanText(parts[i]), `"`, "?")
	}
	p = strings.Join(parts, unknownShown)
	if len(p) > shownHead+3+shownTail {
		head, tail := shownHead, len(p)-shownTail
		for head > 0 && !utf8.RuneStart(p[head]) {
			head--
		}
		for tail < len(p) && !utf8.RuneStart(p[tail]) {
			tail++
		}
		// An unknown part is kept whole or left out.
		for at := 0; ; {
			i := strings.Index(p[at:], unknownShown)
			if i < 0 {
				break
			}
			from := at + i
			if at = from + len(unknownShown); from < head && head < at {
				head = from
			}
			if from < tail && tail < at {
				tail = at
			}
		}
		gap := "..."
		if strings.Contains(p, unknownShown) && !strings.Contains(p[:head], unknownShown) && !strings.Contains(p[tail:], unknownShown) {
			// The reason may speak of it, so one stands in the gap.
			gap += unknownShown
			for tail = max(tail, len(p)-shownTail+len(unknownShown)); tail < len(p) && !utf8.RuneStart(p[tail]); {
				tail++
			}
		}
		p = p[:head] + gap + p[tail:]
	}
	return `"` + p + `"`
}

// withPath returns why, a gate-write's reason, with shown where its path
// belongs, or noPath when shown is empty. Only the first mark is one: what a
// role's entry holds comes after it.
func withPath(why, shown string) string {
	if shown == "" {
		shown = noPath
	}
	return strings.Replace(why, pathMark, shown, 1)
}

// holdsReason is the reason for op, whose target holds a protected name
// (Operation.Holds). For a repository it says to leave the folder, and
// nothing about naming what is inside, which would take the repository apart
// piece by piece. Only where the command isn't known to be a removal
// (Operation.Removes, which many forms of one don't set) does it add how to
// write a file into it.
func holdsReason(op *shellops.Operation) string {
	const leave = "leave the folder as it is and name it in your report"
	const lifts = ", which the gate protects, and no role lifts that; "
	name := op.Holds
	repo := "gate-write: " + pathMark + " is a repository"
	if name != ".git" {
		repo += " and holds " + name
	}
	switch {
	case op.HoldsRepo && op.Removes:
		return repo + lifts + leave
	case op.HoldsRepo:
		return repo + lifts + leave + "; only to put a file in it, write that file's full path"
	case name == "" || name == holdsSome:
		return reasonGateWriteEncloses
	}
	return "gate-write: " + pathMark + " holds " + name + lifts + "name the other files or folders in it, each in full; only a person removes or replaces " + name + " itself"
}

// logStop is stop, what stopped a role's lift, without the program, option
// or mode it names from the command. The other phrases are fixed ones, some
// with an option's letter or a program's name in them, and stay as they are.
func logStop(stop string) string {
	switch {
	case strings.HasPrefix(stop, "the program "):
		return "the program"
	case strings.HasPrefix(stop, "the option "), strings.HasPrefix(stop, "an option in "), strings.HasPrefix(stop, "a long option"):
		return "an option"
	case strings.HasPrefix(stop, "the mode "):
		return "a mode"
	}
	return stop
}

// heldName returns the protected name the directory p directly holds
// (anyDepthNames), or holdsSome, and whether p is a repository.
func heldName(p string, env PathEnv) (name string, repo bool) {
	_, resolved, ok := pathReadings(p, env.Cwd)
	if ok {
		for _, r := range resolved {
			if n := protectedIn(r); n != "" {
				return n, exists(filepath.Join(r, ".git"))
			}
		}
	}
	return holdsSome, false
}
