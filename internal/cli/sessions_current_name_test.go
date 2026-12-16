package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The sessions the current-name tests seed beside tgtAlpha and tgtBeta. Each
// is a Claude session record with a dispatch name, except the Codex one.
const (
	curNameGoneID    = "f1f1f1f1-0000-4000-8000-000000000011"
	curNameBadID     = "f2f2f2f2-0000-4000-8000-000000000012"
	curNameDirtyID   = "f3f3f3f3-0000-4000-8000-000000000013"
	curNameNotStrID  = "f4f4f4f4-0000-4000-8000-000000000014"
	curNameEmptyID   = "f5f5f5f5-0000-4000-8000-000000000015"
	curNameCodexID   = "f6f6f6f6-0000-4000-8000-000000000016"
	curNameRenamedTo = "second-name"
)

// curNameSeed writes a workspace holding alpha (renamed in Claude Code), beta
// (not renamed) and the sessions above, with their job entries, and returns
// its root.
func curNameSeed(t *testing.T) string {
	t.Helper()
	jobs := sessionsHome(t)
	root := probeWorkspace(t)
	probeRegistry(t, probeEntry("ws", root))
	tgtSeed(t, root, tgtAlpha, tgtBeta)
	for _, s := range []struct{ id, agent string }{
		{curNameGoneID, string(agent.AgentClaude)},
		{curNameBadID, string(agent.AgentClaude)},
		{curNameDirtyID, string(agent.AgentClaude)},
		{curNameNotStrID, string(agent.AgentClaude)},
		{curNameEmptyID, string(agent.AgentClaude)},
		{curNameCodexID, string(agent.AgentCodex)},
	} {
		sessionsMapping(t, root, workspace.SessionMapping{
			SessionID:    s.id,
			InstanceName: "st+" + s.id[:8],
			InstancePath: filepath.Join(root, "st+"+s.id[:8]),
			Agent:        s.agent,
			SessionName:  "dispatched-" + s.id[:8],
		})
	}
	// The entry's name and nameSource keys are the ones niwa's job-state
	// fixtures copy from a dispatched worker's entry; no fixture here
	// claims the word a rename leaves in nameSource.
	sessionsJob(t, jobs, tgtAlpha.sessionID, stopJob(tgtAlpha.sessionID, stopJobIdle+`,"name":"`+curNameRenamedTo+`"`))
	sessionsJob(t, jobs, tgtBeta.sessionID, stopJob(tgtBeta.sessionID, stopJobIdle+`,"name":"`+tgtBeta.sessionName+`","nameSource":"flag"`))
	sessionsJob(t, jobs, curNameBadID, "{not json")
	sessionsJob(t, jobs, curNameDirtyID, stopJob(curNameDirtyID, stopJobIdle+`,"name":"evil‮name"`))
	sessionsJob(t, jobs, curNameNotStrID, stopJob(curNameNotStrID, stopJobIdle+`,"name":3`))
	sessionsJob(t, jobs, curNameEmptyID, stopJob(curNameEmptyID, stopJobIdle+`,"name":""`))
	// An entry under the Codex session's id is never read for its name: the
	// agent keeps no such name.
	sessionsJob(t, jobs, curNameCodexID, stopJob(curNameCodexID, stopJobIdle+`,"name":"codex-name"`))
	return root
}

// A row's session carries current_name, the name the session's Claude Code
// job entry records now, beside the dispatch-time session_name, which is left
// as it is. current_name is left out when the entry is gone or can't be read,
// when its name is missing, empty, not a string or fails the display-text
// check, and for a Codex session. It is never filled from session_name.
func TestSessionsListsTheCurrentName(t *testing.T) {
	curNameSeed(t)
	doc, raw, _ := sessionsList(t)

	want := map[string]string{
		tgtAlpha.sessionID: curNameRenamedTo,
		tgtBeta.sessionID:  tgtBeta.sessionName,
		curNameGoneID:      "",
		curNameBadID:       "",
		curNameDirtyID:     "",
		curNameNotStrID:    "",
		curNameEmptyID:     "",
		curNameCodexID:     "",
	}
	for id, w := range want {
		row := sessionsRow(t, doc, id)
		if row.Session.CurrentName != w {
			t.Errorf("session %s current_name = %q, want %q", id, row.Session.CurrentName, w)
		}
	}
	if got := sessionsRow(t, doc, tgtAlpha.sessionID).Session.SessionName; got != tgtAlpha.sessionName {
		t.Errorf("renamed session's session_name = %q, want the dispatch name %q", got, tgtAlpha.sessionName)
	}

	// Left out means the key is absent, not an empty string.
	for _, r := range raw {
		s, _ := r["session"].(map[string]any)
		id, _ := s["session_id"].(string)
		_, has := s["current_name"]
		if has != (want[id] != "") {
			t.Errorf("session %s has current_name key = %v, want %v", id, has, want[id] != "")
		}
	}
}

// The text listing shows a CURRENT NAME column only when some session's
// current name differs from its dispatch name, and in it only the names that
// differ.
func TestSessionsPrintsTheCurrentNameWhenItDiffers(t *testing.T) {
	curNameSeed(t)
	out, _, err := runSessionsCommand(t)
	if err != nil {
		t.Fatalf("sessions: %v", err)
	}
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	var header string
	rows := map[string][]string{}
	for _, l := range lines {
		f := strings.Fields(l)
		if len(f) == 0 {
			continue
		}
		if f[0] == "SESSION" {
			header = l
			continue
		}
		rows[f[0]] = f
	}
	if !strings.HasSuffix(strings.Join(strings.Fields(header), " "), "CREATED NAME CURRENT NAME") {
		t.Fatalf("header = %q, want a CURRENT NAME column after NAME", header)
	}
	alpha := rows[tgtAlpha.handle]
	if len(alpha) != 7 || alpha[5] != tgtAlpha.sessionName || alpha[6] != curNameRenamedTo {
		t.Errorf("renamed row = %q", alpha)
	}
	beta := rows[tgtBeta.handle]
	if len(beta) != 7 || beta[5] != tgtBeta.sessionName || beta[6] != "-" {
		t.Errorf("unrenamed row = %q", beta)
	}
	if strings.Contains(out, "codex-name") {
		t.Errorf("the listing shows a Codex session's job-entry name:\n%s", out)
	}
}

// With no session renamed, the text listing has no CURRENT NAME column.
func TestSessionsLeavesOutTheCurrentNameColumnWhenNoneDiffers(t *testing.T) {
	jobs := sessionsHome(t)
	root := probeWorkspace(t)
	probeRegistry(t, probeEntry("ws", root))
	tgtSeed(t, root, tgtBeta)
	if err := os.MkdirAll(filepath.Join(root, tgtBeta.instanceName), 0o755); err != nil {
		t.Fatal(err)
	}
	sessionsJob(t, jobs, tgtBeta.sessionID, stopJob(tgtBeta.sessionID, stopJobIdle+`,"name":"`+tgtBeta.sessionName+`"`))
	out, _, err := runSessionsCommand(t)
	if err != nil {
		t.Fatalf("sessions: %v", err)
	}
	if strings.Contains(out, "CURRENT NAME") {
		t.Errorf("listing shows a CURRENT NAME column with no session renamed:\n%s", out)
	}
}
