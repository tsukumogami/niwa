package cli

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// Nothing maps a session to a tombstone, and a session mapped while a unit
// is tombstoned is not the unit's: the pass's last session check reads the
// mappings that name the unit's original path before the first removal, the
// reap removes no Claude session, and its settlement deletes only the unit's
// own mapping.

const (
	lateOriginalSID  = "55555555-5555-4555-8555-555555555555"
	lateTombstoneSID = "66666666-6666-4666-8666-666666666666"
)

// removalpass.ClaudeOwners keeps only the mappings that name the instance's own path:
// one naming the instance's tombstone is ignored.
func TestTombstoneMapping_ClaudeOwnersIgnoresAMappingNamingATombstone(t *testing.T) {
	root := canonicalTempDir(t)
	inst := filepath.Join(root, "test-ws-pass")
	tomb := filepath.Join(root, workspace.TombstoneName("test-ws-pass", "0011aabb"))
	mappings := []workspace.SessionMapping{
		{SessionID: lateTombstoneSID, InstancePath: tomb},
		{SessionID: passSessionID, InstancePath: inst},
	}
	owners := removalpass.ClaudeOwners(mappings, []string{inst})
	if len(owners) != 1 || owners[0].SessionID != passSessionID {
		t.Fatalf("owners %+v; want only the mapping naming %s", owners, inst)
	}
}

// A mapping written for another session while the unit is being removed,
// after the last session check (here at the instance's removal), naming the
// instance's path, is left alone: the pass removes the unit with no claude rm
// and settles only the unit's mapping, and the late mapping is there
// afterwards. Claude Code lists the late session throughout; the unit's own
// session it no longer lists, so the unit isn't kept for it.
func TestTombstoneMapping_AMappingWrittenWhileTheUnitIsBeingRemovedIsLeftAlone(t *testing.T) {
	f := newPassFixture(t)
	lockTestHome(t)
	fake := &listingFake{rows: []removalpass.ClaudeSessionRow{
		{ID: lateOriginalSID[:8], SessionID: lateOriginalSID},
	}}
	installListingFake(t, fake)
	destroyed := realRemoval(t)
	var written bool
	prevRemove := removalpass.RemoveInstanceFunc
	removalpass.RemoveInstanceFunc = func(p *workspace.DestroyPlan, at string) error {
		if !written {
			written = true
			mapEphemeral(t, f.root, lateOriginalSID, f.inst, true)
		}
		return prevRemove(p, at)
	}
	t.Cleanup(func() { removalpass.RemoveInstanceFunc = prevRemove })

	res, err := runPass(context.Background(), f.root, removalpass.PassActAll, removalpass.PassScope{JobsDir: f.jobsDir, Now: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	if res.Reaped != 1 || len(*destroyed) != 1 {
		t.Fatalf("reaped %d, removed %v; want the unit removed\nstderr:\n%s", res.Reaped, *destroyed, f.stderr.String())
	}
	if !written {
		t.Fatal("the instance's removal never ran, so no late mapping was written")
	}
	if len(fake.removed) != 0 {
		t.Fatalf("the reap ran claude rm: %q", fake.removed)
	}
	if mappingExists(t, f.root, passSessionID) {
		t.Error("the unit's own mapping wasn't settled")
	}
	m, err := workspace.ReadSessionMapping(f.root, lateOriginalSID)
	if err != nil {
		t.Fatalf("the late mapping is gone: %v", err)
	}
	if m.InstancePath != f.inst {
		t.Errorf("the late mapping names %s; want %s", m.InstancePath, f.inst)
	}
	assertNoTombstone(t, f.root)
}
