package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/watch"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// provisionedOnlyInstance makes an instance that holds nothing but a file
// recorded as provisioned, so the removal rule finds nothing of the user's
// in it, and checks the record is there.
func provisionedOnlyInstance(t *testing.T, root, name string) string {
	t.Helper()
	inst := makeReapInstance(t, root, name)
	writeTestFile(t, filepath.Join(inst, ".claude", "settings.local.json"), "{}\n")
	if err := workspace.RecordProvisionedFiles(inst); err != nil {
		t.Fatal(err)
	}
	requireProvisionedRecord(t, inst)
	return inst
}

func requireProvisionedRecord(t *testing.T, inst string) {
	t.Helper()
	state, err := workspace.LoadState(inst)
	if err != nil {
		t.Fatal(err)
	}
	for _, mf := range state.ManagedFiles {
		if mf.Provisioned && filepath.Base(mf.Path) == "settings.local.json" {
			return
		}
	}
	t.Fatalf("instance %s has no provisioned record of settings.local.json: %+v", inst, state.ManagedFiles)
}

func stageReviewFor(t *testing.T, root, inst string) {
	t.Helper()
	if err := watch.SaveStagedRecord(root, watch.StagedRecord{
		Handle: "watch-acme-widget-7", Owner: "acme", Repo: "widget", Number: 7, InstancePath: inst,
	}); err != nil {
		t.Fatal(err)
	}
}

// provisionedSessionID names the ended session an ephemeral mapping binds
// the provisioned-only instance to, so the reap takes it as a candidate.
const provisionedSessionID = "55555555-5555-4555-8555-555555555555"

func destroyedPath(destroyed []string, inst string) bool {
	for _, d := range destroyed {
		if filepath.Clean(d) == filepath.Clean(inst) {
			return true
		}
	}
	return false
}

// TestReap_AStagedReviewKeepsAnInstanceTheProvisionedRecordFreesForRemoval:
// an instance whose only file is recorded as provisioned, mapped to an ended
// session, is one the reap removes, as the control shows; a staged review
// record naming it keeps it.
func TestReap_AStagedReviewKeepsAnInstanceTheProvisionedRecordFreesForRemoval(t *testing.T) {
	const name = "test-ws+watch-acme-widget-7-0a1b2c3d"
	t.Run("control: no staged record, the reap removes it", func(t *testing.T) {
		f := newPassFixture(t)
		t.Setenv("HOME", filepath.Dir(f.jobsDir))
		t.Setenv("CLAUDE_CONFIG_DIR", "")
		inst := provisionedOnlyInstance(t, f.root, name)
		mapEphemeral(t, f.root, provisionedSessionID, inst, true)
		_, errOut, err := runReapCommand(t, f.root)
		if err != nil {
			t.Fatalf("reap: %v\n%s", err, errOut)
		}
		if !destroyedPath(*f.destroyed, inst) {
			_, statErr := os.Stat(inst)
			t.Fatalf("the reap kept an instance holding only provisioned files, so this test proves nothing (destroyed %v, stat %v):\n%s", *f.destroyed, statErr, errOut)
		}
	})
	t.Run("a staged record keeps it", func(t *testing.T) {
		f := newPassFixture(t)
		t.Setenv("HOME", filepath.Dir(f.jobsDir))
		t.Setenv("CLAUDE_CONFIG_DIR", "")
		inst := provisionedOnlyInstance(t, f.root, name)
		mapEphemeral(t, f.root, provisionedSessionID, inst, true)
		stageReviewFor(t, f.root, inst)
		_, errOut, err := runReapCommand(t, f.root)
		if err != nil {
			t.Fatalf("reap: %v\n%s", err, errOut)
		}
		if destroyedPath(*f.destroyed, inst) {
			t.Fatalf("the reap destroyed the staged review's instance:\n%s", errOut)
		}
		want := "niwa: kept " + name + ": it is the staged review for acme/widget#7 (handle watch-acme-widget-7)"
		if !strings.Contains(errOut, want) {
			t.Errorf("reap output doesn't name the staged review:\n%s\nwant a line containing %q", errOut, want)
		}
		requireProvisionedRecord(t, inst)
	})
}

// TestRetire_RefusesAStagedReviewWithAProvisionedRecord: niwa retire refuses
// a staged review's instance that carries the provisioned-file record, and
// writes no mark.
func TestRetire_RefusesAStagedReviewWithAProvisionedRecord(t *testing.T) {
	f := newRetireFixture(t, true)
	writeTestFile(t, filepath.Join(f.inst, ".claude", "settings.local.json"), "{}\n")
	if err := workspace.RecordProvisionedFiles(f.inst); err != nil {
		t.Fatal(err)
	}
	requireProvisionedRecord(t, f.inst)
	stageReviewFor(t, f.root, f.inst)
	doc, _ := f.refusal(t, "test-ws-pass")
	if doc.Reason != clidoc.ReasonNotDispatched || !strings.Contains(doc.Detail, "it is the staged review for acme/widget#7") {
		t.Errorf("refusal %+v; want not-dispatched naming the staged review", doc)
	}
	f.unmarked(t)
}
