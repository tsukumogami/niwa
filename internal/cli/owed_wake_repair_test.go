package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/claudeconfig"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/hostdir"
	"github.com/tsukumogami/niwa/internal/observe"
)

// laterTurnOf is a transcript of session ownerSID with the turn oweWake stopped and a
// whole one after it.
func laterTurnOf() string {
	at := time.Now().Add(-30 * time.Minute).UTC().Format(time.RFC3339)
	return `{"type":"assistant","uuid":"call-1","timestamp":"` + time.Now().Add(-61*time.Minute).UTC().Format(time.RFC3339) +
		`","message":{"role":"assistant","model":"a-model","content":[{"type":"tool_use","id":"t1","name":"Bash","input":{}}]}}` + "\n" +
		`{"type":"user","uuid":"prompt-2","timestamp":"` + at + `","turnOrigin":"human","promptSource":"typed","origin":{"kind":"human"},"message":{"role":"user","content":"go on"}}` + "\n" +
		`{"type":"assistant","uuid":"answer-2","timestamp":"` + at + `","message":{"role":"assistant","model":"a-model","stop_reason":"end_turn","content":[{"type":"text","text":"done"}]}}` + "\n"
}

// A wake can count by all that niwa could read while a file it couldn't read shows
// that the session went on. The refusal names that file and its repair before the
// removal, which would delete an instance nothing is owed for: once the file can be
// read, the same command goes through without --force.
func TestOwedWake_ARepairComesBeforeTheForceWhereAWakeCounts(t *testing.T) {
	const again = "repair or make readable what is named above, and then run the same command again"
	jobs := func() string { return filepath.Join(claudeconfig.Dir(enginebase.HomeDir(), os.Getenv), "jobs") }
	for name, breakIt := range map[string]func(t *testing.T, held string) (names string, repair func()){
		"its other transcript": func(t *testing.T, held string) (string, func()) {
			path := claudeconfig.TranscriptPath(claudeconfig.Dir(enginebase.HomeDir(), os.Getenv), filepath.Join(filepath.Dir(held), "third"), ownerSID)
			if err := os.MkdirAll(path, 0o700); err != nil {
				t.Fatal(err)
			}
			return ownerSID + ".jsonl", func() {
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
				writeTestFile(t, path, laterTurnOf())
			}
		},
		"the job entry that names its later id": func(t *testing.T, held string) (string, func()) {
			entry := filepath.Join(jobs(), ownerSID[:8], "state.json")
			writeTestFile(t, entry, "{")
			there := filepath.Join(filepath.Dir(held), "third")
			writeTestFile(t, claudeconfig.TranscriptPath(claudeconfig.Dir(enginebase.HomeDir(), os.Getenv), there, laterSID), laterTurnOf())
			return filepath.Join(ownerSID[:8], "state.json"), func() {
				writeTestFile(t, entry, `{"sessionId":"`+ownerSID+`","resumeSessionId":"`+laterSID+`","cwd":"`+there+`"}`)
			}
		},
		"the marker that names its later id": func(t *testing.T, held string) (string, func()) {
			there := filepath.Join(filepath.Dir(held), "third")
			writeTestFile(t, claudeconfig.TranscriptPath(claudeconfig.Dir(enginebase.HomeDir(), os.Getenv), there, laterSID), laterTurnOf())
			marker := filepath.Join(hostdir.ObserverWatchedDir(enginebase.HomeDir()), laterSID+".json")
			writeTestFile(t, marker, "{")
			return laterSID + ".json", func() {
				if err := observe.WriteMarker(hostdir.ObserverWatchedDir(enginebase.HomeDir()), observe.Marker{SessionID: laterSID, RecordedID: ownerSID, PreviousID: ownerSID,
					DispatchID: "d0000000-0000-4000-8000-000000000006", WorkspaceRoot: filepath.Dir(held), Instance: held, DispatchedAt: time.Now().Add(-2 * time.Hour)}); err != nil {
					t.Fatal(err)
				}
			}
		},
	} {
		for verb, run := range map[string]func(t *testing.T, root string) (error, string){
			"destroy":             func(t *testing.T, _ string) (error, string) { return destroyHeld(t, false) },
			"destroy --workspace": func(t *testing.T, root string) (error, string) { return destroyWhole(t, root, false) },
		} {
			t.Run(verb+", "+name, func(t *testing.T) {
				root, held := owedPair(t)
				oweWake(t, held, ownerSID)
				names, repair := breakIt(t, held)

				err, stderr := run(t, root)
				out := assertWakeKept(t, err, stderr, ownerSID, owedText, names, again)
				assertInstancesExist(t, root, "held", "free")
				if at := strings.Index(out, "--force"); at >= 0 && at < strings.Index(out, again) {
					t.Errorf("the refusal names --force before the repair:\n%s", out)
				}
				if verb == "destroy --workspace" && strings.Contains(out, "--force") {
					t.Errorf("the refusal names --force:\n%s", out)
				}

				repair()
				if err, stderr := run(t, root); err != nil {
					t.Fatalf("the same command after the repair: %v\n%s", err, stderr)
				}
				assertDirGone(t, held)
			})
		}
	}
}

// Beside a reason nobody can repair, the refusal still names the state file that
// somebody can, and with it repaired nothing is owed.
func TestOwedWake_TwoReasons(t *testing.T) {
	root, held := owedPair(t)
	there := filepath.Join(root, "elsewhere")
	oweWake(t, there, laterSID)
	writeTestFile(t, claudeconfig.TranscriptPath(claudeconfig.Dir(enginebase.HomeDir(), os.Getenv), there, laterSID),
		`{"type":"assistant","uuid":"call-1","cwd":"`+there+`"}`+"\n"+`{"type":"attachment"`+"\n")
	state := filepath.Join(observe.UnstickDir(enginebase.HomeDir()), laterSID+".json")
	writeTestFile(t, state, "{")

	err, stderr := destroyHeld(t, false)
	out := assertWakeKept(t, err, stderr, laterSID+".json", "a line of its transcript doesn't parse",
		"repair or make readable what is named above, and then run the same command again; if that can't be done, ")
	if first := strings.Index(out, "niwa destroy --force"); first < strings.Index(out, "if that can't be done, ") {
		t.Errorf("the refusal names the removal before the repair:\n%s", out)
	}
	if err := os.Remove(state); err != nil {
		t.Fatal(err)
	}
	if err, stderr := destroyHeld(t, false); err != nil {
		t.Fatalf("destroy after the repair: %v\n%s", err, stderr)
	}
	assertDirGone(t, held)
}
