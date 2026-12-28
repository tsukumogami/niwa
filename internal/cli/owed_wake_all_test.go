package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/claudeconfig"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// breakEverything puts two unreadable files of each kind that a look for owed wakes
// reads beside a workspace, with two transcripts of strayWakeSID and one of each of
// two sessions besides. It gives their paths by what a refusal has to name each by.
func breakEverything(t *testing.T, root string) map[string]string {
	t.Helper()
	home := enginebase.HomeDir()
	claude := claudeconfig.Dir(home, os.Getenv)
	paths := map[string]string{}
	broken := func(path, name string) {
		writeTestFile(t, path, "{")
		paths[name] = path
	}
	if err := os.MkdirAll(workspace.LaunchDir(root), 0o700); err != nil {
		t.Fatal(err)
	}
	for i, digit := range []string{"1", "2"} {
		dispatch := strings.Repeat(digit, 8) + "-0000-4000-8000-00000000000b"
		launch, err := workspace.LaunchRecordPath(root, dispatch)
		if err != nil {
			t.Fatal(err)
		}
		broken(launch, dispatch+".json")
		sid := strings.Repeat(digit, 8) + "-0000-4000-8000-000000000000"
		broken(filepath.Join(workspace.SessionsDir(root), sid+".json"), sid+".json")
		broken(filepath.Join(claude, "jobs", "job-"+digit, "state.json"), filepath.Join("job-"+digit, "state.json"))
		marker := strings.Repeat(digit, 8) + "-0000-4000-8000-00000000000a.json"
		broken(filepath.Join(hostdir.ObserverWatchedDir(home), marker), marker)
		process := strconv.Itoa([]int{os.Getpid(), os.Getppid()}[i]) + ".json"
		broken(filepath.Join(claude, "sessions", process), filepath.Join("sessions", process))
	}
	// A directory in a transcript's place can't be read.
	for _, name := range []string{strayTranscript, secondTranscript, besideTranscript(besideSID), besideTranscript(besideSID2)} {
		transcript := filepath.Join(claude, "projects", name)
		if err := os.MkdirAll(transcript, 0o755); err != nil {
			t.Fatal(err)
		}
		paths[name] = transcript
	}
	return paths
}

// busySID and halfSID are sessions only this file's test uses.
const (
	busySID = "33333333-3333-4333-8333-333333333333"
	halfSID = "44444444-4444-4444-8444-444444444444"
	// lostSID has no transcript, and besideSID and besideSID2 are other sessions of
	// the instance it worked in.
	lostSID    = "55555555-5555-4555-8555-555555555555"
	besideSID  = "66666666-6666-4666-8666-666666666666"
	besideSID2 = "77777777-7777-4777-8777-777777777777"
)

// strayTranscript, secondTranscript and damagedMapping are how breakEverything's
// transcripts and session mappings are named.
const (
	strayTranscript  = "-another-folder/" + strayWakeSID + ".jsonl"
	secondTranscript = "-a-third-folder/" + strayWakeSID + ".jsonl"
	damagedMapping   = "-0000-4000-8000-000000000000.json"
)

func besideTranscript(sid string) string { return "-another-folder/" + sid + ".jsonl" }

// Everything that an owed wake or an unreadable record can stop a destroy of the
// whole workspace for stands together, for instances and for directories niwa
// doesn't list. The first refusal names all of it. After the repairs it asks for, the
// next one has nothing left but the wakes that are owed, and after that the workspace
// goes. What a folder that can't be read hides is the exception: the first refusal
// says that more can come, and the second names all of that.
func TestDestroyWorkspace_TheFirstRefusalNamesEverything(t *testing.T) {
	for _, tc := range []struct {
		name string
		// folder is what can't be read as well, said is how it is named, and hides
		// is how the names end that only show once it is readable.
		folder func(root string) string
		said   string
		hides  []string
	}{
		{name: "nothing hidden"},
		{name: "session store unreadable", folder: workspace.SessionsDir, said: "the session store", hides: []string{damagedMapping, besideTranscript(besideSID), besideTranscript(besideSID2)}},
		{name: "state files unlisted", folder: func(string) string { return observe.UnstickDir(enginebase.HomeDir()) }, said: "make this folder readable: ", hides: []string{".jsonl"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, held := owedPair(t)
			free, nostate, loose := filepath.Join(root, "free"), filepath.Join(root, "nostate"), filepath.Join(root, "loose")
			oweWake(t, held, ownerSID)
			mapNamedSession(t, root, otherSID, free, "other-thing")
			oweWake(t, free, otherSID)
			writeTestFile(t, filepath.Join(observe.UnstickDir(enginebase.HomeDir()), otherSID+".json"), "{")
			writeTestFile(t, filepath.Join(nostate, workspace.StateDir, workspace.StateFile), "{")
			writeTestFile(t, filepath.Join(nostate, "notes"), "work")
			oweLoose(t, loose, false)
			// One that a program holds, a half-removed one, and one a destroy left
			// under its holding name.
			busy, half := filepath.Join(root, "busy"), filepath.Join(root, "half")
			writeTestFile(t, filepath.Join(busy, workspace.StateDir, workspace.StateFile),
				`{"schema_version":1,"instance_name":"busy","instance_number":3,"root":"`+busy+`","repos":{}}`)
			mapNamedSession(t, root, busySID, busy, "busy-thing")
			oweWake(t, busy, busySID)
			holdSession(t, root, busy, busySID)
			oweFolder(t, half, workspace.StateDir, halfSID)
			moved := filepath.Join(root, workspace.HoldingName("moved", "0a1b2c3d"))
			writeTestFile(t, filepath.Join(moved, "notes"), "work")
			// A session whose job entry alone says where it worked, beside two others
			// there. One of them may be that session gone on, so niwa reads them too.
			oweWake(t, held, lostSID)
			claude := claudeconfig.Dir(enginebase.HomeDir(), os.Getenv)
			if err := os.Remove(claudeconfig.TranscriptPath(claude, held, lostSID)); err != nil {
				t.Fatal(err)
			}
			writeTestFile(t, filepath.Join(claude, "jobs", "lost", "state.json"), `{"sessionId":"`+lostSID+`","cwd":"`+held+`"}`)
			mapNamedSession(t, root, besideSID, held, "beside")
			mapNamedSession(t, root, besideSID2, held, "beside-too")
			broken := breakEverything(t, root)

			always := []string{"nostate", "directory loose: ", "directory half: ", "holds busy: ", "niwa can tell every wake it owes only once"}
			first, later := slices.Clone(always), slices.Clone(always)
			for name := range broken {
				if slices.ContainsFunc(tc.hides, func(end string) bool { return strings.HasSuffix(name, end) }) {
					later = append(later, name)
				} else {
					first = append(first, name)
				}
			}
			if tc.folder == nil {
				first = append(first, ownerSID, strayWakeSID, busySID, halfSID, otherSID+".json", "moved (or ")
			} else {
				first = append(first, tc.said)
				later = append(later, ownerSID, strayWakeSID, busySID, halfSID, otherSID+".json", "moved (or ")
				folder := tc.folder(root)
				rename(t, folder, folder+".aside")
				writeTestFile(t, folder, "not a directory")
			}
			repair := func(named []string) {
				for _, name := range named {
					if path, ok := broken[name]; ok {
						if err := os.Remove(path); err != nil {
							t.Fatal(err)
						}
					}
				}
			}

			err, stderr := destroyWhole(t, root, false)
			assertWakeKept(t, err, stderr, first...)
			if tc.folder != nil {
				folder := tc.folder(root)
				if err := os.Remove(folder); err != nil {
					t.Fatal(err)
				}
				rename(t, folder+".aside", folder)
				repair(first)
				err, stderr = destroyWhole(t, root, false)
				assertWakeKept(t, err, stderr, later...)
				repair(later)
			} else {
				repair(first)
			}
			settleWake(t, otherSID)
			settleWake(t, lostSID)

			err, stderr = destroyWhole(t, root, false)
			out := assertWakeKept(t, err, stderr, ownerSID, strayWakeSID, busySID, halfSID, "directory loose: ", "directory half: ", "holds busy: ", "nostate", "moved")
			for _, not := range []string{"repair", "readable", "can't be read", otherSID} {
				if strings.Contains(out, not) {
					t.Errorf("after the repairs the refusal says %q:\n%s", not, out)
				}
			}

			if err, stderr = destroyInside(t, held, true); err != nil {
				t.Fatalf("destroy --force: %v\n%s", err, stderr)
			}
			chdirTo(t, root)
			dropHold(t, root, busySID)
			settleWake(t, busySID)
			moveAway(t, loose)
			moveAway(t, half)
			moveAway(t, moved)
			moveAway(t, nostate)
			if err, stderr = destroyWhole(t, root, false); err != nil {
				t.Fatalf("destroy --workspace once all it named was done: %v\n%s", err, stderr)
			}
			assertDirGone(t, root)
		})
	}
}
