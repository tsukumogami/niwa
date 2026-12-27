package cli

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/workspace"
)

const stagedApplyCredential = "made-up-credential-7b30"

// newStagedApplyFixture is a workspace that declares the model credential, with
// a staged review and, beside it, an ordinary instance made by niwa create.
func newStagedApplyFixture(t *testing.T) (f *watchContinueFixture, ordinary string) {
	t.Helper()
	f = newFollowupFixture(t, true, func(_ *watchContinueFixture, s *watchContinueSetup) {
		s.BeforeApply = func(t *testing.T, inst string) {
			if err := markReviewInstance(io.Discard, inst); err != nil {
				t.Fatal(err)
			}
		}
	})
	appendWorkspaceConfig(t, f.root, "\n[claude.env.vars]\nANTHROPIC_API_KEY = \""+stagedApplyCredential+"\"\n")
	chdir(t, f.root)
	saved := createName
	t.Cleanup(func() { createName = saved })
	createName = "plain"
	cmd, _, errOut := newWatchCharCmd()
	cmd.SetContext(t.Context())
	if err := runCreate(cmd, nil); err != nil {
		t.Fatalf("create: %v\n%s", err, errOut)
	}
	createName = saved
	return f, filepath.Join(f.root, "test-ws+plain")
}

// applyFrom runs niwa apply from dir and returns what it told.
func applyFrom(t *testing.T, dir string, cascade bool) (string, error) {
	t.Helper()
	savedCascade, savedNoCascade := applyCascade, applyNoCascade
	defer func() { applyCascade, applyNoCascade = savedCascade, savedNoCascade }()
	applyCascade, applyNoCascade = cascade, false
	chdir(t, dir)
	var stderr bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(io.Discard)
	cmd.SetErr(&stderr)
	cmd.SetContext(t.Context())
	err := runApply(cmd, nil)
	return stderr.String(), err
}

// credentialIn reports whether any entry of tree holds the credential.
func credentialIn(tree map[string]string) bool {
	for _, entry := range tree {
		if strings.Contains(entry, stagedApplyCredential) {
			return true
		}
	}
	return false
}

// A cascading apply writes nothing into an instance niwa watch staged a session
// in, so the credential stays out of it and the session can still be opened and
// woken. The ordinary instance beside it gets its credential back.
func TestApplyCascadeLeavesAStagedInstance(t *testing.T) {
	f, ordinary := newStagedApplyFixture(t)
	settings := filepath.Join(ordinary, ".claude", "settings.json")
	if err := os.Remove(settings); err != nil {
		t.Fatalf("the ordinary instance has no settings file: %v", err)
	}
	before := retryFolderTree(t, f.inst)

	told, err := applyFrom(t, f.root, true)
	if err != nil {
		t.Fatalf("apply: %v\n%s", err, told)
	}
	for _, want := range []string{"left " + f.inst + " as it is", "none of this apply's changes to repositories, settings or environment", "niwa watch discard"} {
		if !strings.Contains(told, want) {
			t.Errorf("apply doesn't say %q:\n%s", want, told)
		}
	}
	after := retryFolderTree(t, f.inst)
	if changes := retryTreeChanges(before, after); len(changes) > 0 {
		t.Errorf("apply changed the staged instance: %v", changes)
	}
	if credentialIn(after) {
		t.Error("the staged instance holds the credential")
	}
	if data, err := os.ReadFile(settings); err != nil || !strings.Contains(string(data), stagedApplyCredential) {
		t.Errorf("the ordinary instance's settings lack the credential (err %v)", err)
	}

	if attached, err := openReviewForReal(t, f); err != nil || len(attached) != 1 {
		t.Errorf("open after the apply: attached %v, err %v", attached, err)
	}
	if out, _, err := f.run(t); err != nil || len(wakeCalls(f.calls(t))) != 1 {
		t.Errorf("wake after the apply: err %v, calls %q\n%s", err, f.calls(t), out)
	}
}

// The instance of a staged document session is left alone as a review's is: the
// stage marks both alike.
func TestApplyLeavesAStagedDocumentInstance(t *testing.T) {
	root, home := setupWatchCharEnv(t)
	fakes := installWatchCharFakes(t)
	stubWatchTrust(t, home, false)
	stubKotoVersion(t, "koto 0.49.0 (b37fa68 2026-12-13T19:20:57Z)")
	setReviewCallerEnv(t)
	s, _ := newTestDocumentSource(t, root, true)
	if _, err := stageOneDocument(t, s); err != nil {
		t.Fatal(err)
	}
	inst := fakes.provisioned.path
	if !workspace.IsReviewInstance(inst) {
		t.Fatal("the document session's instance isn't marked as one niwa watch staged")
	}
	appendWorkspaceConfig(t, root, "\n[claude.env.vars]\nANTHROPIC_API_KEY = \""+stagedApplyCredential+"\"\n")
	before := retryFolderTree(t, inst)

	told, err := applyFrom(t, root, true)
	if err != nil || !strings.Contains(told, "left "+inst+" as it is") {
		t.Errorf("cascade: err %v, told:\n%s", err, told)
	}
	if _, err := applyFrom(t, inst, false); err == nil || !strings.Contains(err.Error(), "niwa watch staged a session") {
		t.Errorf("apply in the instance: err = %v, want a refusal", err)
	}
	after := retryFolderTree(t, inst)
	if changes := retryTreeChanges(before, after); len(changes) > 0 || credentialIn(after) {
		t.Errorf("apply changed the instance: %v", changes)
	}
}

// An apply or a clone retry of the staged instance itself is refused, with what
// to do, and writes nothing. An apply in the ordinary one goes on as before.
func TestApplyInAStagedInstanceIsRefused(t *testing.T) {
	f, ordinary := newStagedApplyFixture(t)
	before := retryFolderTree(t, f.inst)
	check := func(what string, err error) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), "niwa watch staged a session") || !strings.Contains(err.Error(), "niwa watch discard") {
			t.Errorf("%s: err = %v, want a refusal that says what to do", what, err)
		}
		if changes := retryTreeChanges(before, retryFolderTree(t, f.inst)); len(changes) > 0 {
			t.Errorf("%s changed the staged instance: %v", what, changes)
		}
	}
	_, err := applyFrom(t, f.inst, false)
	check("apply", err)
	_, _, err = runRetryCapturing(t, "--workspace", f.root, filepath.Base(f.inst), "any")
	check("retry", err)
	if err != nil && !strings.HasSuffix(err.Error(), "("+clidoc.ReasonInstanceLocked+")") {
		t.Errorf("the retry's refusal has another reason: %v", err)
	}

	if told, err := applyFrom(t, ordinary, false); err != nil {
		t.Errorf("apply in the ordinary instance: %v\n%s", err, told)
	}
	if !credentialIn(retryFolderTree(t, ordinary)) {
		t.Error("the ordinary instance has no credential after its apply")
	}
}
