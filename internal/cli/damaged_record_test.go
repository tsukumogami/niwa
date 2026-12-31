package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// A session record niwa can't read or parse may name an instance somebody
// removes, so every command that removes an instance keeps the damaged record's,
// names the file and says what to do about it, while it judges the others as it
// always did. Each test below holds one of each: the instance of the damaged
// record, which its session's launch record gives, and one of a readable record
// that nothing keeps, which the same command lets go beside the damage.

// damagedStep is the part of every reason that says what a person does next.
const damagedStep = "repair it in .niwa/sessions as niwa's guide ephemeral-session-instances.md says"

// recordDamage is the two ways a session record is damaged.
var recordDamage = []struct {
	name string
	do   func(t *testing.T, path string)
}{
	{"unreadable", func(t *testing.T, path string) {
		if err := os.Chmod(path, 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(path, 0o600) })
		if _, err := os.ReadFile(path); err == nil {
			t.Skip("NOT RUN: this user reads a file of mode 000 (root does), so no record is unreadable here")
		}
	}},
	{"unparseable", func(t *testing.T, path string) {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data[:len(data)/2], 0o600); err != nil {
			t.Fatal(err)
		}
	}},
}

// unopenableRecord puts a record at path that fails to read for every user,
// root included: a link to a folder. The link stays inside .niwa, so niwa
// follows it and the record counts as a damaged one.
func unopenableRecord(t *testing.T, path string) {
	t.Helper()
	folder := filepath.Join(filepath.Dir(filepath.Dir(path)), "a-folder")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	linkAt(t, filepath.Join("..", "a-folder"), path)
}

// launchedFor writes the launch record of the session whose readable session
// record is in the workspace at root, as its dispatch did, unless it has one. It
// says which instance the session record is of once that one is damaged.
func launchedFor(t *testing.T, root, sessionID string) {
	t.Helper()
	m, err := workspace.ReadSessionMapping(root, sessionID)
	if err != nil {
		t.Fatal(err)
	}
	entries, err := workspace.ListLaunchRecords(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Record.SessionID == sessionID {
			return
		}
	}
	dispatch := sessionID[:14] + "4" + sessionID[15:19] + "8" + sessionID[20:] // a dispatch id is a version 4 UUID
	rec := workspace.LaunchRecord{DispatchID: dispatch, SessionID: sessionID, Agent: "claude", InstanceName: filepath.Base(m.InstancePath)}
	if err := workspace.WriteLaunchRecord(root, rec); err != nil {
		t.Fatal(err)
	}
}

// forEachDamage runs test once per kind of damage, with a function that
// damages the record of a dispatched session in the workspace at root.
func forEachDamage(t *testing.T, test func(t *testing.T, damage func(root, sessionID string))) {
	t.Helper()
	forEachDamageAlone(t, func(t *testing.T, damage func(root, sessionID string)) {
		test(t, func(root, sessionID string) {
			t.Helper()
			launchedFor(t, root, sessionID)
			damage(root, sessionID)
		})
	})
}

// forEachDamageAlone is forEachDamage for a session with no launch record:
// nothing says which instance the damaged record is of.
func forEachDamageAlone(t *testing.T, test func(t *testing.T, damage func(root, sessionID string))) {
	t.Helper()
	for _, d := range recordDamage {
		t.Run(d.name, func(t *testing.T) {
			test(t, func(root, sessionID string) {
				t.Helper()
				d.do(t, filepath.Join(workspace.SessionsDir(root), sessionID+".json"))
			})
		})
	}
}

// assertNamesDamage checks that text names the damaged record of sessionID and
// the next step.
func assertNamesDamage(t *testing.T, what, text, sessionID string) {
	t.Helper()
	for _, want := range []string{sessionID + ".json", damagedStep} {
		if !strings.Contains(text, want) {
			t.Errorf("%s doesn't say %q:\n%s", what, want, text)
		}
	}
}

// assertLetGo checks that the instance directory dir was removed.
func assertLetGo(t *testing.T, what, dir string) {
	t.Helper()
	if _, err := os.Lstat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("%s is still there, though a readable record names it and nothing keeps it: %v", what, err)
	}
}

// addFreeInstance makes an instance called name whose session, otherMappedID,
// has a readable record and is gone.
func addFreeInstance(t *testing.T, root, name string) string {
	t.Helper()
	dir := makeReapInstance(t, root, name)
	mapEphemeral(t, root, otherMappedID, dir, true)
	return dir
}

// The reproduction of the report: the instance's session runs somewhere else,
// so only its record ties it to the instance. The answer is held while the
// record is intact and could-not-check once it is damaged.
func TestDamagedRecord_TheQuestionCouldNotCheck(t *testing.T) {
	forEachDamage(t, func(t *testing.T, damage func(root, sessionID string)) {
		f := newMarkedPass(t, 0, true)
		addFreeInstance(t, f.root, "test-ws-free")
		f.fake.rows = []removalpass.ClaudeSessionRow{{ID: passSessionID[:8], SessionID: passSessionID, Cwd: "/", PID: 4242, Status: "busy"}}
		ask := func() (answers, checks map[string]string) {
			t.Helper()
			out, errOut, err := runReapCommand(t, f.root, "--verdict-only", "--json")
			if err != nil {
				t.Fatalf("the question failed: %v\n%s", err, errOut)
			}
			answers, checks = map[string]string{}, map[string]string{}
			for _, u := range decodeVerdictsStrictly(t, strings.NewReader(out)).Units {
				answers[u.Instance] = u.Answer
				for _, c := range u.Checks {
					checks[u.Instance] += c.Check + ": " + c.Evidence + "\n"
				}
			}
			return answers, checks
		}

		if answers, checks := ask(); answers["test-ws-pass"] != clidoc.AnswerHeld || answers["test-ws-free"] != clidoc.AnswerRemoved {
			t.Fatalf("with the record intact the answers are %v, want held and removed\n%v", answers, checks)
		}
		damage(f.root, passSessionID)
		answers, checks := ask()
		if answers["test-ws-pass"] != clidoc.AnswerCouldNotCheck {
			t.Errorf("with the record damaged the answer is %s, want could-not-check", answers["test-ws-pass"])
		}
		assertNamesDamage(t, "the answer", checks["test-ws-pass"], passSessionID)
		if answers["test-ws-free"] != clidoc.AnswerRemoved {
			t.Errorf("the instance a readable record names answers %s, want removed\n%s", answers["test-ws-free"], checks["test-ws-free"])
		}
	})
}

// A reap's sweep of old dispatch instances no record names spares one a
// damaged record may name, and the same reap removes the instance of a
// readable record.
func TestDamagedRecord_ReapKeeps(t *testing.T) {
	forEachDamage(t, func(t *testing.T, damage func(root, sessionID string)) {
		f := newMarkedPass(t, 0, true)
		inst := addFreeInstance(t, f.root, dispInstOld)
		writeDispatchMarkerAt(t, inst, time.Now().Add(-2*removalpass.DispatchBackstopTTL))
		damage(f.root, otherMappedID)

		targets, spared, err := removalpass.SelectBackstopTargets(f.root, f.jobsDir, time.Now(), idleGraceWarning)
		if err != nil || len(targets) != 0 {
			t.Errorf("the sweep would remove %v (%v), want could-not-check", targets, err)
		}
		if len(spared) != 1 || spared[0].Answer != clidoc.AnswerCouldNotCheck {
			t.Errorf("spared = %+v, want the instance as could-not-check", spared)
		} else {
			assertNamesDamage(t, "the spared instance's reason", spared[0].Reason, otherMappedID)
		}

		f.run(t)
		assertInstancesExist(t, f.root, dispInstOld)
		assertLetGo(t, "the marked instance", f.inst)
	})
}

// A record damaged after a pass chose the instance stops the reads made under
// the instance's lock.
func TestDamagedRecord_StopsTheLastReads(t *testing.T) {
	forEachDamage(t, func(t *testing.T, damage func(root, sessionID string)) {
		f := newMarkedPass(t, 0, true)
		free := addFreeInstance(t, f.root, "test-ws-free")
		damage(f.root, passSessionID)
		// The session's own record would keep the instance before its mappings
		// are read.
		if err := os.RemoveAll(filepath.Join(f.home, ".claude", "jobs")); err != nil {
			t.Fatal(err)
		}

		read := func(sessionID, inst string) (removal.Liveness, string) {
			return removalpass.RereadLiveness(f.root, removalpass.ReapTarget{SessionID: sessionID, InstancePath: inst, Agent: "claude"}, t.TempDir(), time.Now(), idleGraceWarning)
		}
		l, why := read(passSessionID, f.inst)
		if l != removal.LivenessUnreadable {
			t.Errorf("rereadLiveness = %v (%s), want unreadable (could-not-check)", l, why)
		}
		assertNamesDamage(t, "the re-read", why, passSessionID)
		if !removalpass.BackstopMapped(f.root, f.inst) {
			t.Error("an instance a damaged record may name reads as unmapped")
		}
		if l, why := read(otherMappedID, free); l != removal.LivenessGone {
			t.Errorf("the instance a readable record names: %v (%s), want gone", l, why)
		}
	})
}

func TestDamagedRecord_DestroyRefuses(t *testing.T) {
	forEachDamage(t, func(t *testing.T, damage func(root, sessionID string)) {
		f := newMarkedPass(t, 0, true)
		free := addFreeInstance(t, f.root, "test-ws-free")
		damage(f.root, passSessionID)

		stderr, err := destroyFrom(t, f.root)
		if _, serr := os.Stat(f.inst); serr != nil {
			t.Fatalf("an unforced destroy removed an instance a damaged record may name: %v\n%s", serr, stderr)
		}
		if err == nil || removalpass.RefusalAnswerOf(err) != clidoc.AnswerCouldNotCheck {
			t.Errorf("destroy: %v (answer %q), want could-not-check", err, removalpass.RefusalAnswerOf(err))
		}
		assertNamesDamage(t, "destroy's refusal", stderr, passSessionID)

		stderrBuf := quietDestroyCmd()
		if err := runDestroy(destroyCmd, []string{"test-ws-free"}); err != nil {
			t.Fatalf("destroy of the instance a readable record names: %v\n%s", err, stderrBuf)
		}
		assertLetGo(t, "test-ws-free", free)
	})
}

// A forced destroy still removes the instance, and says which file it
// couldn't check.
func TestDamagedRecord_ForcedDestroyWarns(t *testing.T) {
	forEachDamage(t, func(t *testing.T, damage func(root, sessionID string)) {
		f := newMarkedPass(t, 0, true)
		free := addFreeInstance(t, f.root, "test-ws-free")
		damage(f.root, passSessionID)
		chdirTo(t, f.root)
		t.Setenv("PWD", f.root)
		setDestroyFlags(t, true, false, "")

		stderr := quietDestroyCmd()
		if err := runDestroy(destroyCmd, []string{"test-ws-free"}); err != nil {
			t.Fatalf("destroy --force of the instance a readable record names: %v\n%s", err, stderr)
		}
		assertLetGo(t, "test-ws-free", free)
		if strings.Contains(stderr.String(), damagedStep) {
			t.Errorf("destroy --force warns about a record that can't be this instance's:\n%s", stderr)
		}

		// Last: with its instance gone, nothing places the damaged record any more,
		// and it would be warned about for every other instance.
		stderr = quietDestroyCmd()
		if err := runDestroy(destroyCmd, []string{"test-ws-pass"}); err != nil {
			t.Fatalf("destroy --force: %v\n%s", err, stderr)
		}
		assertLetGo(t, "test-ws-pass", f.inst)
		assertNamesDamage(t, "destroy --force", stderr.String(), passSessionID)
	})
}

// A workspace destroy removes every instance or none, so one instance a
// damaged record may name keeps them all, and the refusal names that one
// alone, with a readable record of the same instance beside it too.
func TestDamagedRecord_WorkspaceDestroyRefuses(t *testing.T) {
	for _, tc := range []struct {
		name string
		// remapped gives the damaged record's instance a readable record too.
		remapped bool
	}{{"an instance only the damaged record names", false}, {"every instance named by a readable record", true}} {
		t.Run(tc.name, func(t *testing.T) {
			forEachDamage(t, func(t *testing.T, damage func(root, sessionID string)) {
				vetHome(t, ownerSID[:8])
				root := destroyTestSetup(t, []string{"alpha", "beta"})
				mapNamedSession(t, root, ownerSID, filepath.Join(root, "alpha"), "one")
				mapNamedSession(t, root, otherMappedID, filepath.Join(root, "beta"), "two")
				installListingFake(t, &listingFake{})
				damage(root, ownerSID)
				if tc.remapped {
					mapNamedSession(t, root, resumedRunID, filepath.Join(root, "alpha"), "three")
				}
				chdirTo(t, root)
				stderr := quietDestroyCmd()
				setDestroyFlags(t, false, true, "testws")

				err := runDestroy(destroyCmd, nil)
				if err == nil || removalpass.RefusalAnswerOf(err) != clidoc.AnswerCouldNotCheck {
					t.Errorf("destroy --workspace: %v (answer %q), want could-not-check", err, removalpass.RefusalAnswerOf(err))
				}
				assertInstancesExist(t, root, "alpha", "beta")
				said := stderr.String()
				if err != nil {
					said += err.Error()
				}
				assertNamesDamage(t, "the refusal", said, ownerSID)
				if !strings.Contains(said, "alpha") || strings.Contains(said, "beta") {
					t.Errorf("the refusal should name alpha alone:\n%s", said)
				}
			})
		})
	}
}

// cleanup finds the session by its launch record when its session record is
// damaged, and refuses for want of a readable one.
func TestDamagedRecord_CleanupRefuses(t *testing.T) {
	forEachDamage(t, func(t *testing.T, damage func(root, sessionID string)) {
		f := newCleanupFixture(t)
		f.seed(t, tgtAlpha)
		f.seed(t, tgtBeta)
		damage(f.root, tgtAlpha.sessionID)

		_, errOut, err := f.run(t, tgtAlpha.sessionID)
		if _, serr := os.Stat(f.inst); serr != nil {
			t.Fatalf("cleanup removed an instance a damaged record may name: %v\n%s", serr, errOut)
		}
		if err == nil || removalpass.RefusalAnswerOf(err) != clidoc.AnswerCouldNotCheck {
			t.Fatalf("cleanup: %v (answer %q), want could-not-check", err, removalpass.RefusalAnswerOf(err))
		}
		assertNamesDamage(t, "cleanup's refusal", err.Error(), tgtAlpha.sessionID)
		assertStateUnknown(t, "cleanup", err)

		if _, errOut, err := f.run(t, tgtBeta.sessionID); err != nil {
			t.Fatalf("cleanup of the session with a readable record: %v\n%s", err, errOut)
		}
		assertLetGo(t, tgtBeta.instanceName, filepath.Join(f.root, tgtBeta.instanceName))
	})
}

// assertStateUnknown checks the reason word err carries, which --json prints.
func assertStateUnknown(t *testing.T, what string, err error) {
	t.Helper()
	var refusal *workerRefusal
	if !errors.As(err, &refusal) || refusal.State != retaskStateUnknown {
		t.Errorf("%s: %v, want the reason %s", what, err, retaskStateUnknown)
	}
}

// With no launch record either, nothing names the session: cleanup and retire
// say that a damaged record might, rather than that the target is unknown. A
// command that removes nothing still says unknown.
func TestDamagedRecord_AnUnknownTargetNamesTheFile(t *testing.T) {
	forEachDamageAlone(t, func(t *testing.T, damage func(root, sessionID string)) {
		root := probeWorkspace(t)
		tgtSeed(t, root, tgtDelta)
		const typo = "no-such-session"
		for _, verb := range []string{verbCleanup, verbRetire} {
			_, err := resolveSessionTarget(root, verb, typo)
			var refusal *workerRefusal
			if !errors.As(err, &refusal) || refusal.State != retaskUnknownTarget {
				t.Errorf("%s with every record readable: %v, want %s", verb, err, retaskUnknownTarget)
			}
		}
		damage(root, tgtDelta.sessionID)
		var refusal *workerRefusal
		if _, err := resolveSessionTarget(root, verbStop, typo); !errors.As(err, &refusal) || refusal.State != retaskUnknownTarget {
			t.Errorf("stop with a damaged record: %v, want %s", err, retaskUnknownTarget)
		}
		for _, verb := range []string{verbCleanup, verbRetire} {
			_, err := resolveSessionTarget(root, verb, tgtDelta.sessionID)
			if err == nil {
				t.Fatalf("%s resolved a session whose only record is damaged", verb)
			}
			assertNamesDamage(t, verb+"'s refusal", err.Error(), tgtDelta.sessionID)
			assertStateUnknown(t, verb, err)
		}
	})
}

func TestDamagedRecord_RetireRefuses(t *testing.T) {
	forEachDamage(t, func(t *testing.T, damage func(root, sessionID string)) {
		f := newRetireFixture(t, true)
		makeReapInstance(t, f.root, tgtBeta.instanceName)
		tgtSeed(t, f.root, tgtBeta)
		damage(f.root, tgtBeta.sessionID)

		_, _, err := f.run(t, tgtBeta.sessionID)
		assertInstancesExist(t, f.root, tgtBeta.instanceName)
		if err == nil {
			t.Fatal("retire took an instance only a damaged record names")
		}
		assertNamesDamage(t, "retire's refusal", err.Error(), tgtBeta.sessionID)
		assertStateUnknown(t, "retire", err)

		if _, errOut, err := f.run(t, passSessionID); err != nil {
			t.Fatalf("retire of the instance a readable record names: %v\n%s", err, errOut)
		}
		assertLetGo(t, "test-ws-pass", f.inst)
	})
}

func TestDamagedRecord_ResetRefuses(t *testing.T) {
	forEachDamage(t, func(t *testing.T, damage func(root, sessionID string)) {
		root := resetPair(t)
		mapNamedSession(t, root, ownerSID, filepath.Join(root, "held"), "one")
		mapNamedSession(t, root, otherMappedID, filepath.Join(root, "free"), "two")
		installListingFake(t, &listingFake{})
		damage(root, ownerSID)

		err, stderr := runResetCheckNamed(t, "held")
		if err == nil || errors.Is(err, errResetSeam) {
			t.Fatalf("reset deleted an instance a damaged record may name (%v), want could-not-check\n%s", err, stderr)
		}
		assertInstancesExist(t, root, "held")
		assertNamesDamage(t, "reset's refusal", err.Error()+stderr, ownerSID)
		assertResetDeletes(t, root, "free")
	})
}

// A forced reset ends the sessions it knows of before it deletes. The session
// of a damaged record is one it doesn't, and its process is running here, so
// the reset stops nothing and deletes nothing.
func TestDamagedRecord_ForcedResetDeletesNothing(t *testing.T) {
	forEachDamage(t, func(t *testing.T, damage func(root, sessionID string)) {
		f := newResetStop(t)
		mapNamedSession(t, f.root, otherMappedID, filepath.Join(f.root, "free"), "two")
		damage(f.root, ownerSID)
		// The session works outside the instance, so its record is all that
		// ties it there.
		list := removalpass.ListClaudeSessionsFunc
		removalpass.ListClaudeSessionsFunc = func(ctx context.Context) ([]removalpass.ClaudeSessionRow, error) {
			rows, err := list(ctx)
			for i := range rows {
				rows[i].Cwd = "/"
			}
			return rows, err
		}
		f.assertForcedKeeps(t, ownerSID+".json", damagedStep)
		for _, l := range f.log {
			if strings.HasPrefix(l, "stop ") {
				t.Errorf("the refused reset ran %q", l)
			}
		}
	})
}

// The config refresh a reset makes carries over only the regular files of the
// session store, so a damaged record that is a link is gone after it. A forced
// reset asks before the refresh, or it would find nothing damaged and delete.
func TestDamagedRecord_ForcedResetAsksBeforeTheRefresh(t *testing.T) {
	f := newResetStop(t)
	mapNamedSession(t, f.root, otherMappedID, filepath.Join(f.root, "free"), "two")
	launchedFor(t, f.root, ownerSID)
	record := filepath.Join(workspace.SessionsDir(f.root), ownerSID+".json")
	if err := os.Remove(record); err != nil {
		t.Fatal(err)
	}
	unopenableRecord(t, record)
	refresh := reconcileConfigFunc
	t.Cleanup(func() { reconcileConfigFunc = refresh })
	refreshes := 0
	reconcileConfigFunc = func(_ context.Context, _ string, _ workspace.FetchClient, _ *workspace.Reporter, current *config.ParseResult) (*config.ParseResult, error) {
		refreshes++
		return current, os.RemoveAll(record)
	}

	f.assertForcedKeeps(t, ownerSID+".json", damagedStep)
	// The reset of free refreshed, which shows the refresh was in reach.
	if refreshes != 1 {
		t.Errorf("the config was refreshed %d times, want once, by the reset of free alone", refreshes)
	}
}

// A session record that is a link out of .niwa stops a forced reset of every
// instance, also of one the record has nothing to do with, and the refusal
// says what to do.
func TestLinkedRecord_ForcedResetRefusesForEveryInstance(t *testing.T) {
	f := newResetStop(t)
	mapNamedSession(t, f.root, otherMappedID, filepath.Join(f.root, "free"), "two")
	linkedRecord(t, f.root, ownerSID)
	refresh := reconcileConfigFunc
	t.Cleanup(func() { reconcileConfigFunc = refresh })
	refreshes := 0
	reconcileConfigFunc = func(_ context.Context, _ string, _ workspace.FetchClient, _ *workspace.Reporter, current *config.ParseResult) (*config.ParseResult, error) {
		refreshes++
		return current, nil
	}
	for _, name := range []string{"held", "free"} {
		err, stderr := runResetCheckNamed(t, name)
		if err == nil || errors.Is(err, errResetSeam) {
			t.Fatalf("a forced reset of %s went ahead (%v)\nstderr:\n%s", name, err, stderr)
		}
		for _, want := range []string{"nothing was reset", ownerSID + ".json", "replace the link with a copy of what it points to, then run the command again"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("the refusal for %s doesn't say %q: %v", name, want, err)
			}
		}
	}
	assertInstancesExist(t, f.root, "held", "free")
	if refreshes != 0 {
		t.Errorf("the config was refreshed %d times, want the refusal before any refresh", refreshes)
	}
	if len(f.log) != 0 {
		t.Errorf("the refused resets ran %q", f.log)
	}
}

// What each kind of store says about an instance: removalpass.UnreadMayName and the
// reason's shape, beside the commands above that read it.
func TestDamagedRecord_UnreadMayName(t *testing.T) {
	root := setupHookWorkspace(t, true)
	inst := makeReapInstance(t, root, "inst")
	other := makeReapInstance(t, root, "other")
	named := workspace.SessionMapping{SessionID: "a", InstancePath: inst + "/"}
	elsewhere := workspace.SessionMapping{SessionID: "b", InstancePath: other}
	one := []error{&workspace.UnreadRecordError{File: "x.json", Err: errors.New("cut short")}}
	two := append(slices.Clone(one), &workspace.UnreadRecordError{File: "y.json", Err: errors.New("denied")})
	itsOwn := []error{&workspace.UnreadRecordError{File: "x.json", InstancePath: inst, Err: errors.New("wrong type")}}
	// of is a damaged record of the instance at path, written at created.
	of := func(path string, created time.Time) []error {
		return []error{&workspace.UnreadRecordError{File: passSessionID + ".json", InstancePath: path, Created: created, Err: errors.New("wrong type")}}
	}
	undated := makeReapInstance(t, root, "undated")
	writeTestFile(t, filepath.Join(undated, ".niwa", "instance.json"), fmt.Sprintf(`{"schema_version":%d,"instance_name":"undated","root":%q}`, workspace.SchemaVersion, undated))
	now := time.Now()
	for _, tc := range []struct {
		name     string
		mappings []workspace.SessionMapping
		unread   []error
		want     []string // nil when nothing may name the instance
	}{
		{"every record read", []workspace.SessionMapping{elsewhere}, nil, nil},
		{"a readable record names it too", []workspace.SessionMapping{elsewhere, named}, one, []string{"x.json", "may name any instance", damagedStep}},
		{"none names it", []workspace.SessionMapping{elsewhere}, one, []string{"x.json", "may name any instance", damagedStep}},
		{"the damaged one still names it", []workspace.SessionMapping{named}, itsOwn, []string{"x.json", "may name this instance", damagedStep}},
		{"the damaged one names another", []workspace.SessionMapping{named}, of(other, now), nil},
		{"it names another and none names this one", []workspace.SessionMapping{elsewhere}, of(other, now), []string{"may name this instance", damagedStep}},
		{"it names another and gives no date", []workspace.SessionMapping{named}, of(other, time.Time{}), []string{"is damaged (its age can't be told) and may name any instance;", damagedStep}},
		{"it names another that is younger", []workspace.SessionMapping{named}, of(other, now.Add(-time.Hour)), []string{"is damaged (older than its instance) and may name any instance;", damagedStep}},
		{"it names another that gives no date", []workspace.SessionMapping{named}, of(undated, now), []string{"is damaged (its instance is undated) and may name any instance;", damagedStep}},
		{"no readable record", nil, two, []string{"x.json", damagedStep, "1 more like it"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := removalpass.UnreadMayName(tc.mappings, tc.unread, inst)
			if (got == "") != (tc.want == nil) {
				t.Fatalf("got %q", got)
			}
			for _, w := range tc.want {
				if !strings.Contains(got, w) {
					t.Errorf("%q doesn't say %q", got, w)
				}
			}
			if tc.want == nil {
				return
			}
			// Some callers cut a reason at 200 characters, and others at 400, a
			// few with an answer's word before it.
			short := removal.ScrubEvidence(got, 200)
			for _, w := range []string{".json is damaged", "repair it in .niwa/sessions as niwa's guide ephemeral-session-instances.md"} {
				if !strings.Contains(short, w) {
					t.Errorf("cut short, %q doesn't say %q", short, w)
				}
			}
			if cut := removal.ScrubEvidence("open-elsewhere-unknown: "+got, removalpass.UnitEvidenceMax); !strings.Contains(cut, "then moves the file out") {
				t.Errorf("cut, %q loses the last step", cut)
			}
		})
	}
}

// niwa watch discard removes a review's instance too. The review's own record
// is the one that names it, so a damaged one keeps the review, and another
// session's damaged record doesn't.
func TestDamagedRecord_DiscardKeepsTheReview(t *testing.T) {
	forEachDamage(t, func(t *testing.T, damage func(root, sessionID string)) {
		t.Run("the review's own record", func(t *testing.T) {
			d, rec, jobDir := judgeFirstReview(t)
			record := filepath.Join(workspace.SessionsDir(d.root), rec.SessionID+".json")
			intact, err := os.ReadFile(record)
			if err != nil {
				t.Fatal(err)
			}
			damage(d.root, rec.SessionID)
			out, errOut, err := d.discardNamed(t, rec.Handle, discardOpts{jsonOut: true})
			got := decodeDiscard(t, out).Reviews[0]
			if discardExit(err) != 1 || got.Answer != clidoc.AnswerCouldNotCheck {
				t.Errorf("exit %d, answer %q, want could-not-check: %s", discardExit(err), got.Answer, got.Reason)
			}
			assertNamesDamage(t, "discard's reason", got.Reason, rec.SessionID)
			// The damaged file is still there. It is repaired for the check of
			// the rest, which reads it.
			if err := os.Chmod(record, 0o600); err != nil {
				t.Fatalf("the refused discard took the damaged record: %v", err)
			}
			if err := os.WriteFile(record, intact, 0o600); err != nil {
				t.Fatal(err)
			}
			assertReviewWhole(t, d, rec, jobDir, errOut)
		})
		t.Run("another session's record", func(t *testing.T) {
			d, rec, _ := judgeFirstReview(t)
			mapOtherSession(t, d.root, makeReapInstance(t, d.root, "another-instance"))
			damage(d.root, secondID)
			out, errOut, err := d.discardNamed(t, rec.Handle, discardOpts{jsonOut: true})
			if got := decodeDiscard(t, out).Reviews[0]; err != nil || got.Outcome != clidoc.WatchDiscarded {
				t.Errorf("%v: %+v\n%s", err, got, errOut)
			}
		})
	})
}
