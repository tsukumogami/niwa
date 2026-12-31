package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// These tests follow what a refusal says, step by step, until the instance goes:
// for each command, with the second session's record damaged, missing or whole, and
// that session running, stopped or gone.

// twoSessions is an instance used by a stopped session with a readable record, and
// by the session besideID.
type twoSessions struct {
	root, inst string
	// jobs is where the command reads the sessions' job entries.
	jobs []string
	// second makes Claude Code list rows beside the first session, or fail.
	second func(err error, rows ...removalpass.ClaudeSessionRow)
	// ask runs the command and returns what it said.
	ask func(t *testing.T) string
}

var twoSessionCommands = []struct {
	name string
	make func(t *testing.T) twoSessions
}{
	{"cleanup", func(t *testing.T) twoSessions {
		f := newCleanupFixture(t)
		f.seed(t, tgtAlpha)
		first := f.rows
		return twoSessions{f.root, f.inst, []string{f.jobs},
			func(err error, rows ...removalpass.ClaudeSessionRow) {
				f.listErr, f.rows = err, append(first[:len(first):len(first)], rows...)
			},
			func(t *testing.T) string {
				_, errOut, err := f.run(t, tgtAlpha.sessionID)
				return fmt.Sprint(errOut, err)
			}}
	}},
	{"retire", func(t *testing.T) twoSessions {
		f := newRetireFixture(t, true)
		return f.twoSessions(func(t *testing.T) string {
			out, errOut, err := f.run(t, passSessionID)
			return fmt.Sprint(out, errOut, err)
		})
	}},
	{"destroy", func(t *testing.T) twoSessions {
		f := newMarkedPass(t, 0, true)
		return f.twoSessions(func(t *testing.T) string {
			errOut, err := destroyFrom(t, f.root)
			return fmt.Sprint(errOut, err)
		})
	}},
	{"reset", func(t *testing.T) twoSessions {
		root := resetPair(t)
		inst := filepath.Join(root, "held")
		mapNamedSession(t, root, ownerSID, inst, "one")
		fake := &fakeClaudeSessions{}
		installFakeClaudeSessions(t, fake)
		jobs := filepath.Join(os.Getenv("HOME"), ".claude", "jobs")
		if err := os.MkdirAll(jobs, 0o700); err != nil {
			t.Fatal(err)
		}
		makeSessionsDir(t, jobs)
		first := removalpass.ClaudeSessionRow{ID: ownerSID[:8], SessionID: ownerSID}
		stoppedEntry(t, []string{jobs}, ownerSID)
		fake.rows = []removalpass.ClaudeSessionRow{first}
		return twoSessions{root, inst, []string{jobs},
			func(err error, rows ...removalpass.ClaudeSessionRow) {
				fake.listErr, fake.rows = err, append([]removalpass.ClaudeSessionRow{first}, rows...)
			},
			func(t *testing.T) string {
				err, errOut := runResetCheckNamed(t, "held")
				return fmt.Sprint(errOut, err)
			}}
	}},
	{"reap", func(t *testing.T) twoSessions {
		f := newMarkedPass(t, 0, true)
		return f.twoSessions(func(t *testing.T) string {
			f.stderr.Reset()
			f.run(t)
			return f.stderr.String()
		})
	}},
}

func (f markedPass) twoSessions(ask func(t *testing.T) string) twoSessions {
	return twoSessions{f.root, f.inst, []string{f.jobsDir, filepath.Join(f.home, ".claude", "jobs")},
		func(err error, rows ...removalpass.ClaudeSessionRow) {
			f.fake.listErr, f.fake.rows = err, append([]removalpass.ClaudeSessionRow{passRow()}, rows...)
		}, ask}
}

// stoppedEntry writes the job entry of a stopped session under each of jobs.
func stoppedEntry(t *testing.T, jobs []string, id string) {
	t.Helper()
	for _, dir := range jobs {
		if err := os.MkdirAll(filepath.Join(dir, id[:8]), 0o700); err != nil {
			t.Fatal(err)
		}
		writeTestFile(t, filepath.Join(dir, id[:8], "state.json"), fmt.Sprintf(`{"sessionId":%q,"template":"bg","state":"done","tempo":"idle"}`, id))
	}
}

// secondState is where the second session stands.
type secondState string

const (
	secondRunning secondState = "running"
	secondStopped secondState = "stopped"
	secondGone    secondState = "gone"
	secondListed  secondState = "listed, with no job entry"
)

// put makes the second session stand at state, for Claude Code's list and in the
// job entries.
func (s twoSessions) put(t *testing.T, state secondState) {
	t.Helper()
	for _, dir := range s.jobs {
		if err := os.RemoveAll(filepath.Join(dir, besideID[:8])); err != nil {
			t.Fatal(err)
		}
	}
	switch state {
	case secondRunning:
		for _, dir := range s.jobs {
			writeTestFile(t, filepath.Join(dir, besideID[:8], "state.json"), fmt.Sprintf(`{"sessionId":%q,"template":"bg","state":"working","tempo":"active"}`, besideID))
		}
		s.second(nil, besideRow())
	case secondStopped:
		stoppedEntry(t, s.jobs, besideID)
		s.second(nil, removalpass.ClaudeSessionRow{ID: besideID[:8], SessionID: besideID, Cwd: "/"})
	case secondListed:
		s.second(nil, removalpass.ClaudeSessionRow{ID: besideID[:8], SessionID: besideID, Cwd: "/"})
	default:
		s.second(nil)
	}
}

func (s twoSessions) record() string {
	return filepath.Join(workspace.SessionsDir(s.root), besideID+".json")
}

// goes asserts the command removes the instance now, and returns what it said.
func (s twoSessions) goes(t *testing.T) string {
	t.Helper()
	said := s.ask(t)
	if _, err := os.Stat(filepath.Join(s.inst, ".niwa", "instance.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the instance is still there (%v):\n%s", err, said)
	}
	return said
}

// stays asserts the command keeps the instance and says each of want.
func (s twoSessions) stays(t *testing.T, want ...string) string {
	t.Helper()
	said := s.ask(t)
	if _, err := os.Stat(filepath.Join(s.inst, ".niwa", "instance.json")); err != nil {
		t.Fatalf("the instance is gone (%v):\n%s", err, said)
	}
	for _, w := range want {
		if !strings.Contains(said, w) {
			t.Errorf("the refusal doesn't say %q:\n%s", w, said)
		}
	}
	return said
}

func eachTwoSessions(t *testing.T, test func(t *testing.T, command string, s twoSessions)) {
	for _, c := range twoSessionCommands {
		t.Run(c.name, func(t *testing.T) { test(t, c.name, c.make(t)) })
	}
}

// Moving the damaged file out after its session is gone lets the instance go, and
// until then every command keeps it, wherever that session stands and when Claude
// Code's list can't be read. The text is one and carries its condition each time.
func TestDamagedRecordWays_TheFileMovedOut(t *testing.T) {
	for _, placed := range []bool{true, false} {
		means := map[bool]string{true: "may name this instance", false: "may name any instance"}[placed]
		t.Run(means, func(t *testing.T) {
			eachTwoSessions(t, func(t *testing.T, command string, s twoSessions) {
				mapNamedSession(t, s.root, besideID, s.inst, "beside")
				if placed {
					launchedFor(t, s.root, besideID)
				}
				writeTestFile(t, s.record(), `{"session_id":`)
				want := []string{besideID + ".json is damaged", means, damagedStep, "niwa owes it no wake (leave it when unsure)"}
				s.second(errors.New("claude agents: exit status 2"))
				if command != "cleanup" && command != "reap" {
					s.stays(t, want...)
				} else {
					// These two stop at the list itself, before the records.
					s.stays(t)
				}
				for _, state := range []secondState{secondRunning, secondStopped, secondGone} {
					s.put(t, state)
					s.stays(t, want...)
				}
				if err := os.Remove(s.record()); err != nil {
					t.Fatal(err)
				}
				s.goes(t)
			})
		})
	}
}

// A record written again by hand, with the fields the guide names, is judged
// as any other: what the command says then names the session and the way on, and
// following that lets the instance go.
func TestDamagedRecordWays_TheFileRepaired(t *testing.T) {
	eachTwoSessions(t, func(t *testing.T, command string, s twoSessions) {
		writeTestFile(t, s.record(), `{"session_id":`)
		s.put(t, secondRunning)
		s.stays(t, besideID+".json is damaged")
		writeTestFile(t, s.record(), fmt.Sprintf(`{"session_id":%q,"instance_name":%q,"instance_path":%q,"ephemeral":true}`, besideID, filepath.Base(s.inst), s.inst))
		if said := s.stays(t); strings.Contains(said, "is damaged") {
			t.Errorf("the repaired record still reads as damaged:\n%s", said)
		} else if command != "reap" && !strings.Contains(said, besideID[:8]) {
			t.Errorf("the refusal doesn't name the running session:\n%s", said)
		}
		if command == "reap" {
			return // the pass waits for the first session too
		}
		s.put(t, secondGone)
		s.goes(t)
	})
}

// A damaged record that gives another instance keeps that one only.
func TestDamagedRecordWays_AnotherInstancesRecord(t *testing.T) {
	eachTwoSessions(t, func(t *testing.T, _ string, s twoSessions) {
		other := makeReapInstance(t, s.root, "another-instance")
		writeTestFile(t, s.record(), damagedRecordAt(besideID, other, time.Now()))
		s.put(t, secondRunning)
		if said := s.goes(t); strings.Contains(said, "is damaged") {
			t.Errorf("the command speaks of another instance's record:\n%s", said)
		}
		if _, err := os.Stat(other); err != nil {
			t.Errorf("the other instance: %v", err)
		}
	})
}

// Somebody renamed the instance of a damaged record by hand, and a new instance has
// the name the record gives. The renamed one stays, though a readable record names it
// and that one's session is gone, and the refusal says why the record isn't taken for
// the new one's: it is the older of the two, or gives no date. Both ways out it names
// let the instance go.
func TestDamagedRecordWays_ANewInstanceUnderTheOldName(t *testing.T) {
	for _, tc := range []struct {
		age     string
		written time.Time
	}{
		{"its age can't be told", time.Time{}},
		{"older than its instance", time.Now().Add(-time.Hour)},
	} {
		for _, way := range []string{"repaired", "moved out"} {
			t.Run(tc.age+", "+way, func(t *testing.T) {
				eachTwoSessions(t, func(t *testing.T, command string, s twoSessions) {
					other := makeReapInstance(t, s.root, "another-instance")
					writeTestFile(t, s.record(), damagedRecordAt(besideID, other, tc.written))
					s.put(t, secondGone)
					said := s.stays(t, besideID+".json is damaged ("+tc.age+") and may name any instance", damagedStep, "then moves the file out")
					if command == "reap" && !strings.Contains(said, "every automatic removal in this workspace stops") {
						t.Errorf("the pass doesn't say that it stops for every instance:\n%s", said)
					}
					if way == "repaired" {
						writeTestFile(t, s.record(), fmt.Sprintf(`{"session_id":%q,"instance_name":%q,"instance_path":%q,"ephemeral":true}`, besideID, filepath.Base(s.inst), s.inst))
					} else if err := os.Remove(s.record()); err != nil {
						t.Fatal(err)
					}
					if way == "repaired" && command == "reap" {
						// The pass waits for the first session now, as beside any whole record.
						if said := s.stays(t); strings.Contains(said, "is damaged") {
							t.Errorf("the repaired record still reads as damaged:\n%s", said)
						}
						return
					}
					s.goes(t)
					if _, err := os.Stat(other); err != nil {
						t.Errorf("the new instance: %v", err)
					}
				})
			})
		}
	}
}

// A path to no instance places nothing, so neither a repair that got it wrong nor
// an instance renamed by hand lets the instance of a file still damaged go.
func TestDamagedRecordWays_APathToNoInstance(t *testing.T) {
	eachTwoSessions(t, func(t *testing.T, _ string, s twoSessions) {
		writeTestFile(t, s.record(), fmt.Sprintf(`{"session_id":%q,"instance_path":%q,"ephemeral":"yes"}`, besideID, filepath.Join(s.root, "no-such-instance")))
		s.put(t, secondGone)
		s.stays(t, "may name any instance", besideID+".json")
	})
}

// A session started for the instance that has no session record keeps it for as long
// as Claude Code lists it, stopped too: niwa can't tell what it still needs.
func TestDamagedRecordWays_NoRecordAtAll(t *testing.T) {
	eachTwoSessions(t, func(t *testing.T, _ string, s twoSessions) {
		mapNamedSession(t, s.root, besideID, s.inst, "beside")
		launchedFor(t, s.root, besideID)
		if err := os.Remove(s.record()); err != nil {
			t.Fatal(err)
		}
		for _, state := range []secondState{secondRunning, secondStopped} {
			s.put(t, state)
			s.stays(t, "session "+besideID+" was started for this instance", "it has no session record", "niwa owes it no wake", "leave it when unsure")
		}
		s.put(t, secondGone)
		s.goes(t)
	})
}

// With both records whole, cleanup and retire remove one session's instance only
// when the other is gone, and name the command that removes both. Destroy names
// both before it removes them.
func TestDamagedRecordWays_BothRecordsWhole(t *testing.T) {
	eachTwoSessions(t, func(t *testing.T, command string, s twoSessions) {
		mapNamedSession(t, s.root, besideID, s.inst, "beside")
		name := filepath.Base(s.inst)
		s.put(t, secondRunning)
		running := s.stays(t)
		s.put(t, secondStopped)
		switch command {
		case "cleanup", "retire":
			stopped := s.stays(t)
			s.put(t, secondListed)
			for _, said := range []string{running, stopped, s.stays(t)} {
				for _, want := range []string{"session " + besideID, "if it is running", "niwa destroy " + name, "removes the instance and the sessions Claude Code still lists"} {
					if !strings.Contains(said, want) {
						t.Errorf("the refusal doesn't say %q:\n%s", want, said)
					}
				}
			}
			s.put(t, secondGone)
			s.goes(t)
		case "destroy":
			if !strings.Contains(running, besideID[:8]) {
				t.Errorf("the refusal doesn't name the running session:\n%s", running)
			}
			said := s.goes(t)
			for _, want := range []string{"niwa: 2 sessions use " + name, passSessionID, besideID} {
				if !strings.Contains(said, want) {
					t.Errorf("destroy doesn't say %q:\n%s", want, said)
				}
			}
			for _, sid := range []string{passSessionID, besideID} {
				if _, err := os.Stat(filepath.Join(workspace.SessionsDir(s.root), sid+".json")); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("the record of session %s is still there: %v", sid, err)
				}
			}
		case "reset":
			s.goes(t)
		}
	})
}

// The commands the workspace configures are told the instance's sessions, so
// neither is started while niwa doesn't know them all, and destroy --force says
// what that leaves open.
func TestDamagedRecordWays_TheWorkspacesCommands(t *testing.T) {
	setup := func(t *testing.T) (markedPass, string) {
		f := newMarkedPass(t, 0, true)
		log := declareLoggingGate(t, f.root, "nothing-is-kept")
		mapNamedSession(t, f.root, besideID, f.inst, "beside")
		launchedFor(t, f.root, besideID)
		writeTestFile(t, filepath.Join(workspace.SessionsDir(f.root), besideID+".json"), `{"session_id":`)
		return f, log
	}
	t.Run("reap", func(t *testing.T) {
		f, log := setup(t)
		f.run(t)
		if n := f.overAsked(); n != 0 {
			t.Errorf("[session.over] was asked %d times", n)
		}
		if got := gateRuns(t, log); len(got) != 0 {
			t.Errorf("[session.before_remove] was asked: %q", got)
		}
		assertInstancesExist(t, f.root, "test-ws-pass")
	})
	// A run that isn't given Claude Code's list has no session reason of its own.
	t.Run("a look without the list of sessions", func(t *testing.T) {
		f, log := setup(t)
		kept := removalpass.PreflightKept(removalpass.PreflightRun{Root: f.root, Dirs: []string{f.inst}, Step: "destroy"})
		if len(kept) != 1 || kept[0].Instance != f.inst || !strings.Contains(kept[0].Items[0].Reason, besideID+".json is damaged") {
			t.Errorf("the look doesn't keep the instance for the damaged record: %+v", kept)
		}
		if got := gateRuns(t, log); len(got) != 0 {
			t.Errorf("[session.before_remove] was asked: %q", got)
		}
	})
	for _, force := range []bool{false, true} {
		t.Run(fmt.Sprintf("destroy, force %v", force), func(t *testing.T) {
			f, log := setup(t)
			chdirTo(t, f.root)
			stderr := quietDestroyCmd()
			setDestroyFlags(t, force, false, "")
			err := runDestroy(destroyCmd, []string{"test-ws-pass"})
			said := fmt.Sprint(stderr, err)
			if got := gateRuns(t, log); len(got) != 0 {
				t.Errorf("[session.before_remove] was asked: %q", got)
			}
			want := []string{
				"niwa destroy --force test-ws-pass removes this one instance anyway, with unpushed work in it and its sessions",
				"without asking the workspace's own check; repair the file first to get that answer",
			}
			if force {
				want = []string{
					"the workspace's own check ([session.before_remove]) wasn't asked",
					"niwa doesn't know what it would have kept",
					"repair the file first and run the command again",
					besideID + ".json stays in .niwa/sessions and can hold up other removals",
				}
			}
			for _, w := range want {
				if !strings.Contains(said, w) {
					t.Errorf("destroy doesn't say %q:\n%s", w, said)
				}
			}
			if _, serr := os.Stat(f.inst); (serr == nil) == force {
				t.Errorf("the instance after destroy: %v\n%s", serr, said)
			}
		})
	}
	t.Run("destroy with no command configured", func(t *testing.T) {
		f := newMarkedPass(t, 0, true)
		writeTestFile(t, filepath.Join(workspace.SessionsDir(f.root), besideID+".json"), `{"session_id":`)
		said, err := destroyFrom(t, f.root)
		if err == nil || !strings.Contains(err.Error(), "removes this one instance anyway") || strings.Contains(said+err.Error(), "own check") {
			t.Errorf("destroy speaks of a check the workspace doesn't have, or not of the way past: %v\n%s", err, said)
		}
	})
}

// A file nobody can place stops every removal the pass makes, and both of its
// results say so: its own line, and the reason a program reads, which has to stay
// whole up to the step that moves the file out.
func TestDamagedRecordWays_ThePassSaysItStops(t *testing.T) {
	f := newMarkedPass(t, 0, true)
	addFreeInstance(t, f.root, "test-ws-free")
	writeTestFile(t, filepath.Join(workspace.SessionsDir(f.root), besideID+".json"), `{"session_id":`)
	f.run(t)
	line := "niwa: session record " + besideID + ".json is damaged and may name any instance, so every automatic removal in this workspace stops until it is repaired or moved out"
	if n := strings.Count(f.stderr.String(), line); n != 1 {
		t.Errorf("the pass says it %d times, want once:\n%s", n, f.stderr.String())
	}
	assertInstancesExist(t, f.root, "test-ws-pass", "test-ws-free")

	out, errOut, err := runReapCommand(t, f.root, "--verdict-only", "--json")
	if err != nil {
		t.Fatalf("the question failed: %v\n%s", err, errOut)
	}
	units := decodeVerdictsStrictly(t, strings.NewReader(out)).Units
	if len(units) != 2 {
		t.Fatalf("%d units, want both:\n%s", len(units), out)
	}
	for _, u := range units {
		reason := u.Checks[0].Evidence
		if u.Answer != "could-not-check" || !strings.Contains(reason, "so no automatic removal runs") || !strings.Contains(reason, "then moves the file out: ") {
			t.Errorf("%s answers %s, or its reason is cut: %q", u.Instance, u.Answer, reason)
		}
	}
}

// An instance whose own state file is damaged is named with a way on that works,
// by retire and by each destroy, with --force too.
func TestDamagedRecordWays_ADamagedStateFile(t *testing.T) {
	broken := func(t *testing.T, inst string) string {
		path := filepath.Join(inst, workspace.StateDir, workspace.StateFile)
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		writeTestFile(t, path, `{"schema_version":`)
		return string(data)
	}
	check := func(t *testing.T, inst, said string) {
		t.Helper()
		if _, err := os.Stat(inst); err != nil {
			t.Fatalf("the instance is gone: %v\n%s", err, said)
		}
		for _, want := range []string{filepath.Base(inst), "marker", "repair that and run the same command again"} {
			if !strings.Contains(said, want) {
				t.Errorf("the refusal doesn't say %q:\n%s", want, said)
			}
		}
	}
	t.Run("retire", func(t *testing.T) {
		f := newRetireFixture(t, true)
		whole := broken(t, f.inst)
		out, errOut, err := f.run(t, passSessionID)
		check(t, f.inst, fmt.Sprint(out, errOut, err))
		writeTestFile(t, filepath.Join(f.inst, workspace.StateDir, workspace.StateFile), whole)
		if _, errOut, err := f.run(t, passSessionID); err != nil {
			t.Fatalf("retire after the repair: %v\n%s", err, errOut)
		}
	})
	t.Run("destroy --workspace", func(t *testing.T) {
		lateTestHome(t)
		root := destroyTestSetup(t, []string{"alpha", "beta"})
		installListingFake(t, &listingFake{})
		inst := filepath.Join(root, "alpha")
		broken(t, inst)
		chdirTo(t, root)
		stderr := quietDestroyCmd()
		setDestroyFlags(t, false, true, "testws")
		err := runDestroy(destroyCmd, nil)
		check(t, inst, fmt.Sprint(stderr, err))
		assertInstancesExist(t, root, "beta")
	})
	for _, force := range []bool{false, true} {
		t.Run(fmt.Sprintf("destroy by name, force %v", force), func(t *testing.T) {
			lateTestHome(t)
			root := destroyTestSetup(t, []string{"alpha", "beta"})
			installListingFake(t, &listingFake{})
			inst := filepath.Join(root, "alpha")
			whole := broken(t, inst)
			chdirTo(t, root)
			stderr := quietDestroyCmd()
			setDestroyFlags(t, force, false, "")
			err := runDestroy(destroyCmd, []string{"alpha"})
			if err == nil {
				t.Error("destroy says it succeeded")
			}
			check(t, inst, fmt.Sprint(stderr, err))
			writeTestFile(t, filepath.Join(inst, workspace.StateDir, workspace.StateFile), whole)
			if err := runDestroy(destroyCmd, []string{"alpha"}); err != nil {
				t.Fatalf("destroy after the repair: %v\n%s", err, stderr)
			}
			assertDirGone(t, inst)
			assertInstancesExist(t, root, "beta")
		})
	}
}
