package cli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/claudeconfig"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/linksource"
	"github.com/tsukumogami/niwa/internal/removalpass"
)

// niwa sessions <target> --last-message reads what a session said, so it
// answers the callers niwa stop and niwa cleanup answer: a person reads any
// session, an agent only a session in its own dispatch subtree, and a caller
// niwa can't place reads nothing. It reads the transcript under the
// account's own home, and only a transcript the caller owns.

// lastMessageTarget is the mode fixture's worker as a lineage seed.
var lastMessageTarget = tgtSession{sessionID: modeTestSession, dispatchID: modeTestDispatch, instanceName: "inst-mode"}

// lastMessageLineageFixture is the mode fixture with a transcript, its
// worker dispatched by manager A before caller keys, and the caller placed
// for real.
func lastMessageLineageFixture(t *testing.T) *modeFixture {
	t.Helper()
	f := newModeFixture(t, "auto")
	f.writeTranscript(t, lastMessageTranscript)
	seedLineageManager(t, f.root, lineageManagerA, lineageManagerADispatch, "")
	seedLineageWorker(t, f.root, lastMessageTarget, lineageManagerA, lineageManagerADispatch, linksource.Observed)
	prev := sessionsPlace
	t.Cleanup(func() { sessionsPlace = prev })
	sessionsPlace = func(root string) attribution.Attribution { return callerplace.PlaceWithSessionRecord(root) }
	return f
}

// lastMessageRefusal runs the read and returns its refusal document, failing
// when the read printed the message or gave anything but a refusal.
func lastMessageRefusal(t *testing.T, f *modeFixture) clidoc.Refusal {
	t.Helper()
	out, _, err := runSessionsCommand(t, modeTestSession, "--workspace", f.root, "--last-message", "--json")
	if err == nil {
		t.Fatalf("the read printed %q; want a refusal", out)
	}
	if strings.Contains(out, "final part") {
		t.Fatalf("the refusal carries the message: %q", out)
	}
	var doc clidoc.Refusal
	if jerr := json.Unmarshal([]byte(out), &doc); jerr != nil {
		t.Fatalf("not a refusal document: %q", out)
	}
	return doc
}

// assertLastMessageLineageRefused checks a lineage refusal: its word, that
// it names the read a person runs, and that it names no claude command.
func assertLastMessageLineageRefused(t *testing.T, doc clidoc.Refusal, word string) {
	t.Helper()
	if doc.Reason != word {
		t.Fatalf("reason %q, want %q (%s)", doc.Reason, word, doc.Detail)
	}
	if want := "niwa sessions " + modeTestSession + " --last-message"; !strings.Contains(doc.Detail, want) {
		t.Errorf("refusal %q doesn't name the read a person runs, %q", doc.Detail, want)
	}
	if strings.Contains(doc.Detail, "claude ") {
		t.Errorf("refusal %q names a claude command", doc.Detail)
	}
}

// A manager's caller key places it, and the read refuses a worker another
// manager dispatched.
func TestSessionsLastMessageRefusesASiblingManagersWorker(t *testing.T) {
	f := lastMessageLineageFixture(t)
	seedLineageManager(t, f.root, lineageManagerB, lineageManagerBDispatch, callerplace.KeyHash(lineageManagerBKey))
	withoutAgentVariables(t)
	t.Setenv(config.CallerKeyEnv, lineageManagerBKey)

	doc := lastMessageRefusal(t, f)
	assertLastMessageLineageRefused(t, doc, clidoc.ReasonSessionContext)
	if !strings.Contains(doc.Detail, lineageManagerB) {
		t.Errorf("refusal %q doesn't name the calling session %s", doc.Detail, lineageManagerB)
	}
}

// A manager dispatched before caller keys reads its own worker's last
// message, placed by its Claude Code session record.
func TestSessionsLastMessageAKeylessManagerReadsItsOwnWorker(t *testing.T) {
	f := lastMessageLineageFixture(t)
	asKeylessClaude(t, lineageManagerA)
	out, _, err := runSessionsCommand(t, modeTestSession, "--workspace", f.root, "--last-message")
	if err != nil {
		t.Fatalf("manager A couldn't read its own worker: %v\n%s", err, out)
	}
	if !strings.Contains(out, "final part two") {
		t.Errorf("output %q lacks the worker's last message", out)
	}
}

// A keyless manager is placed as itself, so another manager's worker is
// refused.
func TestSessionsLastMessageAKeylessManagerIsRefusedAnotherManagersWorker(t *testing.T) {
	f := lastMessageLineageFixture(t)
	seedLineageManager(t, f.root, lineageManagerB, lineageManagerBDispatch, "")
	asKeylessClaude(t, lineageManagerB)
	doc := lastMessageRefusal(t, f)
	assertLastMessageLineageRefused(t, doc, clidoc.ReasonSessionContext)
	if !strings.Contains(doc.Detail, lineageManagerB) {
		t.Errorf("refusal %q doesn't name manager %s", doc.Detail, lineageManagerB)
	}
}

// An agent niwa can't identify, and a caller it can't place at all, read
// nothing.
func TestSessionsLastMessageRefusesCallersNiwaCantPlace(t *testing.T) {
	t.Run("agent with no record", func(t *testing.T) {
		f := lastMessageLineageFixture(t)
		asKeylessClaude(t, "")
		assertLastMessageLineageRefused(t, lastMessageRefusal(t, f), clidoc.ReasonUnboundSession)
	})
	t.Run("unplaced", func(t *testing.T) {
		f := lastMessageLineageFixture(t)
		sessionsPlace = func(string) attribution.Attribution {
			return attribution.Attribution{Kind: attribution.Unknown, Evidence: "no controlling terminal"}
		}
		assertLastMessageLineageRefused(t, lastMessageRefusal(t, f), clidoc.ReasonCallerUnplaced)
	})
}

// The transcript is read under the account's home from the user database.
// HOME or CLAUDE_CONFIG_DIR naming anywhere else is refused, not followed:
// either could point the read at a file someone else put there.
func TestSessionsLastMessageRefusesAnotherHome(t *testing.T) {
	t.Run("HOME", func(t *testing.T) {
		f := newModeFixture(t, "auto")
		f.writeTranscript(t, lastMessageTranscript)
		home := enginebase.HomeDir()
		prev := lastMessageAccountHome
		t.Cleanup(func() { lastMessageAccountHome = prev })
		lastMessageAccountHome = func() (string, error) { return home, nil }
		t.Setenv("HOME", canonicalTempDir(t))
		doc := lastMessageRefusal(t, f)
		if doc.Reason != clidoc.ReasonNoTranscript || !strings.Contains(doc.Detail, "HOME") {
			t.Errorf("refusal %+v; want no-transcript naming HOME", doc)
		}
	})
	t.Run(claudeconfig.EnvVar, func(t *testing.T) {
		f := newModeFixture(t, "auto")
		t.Setenv(claudeconfig.EnvVar, canonicalTempDir(t))
		f.writeTranscript(t, lastMessageTranscript)
		doc := lastMessageRefusal(t, f)
		if doc.Reason != clidoc.ReasonNoTranscript || !strings.Contains(doc.Detail, claudeconfig.EnvVar) {
			t.Errorf("refusal %+v; want no-transcript naming %s", doc, claudeconfig.EnvVar)
		}
	})
}

// A transcript the caller doesn't own isn't read.
func TestSessionsLastMessageRefusesATranscriptAnotherUserOwns(t *testing.T) {
	f := newModeFixture(t, "auto")
	f.writeTranscript(t, lastMessageTranscript)
	prev := lastMessageOwner
	t.Cleanup(func() { lastMessageOwner = prev })
	lastMessageOwner = func() int { return os.Getuid() + 1 }
	doc := lastMessageRefusal(t, f)
	if doc.Reason != clidoc.ReasonNoTranscript || !strings.Contains(doc.Detail, "owned") {
		t.Errorf("refusal %+v; want no-transcript saying who owns it", doc)
	}
}

// niwa destroy's help names niwa's own commands, never a claude one.
func TestDestroyHelpNamesNoClaudeCommand(t *testing.T) {
	for _, c := range []string{"claude rm", "claude --resume", "claude stop", "claude attach", "claude logs", "claude agents"} {
		if strings.Contains(destroyCmd.Long, c) {
			t.Errorf("niwa destroy --help names %q", c)
		}
	}
}

// claudeOutputMarker is what a stubbed removal prints; no niwa message may
// quote it, since Claude Code's output can carry what the session held.
const claudeOutputMarker = "SESSION-HELD-TEXT"

// stubFailingRemoval lists rows, stops nothing and fails every removal with
// output carrying claudeOutputMarker.
func stubFailingRemoval(t *testing.T, rows []removalpass.ClaudeSessionRow) {
	t.Helper()
	prevList, prevStop, prevRemove := removalpass.ListClaudeSessionsFunc, stopSessionFunc, removalpass.RemoveClaudeSessionFunc
	t.Cleanup(func() {
		removalpass.ListClaudeSessionsFunc, stopSessionFunc, removalpass.RemoveClaudeSessionFunc = prevList, prevStop, prevRemove
	})
	removalpass.ListClaudeSessionsFunc = func(context.Context) ([]removalpass.ClaudeSessionRow, error) { return rows, nil }
	// The rows' pid is made up, so no process of this machine is looked at.
	prevObserve := observeWorkerProcessFunc
	observeWorkerProcessFunc = func(int) workerProcess { return workerProcess{} }
	t.Cleanup(func() { observeWorkerProcessFunc = prevObserve })
	stopSessionFunc = func(context.Context, string) error {
		for i := range rows {
			rows[i].PID = 0
		}
		return nil
	}
	removalpass.RemoveClaudeSessionFunc = func(context.Context, string) (string, error) {
		return claudeOutputMarker + "\n", errors.New(claudeOutputMarker + ": exit status 1")
	}
}

// When Claude Code's removal of a resumed job fails, resume says so in
// niwa's words and quotes nothing Claude Code printed.
func TestResumeWithdrawalQuotesNoClaudeOutput(t *testing.T) {
	const newID, handle = "21212121-2121-4212-8212-212121212121", "21212121"
	stubFailingRemoval(t, []removalpass.ClaudeSessionRow{{ID: handle, SessionID: newID, PID: 4242}})
	t.Setenv("CLAUDE_CONFIG_DIR", canonicalTempDir(t))
	if err := os.MkdirAll(testJobsRoot(), 0o700); err != nil {
		t.Fatal(err)
	}
	got, _ := withdrawResumedJob(context.Background(), canonicalTempDir(t), canonicalTempDir(t), newID, handle)
	if !strings.Contains(got, "Claude Code's removal") {
		t.Fatalf("reason %q doesn't say the removal failed", got)
	}
	if strings.Contains(got, claudeOutputMarker) {
		t.Errorf("reason %q quotes Claude Code's output", got)
	}
}

// When retask can't remove a copy, it says so in niwa's words and quotes
// nothing Claude Code printed.
func TestRetaskCopyRemovalQuotesNoClaudeOutput(t *testing.T) {
	const worker, copyID, handle = "31313131-3131-4313-8313-313131313131", "32323232-3232-4323-8323-323232323232", "32323232"
	inst := canonicalTempDir(t)
	cp := removalpass.ClaudeSessionRow{ID: handle, SessionID: copyID, Cwd: inst, PID: 4242}
	stubFailingRemoval(t, []removalpass.ClaudeSessionRow{cp})
	r := &retaskRun{ctx: context.Background(), v: workerView{SessionID: worker, InstancePath: inst}}
	removed, got, _ := r.removeCopy(cp, map[string]bool{})
	if removed || !strings.Contains(got, "Claude Code's removal") {
		t.Fatalf("removeCopy = %v, %q; want the failed removal named", removed, got)
	}
	if strings.Contains(got, claudeOutputMarker) {
		t.Errorf("reason %q quotes Claude Code's output", got)
	}
}
