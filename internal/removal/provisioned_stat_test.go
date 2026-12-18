package removal

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Issue 1209: provisioning records each file it delivered outside the
// repositories with its hash, size and modification time. The outside check
// compares the size and time first and hashes only when both match, and a
// path a person asked to discard counts as disposable only as a regular
// file.

// withProvisioned rewrites the class fixture's instance.json so
// managed_files lists the fixture's CLAUDE.md and rel, recorded with the
// hash of body and with st as its size and time.
func withProvisioned(t *testing.T, f fixture, rel, body string, st managedStat) {
	t.Helper()
	sum := sha256.Sum256([]byte(body))
	claude := sha256.Sum256([]byte("# context\n"))
	entries := []map[string]any{
		{"path": filepath.Join(f.instance, "CLAUDE.md"), "hash": "sha256:" + hex.EncodeToString(claude[:])},
		{"path": filepath.Join(f.instance, filepath.FromSlash(rel)), "hash": "sha256:" + hex.EncodeToString(sum[:]), "provisioned": true, "stat": st},
	}
	state, err := json.Marshal(map[string]any{"managed_files": entries})
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(f.instance, ".niwa", "instance.json"), string(state))
}

// statOf is the size and time of the file at p.
func statOf(t *testing.T, p string) managedStat {
	t.Helper()
	info, err := os.Lstat(p)
	if err != nil {
		t.Fatal(err)
	}
	return managedStat{Size: info.Size(), MtimeNS: info.ModTime().UnixNano()}
}

const deliveredRel = ".claude/bin/workflow-tool"
const deliveredBody = "#!/bin/sh\necho tool\n"

// TestEvaluatePassesAProvisionedFileWhoseRecordMatches: size, time and
// hash all match the record, so the file is generated and the unit goes.
func TestEvaluatePassesAProvisionedFileWhoseRecordMatches(t *testing.T) {
	f := classFixture(t)
	p := filepath.Join(f.instance, filepath.FromSlash(deliveredRel))
	writeFile(t, p, deliveredBody)
	withProvisioned(t, f, deliveredRel, deliveredBody, statOf(t, p))

	v := Evaluate(context.Background(), f.unit(), classPolicy(t, f))
	if v.Kind != Reap {
		t.Fatalf("verdict %s %+v; want reap", v.Kind, v.Checks)
	}
	wantClass(t, v, deliveredRel, ClassGenerated, "")
}

// TestEvaluateKeepsAProvisionedFileWhoseTimeDiffers: the bytes are the
// recorded ones, but the time differs from the record's, so the first look
// refuses it without hashing and the file keeps the unit.
func TestEvaluateKeepsAProvisionedFileWhoseTimeDiffers(t *testing.T) {
	f := classFixture(t)
	p := filepath.Join(f.instance, filepath.FromSlash(deliveredRel))
	writeFile(t, p, deliveredBody)
	st := statOf(t, p)
	st.MtimeNS -= int64(time.Hour)
	withProvisioned(t, f, deliveredRel, deliveredBody, st)

	v := Evaluate(context.Background(), f.unit(), classPolicy(t, f))
	if v.Kind != Keep {
		t.Fatalf("verdict %s %+v; want keep", v.Kind, v.Checks)
	}
	wantClass(t, v, deliveredRel, ClassUnique, "")
}

// TestEvaluateKeepsAProvisionedFileEditedBehindItsRecordedStat: the file
// is changed to other bytes of the same size and its time is set back to
// the recorded one, so the first look matches. The hash still differs, and
// the file keeps the unit: a time set by hand never passes a file alone.
func TestEvaluateKeepsAProvisionedFileEditedBehindItsRecordedStat(t *testing.T) {
	f := classFixture(t)
	p := filepath.Join(f.instance, filepath.FromSlash(deliveredRel))
	writeFile(t, p, deliveredBody)
	st := statOf(t, p)
	withProvisioned(t, f, deliveredRel, deliveredBody, st)

	edited := []byte(deliveredBody)
	edited[len(edited)-2] = 'X'
	if err := os.WriteFile(p, edited, 0o644); err != nil {
		t.Fatal(err)
	}
	mt := time.Unix(0, st.MtimeNS)
	if err := os.Chtimes(p, mt, mt); err != nil {
		t.Fatal(err)
	}
	if got := statOf(t, p); got != st {
		t.Fatalf("the edit didn't keep the recorded size and time: %+v, want %+v", got, st)
	}

	v := Evaluate(context.Background(), f.unit(), classPolicy(t, f))
	if v.Kind != Keep {
		t.Fatalf("verdict %s %+v; want keep", v.Kind, v.Checks)
	}
	wantClass(t, v, deliveredRel, ClassUnique, "")
}

// TestEvaluateDisposesOfADiscardedRegularFile: a regular file at a path the
// person asked to discard is disposable, and the unit goes.
func TestEvaluateDisposesOfADiscardedRegularFile(t *testing.T) {
	f := classFixture(t)
	writeFile(t, filepath.Join(f.instance, "watch-review-draft.md"), "a draft\n")
	u := f.unit()
	u.Discarded = []string{"watch-review-draft.md"}

	v := Evaluate(context.Background(), u, classPolicy(t, f))
	if v.Kind != Reap {
		t.Fatalf("verdict %s %+v; want reap", v.Kind, v.Checks)
	}
	wantClass(t, v, "watch-review-draft.md", ClassDisposable, "")
}

// TestEvaluateKeepsALinkAtADiscardedPath: a link at the discarded path is
// not the file the person was told about. It is judged like any other path
// and keeps the unit.
func TestEvaluateKeepsALinkAtADiscardedPath(t *testing.T) {
	f := classFixture(t)
	target := filepath.Join(t.TempDir(), "notes.md")
	writeFile(t, target, "a note\n")
	symlink(t, target, filepath.Join(f.instance, "watch-review-draft.md"))
	u := f.unit()
	u.Discarded = []string{"watch-review-draft.md"}

	v := Evaluate(context.Background(), u, classPolicy(t, f))
	if v.Kind != Keep {
		t.Fatalf("verdict %s %+v; want keep", v.Kind, v.Checks)
	}
	wantClass(t, v, "watch-review-draft.md", ClassUnique, "")
}

// TestEvaluateKeepsADiscardedPathsNeighbours: naming one path discarded
// changes nothing for any other file.
func TestEvaluateKeepsADiscardedPathsNeighbours(t *testing.T) {
	f := classFixture(t)
	writeFile(t, filepath.Join(f.instance, "watch-review-draft.md"), "a draft\n")
	writeFile(t, filepath.Join(f.instance, "watch-review-draft.md.bak"), "a draft\n")
	u := f.unit()
	u.Discarded = []string{"watch-review-draft.md"}

	v := Evaluate(context.Background(), u, classPolicy(t, f))
	if v.Kind != Keep {
		t.Fatalf("verdict %s %+v; want keep", v.Kind, v.Checks)
	}
	wantClass(t, v, "watch-review-draft.md.bak", ClassUnique, "")
}

// TestEvaluateKeepsWhenTheOutsideWalkRunsOut: a walk cut short by its
// deadline never removes the unit, whatever the record says about the
// files it reached.
func TestEvaluateKeepsWhenTheOutsideWalkRunsOut(t *testing.T) {
	f := classFixture(t)
	p := filepath.Join(f.instance, filepath.FromSlash(deliveredRel))
	writeFile(t, p, deliveredBody)
	withProvisioned(t, f, deliveredRel, deliveredBody, statOf(t, p))
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()

	v := Evaluate(ctx, f.unit(), classPolicy(t, f))
	if v.Kind == Reap {
		t.Fatalf("verdict %s %+v; a walk past its deadline removed the unit", v.Kind, v.Checks)
	}
}
