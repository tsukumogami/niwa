package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/filelock"
)

// restoreFixture is a workspace root holding data as the root copy of
// rewriteDispatchID's record, and an instance with no record, as resume and
// reset leave one right after they provision it.
func restoreFixture(t *testing.T, data string) (string, string) {
	t.Helper()
	root := t.TempDir()
	inst := authorityInstance(t)
	if err := os.MkdirAll(filepath.Join(root, AuthorityCopyDirName), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(AuthorityCopyPath(root, rewriteDispatchID), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	return root, inst
}

func assertNoInstanceRecord(t *testing.T, inst string) {
	t.Helper()
	if _, err := os.Lstat(AuthorityRecordPath(inst)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("an instance record was written (stat err %v)", err)
	}
}

// The restored instance copy is the root copy's bytes, a member this build
// doesn't know at the top level and inside change included, and the root
// copy isn't touched.
func TestRestoreAuthorityRecord_CopiesTheRootCopyByteForByte(t *testing.T) {
	root, inst := restoreFixture(t, futureRecordFile)
	past := time.Now().Add(-time.Hour)
	copyPath := AuthorityCopyPath(root, rewriteDispatchID)
	if err := os.Chtimes(copyPath, past, past); err != nil {
		t.Fatal(err)
	}
	restored, err := RestoreAuthorityRecord(root, inst, rewriteDispatchID)
	if err != nil || !restored {
		t.Fatalf("restored = %v, err = %v; want true, nil", restored, err)
	}
	c, in := readBoth(t, root, inst)
	if in != futureRecordFile {
		t.Errorf("the instance copy differs from the root copy:\n%s", in)
	}
	if c != futureRecordFile {
		t.Errorf("the root copy was changed")
	}
	info, err := os.Stat(copyPath)
	if err != nil {
		t.Fatal(err)
	}
	if !info.ModTime().Equal(past) {
		t.Errorf("the root copy was rewritten")
	}
	if info, err := os.Stat(AuthorityRecordPath(inst)); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("instance record mode = %v (err %v), want 0600", info.Mode().Perm(), err)
	}
}

// A restore replaces whatever the recreated instance holds at the path.
func TestRestoreAuthorityRecord_ReplacesAStaleInstanceRecord(t *testing.T) {
	root, inst := restoreFixture(t, futureRecordFile)
	if err := os.WriteFile(AuthorityRecordPath(inst), []byte(goldenRecordFile), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := RestoreAuthorityRecord(root, inst, rewriteDispatchID); err != nil {
		t.Fatal(err)
	}
	if _, in := readBoth(t, root, inst); in != futureRecordFile {
		t.Errorf("the instance copy wasn't replaced by the root copy")
	}
}

// A dispatch with no root copy restores nothing, says nothing went wrong,
// and takes no lock: no copy directory or lock file appears.
func TestRestoreAuthorityRecord_NoCopyIsNotAnError(t *testing.T) {
	root := t.TempDir()
	inst := authorityInstance(t)
	restored, err := RestoreAuthorityRecord(root, inst, rewriteDispatchID)
	if err != nil || restored {
		t.Fatalf("restored = %v, err = %v; want false, nil", restored, err)
	}
	assertNoInstanceRecord(t, inst)
	if _, err := os.Lstat(filepath.Join(root, AuthorityCopyDirName)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the restore created the copy directory (stat err %v)", err)
	}
}

// Every copy that can't be used is an error and writes nothing: malformed,
// a later schema version, one naming another dispatch, a symlink.
func TestRestoreAuthorityRecord_UnusableCopies(t *testing.T) {
	other := `{"schema": "niwa.authority.record/v1", "record": true, "dispatch_id": "7f1d2c3b-9a8e-4d6c-b5a4-0e1f2a3b4c5d"}` + "\n"
	cases := []struct {
		name  string
		data  string
		check func(error) bool
	}{
		{"malformed", "{not json", func(err error) bool {
			var re *AuthorityRecordError
			return errors.As(err, &re) && re.Class == RecordClassMalformed
		}},
		{"later version", `{"schema": "niwa.authority.record/v2", "dispatch_id": "` + rewriteDispatchID + `"}` + "\n", func(err error) bool {
			return errors.Is(err, ErrNewerVersionRecord)
		}},
		{"another dispatch", other, func(err error) bool {
			var re *AuthorityRecordError
			return errors.As(err, &re) && re.Class == RecordClassMalformed
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root, inst := restoreFixture(t, tc.data)
			restored, err := RestoreAuthorityRecord(root, inst, rewriteDispatchID)
			if restored || !tc.check(err) {
				t.Fatalf("restored = %v, err = %v", restored, err)
			}
			assertNoInstanceRecord(t, inst)
		})
	}

	t.Run("symlink", func(t *testing.T) {
		root, inst := restoreFixture(t, futureRecordFile)
		target := filepath.Join(t.TempDir(), "elsewhere.json")
		if err := os.WriteFile(target, []byte(futureRecordFile), 0o600); err != nil {
			t.Fatal(err)
		}
		copyPath := AuthorityCopyPath(root, rewriteDispatchID)
		if err := os.Remove(copyPath); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, copyPath); err != nil {
			t.Fatal(err)
		}
		restored, err := RestoreAuthorityRecord(root, inst, rewriteDispatchID)
		var re *AuthorityRecordError
		if restored || !errors.As(err, &re) || re.Class != RecordClassSymlink {
			t.Fatalf("restored = %v, err = %v; want a symlink refusal", restored, err)
		}
		assertNoInstanceRecord(t, inst)
	})
}

// The restore waits on the same lock every rewrite holds, and gives up with
// ErrAuthorityRecordBusy, writing nothing.
func TestRestoreAuthorityRecord_HoldsTheRecordLock(t *testing.T) {
	root, inst := restoreFixture(t, futureRecordFile)
	release, err := filelock.WaitFileLock(t.Context(), AuthorityLockPath(root, rewriteDispatchID), "test", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	prev := authorityRecordLockWait
	authorityRecordLockWait = 50 * time.Millisecond
	defer func() { authorityRecordLockWait = prev }()
	restored, err := RestoreAuthorityRecord(root, inst, rewriteDispatchID)
	if restored || !errors.Is(err, ErrAuthorityRecordBusy) {
		t.Fatalf("restored = %v, err = %v; want ErrAuthorityRecordBusy", restored, err)
	}
	assertNoInstanceRecord(t, inst)
}
