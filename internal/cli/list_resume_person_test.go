package cli

import (
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/agentplan"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// For an agent whose workers niwa reaches with its own commands, dispatch
// marks the attach line as one for a person at a terminal, since a session
// can't attach. niwa list prints the same command, so its resume line carries
// the same mark; an agent niwa doesn't reach that way gets none.
func TestList_ResumeLineMarksAttachForAPerson(t *testing.T) {
	reached := listPlainSpec
	reached.NiwaReaches = true
	prev := enginebase.DispatchLaunchSpec
	enginebase.DispatchLaunchSpec = func(ag agent.Agent) (agentplan.LaunchSpec, bool) {
		switch ag {
		case agent.AgentCodex:
			return listGrantSpec, true
		case agent.AgentClaude:
			return reached, true
		}
		return agentplan.LaunchSpec{}, false
	}
	t.Cleanup(func() { enginebase.DispatchLaunchSpec = prev })

	t.Setenv("HOME", t.TempDir())
	root := setupDispatchWorkspace(t)
	codexInstance := seedInstance(t, root, "test-ws+codex-aaaa1111", 1)
	claudeInstance := seedInstance(t, root, "test-ws+claude-bbbb2222", 2)
	chdir(t, root)
	const claudeHandle = "01f00000"
	for _, m := range []workspace.SessionMapping{
		{
			SessionID: resumeSessionID, InstanceName: "test-ws+codex-aaaa1111",
			InstancePath: codexInstance, Agent: string(agent.AgentCodex),
			Handle: resumeSessionID, Ephemeral: true, Origin: "dispatch",
		},
		{
			SessionID: otherResumeSessionID, InstanceName: "test-ws+claude-bbbb2222",
			InstancePath: claudeInstance, Agent: string(agent.AgentClaude),
			Handle: claudeHandle, Ephemeral: true, Origin: "dispatch",
		},
	} {
		if err := workspace.WriteSessionMapping(root, m); err != nil {
			t.Fatal(err)
		}
	}

	var lines []string
	for _, l := range strings.Split(runListHuman(t), "\n") {
		if strings.HasPrefix(l, "  resume: ") {
			lines = append(lines, l)
		}
	}
	if len(lines) != 2 {
		t.Fatalf("want two resume lines, got %q", lines)
	}
	for _, l := range lines {
		marked := strings.Contains(l, "# for a person at a terminal; a session uses niwa sessions and niwa stop")
		switch {
		case strings.Contains(l, "invented-plain-agent latch "+claudeHandle+"  #"):
			if !marked {
				t.Errorf("the reached agent's resume line isn't marked for a person: %q", l)
			}
		case strings.Contains(l, wantGrantedResume(codexInstance, resumeSessionID)):
			if strings.Contains(l, "#") {
				t.Errorf("the other agent's resume line carries a mark: %q", l)
			}
		default:
			t.Errorf("unexpected resume line %q", l)
		}
	}
}
