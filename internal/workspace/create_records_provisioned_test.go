package workspace

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Issue 1156: niwa create provisioned .claude/settings.local.json (and
// whatever setup scripts wrote at the instance root) without recording it,
// so the removal rule kept a clean instance on it. Create itself now records
// what provisioning left outside the repositories, for every command that
// makes an instance.

// TestCreate_RecordsWhatProvisioningLeftOutsideTheRepositories: the files
// the plugin pre-warm and a setup script write during Create are in the
// instance's managed files when Create returns, flagged provisioned, with
// their hash, size and time.
func TestCreate_RecordsWhatProvisioningLeftOutsideTheRepositories(t *testing.T) {
	f := newTrustFixture(t)
	cfg := f.writeConfig(t, "")
	f.applier.PrewarmDeclaredPlugins = func(_ context.Context, root string, _ *Reporter, _ bool) {
		writeInstanceFile(t, root, ProvisionedLocalSettingsRel, provisionedSettingsBytes)
		writeInstanceFile(t, root, setupToolRel, setupToolBody)
	}

	f.mustCreate(t, cfg)

	for _, want := range []struct{ rel, body string }{
		{ProvisionedLocalSettingsRel, provisionedSettingsBytes},
		{setupToolRel, setupToolBody},
	} {
		rel, body := want.rel, want.body
		p := filepath.Join(f.instanceRoot, filepath.FromSlash(rel))
		got := provisionedEntries(t, f.instanceRoot, p)
		if len(got) != 1 {
			t.Fatalf("%s: entries %+v; want one", rel, got)
		}
		mf := got[0]
		info, err := os.Lstat(p)
		if err != nil {
			t.Fatal(err)
		}
		if !mf.Provisioned || mf.ContentHash != HashBytes([]byte(body)) || mf.Stat == nil ||
			mf.Stat.Size != info.Size() || mf.Stat.MtimeNS != info.ModTime().UnixNano() {
			t.Errorf("%s: entry %+v; want provisioned with its hash, size and time", rel, mf)
		}
	}
}

// TestCreate_AFileWrittenAfterCreateIsNotRecorded: Create records only what
// was there when provisioning finished. A file a caller writes after Create
// returns stays unrecorded, so the removal rule keeps the instance on it.
func TestCreate_AFileWrittenAfterCreateIsNotRecorded(t *testing.T) {
	f := newTrustFixture(t)
	cfg := f.writeConfig(t, "")
	f.applier.PrewarmDeclaredPlugins = func(context.Context, string, *Reporter, bool) {}

	f.mustCreate(t, cfg)
	later := writeInstanceFile(t, f.instanceRoot, "notes.md", "the person's notes\n")

	if got := provisionedEntries(t, f.instanceRoot, later); len(got) != 0 {
		t.Errorf("a file written after Create was recorded: %+v", got)
	}
}

// TestCreate_ARecordThatFailsWarnsAndCreateSucceeds: a record cut short
// doesn't fail the create. It warns that the removal rule will keep the
// instance on any file left unrecorded.
func TestCreate_ARecordThatFailsWarnsAndCreateSucceeds(t *testing.T) {
	f := newTrustFixture(t)
	cfg := f.writeConfig(t, "")
	f.applier.PrewarmDeclaredPlugins = func(_ context.Context, root string, _ *Reporter, _ bool) {
		writeInstanceFile(t, root, ProvisionedLocalSettingsRel, provisionedSettingsBytes)
	}
	prev := provisionedRecordBound
	provisionedRecordBound = 0
	t.Cleanup(func() { provisionedRecordBound = prev })

	out := f.mustCreate(t, cfg)

	for _, want := range []string{
		"warning: recording provisioned files: ",
		"; the removal rule will keep this instance on any file left unrecorded",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("create output lacks %q:\n%s", want, out)
		}
	}
	p := filepath.Join(f.instanceRoot, filepath.FromSlash(ProvisionedLocalSettingsRel))
	if got := provisionedEntries(t, f.instanceRoot, p); len(got) != 0 {
		t.Errorf("a record cut short still recorded %s: %+v", ProvisionedLocalSettingsRel, got)
	}
}
