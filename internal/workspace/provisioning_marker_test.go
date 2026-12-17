package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// killCreateAt makes the next create stop at step as a kill would, leaving
// everything it wrote in place.
func killCreateAt(t *testing.T, step string) {
	t.Helper()
	orig := createStepHook
	createStepHook = func(s string) error {
		if s == step {
			return errSimulatedKill
		}
		return nil
	}
	t.Cleanup(func() { createStepHook = orig })
}

func listedState(t *testing.T, workspaceRoot, name string) (string, bool) {
	t.Helper()
	recs, err := EnumerateInstanceRecords(workspaceRoot)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range recs {
		if r.Name == name {
			return r.State, true
		}
	}
	return "", false
}

// A create killed at any point after the marker is written lists as
// half-made, and what it wrote stays where it was.
func TestCreateWith_KilledCreateListsHalfMade(t *testing.T) {
	for _, step := range []string{createStepMarker, createStepGitignore, createStepClaimDropped, createStepClone, createStepBeforeReady} {
		t.Run(step, func(t *testing.T) {
			h := newSetupVerdictHarness(t, []string{"alpha"}, nil)
			killCreateAt(t, step)
			_, err := h.applier.CreateWith(context.Background(), h.cfg, h.niwaDir, h.workspaceRoot, h.instanceName, CreateOptions{})
			if !errors.Is(err, errSimulatedKill) {
				t.Fatalf("CreateWith err = %v, want the simulated kill", err)
			}
			state, ok := listedState(t, h.workspaceRoot, h.instanceName)
			if !ok {
				t.Fatalf("the killed create's instance is not listed")
			}
			if state != ListStateHalfMade {
				t.Errorf("state = %q, want %q", state, ListStateHalfMade)
			}
		})
	}
}

// The marker is on disk before the claim marker is dropped, so no moment
// leaves the directory claim-less and marker-less.
func TestCreateWith_MarkerPrecedesClaimDrop(t *testing.T) {
	h := newSetupVerdictHarness(t, []string{"alpha"}, nil)
	instanceRoot := filepath.Join(h.workspaceRoot, h.instanceName)
	var sawMarkerWithClaim, sawNoClaimWithMarker bool
	orig := createStepHook
	createStepHook = func(step string) error {
		_, claimErr := os.Stat(filepath.Join(instanceRoot, InstanceClaimMarker))
		st, loadErr := LoadState(instanceRoot)
		hasMarker := loadErr == nil && st.EffectiveLifecycle() == LifecycleProvisioning
		switch step {
		case createStepMarker:
			sawMarkerWithClaim = hasMarker
			// The marker goes in before .gitignore is written.
			if _, err := os.Stat(filepath.Join(instanceRoot, ".gitignore")); err == nil {
				t.Errorf(".gitignore already exists when the marker is written")
			}
		case createStepClaimDropped:
			sawNoClaimWithMarker = hasMarker && errors.Is(claimErr, os.ErrNotExist)
		}
		return nil
	}
	t.Cleanup(func() { createStepHook = orig })
	if _, err := h.applier.CreateWith(context.Background(), h.cfg, h.niwaDir, h.workspaceRoot, h.instanceName, CreateOptions{}); err != nil {
		t.Fatalf("CreateWith: %v", err)
	}
	if !sawMarkerWithClaim || !sawNoClaimWithMarker {
		t.Errorf("marker at marker step = %v, marker with claim dropped = %v; both want true", sawMarkerWithClaim, sawNoClaimWithMarker)
	}
	st, err := LoadState(instanceRoot)
	if err != nil || !st.IsReady() || st.Lifecycle != LifecycleReady {
		t.Errorf("final state = %+v, %v; want ready", st, err)
	}
	if state, _ := listedState(t, h.workspaceRoot, h.instanceName); state != "" {
		t.Errorf("a finished instance lists with state %q", state)
	}
}

// A create that fails without being killed leaves nothing behind.
func TestCreateWith_FailedCreateLeavesNothing(t *testing.T) {
	h := newSetupVerdictHarness(t, []string{"alpha"}, nil)
	boom := errors.New("boom")
	orig := createStepHook
	t.Cleanup(func() { createStepHook = orig })
	createStepHook = func(step string) error {
		if step == createStepBeforeReady {
			return boom
		}
		return nil
	}
	_, err := h.applier.CreateWith(context.Background(), h.cfg, h.niwaDir, h.workspaceRoot, h.instanceName, CreateOptions{})
	if err == nil {
		t.Fatal("CreateWith succeeded")
	}
	if _, statErr := os.Lstat(filepath.Join(h.workspaceRoot, h.instanceName)); statErr == nil {
		t.Errorf("a failed create left its instance directory behind")
	}
}

func TestSaveState_IsAtomic(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, StateDir), 0o755); err != nil {
		t.Fatal(err)
	}
	first := &InstanceState{SchemaVersion: SchemaVersion, InstanceName: "one", InstanceNumber: 1, Lifecycle: LifecycleReady}
	if err := SaveState(dir, first); err != nil {
		t.Fatal(err)
	}

	// A save that dies before the rename leaves the old marker whole.
	orig := saveStateBeforeRename
	saveStateBeforeRename = func(string) error { return errSimulatedKill }
	t.Cleanup(func() { saveStateBeforeRename = orig })
	second := &InstanceState{SchemaVersion: SchemaVersion, InstanceName: "two", InstanceNumber: 2}
	if err := SaveState(dir, second); err == nil {
		t.Fatal("SaveState succeeded despite the kill")
	}
	got, err := LoadState(dir)
	if err != nil || got.InstanceName != "one" {
		t.Fatalf("after a killed save the marker = %+v, %v; want the old one", got, err)
	}
	entries, _ := os.ReadDir(filepath.Join(dir, StateDir))
	var temps int
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), StateTempPrefix) {
			temps++
		}
	}
	if temps != 1 {
		t.Errorf("temp files after a killed save = %d, want 1", temps)
	}
}

func TestSaveState_SweepsStaleTemps(t *testing.T) {
	dir := t.TempDir()
	niwaDir := filepath.Join(dir, StateDir)
	if err := os.MkdirAll(niwaDir, 0o755); err != nil {
		t.Fatal(err)
	}
	stale := filepath.Join(niwaDir, StateTempPrefix+"old")
	fresh := filepath.Join(niwaDir, StateTempPrefix+"new")
	for _, p := range []string{stale, fresh} {
		if err := os.WriteFile(p, []byte("{"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(stale, old, old); err != nil {
		t.Fatal(err)
	}
	if err := SaveState(dir, &InstanceState{SchemaVersion: SchemaVersion, InstanceName: "x", InstanceNumber: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stale); err == nil {
		t.Errorf("the stale temp file survived the save")
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Errorf("a fresh temp file (maybe another save's) was removed: %v", err)
	}
}

// An instance.json that doesn't carry the lifecycle reads as ready, and an
// older reader's struct (without the field) reads a marker that does.
func TestLifecycleCompatibility(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, StateDir), 0o755); err != nil {
		t.Fatal(err)
	}
	old := `{"schema_version":1,"instance_name":"a","instance_number":1,"created":"2026-01-01T00:00:00Z","last_applied":"2026-01-01T00:00:00Z","repos":{}}`
	if err := os.WriteFile(filepath.Join(dir, StateDir, StateFile), []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	st, err := LoadState(dir)
	if err != nil || !st.IsReady() {
		t.Fatalf("a marker with no lifecycle: %+v, %v; want ready", st, err)
	}
	if err := MarkProvisioning(dir, time.Now()); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, StateDir, StateFile))
	if err != nil {
		t.Fatal(err)
	}
	var older struct {
		SchemaVersion int    `json:"schema_version"`
		InstanceName  string `json:"instance_name"`
	}
	// The literal is the version before the lifecycle field existed: the
	// field is optional, so the schema version doesn't move.
	if err := json.Unmarshal(data, &older); err != nil || older.SchemaVersion != 4 {
		t.Errorf("a reader without the field fails on the marker: %+v, %v", older, err)
	}
	if SchemaVersion != 4 {
		t.Errorf("SchemaVersion = %d, want 4: the lifecycle field must not bump it", SchemaVersion)
	}
}

// The prefix of the marker's temp files is the literal internal/removal
// matches as niwa's own; its test pins the same one.
func TestStateTempPrefixLiteral(t *testing.T) {
	if StateTempPrefix != "instance.json.tmp-" {
		t.Errorf("StateTempPrefix = %q, want instance.json.tmp-", StateTempPrefix)
	}
}

// A create killed inside the final ready save (after the temp file is
// written, before the rename) leaves the provisioning marker whole, and the
// instance lists as half-made.
func TestCreateWith_KilledInsideTheReadySaveListsHalfMade(t *testing.T) {
	h := newSetupVerdictHarness(t, []string{"alpha"}, nil)
	orig := saveStateBeforeRename
	saveStateBeforeRename = func(tmp string) error {
		data, err := os.ReadFile(tmp)
		if err == nil && strings.Contains(string(data), `"lifecycle": "ready"`) {
			return errSimulatedKill
		}
		return nil
	}
	t.Cleanup(func() { saveStateBeforeRename = orig })

	_, err := h.applier.CreateWith(context.Background(), h.cfg, h.niwaDir, h.workspaceRoot, h.instanceName, CreateOptions{})
	if !errors.Is(err, errSimulatedKill) {
		t.Fatalf("CreateWith err = %v, want the simulated kill", err)
	}
	if state, ok := listedState(t, h.workspaceRoot, h.instanceName); !ok || state != ListStateHalfMade {
		t.Errorf("listed = %v, state = %q; want half-made", ok, state)
	}
}

// A rename that fails leaves the previous marker whole and no temp behind.
func TestSaveState_FailedRenameKeepsThePreviousMarker(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, StateDir), 0o755); err != nil {
		t.Fatal(err)
	}
	first := &InstanceState{SchemaVersion: SchemaVersion, InstanceName: "one", InstanceNumber: 1, Lifecycle: LifecycleReady}
	if err := SaveState(dir, first); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(statePath(dir))
	if err != nil {
		t.Fatal(err)
	}

	orig := renameStateFile
	boom := errors.New("rename refused")
	renameStateFile = func(string, string) error { return boom }
	t.Cleanup(func() { renameStateFile = orig })

	second := &InstanceState{SchemaVersion: SchemaVersion, InstanceName: "two", InstanceNumber: 2}
	if err := SaveState(dir, second); err == nil {
		t.Fatal("SaveState succeeded though the rename failed")
	}
	after, err := os.ReadFile(statePath(dir))
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Errorf("a failed rename changed instance.json:\nbefore: %s\nafter: %s", before, after)
	}
	got, err := LoadState(dir)
	if err != nil || got.InstanceName != "one" {
		t.Fatalf("marker after the failed rename = %+v, %v; want the old one", got, err)
	}
	entries, _ := os.ReadDir(filepath.Join(dir, StateDir))
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), StateTempPrefix) {
			t.Errorf("a failed save left the temp file %s", e.Name())
		}
	}
}
