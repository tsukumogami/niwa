package cli

import (
	"testing"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// TestDispatch_ChildModeNoWiderThanItsDispatchers is the case issue #1681
// reports: a person dispatches a session in auto, and that session dispatches
// another and names no mode, on a machine whose dispatch_permission_mode is
// bypassPermissions. The child has to launch in its dispatcher's auto.
func TestDispatch_ChildModeNoWiderThanItsDispatchers(t *testing.T) {
	for _, route := range levelCapRoutes {
		t.Run(route.name, func(t *testing.T) {
			resetParentFrom(t)
			root, f := authorityWorkspace(t, r8aExample, "[global]\ndispatch_permission_mode = \"bypassPermissions\"\n")
			inst := installedInstance(t, root, "test-ws-parent", parentRecord(t))
			if err := workspace.WriteLaunchRecord(root, workspace.LaunchRecord{
				DispatchID: parentDispatchID, SessionID: callerSessionID, Agent: string(agent.AgentClaude), PermissionMode: "auto",
			}); err != nil {
				t.Fatal(err)
			}
			route.setup(t, root, inst)
			var pass []string
			captureLaunchPassthrough(f, &pass)
			if _, stderr, err := runDispatchCmd(t, "do a thing"); err != nil {
				t.Fatalf("dispatch: %v\n%s", err, stderr)
			}
			mode := ""
			for i, a := range pass {
				if a == "--permission-mode" && i+1 < len(pass) {
					mode = pass[i+1]
				}
			}
			switch mode {
			case "auto":
			case "bypassPermissions":
				t.Errorf("the child of a dispatcher in auto launches in `bypassPermissions`, from the machine setting")
			default:
				t.Errorf("the child of a dispatcher in auto launched in %q, want auto (argv %v)", mode, pass)
			}
		})
	}
}
