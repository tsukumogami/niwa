package activity

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"time"
)

// A slash command somebody types, and a compaction somebody asks for, leave no
// label that says who sent them. Claude Code writes them in one of three
// forms, which vary by version and command (testdata/README.md):
//
//   - a user entry with no label, whose text starts with a command tag;
//   - a system entry with subtype local_command, whose content starts with one;
//   - a system entry with subtype compact_boundary.
//
// Such an entry may be a person's (Possible.Command). It isn't a turn: no
// ledger entry claims it, and it is never counted as a person's activity
// itself, only as the time a person may have been active (MaybeNewer).

// commandTags begin the text of an entry that records a command. A tag
// further in, or another one (a command's output, a caveat), makes no command.
var commandTags = []string{"<command-name>", "<command-message>"}

const (
	subtypeLocalCommand    = "local_command"
	subtypeCompactBoundary = "compact_boundary"
	// triggerAuto is the compactMetadata.trigger of a compaction Claude Code
	// started by itself. With any other value, or none, a person may have.
	triggerAuto = "auto"
	// rowSourceHarness is the rowSource of an entry Claude Code wrote itself.
	rowSourceHarness = "harness"
)

// commandLine is what the scan reads of a line to tell whether it records a
// command. No member's type can fail the decode.
type commandLine struct {
	Subtype         text            `json:"subtype"`
	Content         text            `json:"content"`
	Message         commandMessage  `json:"message"`
	CompactMetadata compactMetadata `json:"compactMetadata"`

	// The marks of an entry Claude Code wrote by itself. Only the entry's own
	// members count, so text that names one marks nothing. None has been seen
	// on a command's own entry, and sourceToolUseID is an assumption
	// (testdata/README.md).
	IsMeta          flag `json:"isMeta"`
	RowSource       text `json:"rowSource"`
	SourceToolUseID text `json:"sourceToolUseID"`
}

// marked is whether l carries one of those marks.
func (l commandLine) marked() bool {
	return bool(l.IsMeta) || l.RowSource == rowSourceHarness || l.SourceToolUseID != ""
}

// markedLine is whether line carries one, false for a line that can't be
// decoded.
func markedLine(line []byte) bool {
	var l commandLine
	return json.Unmarshal(bytes.TrimSpace(line), &l) == nil && l.marked()
}

// WrittenByClaudeCode is whether line, one entry of a transcript, carries a mark
// that says Claude Code wrote it by itself. It is false for a line that can't
// be decoded.
func WrittenByClaudeCode(line []byte) bool { return markedLine(line) }

// flag is whether a member is true, false for a value of any other type.
type flag bool

// UnmarshalJSON never fails.
func (f *flag) UnmarshalJSON(data []byte) error {
	*f = string(data) == "true"
	return nil
}

// compactMetadata is what a compaction boundary says started it.
type compactMetadata struct {
	trigger text
}

// UnmarshalJSON never fails: metadata in an unknown form names no trigger.
func (c *compactMetadata) UnmarshalJSON(data []byte) error {
	var m struct {
		Trigger text `json:"trigger"`
	}
	if json.Unmarshal(data, &m) != nil {
		m.Trigger = ""
	}
	c.trigger = m.Trigger
	return nil
}

// commandMessage is whether a message's text starts with a command tag. The
// text itself isn't kept.
type commandMessage bool

// UnmarshalJSON never fails: a message in an unknown form is no command.
func (c *commandMessage) UnmarshalJSON(data []byte) error {
	*c = false
	var m struct {
		Content json.RawMessage `json:"content"`
	}
	if json.Unmarshal(data, &m) != nil {
		return nil
	}
	var words string
	if json.Unmarshal(m.Content, &words) == nil {
		*c = commandMessage(startsWithTag(words))
		return nil
	}
	var blocks []struct {
		Type text `json:"type"`
		Text text `json:"text"`
	}
	if json.Unmarshal(m.Content, &blocks) != nil {
		return nil
	}
	for _, b := range blocks {
		if b.Type == "text" {
			*c = commandMessage(startsWithTag(string(b.Text)))
			return nil
		}
	}
	return nil
}

func startsWithTag(s string) bool {
	return slices.ContainsFunc(commandTags, func(tag string) bool { return strings.HasPrefix(s, tag) })
}

// What commandOn found on a line.
const (
	noCommand = iota
	// typedCommand is a command a person may have typed.
	typedCommand
	// askedCompaction is the boundary of a compaction a person may have asked
	// for.
	askedCompaction
	// autoCompaction is the boundary of one Claude Code started by itself.
	autoCompaction
)

// commandSigns are the bytes one of which every command and boundary holds: how
// each tag begins, the boundary's subtype, and the escape either could be
// written with.
var commandSigns = [][]byte{[]byte("<command-"), []byte(subtypeCompactBoundary), []byte(`\u`)}

// commandOn says what line, decoded as e, records. The caller passes only
// system entries and the user entries isDoubt found to have no label and no
// tool result, and only those that hold a sign are decoded again: most system
// entries record something else.
//
// A boundary goes by its trigger alone. Claude Code writes every one itself, so
// the members that mark a command as its own don't say who asked for the
// compaction.
func commandOn(line []byte, e entry) int {
	if e.IsSidechain || !slices.ContainsFunc(commandSigns, func(sign []byte) bool { return bytes.Contains(line, sign) }) {
		return noCommand
	}
	var l commandLine
	if json.Unmarshal(bytes.TrimSpace(line), &l) != nil {
		return noCommand
	}
	command := bool(l.Message)
	if e.Type == "system" {
		if l.Subtype == subtypeCompactBoundary {
			if l.CompactMetadata.trigger == triggerAuto {
				return autoCompaction
			}
			return askedCompaction
		}
		command = l.Subtype == subtypeLocalCommand && startsWithTag(string(l.Content))
	}
	if !command || l.marked() {
		return noCommand
	}
	return typedCommand
}

// ownCommands reports which of res.Possible are commands a program sent: for
// each program's entry in ledger whose prompt no turn may be, the first command
// dated within OwnPromptWindow after it. by is the entry that claimed each
// candidate turn, the zero Entry for an unclaimed one (claimBy).
//
// Two entries with the same first command account for that one alone: the
// earlier may never have been delivered, and then the next command is a
// person's.
//
// An entry takes no command when it claimed a turn, or when its prompt may be
// something else: any human-labelled turn dated in the window, a line with no
// usable time that may have been written in it, or a line before the part that
// was read. Which entry claimed the turn in the window doesn't matter: one
// whose prompt never arrived claims the prompt of a retry, and leaves the
// retry's own entry with no turn.
func ownCommands(res Result, limit time.Time, ledger, by []Entry) []bool {
	own := make([]bool, len(res.Possible))
	sends := slices.DeleteFunc(slices.Clone(ledger), func(e Entry) bool { return e.OutsideResume || e.EvictedThrough })
	for _, claimer := range by {
		if i := slices.Index(sends, claimer); i >= 0 {
			sends = slices.Delete(sends, i, i+1)
		}
	}

	for _, s := range sends {
		end := s.At.Add(OwnPromptWindow)
		within := func(at time.Time) bool { return !at.Before(s.At) && !at.After(end) }
		if !res.Whole && (res.FirstAt.IsZero() || res.FirstAt.After(s.At)) {
			continue
		}
		if slices.ContainsFunc(res.Turns, func(t Turn) bool { return t.Readable && t.Human && within(t.At) }) {
			continue
		}
		first, hidden := -1, false
		for i, p := range res.Possible {
			switch {
			case p.Turn < 0 && !p.Command:
				// An answer is nobody's prompt.
			case !usable(p.At, limit):
				hidden = hidden || (p.By.IsZero() || !p.By.Before(s.At)) && !p.After.After(end)
			case p.Command && within(p.At) && (first < 0 || p.At.Before(res.Possible[first].At)):
				first = i
			}
		}
		if first >= 0 && !hidden {
			own[first] = true
		}
	}
	return own
}
