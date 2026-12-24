package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/release"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// secondJobSession maps otherSID to instance alpha beside ownerSID, lists it
// stopped and returns its job directory, next to the first one's.
func secondJobSession(t *testing.T, root, jobDir string, fake *fakeClaudeSessions) string {
	t.Helper()
	writeTestMapping(t, root, otherSID, filepath.Join(root, "alpha"), "")
	fake.rows = append(fake.rows, removalpass.ClaudeSessionRow{ID: otherSID[:8], SessionID: otherSID})
	second := filepath.Join(filepath.Dir(jobDir), otherSID[:8])
	if err := os.MkdirAll(filepath.Join(second, "tmp"), 0o700); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(second, "state.json"), "{}")
	return second
}

// assertDestroyKept fails unless err kept alpha, its sessions and both
// mappings that exist.
func assertDestroyKept(t *testing.T, root string, fake *fakeClaudeSessions, err error, sids ...string) {
	t.Helper()
	if err == nil {
		t.Fatal("destroy succeeded; want it refused")
	}
	if len(fake.removed) != 0 {
		t.Errorf("claude rm ran: %q", fake.removed)
	}
	assertInstancesExist(t, root, "alpha")
	for _, sid := range sids {
		if !mappingExists(t, root, sid) {
			t.Errorf("the mapping of session %s is gone", sid)
		}
	}
	if recs := waivedRecords(t, root); len(recs) != 0 {
		t.Errorf("a refused removal left %d removal record(s)", len(recs))
	}
}

// waivedRecords is every waived item in the workspace's removal records.
func waivedRecords(t *testing.T, root string) []release.Waived {
	t.Helper()
	recs, err := release.Removals(enginebase.HomeDir(), root, time.Now(), "")
	if err != nil {
		t.Fatal(err)
	}
	var out []release.Waived
	for _, r := range recs {
		out = append(out, r.Waived...)
	}
	return out
}

// hasWaived reports whether items holds one naming path whose evidence holds
// every one of words.
func hasWaived(items []release.Waived, path string, words ...string) bool {
	for _, w := range items {
		if strings.Contains(strings.Join(w.Paths, "\n"), path) && containsAll(w.Evidence, words) {
			return true
		}
	}
	return false
}

// hasHeldLoss is hasWaived over a document's losses.
func hasHeldLoss(losses []clidoc.Loss, path string, words ...string) bool {
	for _, l := range losses {
		if l.Kind == "held" && hasWaived([]release.Waived{{Evidence: l.Evidence, Paths: l.Paths}}, path, words...) {
			return true
		}
	}
	return false
}

// containsAll reports whether s holds every one of words. A word that is a
// job directory's path matches by its end, /.claude/jobs/<short id>: evidence
// redacts a long temporary directory's name. That end starts at the last
// /.claude/jobs/, since TMPDIR can itself be in a job directory.
func containsAll(s string, words []string) bool {
	for _, w := range words {
		if i := strings.LastIndex(w, "/.claude/jobs/"); i >= 0 {
			w = w[i:]
		}
		if !strings.Contains(s, w) {
			return false
		}
	}
	return true
}

// The temporary directory's name is redacted wherever TMPDIR is, a job
// directory included, and the job directory's own end still has to be there.
func TestContainsAllMatchesAJobDirectoryByItsEnd(t *testing.T) {
	for _, tmp := range []string{"/tmp", "/home/u/.claude/jobs/99999999/tmp"} {
		jobDir := tmp + "/TestSomething123/001/.claude/jobs/11111111"
		for _, tc := range []struct {
			name, text string
			want       bool
		}{
			{"redacted", "job directory " + tmp + "/[redacted]/001/.claude/jobs/11111111: job:tmp/app", true},
			{"in full", "job directory " + jobDir + ": job:tmp/app", true},
			{"another job's", "job directory " + tmp + "/[redacted]/001/.claude/jobs/22222222: job:tmp/app", false},
			{"left out", "job directory " + tmp + ": job:tmp/app", false},
		} {
			if got := containsAll(tc.text, []string{jobDir, "job:tmp/app"}); got != tc.want {
				t.Errorf("TMPDIR %s, %s: containsAll(%q) = %v, want %v", tmp, tc.name, tc.text, got, tc.want)
			}
		}
	}
}

// writeJobKeep writes a keep record in instance that names files and holds
// nothing else.
func writeJobKeep(t *testing.T, instance string, paths ...string) {
	t.Helper()
	rec := removal.KeepRecord{
		Schema: removal.KeepSchema, Instance: filepath.Base(instance), Owner: "dana", Reason: "results",
		Written: "2026-01-02", WrittenAt: time.Now().Add(-time.Hour), Protects: []string{},
	}
	for _, p := range paths {
		rec.Files = append(rec.Files, removal.KeepFile{Path: p, SHA256: strings.Repeat("a", 64), Bytes: 5})
	}
	data, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(instance, removal.KeepRecordPath), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

// destroyLosses is the losses member of a niwa.destroy/v1 document.
func destroyLosses(t *testing.T, doc map[string]json.RawMessage) []clidoc.Loss {
	t.Helper()
	var losses []clidoc.Loss
	if raw := doc["losses"]; raw != nil {
		if err := json.Unmarshal(raw, &losses); err != nil {
			t.Fatal(err)
		}
	}
	return losses
}

func TestCleanupRefusalNamesTheSessionAndItsJobDirectory(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	jobDir := filepath.Join(f.jobs, tgtAlpha.sessionID[:8])
	jobDirUnpushed(t, f.root, jobDir)

	out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
	wr, doc := assertCleanupRefused(t, out, err, tgtAlpha.sessionID, cleanupUnpushedWork)
	if !containsAll(wr.Detail, []string{"session " + tgtAlpha.sessionID[:8] + "'s job directory ", jobDir, "never-pushed", "push it, or copy it out", "--discard-unpushed"}) {
		t.Errorf("text doesn't say whose work it is and what to do:\n%s", wr.Detail)
	}
	if !hasHeldLoss(doc.Losses, "job:tmp/app", jobDir, "never-pushed") {
		t.Errorf("losses = %+v, want the job directory's branch", doc.Losses)
	}
}

// --discard-unpushed removes the session and names what went with it, on
// standard output, in the document and in the removal record.
func TestCleanupDiscardUnpushedListsTheJobDirectorysWork(t *testing.T) {
	for _, jsonOut := range []bool{false, true} {
		f := newCleanupFixture(t)
		f.seed(t, tgtAlpha)
		jobDir := filepath.Join(f.jobs, tgtAlpha.sessionID[:8])
		jobDirUnpushed(t, f.root, jobDir)
		deletingClaudeRm(t, f.jobs)

		args := []string{"--discard-unpushed", tgtAlpha.sessionID}
		if jsonOut {
			args = append([]string{"--json"}, args...)
		}
		out, _, err := f.run(t, args...)
		if err != nil {
			t.Fatalf("cleanup: %v", err)
		}
		if _, err := os.Stat(jobDir); !os.IsNotExist(err) {
			t.Errorf("the job directory is still there: %v", err)
		}
		if jsonOut {
			if doc := decodeCleanupDoc(t, out); !hasHeldLoss(doc.Losses, "job:tmp/app", jobDir, "never-pushed") {
				t.Errorf("losses = %+v", doc.Losses)
			}
		} else if !containsAll(out, []string{"discarded held work", jobDir, "never-pushed"}) {
			t.Errorf("output doesn't list the work:\n%s", out)
		}
		if items := waivedRecords(t, f.root); !hasWaived(items, "job:tmp/app", jobDir, "never-pushed") {
			t.Errorf("removal record = %+v", items)
		}
	}
}

// With its instance already gone, a session still has a job directory.
func TestCleanupJudgesTheJobDirectoryWhenTheInstanceIsGone(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	jobDir := filepath.Join(f.jobs, tgtAlpha.sessionID[:8])
	clone := jobDirUnpushed(t, f.root, jobDir)
	deletingClaudeRm(t, f.jobs)
	if err := os.RemoveAll(filepath.Join(f.root, tgtAlpha.instanceName)); err != nil {
		t.Fatal(err)
	}

	out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
	assertJobDirWorkKept(t, clone, err)
	assertCleanupRefused(t, out, err, tgtAlpha.sessionID, cleanupUnpushedWork)
	if len(f.rms) != 0 {
		t.Errorf("claude rm ran: %q", f.rms)
	}

	out, _, err = f.run(t, "--json", "--discard-unpushed", tgtAlpha.sessionID)
	if err != nil {
		t.Fatalf("cleanup --discard-unpushed: %v", err)
	}
	if doc := decodeCleanupDoc(t, out); !hasHeldLoss(doc.Losses, "job:tmp/app", "never-pushed") {
		t.Errorf("losses = %+v", doc.Losses)
	}
	if items := waivedRecords(t, f.root); !hasWaived(items, "job:tmp/app", "never-pushed") {
		t.Errorf("removal record = %+v", items)
	}
}

// Once claude rm has removed the job directory, a later failure neither takes
// the record back nor hides the work that went.
func TestCleanupKeepsTheRecordWhenTheInstanceRemovalFailsAfterClaudeRm(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	jobDirUnpushed(t, f.root, filepath.Join(f.jobs, tgtAlpha.sessionID[:8]))
	deletingClaudeRm(t, f.jobs)
	inst := filepath.Join(f.root, tgtAlpha.instanceName)
	f.rmHook = func() {
		if err := os.Chmod(inst, 0o500); err != nil {
			t.Error(err)
		}
	}
	t.Cleanup(func() { _ = os.Chmod(inst, 0o700) })

	out, _, err := f.run(t, "--json", "--discard-unpushed", tgtAlpha.sessionID)
	if err == nil {
		t.Skip("this user removes an unwritable directory")
	}
	if doc := decodeRefusal(t, []byte(out)); !hasHeldLoss(doc.Losses, "job:tmp/app", "never-pushed") {
		t.Errorf("losses = %+v", doc.Losses)
	}
	if items := waivedRecords(t, f.root); !hasWaived(items, "job:tmp/app", "never-pushed") {
		t.Errorf("removal record = %+v", items)
	}
}

// A finished worker whose job directory holds scratch alone, a pushed clone
// among it, goes by default, as reap lets it go.
func TestAScratchOnlyJobDirectoryIsStillRemoved(t *testing.T) {
	t.Run("cleanup", func(t *testing.T) {
		f := newCleanupFixture(t)
		f.seed(t, tgtAlpha)
		jobDir := filepath.Join(f.jobs, tgtAlpha.sessionID[:8])
		jobDirRepo(t, f.root, jobDir)
		writeTestFile(t, filepath.Join(jobDir, "tmp", "notes.txt"), "scratch\n")
		if _, _, err := f.run(t, tgtAlpha.sessionID); err != nil {
			t.Fatalf("cleanup: %v", err)
		}
		if len(f.rms) != 1 {
			t.Errorf("claude rm calls %q, want one", f.rms)
		}
	})
	t.Run("destroy", func(t *testing.T) {
		root, jobDir, fake := destroyVetSetup(t, false, false, "")
		second := secondJobSession(t, root, jobDir, fake)
		jobDirRepo(t, root, jobDir)
		writeTestFile(t, filepath.Join(second, "tmp", "notes.txt"), "scratch\n")
		if err := runDestroy(destroyCmd, []string{"alpha"}); err != nil {
			t.Fatalf("destroy: %v", err)
		}
		if len(fake.removed) != 2 {
			t.Errorf("claude rm calls %q, want both sessions", fake.removed)
		}
	})
}

func TestDestroyJudgesEverySessionsJobDirectory(t *testing.T) {
	root, jobDir, fake := destroyVetSetup(t, false, false, "")
	second := secondJobSession(t, root, jobDir, fake)
	clone := jobDirUnpushed(t, root, second)
	err := runDestroy(destroyCmd, []string{"alpha"})
	assertDestroyKept(t, root, fake, err, ownerSID, otherSID)
	assertJobDirWorkKept(t, clone, err)
	if !containsAll(err.Error(), []string{"session " + otherSID[:8] + "'s job directory ", second}) {
		t.Errorf("refusal doesn't name the second session's directory:\n%v", err)
	}
}

func TestDestroyWorkspaceJudgesJobDirectories(t *testing.T) {
	root, jobDir, fake := destroyVetSetup(t, false, true, "testws")
	second := secondJobSession(t, root, jobDir, fake)
	writeTestMapping(t, root, otherSID, filepath.Join(root, "beta"), "")
	clone := jobDirUnpushed(t, root, second)
	err := runDestroy(destroyCmd, nil)
	assertDestroyKept(t, root, fake, err, ownerSID, otherSID)
	assertInstancesExist(t, root, "beta")
	assertJobDirWorkKept(t, clone, err)
	if !containsAll(err.Error(), []string{second}) {
		t.Errorf("refusal doesn't name %s:\n%v", second, err)
	}
}

// The session records can stop reading while destroy judges one instance after
// another, and read again by its last check. No instance may go unjudged for
// that: the work in its session's job directory keeps the whole workspace.
func TestDestroyWorkspaceJudgesEveryInstanceWhenTheRecordsStopReading(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads a file whatever its mode")
	}
	root, jobDir, fake := destroyVetSetup(t, false, true, "testws")
	second := secondJobSession(t, root, jobDir, fake)
	writeTestMapping(t, root, otherSID, filepath.Join(root, "beta"), "")
	clone := jobDirUnpushed(t, root, second)
	deletingClaudeRm(t, filepath.Dir(jobDir))

	record := filepath.Join(workspace.SessionsDir(root), otherSID+".json")
	mode := func(m os.FileMode) {
		if err := os.Chmod(record, m); err != nil {
			t.Error(err)
		}
	}
	// alpha's directory is looked up first: beta's record stops reading then,
	// after the sessions to remove were chosen.
	lookups := 0
	prevList := removalpass.ListJobsRoot
	removalpass.ListJobsRoot = func(dir string) ([]os.DirEntry, error) {
		if lookups++; lookups == 1 {
			mode(0)
		}
		return prevList(dir)
	}
	t.Cleanup(func() { removalpass.ListJobsRoot = prevList })
	prevAfter := afterDestroyJudgment
	afterDestroyJudgment = func(string) { mode(0o600) }
	t.Cleanup(func() { afterDestroyJudgment = prevAfter })

	err := runDestroy(destroyCmd, nil)
	if lookups == 0 {
		t.Fatal("destroy never looked a job directory up")
	}
	assertJobDirWorkKept(t, clone, err)
	mode(0o600)
	assertDestroyKept(t, root, fake, err, ownerSID, otherSID)
	assertInstancesExist(t, root, "beta")
	if !containsAll(err.Error(), []string{"session " + otherSID[:8] + "'s job directory ", second}) {
		t.Errorf("refusal doesn't name beta's session and its directory:\n%v", err)
	}
}

func TestDestroyForceListsTheJobDirectorysWork(t *testing.T) {
	root, jobDir, fake := destroyVetSetup(t, true, false, "")
	second := secondJobSession(t, root, jobDir, fake)
	jobDirUnpushed(t, root, second)
	doc, err := runDestroyJSON(t)
	if err != nil {
		t.Fatalf("destroy --force: %v", err)
	}
	if len(fake.removed) != 2 {
		t.Errorf("claude rm calls %q, want both sessions", fake.removed)
	}
	if losses := destroyLosses(t, doc); !hasHeldLoss(losses, "job:tmp/app", second, "never-pushed") {
		t.Errorf("losses = %+v", losses)
	}
	if items := waivedRecords(t, root); !hasWaived(items, "job:tmp/app", second, "never-pushed") {
		t.Errorf("removal record = %+v", items)
	}
}

func TestDestroyForcePrintsTheJobDirectorysWork(t *testing.T) {
	root, jobDir, _ := destroyVetSetup(t, true, false, "")
	jobDirUnpushed(t, root, jobDir)
	stderr := quietDestroyCmd()
	if err := runDestroy(destroyCmd, []string{"alpha"}); err != nil {
		t.Fatalf("destroy --force: %v", err)
	}
	if !containsAll(stderr.String(), []string{"waived repository check: session " + ownerSID[:8] + "'s job directory ", jobDir, "never-pushed"}) {
		t.Errorf("stderr doesn't list the work:\n%s", stderr.String())
	}
}

// --keep-session passes no session to claude rm, so the job directory stays
// and what it holds keeps nothing.
func TestDestroyKeepSessionDoesNotJudgeTheJobDirectory(t *testing.T) {
	root, jobDir, fake := destroyVetSetup(t, false, false, "")
	clone := jobDirUnpushed(t, root, jobDir)
	setKeepSession(t, true)
	err := runDestroy(destroyCmd, []string{"alpha"})
	if err != nil {
		t.Fatalf("destroy --keep-session: %v", err)
	}
	assertJobDirWorkKept(t, clone, err)
	if _, err := os.Stat(filepath.Join(root, "alpha")); !os.IsNotExist(err) || len(fake.removed) != 0 {
		t.Errorf("instance: %v, claude rm calls %q; want the instance gone and no call", err, fake.removed)
	}
}

// A jobs root or a job directory that can't be read keeps everything.
func TestAnUnreadableJobDirectoryKeepsEverything(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads any directory")
	}
	for _, name := range []string{"the jobs root", "the job directory", "a directory in it"} {
		t.Run(name, func(t *testing.T) {
			root, jobDir, fake := destroyVetSetup(t, false, false, "")
			dir := map[string]string{
				"the jobs root":     filepath.Dir(jobDir),
				"the job directory": jobDir,
				"a directory in it": filepath.Join(jobDir, "scratch"),
			}[name]
			if err := os.Chmod(dir, 0); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
			assertDestroyKept(t, root, fake, runDestroy(destroyCmd, []string{"alpha"}), ownerSID)
		})
	}
	for _, name := range []string{"the jobs root", "a directory in the job directory"} {
		t.Run("cleanup, "+name, func(t *testing.T) {
			f := newCleanupFixture(t)
			cleanupVetFunc = removalpass.VetBeforeRemoval
			f.seed(t, tgtAlpha)
			scratch := filepath.Join(f.jobs, tgtAlpha.sessionID[:8], "tmp")
			if err := os.MkdirAll(scratch, 0o700); err != nil {
				t.Fatal(err)
			}
			dir := scratch
			if name == "the jobs root" {
				dir = f.jobs
			}
			if err := os.Chmod(dir, 0); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
			if _, _, err := f.run(t, tgtAlpha.sessionID); err == nil {
				t.Fatal("cleanup succeeded over a directory it can't read")
			}
			assertCleanupKeptAll(t, f, tgtAlpha)
		})
	}
}

// failJobsRootListing makes the listing vettedJobDirs takes fail, after the
// vet's own has passed, and returns how often it was asked.
func failJobsRootListing(t *testing.T) *int {
	t.Helper()
	calls := 0
	prev := removalpass.ListJobsRoot
	removalpass.ListJobsRoot = func(root string) ([]os.DirEntry, error) {
		calls++
		return nil, &os.PathError{Op: "open", Path: root, Err: os.ErrPermission}
	}
	t.Cleanup(func() { removalpass.ListJobsRoot = prev })
	return &calls
}

// The vet can pass and the listing after it fail. That leaves a job
// directory nobody judged, so it keeps everything, --force and
// --discard-unpushed included, as a check that couldn't run.
func TestAJobsRootUnlistedAfterTheVetKeepsEverything(t *testing.T) {
	const want = "the jobs root can't be listed at "
	check := func(t *testing.T, calls *int, err error) {
		t.Helper()
		if *calls == 0 {
			t.Fatal("the listing after the vet never ran")
		}
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("err = %v; want it to say %q", err, want)
		}
	}
	for _, force := range []bool{false, true} {
		t.Run(fmt.Sprintf("destroy, force %v", force), func(t *testing.T) {
			root, jobDir, fake := destroyVetSetup(t, force, false, "")
			clone := jobDirUnpushed(t, root, jobDir)
			calls := failJobsRootListing(t)
			err := runDestroy(destroyCmd, []string{"alpha"})
			assertDestroyKept(t, root, fake, err, ownerSID)
			assertJobDirWorkKept(t, clone, nil)
			check(t, calls, err)
		})
	}
	t.Run("destroy, the whole workspace", func(t *testing.T) {
		root, jobDir, fake := destroyVetSetup(t, false, true, "testws")
		clone := jobDirUnpushed(t, root, jobDir)
		calls := failJobsRootListing(t)
		err := runDestroy(destroyCmd, nil)
		assertDestroyKept(t, root, fake, err, ownerSID)
		assertInstancesExist(t, root, "beta")
		assertJobDirWorkKept(t, clone, nil)
		check(t, calls, err)
	})
	for _, flags := range [][]string{nil, {"--" + cleanupDiscardUnpushedFlag}} {
		t.Run(fmt.Sprintf("cleanup %v", flags), func(t *testing.T) {
			f := newCleanupFixture(t)
			f.seed(t, tgtAlpha)
			calls := failJobsRootListing(t)
			_, _, err := f.run(t, append([]string{tgtAlpha.sessionID}, flags...)...)
			check(t, calls, err)
			assertCleanupKeptAll(t, f, tgtAlpha)
		})
	}
	if got := removalpass.VetAnswer(&removalpass.JobsRootUnlistedError{Err: os.ErrPermission}); got != clidoc.AnswerCouldNotCheck {
		t.Errorf("answer = %q, want %q", got, clidoc.AnswerCouldNotCheck)
	}
}

// linkedPair is a clone at clone, pushed, with a linked worktree at worktree
// on a branch of its own. work says what only the worktree holds: a commit,
// a changed file, or nothing.
func linkedPair(t *testing.T, root, clone, worktree, work string) {
	t.Helper()
	scratch := canonicalTempDir(t)
	src := jobDirRepo(t, root, scratch)
	if err := os.MkdirAll(filepath.Dir(clone), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(src, clone); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(worktree), 0o700); err != nil {
		t.Fatal(err)
	}
	passGit(t, clone, "worktree", "add", "-q", "-b", "side", worktree)
	switch work {
	case "commit":
		writeTestFile(t, filepath.Join(worktree, "work.txt"), "work\n")
		passGit(t, worktree, "add", "work.txt")
		passGit(t, worktree, "commit", "-q", "-m", "work")
	case "change":
		writeTestFile(t, filepath.Join(worktree, "README"), "changed\n")
	}
}

// A worktree and its clone on either side of the instance and the second
// session's job directory, which is judged alone: work in the worktree keeps
// everything, and so does a clean pair, since neither side can be read
// without the other. The refusal names the link.
func TestDestroyKeepsLinksBetweenTheInstanceAndASecondJobDirectory(t *testing.T) {
	for _, dir := range []string{"worktree in the job directory", "clone in the job directory"} {
		for _, work := range []string{"commit", "change", "nothing"} {
			t.Run(dir+" with "+work, func(t *testing.T) {
				root, jobDir, fake := destroyVetSetup(t, false, false, "")
				second := secondJobSession(t, root, jobDir, fake)
				inInstance, inJob := filepath.Join(root, "alpha", "app"), filepath.Join(second, "tmp", "app")
				clone, worktree := inInstance, inJob
				if dir == "clone in the job directory" {
					clone, worktree = inJob, inInstance
				}
				linkedPair(t, root, clone, worktree, work)
				err := runDestroy(destroyCmd, []string{"alpha"})
				assertDestroyKept(t, root, fake, err, ownerSID, otherSID)
				for _, p := range []string{clone, worktree} {
					if _, serr := os.Stat(filepath.Join(p, ".git")); serr != nil {
						t.Errorf("%s is gone: %v", p, serr)
					}
				}
				t.Logf("refusal:\n%v", err)
				if !strings.Contains(err.Error(), "worktree") {
					t.Errorf("refusal doesn't say a linked worktree is why:\n%v", err)
				}
			})
		}
	}
}

// A keep record's job: files are looked for in every session's directory. A
// hand removal saves none of them, so each keeps everything, under the
// session it belongs to or as one niwa can't place.
func TestAKeepRecordsJobFilesKeepEverything(t *testing.T) {
	root, jobDir, fake := destroyVetSetup(t, false, false, "")
	second := secondJobSession(t, root, jobDir, fake)
	writeTestFile(t, filepath.Join(second, "tmp", "only-second"), "data\n")
	writeTestFile(t, filepath.Join(jobDir, "both"), "data\n")
	writeTestFile(t, filepath.Join(second, "both"), "data\n")
	writeJobKeep(t, filepath.Join(root, "alpha"), "job:tmp/only-second", "job:both", "job:nowhere")

	err := runDestroy(destroyCmd, []string{"alpha"})
	assertDestroyKept(t, root, fake, err, ownerSID, otherSID)
	for _, want := range []string{
		"/.claude/jobs/" + otherSID[:8] + ": it holds files the keep record names: job:tmp/only-second",
		"niwa can't tell which session's it means: job:both, job:nowhere",
		"copy them somewhere else first",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("refusal doesn't say %q:\n%v", want, err)
		}
	}
	if strings.Contains(err.Error(), "can't be resolved") || strings.Contains(err.Error(), "no such file") {
		t.Errorf("refusal reports a file of one session as missing from another:\n%v", err)
	}

	setDestroyFlags(t, true, false, "")
	doc, err := runDestroyJSON(t)
	if err != nil {
		t.Fatalf("destroy --force: %v", err)
	}
	losses, items := destroyLosses(t, doc), waivedRecords(t, root)
	for _, p := range []string{"job:tmp/only-second", "job:both", "job:nowhere"} {
		if !hasHeldLoss(losses, p) || !hasWaived(items, p) {
			t.Errorf("%s isn't listed as let go: losses %+v, record %+v", p, losses, items)
		}
	}
}

func TestCleanupListsAKeepRecordsJobFiles(t *testing.T) {
	f := newCleanupFixture(t)
	f.seed(t, tgtAlpha)
	writeTestFile(t, filepath.Join(f.jobs, tgtAlpha.sessionID[:8], "result"), "data\n")
	writeJobKeep(t, filepath.Join(f.root, tgtAlpha.instanceName), "job:result")

	out, _, err := f.run(t, "--json", tgtAlpha.sessionID)
	wr, _ := assertCleanupRefused(t, out, err, tgtAlpha.sessionID, cleanupUnpushedWork)
	assertCleanupKeptAll(t, f, tgtAlpha)
	if !containsAll(wr.Detail, []string{"job:result", "copy them somewhere else first", "--discard-unpushed"}) {
		t.Errorf("refusal doesn't say how to get past it:\n%s", wr.Detail)
	}

	out, stderr, err := f.run(t, "--json", "--discard-unpushed", tgtAlpha.sessionID)
	if err != nil {
		t.Fatalf("cleanup --discard-unpushed: %v", err)
	}
	if doc := decodeCleanupDoc(t, out); !hasHeldLoss(doc.Losses, "job:result") {
		t.Errorf("losses = %+v", doc.Losses)
	}
	if !strings.Contains(stderr, "waived named files check") || !strings.Contains(stderr, "job:result") {
		t.Errorf("stderr doesn't list the file:\n%s", stderr)
	}
	if items := waivedRecords(t, f.root); !hasWaived(items, "job:result") {
		t.Errorf("removal record = %+v", items)
	}
}

// The sessions judged are the ones removed: a mapping or a listing that
// changes between the two keeps everything, --force included.
func TestDestroyKeepsEverythingWhenTheSessionsChange(t *testing.T) {
	changes := map[string]func(t *testing.T, root string, fake *fakeClaudeSessions){
		"a session mapped since": func(t *testing.T, root string, fake *fakeClaudeSessions) {
			writeTestMapping(t, root, otherSID, filepath.Join(root, "alpha"), "")
		},
		"a session listed since": func(t *testing.T, root string, fake *fakeClaudeSessions) {
			fake.rows = append([]removalpass.ClaudeSessionRow(nil), fake.rows...)
			fake.rows = append(fake.rows, removalpass.ClaudeSessionRow{ID: "33333333", SessionID: "33333333-3333-4333-8333-333333333333"})
			writeTestMapping(t, root, "33333333-3333-4333-8333-333333333333", filepath.Join(root, "alpha"), "")
		},
		"a session running again": func(t *testing.T, root string, fake *fakeClaudeSessions) {
			fake.rows = []removalpass.ClaudeSessionRow{{ID: ownerSID[:8], SessionID: ownerSID, PID: 7}, {ID: otherSID[:8], SessionID: otherSID}}
		},
		"a listing that fails": func(t *testing.T, root string, fake *fakeClaudeSessions) {
			fake.listErr = context.DeadlineExceeded
		},
	}
	for name, change := range changes {
		for _, whole := range []bool{false, true} {
			t.Run(name+map[bool]string{false: " one instance", true: " workspace"}[whole], func(t *testing.T) {
				confirm, args := "", []string{"alpha"}
				if whole {
					confirm, args = "testws", nil
				}
				root, _, fake := destroyVetSetup(t, !whole, whole, confirm)
				fake.rows = append(fake.rows, removalpass.ClaudeSessionRow{ID: otherSID[:8], SessionID: otherSID})
				if whole {
					prev := afterDestroyJudgment
					afterDestroyJudgment = func(string) { change(t, root, fake) }
					t.Cleanup(func() { afterDestroyJudgment = prev })
				} else {
					prev := removalpass.AtFlipFunc
					removalpass.AtFlipFunc = func(string) { change(t, root, fake) }
					t.Cleanup(func() { removalpass.AtFlipFunc = prev })
				}
				err := runDestroy(destroyCmd, args)
				assertDestroyKept(t, root, fake, err, ownerSID)
				if !strings.Contains(err.Error(), "run niwa destroy again") {
					t.Errorf("refusal doesn't say to run it again: %v", err)
				}
			})
		}
	}
}

// Cleanup removes one session, the one it judged, and claude rm is its first
// removal: the guarded call lists again and refuses a row that changed, so a
// session that came back since keeps everything.
func TestCleanupsClaudeRmRefusesASessionThatChanged(t *testing.T) {
	for name, row := range map[string]removalpass.ClaudeSessionRow{
		"running again":    {ID: ownerSID[:8], SessionID: ownerSID, PID: 7},
		"another short id": {ID: "33333333", SessionID: ownerSID},
		"another session":  {ID: ownerSID[:8], SessionID: otherSID},
	} {
		installFakeClaudeSessions(t, &fakeClaudeSessions{rows: []removalpass.ClaudeSessionRow{row}})
		if _, err := removalpass.StoppedSessionRow(removalpass.WithRemovalSession(context.Background(), ownerSID), ownerSID[:8]); err == nil {
			t.Errorf("%s: the guarded claude rm would go ahead", name)
		}
	}
}
