package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/cli/sessionattach"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// A continued session that works in a folder below the instance has its
// transcript in that folder's project directory. When no line of the
// transcript names the folder, only the job record does, and that record is
// under the recorded id.
func TestStopContinuedSessionFindsTheTranscriptByItsJobRecord(t *testing.T) {
	f := continuedStopFixture(t)
	folder := filepath.Join(f.root, tgtAlpha.instanceName, "public", "app")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	f.job(t, tgtAlpha.sessionID, stopJob(tgtAlpha.sessionID,
		`,"resumeSessionId":"`+stopRunningSID+`","cwd":"`+folder+`"`+stopJobIdle))
	p := sessionattach.TranscriptPath(enginebase.HomeDir(), folder, stopRunningSID)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(openCall("toolu_folder")), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := f.run(t, "--json", tgtAlpha.sessionID); err != nil {
		t.Fatalf("stop: %v", err)
	}
	note, err := workspace.ReadStopNote(f.root, tgtAlpha.sessionID)
	if err != nil {
		t.Fatalf("no stop note under the recorded id: %v", err)
	}
	if data, _ := json.Marshal(note); !strings.Contains(string(data), "toolu_folder") {
		t.Errorf("the note is %s, want it to name the call the transcript leaves open", data)
	}
}
