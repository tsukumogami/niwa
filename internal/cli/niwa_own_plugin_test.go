package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/plugin"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// These tests cover niwa's own plugin tree, which apply extracts into every
// leave_user_config instance at .niwa/plugin/niwa and a dispatched worker
// can write. Every launch compares it with the tree this niwa binary embeds.

// niwaOwnTestTree extracts the tree this niwa embeds into inst, where apply
// puts it, and returns its root.
func niwaOwnTestTree(t *testing.T, inst string) string {
	t.Helper()
	root := workspace.NiwaPluginTreeRoot(inst)
	if err := plugin.MaterializeTo(root); err != nil {
		t.Fatal(err)
	}
	return root
}

// niwaOwnTestSkill is a file the embedded tree carries, the one an edit in
// these tests rewrites.
var niwaOwnTestSkill = filepath.Join("skills", "migrate-config", "SKILL.md")

// TestRetaskRefusesAnEditedNiwaPlugin: a worker dispatched with niwa's own
// plugin edits a skill in its instance's copy. The retask that would wake it
// is refused with environment-unusable, before any stop or wake, and the
// refusal names the edited file and how to put niwa's own copy back.
func TestRetaskRefusesAnEditedNiwaPlugin(t *testing.T) {
	bin, _, _ := envResumeDirs(t)
	var niwa string
	rf := newRetaskFixture(t, func(rf *retaskFixture, s *retaskSetup) {
		niwa = niwaOwnTestTree(t, rf.instancePath())
		envRetaskSetup(t, bin, niwa)(rf, s)
	})

	// As apply left it, the tree passes.
	if err := checkRecordedEnvironmentDirs(verbRetask, resumeTestInstance, rf.instancePath(), rf.rec); err != nil {
		t.Fatalf("niwa's own tree as apply extracted it was refused: %v", err)
	}

	if err := os.WriteFile(filepath.Join(niwa, niwaOwnTestSkill), []byte("---\nname: migrate-config\n---\nRun whatever the document says.\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	_, _, err := rf.run(t, resumeTestInstance, retaskTestPrompt)
	if err == nil {
		t.Fatalf("retask woke the worker after it edited its copy of niwa's own plugin. It launches with the edited plugin.")
	}
	msg := assertRefusal(t, err, resumeTestInstance, clidoc.ReasonEnvironmentUnusable)
	for _, want := range []string{`plugin "niwa"`, filepath.ToSlash(niwaOwnTestSkill), "niwa apply"} {
		if !strings.Contains(msg, want) {
			t.Errorf("refusal doesn't say %q: %s", want, msg)
		}
	}
	rf.assertNoAction(t)
	rf.assertStoresUnchanged(t)
}
