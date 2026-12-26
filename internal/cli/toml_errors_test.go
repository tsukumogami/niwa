package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/gate"
	"github.com/tsukumogami/niwa/internal/testutil/brokentoml"
)

// niwa workspace check names a broken config's line in its error and in its
// document, and repeats nothing from the file.
func TestWorkspaceCheckNamesTheBrokenLine(t *testing.T) {
	probeRegistry(t, "")
	for _, tc := range brokentoml.Cases {
		t.Run(tc.Name, func(t *testing.T) {
			folder := wsConfig(t, tc.Content)
			out, err := runWorkspaceCommand(t, "check", "--json", folder)
			doc := decodeRefusal(t, []byte(out))
			if doc.Reason != clidoc.ReasonConfigSyntax {
				t.Errorf("reason = %q, want %q", doc.Reason, clidoc.ReasonConfigSyntax)
			}
			for _, got := range []string{doc.Detail, err.Error()} {
				if !strings.Contains(got, "workspace.toml, line 2: not valid TOML;") || strings.Contains(got, tc.Value) {
					t.Errorf("got %q, want the file and the line, without %q", got, tc.Value)
				}
			}
		})
	}
}

// The same for the machine config, which niwa sessions reads.
func TestSessionsNamesTheMachineConfigsBrokenLine(t *testing.T) {
	for _, tc := range brokentoml.Cases {
		t.Run(tc.Name, func(t *testing.T) {
			probeRegistry(t, tc.Content)
			cmd := newSessionsCmd()
			var out, errOut bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetErr(&errOut)
			cmd.SilenceErrors, cmd.SilenceUsage = true, true
			cmd.SetArgs([]string{"--json"})
			err := cmd.Execute()
			if err == nil {
				t.Fatal("a broken machine config gave no error")
			}
			doc := decodeRefusal(t, out.Bytes())
			for _, got := range []string{doc.Detail, err.Error()} {
				if !strings.Contains(got, "config.toml, line 2: not valid TOML;") {
					t.Errorf("got %q, want the file and the line", got)
				}
			}
			if all := out.String() + errOut.String() + err.Error(); strings.Contains(all, tc.Value) {
				t.Errorf("the output holds %q: %s", tc.Value, all)
			}
		})
	}
}

// A load error names the file and the line.
func TestGateLoadErrorNamesFileAndLine(t *testing.T) {
	for _, tc := range brokentoml.Cases {
		t.Run(tc.Name, func(t *testing.T) {
			home := gateTestEnv(t)
			w := newShowWorkspace(t, "")
			inst := w.instance(t, "ws-1")
			writeShowFile(t, filepath.Join(w.root, ".niwa", "workspace.toml"), tc.Content, 0o644)
			doc := bash(t, inst, showSessionA, "gh pr merge 12", "default")
			if doc.Failure != gate.FailurePolicy {
				t.Fatalf("doc = %+v, want failure policy", doc)
			}
			log, err := os.ReadFile(filepath.Join(home, ".niwa", gateLogFile))
			if err != nil {
				t.Fatal(err)
			}
			for _, got := range []string{doc.Cause, string(log)} {
				if !strings.Contains(got, "workspace.toml, line 2: ") || strings.Contains(got, tc.Value) {
					t.Errorf("got %q, want the file and the line, without %q", got, tc.Value)
				}
			}
		})
	}
}
