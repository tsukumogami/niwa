package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// A forced destroy removes an instance a listed session without a session record was
// started for, and says so as a warning, beside a readable record and without one.
func TestUnrecordedSession_AForcedDestroyRemovesWithAWarning(t *testing.T) {
	for _, recorded := range []bool{true, false} {
		t.Run(fmt.Sprintf("another session recorded %v", recorded), func(t *testing.T) {
			vetHome(t, "ffffffff")
			root := destroyTestSetup(t, []string{"alpha"})
			inst := filepath.Join(root, "alpha")
			if recorded {
				mapNamedSession(t, root, ownerSID, inst, "one")
			}
			launchOnly(t, root, besideID, "alpha")
			installListingFake(t, &listingFake{rows: []removalpass.ClaudeSessionRow{{ID: besideID[:8], SessionID: besideID, Cwd: "/"}}})
			chdirTo(t, root)
			stderr := quietDestroyCmd()
			setDestroyFlags(t, true, false, "")
			if err := runDestroy(destroyCmd, []string{"alpha"}); err != nil {
				t.Fatalf("destroy --force: %v\n%s", err, stderr)
			}
			if exists(inst) {
				t.Error("the instance is still there")
			}
			if said := stderr.String(); !strings.Contains(said, "--force overrides what still needs alpha") || !strings.Contains(said, "session "+besideID+" was started for this instance") {
				t.Errorf("no warning names the session:\n%s", said)
			}
		})
	}
}

// Whatever folder Claude Code's entry for the second session names, or none, a
// damaged record and a missing one keep every instance from a workspace destroy.
func TestDamagedRecord_WhateverFolderTheListNamesInAWorkspaceDestroy(t *testing.T) {
	for _, damaged := range []bool{true, false} {
		for _, at := range []string{"no folder", "another folder", "the workspace", "the instance"} {
			t.Run(fmt.Sprintf("damaged %v, %s", damaged, at), func(t *testing.T) {
				vetHome(t, "ffffffff")
				root := destroyTestSetup(t, []string{"alpha", "beta"})
				inst := filepath.Join(root, "alpha")
				mapNamedSession(t, root, ownerSID, inst, "one")
				mapNamedSession(t, root, besideID, inst, "beside")
				launchedFor(t, root, besideID)
				record := filepath.Join(workspace.SessionsDir(root), besideID+".json")
				want := besideID + ".json is damaged"
				if damaged {
					writeTestFile(t, record, `{"session_id":`)
				} else {
					want = "session " + besideID + " was started for this instance"
					if err := os.Remove(record); err != nil {
						t.Fatal(err)
					}
				}
				cwd := map[string]string{"another folder": "/", "the workspace": root, "the instance": inst}[at]
				installListingFake(t, &listingFake{rows: []removalpass.ClaudeSessionRow{{ID: besideID[:8], SessionID: besideID, Cwd: cwd}}})
				chdirTo(t, root)
				stderr := quietDestroyCmd()
				setDestroyFlags(t, false, true, "testws")
				err := runDestroy(destroyCmd, nil)
				if said := fmt.Sprint(stderr, err); err == nil || !strings.Contains(said, want) {
					t.Errorf("destroy --workspace: %v, want a refusal naming %q:\n%s", err, want, said)
				}
				assertInstancesExist(t, root, "alpha", "beta")
			})
		}
	}
}
