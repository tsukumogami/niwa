package workspace

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Issue 1209: provisioning records every file it left outside the
// repositories, a workspace setup script's output included, not only the
// pre-warmed settings file.

const setupToolRel = ".claude/bin/workflow-tool"
const setupToolBody = "#!/bin/sh\necho tool\n"

func writeInstanceFile(t *testing.T, inst, rel, body string) string {
	t.Helper()
	p := filepath.Join(inst, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// TestRecordProvisionedFiles_RecordsWhatProvisioningLeftOutsideRepositories:
// a setup script's tool under .claude and a loose file at the root are
// recorded, flagged provisioned, with their hash, size and time. A file in a
// repository, in a worktree (a .git file) and under .niwa is not.
func TestRecordProvisionedFiles_RecordsWhatProvisioningLeftOutsideRepositories(t *testing.T) {
	inst := provisionedInstance(t)
	tool := writeInstanceFile(t, inst, setupToolRel, setupToolBody)
	loose := writeInstanceFile(t, inst, "tools.lock", "v1\n")
	writeInstanceFile(t, inst, "public/app/.git/HEAD", "ref: refs/heads/main\n")
	inRepo := writeInstanceFile(t, inst, "public/app/notes.md", "in a repository\n")
	writeInstanceFile(t, inst, "wt/.git", "gitdir: /elsewhere\n")
	inWorktree := writeInstanceFile(t, inst, "wt/notes.md", "in a worktree\n")
	inNiwa := writeInstanceFile(t, inst, ".niwa/extra.json", "{}\n")

	if err := RecordProvisionedFiles(inst); err != nil {
		t.Fatalf("RecordProvisionedFiles: %v", err)
	}

	for _, p := range []string{tool, loose} {
		got := provisionedEntries(t, inst, p)
		if len(got) != 1 {
			t.Fatalf("%s: entries %+v; want one", p, got)
		}
		mf := got[0]
		data, _ := os.ReadFile(p)
		info, _ := os.Lstat(p)
		if !mf.Provisioned || mf.ContentHash != HashBytes(data) || mf.Stat == nil ||
			mf.Stat.Size != info.Size() || mf.Stat.MtimeNS != info.ModTime().UnixNano() {
			t.Errorf("%s: entry %+v; want provisioned with its hash, size and time", p, mf)
		}
	}
	for _, p := range []string{inRepo, inWorktree, inNiwa} {
		if got := provisionedEntries(t, inst, p); len(got) != 0 {
			t.Errorf("%s was recorded: %+v", p, got)
		}
	}
}

// TestRecordProvisionedFiles_LeavesAMatchingEntryAlone: a file the pipeline
// already records at its current bytes keeps its entry as it was, unflagged,
// so an apply goes on managing it.
func TestRecordProvisionedFiles_LeavesAMatchingEntryAlone(t *testing.T) {
	inst := provisionedInstance(t)
	p := writeInstanceFile(t, inst, "CLAUDE.md", "# context\n")
	if err := RecordManagedFile(inst, p, nil, false, []byte("# context\n")); err != nil {
		t.Fatal(err)
	}

	if err := RecordProvisionedFiles(inst); err != nil {
		t.Fatalf("RecordProvisionedFiles: %v", err)
	}
	got := provisionedEntries(t, inst, p)
	if len(got) != 1 || got[0].Provisioned || got[0].Stat != nil {
		t.Errorf("entries %+v; want the pipeline's one entry unchanged", got)
	}
}

// TestRecordProvisionedFiles_ALinkIsNotRecorded: a link outside the
// repositories is never recorded, whatever it points at.
func TestRecordProvisionedFiles_ALinkIsNotRecorded(t *testing.T) {
	inst := provisionedInstance(t)
	target := filepath.Join(t.TempDir(), "tool")
	if err := os.WriteFile(target, []byte(setupToolBody), 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(inst, filepath.FromSlash(setupToolRel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, p); err != nil {
		t.Fatal(err)
	}

	if err := RecordProvisionedFiles(inst); err != nil {
		t.Fatalf("RecordProvisionedFiles: %v", err)
	}
	if got := provisionedEntries(t, inst, p); len(got) != 0 {
		t.Errorf("a link was recorded: %+v", got)
	}
}

// TestRecordProvisionedFiles_ABoundThatRunsOutRecordsLessAndSaysSo: when the
// time bound runs out, the record stops, saves nothing it didn't vouch for,
// and the error says the record is incomplete, so the caller warns and the
// rule keeps the instance on every file left out.
func TestRecordProvisionedFiles_ABoundThatRunsOutRecordsLessAndSaysSo(t *testing.T) {
	inst := provisionedInstance(t)
	tool := writeInstanceFile(t, inst, setupToolRel, setupToolBody)
	prev := provisionedRecordBound
	provisionedRecordBound = -time.Second
	t.Cleanup(func() { provisionedRecordBound = prev })

	err := RecordProvisionedFiles(inst)
	if err == nil || !strings.Contains(err.Error(), "recording provisioned files: stopped after 0") {
		t.Fatalf("err %v; want the record reported stopped", err)
	}
	if got := provisionedEntries(t, inst, tool); len(got) != 0 {
		t.Errorf("a file past the bound was recorded: %+v", got)
	}
}

// An apply carries a provisioned setup-script file while it holds the
// recorded bytes, and never deletes it; once changed, the file stays as it
// is and loses its record.
func TestApplyProvisionedFiles_CarriesAnUnchangedSetupScriptFile(t *testing.T) {
	f := newTrustFixture(t)
	cfg := f.writeConfig(t, "")
	f.mustCreate(t, cfg)
	tool := writeInstanceFile(t, f.instanceRoot, setupToolRel, setupToolBody)
	if err := RecordProvisionedFiles(f.instanceRoot); err != nil {
		t.Fatal(err)
	}
	f.applier.PrewarmDeclaredPlugins = func(context.Context, string, *Reporter, bool) {}

	f.mustApply(t, cfg)
	assertFileHolds(t, tool, setupToolBody)
	mf, ok := provisionedEntry(t, f.instanceRoot, tool)
	if !ok || !mf.Provisioned || mf.ContentHash != HashBytes([]byte(setupToolBody)) {
		t.Fatalf("entry %+v (found %v); want the provisioning record carried", mf, ok)
	}

	const edited = "#!/bin/sh\necho edited\n"
	if err := os.WriteFile(tool, []byte(edited), 0o755); err != nil {
		t.Fatal(err)
	}
	f.mustApply(t, cfg)
	assertFileHolds(t, tool, edited)
	if mf, ok := provisionedEntry(t, f.instanceRoot, tool); ok {
		t.Errorf("the apply kept a record (%s) for a changed file", mf.ContentHash)
	}
}
