package callerplace

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/config"
)

// Whose act a launch, a grant change or a watch command is.
//
// niwa dispatch and niwa authority change take their caller as the person's
// unless niwa detects an agent session behind it, and then as that session's.
// What niwa can't tell counts as the person's: grants guard against mistakes,
// and a scheduled job or an app is as much the person's as a command they
// typed. niwa's library judges a program that calls it to prepare an instance,
// register a session or end a hold the same way, and refuses an agent session.
// niwa watch --once and niwa watch discard judge their caller the same
// way, and refuse an agent session; on cron, niwa watch schedule install does
// too, and runs no first pass for one. Place answers a stricter question for
// the other commands, which act for a person only when niwa could check
// everything, and keeps its answers. Two of those, niwa stop and niwa cleanup,
// ask Find and WhoseAct about a caller Place leaves unknown. niwa retask records
// its sender by Find and WhoseAct in the published retask-turns file, and
// records unknown, not the person, for a caller niwa couldn't read completely.

// Found is what niwa found out about its caller, for WhoseAct to judge.
type Found struct {
	// Agent is the agent session detected behind the caller, the zero value
	// when none was. It names the session when a caller key identified it.
	Agent attribution.Attribution
	// Terminal says the process has a controlling terminal.
	Terminal bool
	// Asker is the name of the program that asked, "" when niwa couldn't read
	// one. Find gives the process that started this one, which is right for a
	// niwa command; a program that calls Find itself is the asker, and sets
	// its own name.
	Asker string
	// Unread is what kept niwa from reading every process above the caller,
	// "" when it read them all.
	Unread string
}

// CodexThreadEnv names the thread a Codex session gives the commands it runs.
const CodexThreadEnv = "CODEX_THREAD_ID"

// EvidenceCodexThread is the evidence of an agent only CodexThreadEnv shows.
const EvidenceCodexThread = CodexThreadEnv + evidenceOwnVariableIsSet

// Find gathers what WhoseAct judges, for the workspace at root. An agent is
// detected by a caller key or an agent variable in the caller's own
// environment, or by an ancestor process. A variable that is set but empty
// counts as not set. Codex's thread variable is read last, so that a codex
// process above the caller is the one named.
func Find(root string) Found {
	return find(sessionOfKey(root))
}

// FindWithoutKeyLookup is Find for a caller that matches the caller key
// itself, or that takes every key for an agent's: a key counts as an agent's,
// and the evidence is EvidenceUnmatchedKey.
// It reads nothing of the workspace.
func FindWithoutKeyLookup() Found {
	return find(func(string) string { return "" })
}

func find(sessionOf func(key string) string) Found {
	f := Found{Terminal: Terminal(), Asker: asker()}
	set := func(name string) (string, bool) {
		v, _ := lookupEnv(name)
		return v, v != ""
	}
	if a, ok := agentVariable(sessionOf, set); ok {
		f.Agent = a
		return f
	}
	switch anc := readWholeAncestry(); anc.Verdict {
	case AncestryAgent:
		f.Agent = attribution.Attribution{Kind: attribution.Agent, Evidence: anc.Detail}
	case AncestryUnknown:
		f.Unread = anc.Detail
	}
	if _, ok := set(CodexThreadEnv); ok && f.Agent.Kind != attribution.Agent {
		f.Agent = attribution.Attribution{Kind: attribution.Agent, Evidence: EvidenceCodexThread}
	}
	return f
}

// WhoseAct says whose act the caller's command is: the agent
// session's when one was detected, identified or not, and otherwise a
// person's. A person's evidence says when there was no terminal, which
// program asked, and what niwa couldn't read. With a terminal and everything
// read it is EvidenceTerminalNoAgent, as Place's is.
func WhoseAct(f Found) attribution.Attribution {
	if f.Agent.Kind == attribution.Agent {
		return f.Agent
	}
	if f.Terminal && f.Unread == "" {
		return attribution.Attribution{Kind: attribution.Person, Evidence: EvidenceTerminalNoAgent}
	}
	evidence := EvidenceNoTerminal
	if f.Terminal {
		evidence = "controlling terminal"
	}
	evidence += ", no agent detected; asked by "
	if name := printable(f.Asker, maxAskerBytes); name != "" {
		evidence += name
	} else {
		evidence += "a program niwa couldn't name"
	}
	if f.Unread != "" {
		evidence += "; " + f.Unread
	}
	return attribution.Attribution{Kind: attribution.Person, Evidence: printable(evidence, attribution.MaxEvidenceBytes)}
}

// agentVariable is the agent session the caller's own environment marks:
// the one its caller key identifies, or an unidentified one when the key
// matches none or only an agent's variable is set. sessionOf gives a key's
// session or "", and get says whether a variable counts as set.
func agentVariable(sessionOf func(key string) string, get func(string) (string, bool)) (attribution.Attribution, bool) {
	if key, ok := get(config.CallerKeyEnv); ok {
		if id := sessionOf(key); id != "" {
			return attribution.Attribution{Kind: attribution.Agent, Session: id, Evidence: EvidenceCallerKey}, true
		}
		return attribution.Attribution{Kind: attribution.Agent, Evidence: EvidenceUnmatchedKey}, true
	}
	if n := agentVariableName(get); n != "" {
		return attribution.Attribution{Kind: attribution.Agent, Evidence: n + evidenceOwnVariableIsSet}, true
	}
	return attribution.Attribution{}, false
}

// agentVariableName is the first, by name, of the variables an agent's session
// sets that get says is set, or "".
func agentVariableName(get func(string) (string, bool)) string {
	for _, n := range slices.Sorted(maps.Keys(processSignals().envNames)) {
		if _, ok := get(n); ok {
			return n
		}
	}
	return ""
}

// sessionOfKey is KeySession's id for the workspace at root.
func sessionOfKey(root string) func(key string) string {
	return func(key string) string {
		id, _ := KeySession(root, key)
		return id
	}
}

// maxAskerBytes bounds the program's name in a person's evidence.
const maxAskerBytes = 64

// asker is the name of the process that started niwa: its executable's,
// else its command name. A variable so tests can name one.
var asker = func() string {
	info, err := ReadProc(os.Getppid())
	if err != nil {
		return ""
	}
	if exe := strings.TrimSuffix(info.Exe, " (deleted)"); exe != "" {
		return filepath.Base(exe)
	}
	return info.Comm
}

// printable is s without the characters a record can't hold, cut to max
// bytes.
func printable(s string, max int) string {
	s = strings.Map(func(r rune) rune {
		if r == unicode.ReplacementChar || !unicode.IsPrint(r) {
			return -1
		}
		return r
	}, s)
	if len(s) > max {
		s = strings.ToValidUTF8(s[:max], "")
	}
	return s
}
