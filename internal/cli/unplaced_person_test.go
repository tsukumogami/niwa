package cli

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/enginebase"
)

// unplacedCaller is a caller of niwa stop or niwa cleanup, and what it gets.
type unplacedCaller struct {
	name string
	// place is the caller's placement, the real one when it is the zero value.
	place    attribution.Attribution
	env      map[string]string
	above    callerplace.AncestryVerdict
	terminal bool
	// refused is the refusal's word, "" when the command goes ahead.
	refused string
	// sign is the sign of an agent the refusal names.
	sign string
	// logged says the command goes ahead with a line in the unattended log,
	// which holds each of these.
	logged []string
}

func unplacedCallers() []unplacedCaller {
	noTTY := attribution.Attribution{Kind: attribution.Unknown, Evidence: callerplace.EvidenceNoTerminal}
	unread := attribution.Attribution{Kind: attribution.Unknown, Evidence: unreadAbove.Detail}
	return []unplacedCaller{
		{name: "no terminal, no agent", place: noTTY, above: noAgentAbove,
			logged: []string{"no controlling terminal, no agent detected; asked by "}},
		{name: "no terminal, a process above unread", place: unread, above: unreadAbove,
			logged: []string{"no controlling terminal, no agent detected; asked by ", unreadAbove.Detail}},
		{name: "a terminal, a process above unread", place: unread, above: unreadAbove, terminal: true},
		{name: "a caller key that matches no session", env: map[string]string{config.CallerKeyEnv: otherTestKey}, above: noAgentAbove,
			refused: clidoc.ReasonUnboundSession, sign: callerplace.EvidenceUnmatchedKey},
		{name: "an agent variable", env: map[string]string{"CLAUDECODE": "1"}, above: noAgentAbove,
			refused: clidoc.ReasonUnboundSession, sign: "CLAUDECODE is set"},
		// An app an agent session started has the agent above it.
		{name: "an agent above", above: agentAbove,
			refused: clidoc.ReasonUnboundSession, sign: agentAbove.Detail},
		// The placement stops at the unread process; the longer walk goes past it.
		{name: "an agent above a process that is unread", place: unread, above: agentAbove,
			refused: clidoc.ReasonCallerUnplaced, sign: agentAbove.Detail},
		{name: "Codex's thread variable, no terminal", place: noTTY, env: map[string]string{callerplace.CodexThreadEnv: "t"}, above: noAgentAbove,
			refused: clidoc.ReasonCallerUnplaced, sign: callerplace.EvidenceCodexThread},
		{name: "Codex's thread variable, a process above unread", place: unread, env: map[string]string{callerplace.CodexThreadEnv: "t"}, above: unreadAbove, terminal: true,
			refused: clidoc.ReasonCallerUnplaced, sign: callerplace.EvidenceCodexThread},
	}
}

// become makes this process look like the caller to the command whose
// placement seam is place.
func (c unplacedCaller) become(t *testing.T, place *func(string) attribution.Attribution) {
	t.Helper()
	callerRow{env: c.env, above: c.above, terminal: c.terminal}.become(t)
	*place = func(root string) attribution.Attribution {
		if c.place.Kind != "" {
			return c.place
		}
		return callerplace.PlaceWithSessionRecord(root)
	}
}

// assertNamesSign checks the refusal gives the sign of an agent as its reason,
// and not what kept niwa from placing the caller, which refuses nobody here.
// The document in out gives it too, since that is all a program reads.
func (c unplacedCaller) assertNamesSign(t *testing.T, out string, wr *workerRefusal) {
	t.Helper()
	if !strings.Contains(wr.Detail, "("+c.sign+")") {
		t.Errorf("refusal %q doesn't give %q as its reason", wr.Detail, c.sign)
	}
	if doc := decodeRefusal(t, []byte(out)); !strings.Contains(doc.Detail, "("+c.sign+")") {
		t.Errorf("the document's detail %q doesn't give %q as its reason", doc.Detail, c.sign)
	}
}

// unattendedLines are the uses in the log under the test's home.
func unattendedLines(t *testing.T) []unattendedUse {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(enginebase.HomeDir(), ".niwa", unattendedLogName))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var uses []unattendedUse
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var u unattendedUse
		if err := json.Unmarshal([]byte(line), &u); err != nil {
			t.Fatalf("line %q: %v", line, err)
		}
		uses = append(uses, u)
	}
	return uses
}

// assertUse checks the log holds one use of command on target whose evidence
// holds each of want, or no use at all when want is empty.
func assertUse(t *testing.T, command, target string, want []string) {
	t.Helper()
	uses := unattendedLines(t)
	if len(want) == 0 {
		if len(uses) != 0 {
			t.Errorf("the log holds %+v, want no line", uses)
		}
		return
	}
	if len(uses) != 1 || uses[0].Command != command || uses[0].Target != target || uses[0].Time == "" {
		t.Fatalf("the log holds %+v, want one %s of %s", uses, command, target)
	}
	for _, w := range want {
		if !strings.Contains(uses[0].Evidence, w) {
			t.Errorf("evidence %q doesn't say %q", uses[0].Evidence, w)
		}
	}
}

// blockUnattendedLog makes every write to the log under the test's home fail.
func blockUnattendedLog(t *testing.T) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(enginebase.HomeDir(), ".niwa", unattendedLogName), 0o700); err != nil {
		t.Fatal(err)
	}
}

// With no sign of an agent niwa stop's caller is the person, whatever it can't
// tell; with one, it is judged as it always was.
func TestStopACallerNiwaCantPlace(t *testing.T) {
	for _, c := range unplacedCallers() {
		t.Run(c.name, func(t *testing.T) {
			f := stopLineageFixture(t)
			c.become(t, &stopPlace)
			out, err := f.run(t, "--json", tgtAlpha.sessionID)
			if c.refused != "" {
				c.assertNamesSign(t, out, assertStopRefused(t, f, out, err, tgtAlpha.sessionID, c.refused))
			} else if err != nil || len(f.stops) != 1 {
				t.Fatalf("claude stop ran %v, %v; want one stop", f.stops, err)
			}
			assertUse(t, verbStop, filepath.Join(f.root, tgtAlpha.instanceName), c.logged)
		})
	}
}

// The same for niwa cleanup.
func TestCleanupACallerNiwaCantPlace(t *testing.T) {
	for _, c := range unplacedCallers() {
		t.Run(c.name, func(t *testing.T) {
			f := cleanupLineageFixture(t)
			c.become(t, &cleanupPlace)
			out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
			if c.refused != "" {
				c.assertNamesSign(t, out, assertCleanupLineageRefused(t, f, out, err, tgtAlpha.sessionID, c.refused))
			} else {
				if err != nil {
					t.Fatalf("cleanup refused the person: %v\n%s", err, out)
				}
				if _, err := os.Lstat(f.inst); !errors.Is(err, fs.ErrNotExist) {
					t.Errorf("the instance is still there: %v", err)
				}
			}
			assertUse(t, verbCleanup, f.inst, c.logged)
		})
	}
}

// A plain cleanup without a terminal is let in and logged, and unpushed work
// still keeps the instance. The line stays: it says what was asked.
func TestCleanupWithoutATerminalKeepsUnpushedWork(t *testing.T) {
	for _, c := range unplacedCallers() {
		if c.refused != "" || c.terminal {
			continue
		}
		t.Run(c.name, func(t *testing.T) {
			f := cleanupLineageFixture(t)
			writeTestFile(t, filepath.Join(cleanupCloneInto(t, f.inst), "notes.txt"), "not committed\n")
			c.become(t, &cleanupPlace)
			out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
			assertCleanupRefused(t, out, err, tgtAlpha.sessionID, "unpushed-work")
			assertCleanupKeptAll(t, f, tgtAlpha)
			assertUse(t, verbCleanup, f.inst, c.logged)
		})
	}
}

// Without a terminal, --discard-unpushed is refused before the lock, whether
// or not the instance holds unpushed work, and the refusal says why. At a
// terminal it discards, though a process above couldn't be read.
func TestCleanupDiscardUnpushedNeedsATerminal(t *testing.T) {
	for _, c := range unplacedCallers() {
		if c.refused != "" {
			continue
		}
		t.Run(c.name, func(t *testing.T) {
			f := cleanupLineageFixture(t)
			writeTestFile(t, filepath.Join(cleanupCloneInto(t, f.inst), "notes.txt"), "not committed\n")
			c.become(t, &cleanupPlace)
			out, _, err := f.run(t, "--json", "--"+cleanupDiscardUnpushedFlag, tgtAlpha.sessionID)
			if c.terminal {
				if err != nil {
					t.Fatalf("cleanup refused the person at a terminal: %v\n%s", err, out)
				}
				if _, err := os.Lstat(f.inst); !errors.Is(err, fs.ErrNotExist) {
					t.Errorf("the instance is still there: %v", err)
				}
				return
			}
			wr, _ := assertCleanupRefused(t, out, err, tgtAlpha.sessionID, clidoc.ReasonNoTerminal)
			assertCleanupKeptAll(t, f, tgtAlpha)
			for _, want := range []string{"--" + cleanupDiscardUnpushedFlag, "no controlling terminal", "nothing was removed"} {
				if !strings.Contains(wr.Detail, want) {
					t.Errorf("refusal %q doesn't say %q", wr.Detail, want)
				}
			}
			if len(f.locks) != 0 {
				t.Errorf("the lock was taken for %v before the refusal", f.locks)
			}
			assertUse(t, verbCleanup, f.inst, nil)
		})
	}
}

// The checks a refusal of the caller left out say why: a terminal is missing,
// or the caller may not clean up the session, whatever flags it gave.
func TestCleanupSaysWhyACallersChecksWereNotMade(t *testing.T) {
	confirm, discard := "--"+cleanupConfirmFlag, "--"+cleanupDiscardUnpushedFlag
	for _, c := range unplacedCallers() {
		for _, flags := range [][]string{nil, {confirm}, {discard}, {confirm, discard}} {
			word, want := c.refused, "this caller may not clean up the session"
			if word == "" {
				if c.terminal || flags == nil {
					continue // The caller is let in.
				}
				word, want = clidoc.ReasonNoTerminal, "this command needs a person at a terminal"
			}
			t.Run(strings.Join(append([]string{c.name}, flags...), " "), func(t *testing.T) {
				f := cleanupLineageFixture(t)
				c.become(t, &cleanupPlace)
				out, _, err := f.run(t, append(append([]string{"--json"}, flags...), tgtAlpha.sessionID)...)
				_, doc := assertCleanupRefused(t, out, err, tgtAlpha.sessionID, word)
				if len(doc.NotChecked) == 0 {
					t.Error("the document names no check as not made")
				}
				for _, n := range doc.NotChecked {
					if n.Reason != want {
						t.Errorf("%q wasn't made because %q, want %q", n.Check, n.Reason, want)
					}
				}
			})
		}
	}
}

// A use without a terminal that can't be written to the log isn't let
// through. One at a terminal writes no line, so the log doesn't matter to it.
func TestStopAndCleanupNeedTheLogOnlyWithoutATerminal(t *testing.T) {
	for _, c := range unplacedCallers() {
		if c.refused != "" {
			continue
		}
		t.Run("stop, "+c.name, func(t *testing.T) {
			f := stopLineageFixture(t)
			c.become(t, &stopPlace)
			blockUnattendedLog(t)
			out, err := f.run(t, "--json", tgtAlpha.sessionID)
			if c.terminal {
				if err != nil {
					t.Fatalf("stop refused the person at a terminal: %v", err)
				}
				return
			}
			wr := assertStopRefused(t, f, out, err, tgtAlpha.sessionID, clidoc.ReasonCallerUnplaced)
			if !strings.Contains(wr.Detail, unattendedLogName) {
				t.Errorf("refusal %q doesn't name the log", wr.Detail)
			}
		})
		t.Run("cleanup, "+c.name, func(t *testing.T) {
			f := cleanupLineageFixture(t)
			c.become(t, &cleanupPlace)
			blockUnattendedLog(t)
			out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
			if c.terminal {
				if err != nil {
					t.Fatalf("cleanup refused the person at a terminal: %v", err)
				}
				return
			}
			wr := assertCleanupLineageRefused(t, f, out, err, tgtAlpha.sessionID, clidoc.ReasonCallerUnplaced)
			if !strings.Contains(wr.Detail, unattendedLogName) {
				t.Errorf("refusal %q doesn't name the log", wr.Detail)
			}
		})
	}
}
