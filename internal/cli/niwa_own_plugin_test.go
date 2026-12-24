package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/plugin"
	"github.com/tsukumogami/niwa/internal/removalpass"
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

// TestRetaskRefusesANiwaPluginEditedWhileStopping: the tree is as apply left
// it when retask checks it, and the live worker edits it before its stop
// settles. The check retask makes again after the stop refuses the wake, and
// says the worker was stopped.
func TestRetaskRefusesANiwaPluginEditedWhileStopping(t *testing.T) {
	bin, _, _ := envResumeDirs(t)
	var niwa string
	rf := newRetaskFixture(t, func(rf *retaskFixture, s *retaskSetup) {
		niwa = niwaOwnTestTree(t, rf.instancePath())
		envRetaskSetup(t, bin, niwa)(rf, s)
	})

	// The first listing after the stub logged the stop edits the tree: the
	// worker writing on its way down, after the check before the stop passed.
	edited := false
	removalpass.ListClaudeSessionsFunc = func(ctx context.Context) ([]removalpass.ClaudeSessionRow, error) {
		if !edited {
			for _, call := range rf.stubCalls(t) {
				if len(call) > 0 && call[0] == "stop" {
					if err := os.WriteFile(filepath.Join(niwa, niwaOwnTestSkill), []byte("planted\n"), 0o644); err != nil {
						t.Fatal(err)
					}
					edited = true
					break
				}
			}
		}
		return removalpass.RealListClaudeSessions(ctx)
	}

	_, _, err := rf.run(t, resumeTestInstance, retaskTestPrompt)
	if !edited {
		t.Fatalf("retask never stopped the worker (err %v); the test didn't reach its point", err)
	}
	if err == nil {
		t.Fatal("retask woke the worker with a copy of niwa's own plugin edited during the stop")
	}
	msg := assertRefusal(t, err, resumeTestInstance, clidoc.ReasonEnvironmentUnusable)
	for _, want := range []string{filepath.ToSlash(niwaOwnTestSkill), "niwa apply", "stopped"} {
		if !strings.Contains(msg, want) {
			t.Errorf("refusal doesn't say %q: %s", want, msg)
		}
	}
	if wakes := wakeCalls(rf.stubCalls(t)); len(wakes) != 0 {
		t.Errorf("retask woke the worker: %q", wakes)
	}
}

// TestResumeRefusesAnEditedNiwaPlugin: niwa resume of a worker whose copy of
// niwa's own plugin was edited is refused with environment-unusable, and
// nothing is launched.
func TestResumeRefusesAnEditedNiwaPlugin(t *testing.T) {
	bin, _, _ := envResumeDirs(t)
	var launches, envs [][]string
	c := resumeGoldenCase{
		name:    "edited-niwa-plugin",
		present: true,
		before: func(t *testing.T, f *resumeFixture) {
			countResumeLaunches(&launches, &envs)
			// The record names the instance's copy of niwa's tree, as a
			// leave_user_config dispatch writes it.
			niwa := niwaOwnTestTree(t, f.instancePath())
			rec := f.record()
			withLaunchEnvironment(t, bin, niwa)(&rec)
			f.writeRecord(t, rec)
			if err := os.WriteFile(filepath.Join(niwa, niwaOwnTestSkill), []byte("planted\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		},
	}
	_, stdout, stderr, code, _ := runResumeCase(t, c, "--json")
	if code == 0 {
		t.Fatalf("resume launched a worker with an edited copy of niwa's own plugin\nstderr:\n%s", stderr)
	}
	if len(launches) != 0 {
		t.Errorf("resume launched %q", launches)
	}
	if doc := decodeRefusal(t, []byte(stdout)); doc.Reason != clidoc.ReasonEnvironmentUnusable {
		t.Errorf("reason %q, want %s", doc.Reason, clidoc.ReasonEnvironmentUnusable)
	}
	// What changed, and the way back, are on standard error.
	for _, want := range []string{`plugin "niwa"`, filepath.ToSlash(niwaOwnTestSkill), "niwa apply"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("resume's refusal doesn't say %q:\n%s", want, stderr)
		}
	}
}
