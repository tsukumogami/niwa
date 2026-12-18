package cli

import (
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
	"github.com/tsukumogami/niwa/internal/linksource"
)

// cleanupLineageFixture is the cleanup fixture with tgtAlpha a finished
// worker manager A dispatched before caller keys, and the caller placed for
// real.
func cleanupLineageFixture(t *testing.T) *cleanupFixture {
	t.Helper()
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	seedLineageManager(t, f.root, lineageManagerA, lineageManagerADispatch, "")
	seedLineageWorker(t, f.root, tgtAlpha, lineageManagerA, lineageManagerADispatch, linksource.Observed)
	cleanupPlace = func(root string) attribution.Attribution { return callerplace.PlaceWithSessionRecord(root) }
	return f
}

// assertCleanupLineageRefused checks cleanup refused target with word and
// removed nothing, and that the refusal names the cleanup a person runs and
// no claude command.
func assertCleanupLineageRefused(t *testing.T, f *cleanupFixture, out string, err error, target, word string) *workerRefusal {
	t.Helper()
	if err == nil {
		t.Fatalf("cleanup removed %s; want it refused, since cleanup must refuse any other session (another manager's workers, host sessions, a release session); output %s", target, out)
	}
	wr, _ := assertCleanupRefused(t, out, err, target, word)
	assertCleanupKeptAll(t, f, tgtAlpha)
	if !strings.Contains(wr.Detail, "niwa cleanup "+target) {
		t.Errorf("refusal %q doesn't name the cleanup a person runs", wr.Detail)
	}
	if strings.Contains(wr.Detail, "claude ") {
		t.Errorf("refusal %q names a claude command", wr.Detail)
	}
	return wr
}

// A manager's caller key places it, and niwa cleanup refuses a worker
// another manager dispatched, with nothing removed.
func TestCleanupRefusesASiblingManagersWorker(t *testing.T) {
	f := cleanupLineageFixture(t)
	seedLineageManager(t, f.root, lineageManagerB, lineageManagerBDispatch, callerplace.KeyHash(lineageManagerBKey))
	withoutAgentVariables(t)
	t.Setenv(config.CallerKeyEnv, lineageManagerBKey)

	out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
	wr := assertCleanupLineageRefused(t, f, out, err, tgtAlpha.sessionID, clidoc.ReasonSessionContext)
	if !strings.Contains(wr.Detail, lineageManagerB) {
		t.Errorf("refusal %q doesn't name the calling session %s", wr.Detail, lineageManagerB)
	}

	// --discard-unpushed is no way past the subtree: the sibling's worker
	// holding unpushed work is refused the same way, and the work stays.
	writeTestFile(t, filepath.Join(cleanupCloneInto(t, f.inst), "notes.txt"), "not committed\n")
	out, _, err = f.run(t, "--json", "--"+cleanupDiscardUnpushedFlag, tgtAlpha.sessionID)
	assertCleanupLineageRefused(t, f, out, err, tgtAlpha.sessionID, clidoc.ReasonSessionContext)
}

// cleanupWayOutRunners is who the unpushed-work refusal names as running
// --discard-unpushed: a manager decides what happens to its own workers'
// unpushed work, and a person may decide for any session.
const cleanupWayOutRunners = "a session above it in its dispatch lineage, or a person from a terminal outside any agent session"

// The manager that dispatched a worker may discard the worker's unpushed
// work, as the refusal says: --discard-unpushed from that manager removes
// the instance.
func TestCleanupADispatchingManagerDiscardsItsWorkersUnpushedWork(t *testing.T) {
	f := cleanupLineageFixture(t)
	writeTestFile(t, filepath.Join(cleanupCloneInto(t, f.inst), "notes.txt"), "not committed\n")
	asKeylessClaude(t, lineageManagerA)

	out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
	assertCleanupRefused(t, out, err, tgtAlpha.sessionID, cleanupUnpushedWork)

	out, _, err = f.run(t, "--json", "--"+cleanupDiscardUnpushedFlag, tgtAlpha.sessionID)
	if err != nil {
		t.Fatalf("manager A couldn't discard its own worker's unpushed work: %v\n%s", err, out)
	}
	if _, err := os.Lstat(f.inst); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the worker's instance is still there: %v", err)
	}
}

// A manager dispatched before caller keys cleans up its own finished
// worker, placed by its Claude Code session record against its old-format
// mapping and launch record.
func TestCleanupAKeylessManagerCleansUpItsOwnWorker(t *testing.T) {
	f := cleanupLineageFixture(t)
	asKeylessClaude(t, lineageManagerA)
	out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
	if err != nil {
		t.Fatalf("manager A couldn't clean up its own worker: %v\n%s", err, out)
	}
	if _, err := os.Lstat(f.inst); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the worker's instance is still there: %v", err)
	}
}

// A keyless manager whose record names it is placed as itself, so a worker
// another manager dispatched is refused.
func TestCleanupAKeylessManagerIsRefusedAnotherManagersWorker(t *testing.T) {
	f := cleanupLineageFixture(t)
	seedLineageManager(t, f.root, lineageManagerB, lineageManagerBDispatch, "")
	asKeylessClaude(t, lineageManagerB)
	out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
	wr := assertCleanupLineageRefused(t, f, out, err, tgtAlpha.sessionID, clidoc.ReasonSessionContext)
	if !strings.Contains(wr.Detail, lineageManagerB) {
		t.Errorf("refusal %q doesn't name manager %s", wr.Detail, lineageManagerB)
	}
}

// A record can't claim a session that carries a caller key: the mapping's
// key hash refuses the match, so the caller stays an agent niwa can't
// identify, and cleanup removes nothing.
func TestCleanupARecordNamingAKeyedSessionPlacesNobody(t *testing.T) {
	f := cleanupLineageFixture(t)
	seedLineageManager(t, f.root, lineageManagerB, lineageManagerBDispatch, callerplace.KeyHash(lineageManagerBKey))
	asKeylessClaude(t, lineageManagerB)
	out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
	wr := assertCleanupLineageRefused(t, f, out, err, tgtAlpha.sessionID, clidoc.ReasonUnboundSession)
	assertUnplacedAgentRefusalExplains(t, wr.Detail)
}

// Each caller niwa can't place as a person or as a session with a subtree is
// refused before anything is removed, and the refusal names the cleanup a
// person runs.
func TestCleanupRefusesCallersThatMayNotCleanUp(t *testing.T) {
	for _, tc := range []struct {
		name  string
		place attribution.Attribution
		want  string
	}{
		{"unknown", attribution.Attribution{Kind: attribution.Unknown, Evidence: callerplace.EvidenceNoTerminal}, clidoc.ReasonCallerUnplaced},
		{"unidentified agent", attribution.Attribution{Kind: attribution.Agent, Evidence: "CLAUDECODE is set"}, clidoc.ReasonUnboundSession},
		{"unmatched key", attribution.Attribution{Kind: attribution.Agent, Evidence: callerplace.EvidenceUnmatchedKey}, clidoc.ReasonUnboundSession},
		{"identified agent with no subtree", attribution.Attribution{Kind: attribution.Agent, Session: lineageManagerB, Evidence: callerplace.EvidenceCallerKey}, clidoc.ReasonSessionContext},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := cleanupLineageFixture(t)
			cleanupPlace = func(string) attribution.Attribution { return tc.place }
			out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
			wr := assertCleanupLineageRefused(t, f, out, err, tgtAlpha.sessionID, tc.want)
			if !strings.Contains(wr.Detail, "nothing was removed") {
				t.Errorf("refusal %q doesn't say nothing was removed", wr.Detail)
			}
			if len(f.locks) != 0 {
				t.Errorf("the instance lock was taken for %v before the caller was refused", f.locks)
			}
		})
	}
}

// personOutsideSessions is what a refusal says about the person who runs the
// command instead: a `!` command typed in a Claude Code session runs in that
// session, so niwa reads it as the session's and the person's own route is a
// terminal outside every agent session.
const personOutsideSessions = "from a terminal outside any agent session"

// A person who types niwa cleanup as a `!` command in an agent session that
// niwa can't place is refused as that session, since the command runs with
// the session's environment and under its process. The refusal says the
// person runs it from a terminal outside any agent session, and that a `!`
// command counts as the session's.
func TestCleanupBangCommandRefusalSendsThePersonOutside(t *testing.T) {
	f := cleanupLineageFixture(t)
	cleanupPlace = func(string) attribution.Attribution {
		return attribution.Attribution{Kind: attribution.Agent, Evidence: "CLAUDECODE is set"}
	}
	out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
	wr := assertCleanupLineageRefused(t, f, out, err, tgtAlpha.sessionID, clidoc.ReasonUnboundSession)
	for _, want := range []string{personOutsideSessions, "a ! command"} {
		if !strings.Contains(wr.Detail, want) {
			t.Errorf("refusal %q doesn't say %q", wr.Detail, want)
		}
	}
}

// A worker dispatched before dispatch recorded its parent is in no
// session's subtree: niwa holds nothing made at dispatch time that says who
// dispatched it, so the manager that did is refused, and a person removes
// it, from a terminal outside any agent session.
func TestCleanupAPreParentRecordWorkerIsAPersonsToRemove(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtBeta)
	seedLineageManager(t, f.root, lineageManagerB, lineageManagerBDispatch, callerplace.KeyHash(lineageManagerBKey))
	cleanupPlace = func(root string) attribution.Attribution { return callerplace.PlaceWithSessionRecord(root) }
	withoutAgentVariables(t)
	t.Setenv(config.CallerKeyEnv, lineageManagerBKey)
	out, _, err := f.run(t, "--json", tgtBeta.sessionID)
	if err == nil {
		t.Fatalf("manager B removed a worker niwa holds no dispatcher record for; output %s", out)
	}
	wr, _ := assertCleanupRefused(t, out, err, tgtBeta.sessionID, clidoc.ReasonSessionContext)
	for _, want := range []string{"niwa holds no verified record of which session dispatched it", personOutsideSessions} {
		if !strings.Contains(wr.Detail, want) {
			t.Errorf("refusal %q doesn't say %q", wr.Detail, want)
		}
	}
	if _, err := os.Lstat(filepath.Join(f.root, tgtBeta.instanceName)); err != nil {
		t.Errorf("the worker's instance is gone: %v", err)
	}
}

// An identified manager cleans up a finished worker it dispatched.
func TestCleanupAKeyedManagerCleansUpItsSubtree(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtBeta)
	seedLineageManager(t, f.root, lineageManagerB, lineageManagerBDispatch, callerplace.KeyHash(lineageManagerBKey))
	seedLineageWorker(t, f.root, tgtBeta, lineageManagerB, lineageManagerBDispatch, linksource.Keyed)
	cleanupPlace = func(root string) attribution.Attribution { return callerplace.PlaceWithSessionRecord(root) }
	withoutAgentVariables(t)
	t.Setenv(config.CallerKeyEnv, lineageManagerBKey)
	out, _, err := f.run(t, "--json", tgtBeta.sessionID)
	if err != nil {
		t.Fatalf("manager B couldn't clean up its own worker: %v\n%s", err, out)
	}
	if _, err := os.Lstat(filepath.Join(f.root, tgtBeta.instanceName)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the worker's instance is still there: %v", err)
	}
}

// The unpushed-work refusal names the way out, niwa cleanup
// --discard-unpushed, as what a session above it in its dispatch lineage,
// or a person from a terminal outside any agent session, runs, in the text
// whether or not a terminal is attached and in the document's detail.
func TestCleanupUnpushedRefusalNamesTheDiscardASessionAboveOrAPersonRuns(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	clone := cleanupCloneInto(t, f.inst)
	writeTestFile(t, filepath.Join(clone, "notes.txt"), "not committed\n")
	want := "niwa cleanup --" + cleanupDiscardUnpushedFlag + " " + tgtAlpha.sessionID

	_, _, err := f.run(t, tgtAlpha.sessionID)
	if err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), cleanupWayOutRunners) {
		t.Errorf("refusal text doesn't name %q as what %s runs (a manager decides what happens to its own workers' unpushed work):\n%v", want, cleanupWayOutRunners, err)
	}

	out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
	_, doc := assertCleanupRefused(t, out, err, tgtAlpha.sessionID, cleanupUnpushedWork)
	if !strings.Contains(doc.Detail, want) || !strings.Contains(doc.Detail, cleanupWayOutRunners) {
		t.Errorf("document detail %q doesn't name %q as what %s runs", doc.Detail, want, cleanupWayOutRunners)
	}
	if strings.Contains(doc.Detail, "destroyed") {
		t.Errorf("document detail %q speaks of a destroy, not a cleanup", doc.Detail)
	}
	assertCleanupKeptAll(t, f, tgtAlpha)
}
