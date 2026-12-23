package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// newDestroyedNoticeFixture is newResumeNoticeFixture's worker with its
// instance destroyed: the record went with it, the root copy holds one
// change the session hasn't been told of, and resume provisions a minimal
// instance in its place. The order the restore and the notice's rewrites
// run in is logged to *order.
func newDestroyedNoticeFixture(t *testing.T) (*retaskFixture, *[]string) {
	t.Helper()
	rf := newResumeNoticeFixture(t)
	if err := os.RemoveAll(rf.instancePath()); err != nil {
		t.Fatal(err)
	}
	order := &[]string{}
	prevProvision, prevDestroy := provisionInstanceNamedFunc, destroyInstanceFunc
	prevRestore, prevRewrite := restoreAuthorityRecordFunc, rewriteAuthorityRecordFunc
	provisionInstanceNamedFunc = func(_ context.Context, root, name string) (provisionResult, error) {
		*order = append(*order, "provision")
		path := filepath.Join(root, name)
		if err := writeMinimalInstanceState(path); err != nil {
			return provisionResult{}, err
		}
		return provisionResult{Name: name, Path: path}, nil
	}
	destroyInstanceFunc = func(path string) error {
		*order = append(*order, "destroy")
		return os.RemoveAll(path)
	}
	restoreAuthorityRecordFunc = func(root, inst, id string) (bool, error) {
		*order = append(*order, "restore")
		return prevRestore(root, inst, id)
	}
	rewriteAuthorityRecordFunc = func(root, inst, id string, change func(*authority.Record) error) error {
		*order = append(*order, "rewrite")
		return prevRewrite(root, inst, id, change)
	}
	t.Cleanup(func() {
		provisionInstanceNamedFunc, destroyInstanceFunc = prevProvision, prevDestroy
		restoreAuthorityRecordFunc, rewriteAuthorityRecordFunc = prevRestore, prevRewrite
	})
	return rf, order
}

func rootCopyNoticed(t *testing.T, rf *retaskFixture) int {
	t.Helper()
	cp, found, err := workspace.ReadAuthorityCopy(rf.root, resumeTestDispatchID)
	if err != nil || !found || cp.Change == nil {
		t.Fatalf("root copy: found %v, err %v", found, err)
	}
	return cp.Change.Noticed
}

// Resume of a destroyed instance writes the record back from the root copy
// before its notice step, so the notice goes ahead of the prompt once and
// noticed advances in both copies, which end byte-identical.
func TestResumeRestoresTheAuthorityRecordBeforeTheNotice(t *testing.T) {
	rf, order := newDestroyedNoticeFixture(t)
	_, stderr, err := runResumeCmd(t, resumeTestInstance, resumeNoticePrompt)
	if err != nil {
		t.Fatalf("resume: %v\nstderr:\n%s", err, stderr)
	}
	if got := strings.Join(*order, ","); got != "provision,restore,rewrite" {
		t.Errorf("order = %s, want provision,restore,rewrite", got)
	}
	notice, rest, ok := strings.Cut(lastResumePrompt(t, rf.resumeFixture, 0), "\n\n"+resumeNoticePrompt)
	if !ok || rest != "" || !isNotice(notice) {
		t.Errorf("the resume didn't carry the notice ahead of its prompt")
	}
	if n := noticed(t, rf); n != 1 {
		t.Errorf("noticed = %d after the resume, want 1", n)
	}
	cp, err := os.ReadFile(workspace.AuthorityCopyPath(rf.root, resumeTestDispatchID))
	if err != nil {
		t.Fatal(err)
	}
	in, err := os.ReadFile(workspace.AuthorityRecordPath(rf.instancePath()))
	if err != nil {
		t.Fatal(err)
	}
	if string(cp) != string(in) {
		t.Errorf("the restored instance copy differs from the root copy")
	}
	if strings.Contains(stderr, "wasn't restored") {
		t.Errorf("a clean restore warned:\n%s", stderr)
	}
}

// A launch that fails after the restore puts noticed back in the root copy
// before the rollback destroys the restored instance, so the notice stays
// pending for the next wake.
func TestResumeRestoreLeavesTheNoticePendingOnAFailedLaunch(t *testing.T) {
	rf, order := newDestroyedNoticeFixture(t)
	prev := resumeLaunchFunc
	resumeLaunchFunc = func(context.Context, string, []string, string, []string) error {
		return errors.New("the launcher exited 1")
	}
	t.Cleanup(func() { resumeLaunchFunc = prev })

	if _, _, err := runResumeCmd(t, resumeTestInstance, resumeNoticePrompt); err == nil {
		t.Fatal("resume succeeded with a failing launch")
	}
	if n := rootCopyNoticed(t, rf); n != 0 {
		t.Errorf("noticed = %d in the root copy after a failed launch, want 0", n)
	}
	if got := strings.Join(*order, ","); got != "provision,restore,rewrite,rewrite,destroy" {
		t.Errorf("order = %s, want the notice put back before the rollback", got)
	}
}

// A root copy that can't be used restores nothing: one warning names the
// dispatch, no instance record is written, and the resume goes ahead.
func TestResumeWithAMalformedRootCopyWarnsAndRestoresNothing(t *testing.T) {
	for _, tc := range []struct{ name, data string }{
		{"malformed", "{not a record"},
		{"later version", `{"schema": "niwa.authority.record/v2", "dispatch_id": "` + resumeTestDispatchID + `"}` + "\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rf, _ := newDestroyedNoticeFixture(t)
			if err := os.WriteFile(workspace.AuthorityCopyPath(rf.root, resumeTestDispatchID), []byte(tc.data), 0o600); err != nil {
				t.Fatal(err)
			}
			_, stderr, err := runResumeCmd(t, resumeTestInstance, resumeNoticePrompt)
			if err != nil {
				t.Fatalf("resume refused: %v\nstderr:\n%s", err, stderr)
			}
			want := "the authority record of dispatch " + resumeTestDispatchID + " wasn't restored"
			if n := strings.Count(stderr, want); n != 1 {
				t.Errorf("stderr carries the warning %d times, want 1:\n%s", n, stderr)
			}
			if _, err := os.Lstat(workspace.AuthorityRecordPath(rf.instancePath())); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("an instance record was written (stat err %v)", err)
			}
			if got := lastResumePrompt(t, rf.resumeFixture, 0); got != resumeNoticePrompt {
				t.Errorf("the resume carried %q, want the prompt alone", got)
			}
		})
	}
}

// A dispatch with no root copy gets no record and no warning.
func TestResumeWithNoRootCopyRestoresNothingQuietly(t *testing.T) {
	rf, _ := newDestroyedNoticeFixture(t)
	if err := os.Remove(workspace.AuthorityCopyPath(rf.root, resumeTestDispatchID)); err != nil {
		t.Fatal(err)
	}
	_, stderr, err := runResumeCmd(t, resumeTestInstance, resumeNoticePrompt)
	if err != nil {
		t.Fatalf("resume: %v\nstderr:\n%s", err, stderr)
	}
	if strings.Contains(stderr, "authority record") {
		t.Errorf("a dispatch with no copy warned:\n%s", stderr)
	}
	if _, err := os.Lstat(workspace.AuthorityRecordPath(rf.instancePath())); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("an instance record was written (stat err %v)", err)
	}
}
