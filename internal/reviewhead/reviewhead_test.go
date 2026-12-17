package reviewhead

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	headA = "1111111111111111111111111111111111111111"
	headB = "2222222222222222222222222222222222222222"
)

func setup(t *testing.T) (home, root string, created time.Time) {
	t.Helper()
	base := t.TempDir()
	return filepath.Join(base, "home"), filepath.Join(base, "ws"), time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
}

func TestLoadWithNoRecordIsNone(t *testing.T) {
	home, root, created := setup(t)
	heads, err := Load(home, root, "ws-1", created)
	if err != nil || heads != nil {
		t.Fatalf("Load = %v, %v; want none", heads, err)
	}
}

func TestAddAccumulatesHeadsOnce(t *testing.T) {
	home, root, created := setup(t)
	for _, c := range []string{headA, headB, headA} {
		if err := Add(home, root, "ws-1", created, Head{Repo: "pr-clone", Commit: c}); err != nil {
			t.Fatal(err)
		}
	}
	heads, err := Load(home, root, "ws-1", created)
	if err != nil {
		t.Fatal(err)
	}
	if len(heads) != 2 || heads[0].Commit != headA || heads[1].Commit != headB {
		t.Fatalf("heads %+v; want A then B once each", heads)
	}
	info, err := os.Stat(FilePath(home, root, "ws-1"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode %o, want 600", info.Mode().Perm())
	}
}

// A record a removed instance of the same name left, bound to an earlier
// creation time, isn't the new instance's.
func TestLoadIgnoresAnEarlierInstancesRecord(t *testing.T) {
	home, root, created := setup(t)
	if err := Add(home, root, "ws-1", created, Head{Repo: "pr-clone", Commit: headA}); err != nil {
		t.Fatal(err)
	}
	later := created.Add(time.Hour)
	heads, err := Load(home, root, "ws-1", later)
	if err != nil || heads != nil {
		t.Fatalf("Load = %v, %v; want none", heads, err)
	}
	if err := Add(home, root, "ws-1", later, Head{Repo: "pr-clone", Commit: headB}); err != nil {
		t.Fatal(err)
	}
	heads, err = Load(home, root, "ws-1", later)
	if err != nil || len(heads) != 1 || heads[0].Commit != headB {
		t.Fatalf("Load = %v, %v; want only the new head", heads, err)
	}
}

func TestLoadRefusesAnUnreadableRecord(t *testing.T) {
	home, root, created := setup(t)
	if err := Add(home, root, "ws-1", created, Head{Repo: "pr-clone", Commit: headA}); err != nil {
		t.Fatal(err)
	}
	p := FilePath(home, root, "ws-1")
	cases := map[string]func(){
		"mode":   func() { _ = os.Chmod(p, 0o644) },
		"parse":  func() { _ = os.WriteFile(p, []byte("{"), 0o600) },
		"schema": func() { _ = os.WriteFile(p, []byte(`{"schema":"x"}`), 0o600) },
	}
	for name, spoil := range cases {
		t.Run(name, func(t *testing.T) {
			if err := Add(home, root, "ws-1", created, Head{Repo: "pr-clone", Commit: headA}); err != nil && name == "mode" {
				t.Fatal(err)
			}
			spoil()
			_, err := Load(home, root, "ws-1", created)
			if !errors.Is(err, ErrUnreadable) || !strings.HasPrefix(err.Error(), "the review-head record can't be read: ") {
				t.Fatalf("Load error %v; want ErrUnreadable", err)
			}
			_ = os.Remove(p)
		})
	}
}

func TestLoadWithNoCreationTimeIsUnreadable(t *testing.T) {
	home, root, _ := setup(t)
	if _, err := Load(home, root, "ws-1", time.Time{}); !errors.Is(err, ErrUnreadable) {
		t.Fatalf("Load error %v; want ErrUnreadable", err)
	}
}

func TestAddRefusesABadHead(t *testing.T) {
	home, root, created := setup(t)
	for _, h := range []Head{{Repo: "pr-clone", Commit: "abc"}, {Repo: "", Commit: headA}, {Repo: "../x", Commit: headA}} {
		if err := Add(home, root, "ws-1", created, h); err == nil {
			t.Errorf("Add(%+v) succeeded; want refused", h)
		}
	}
}

func TestAddFailsWhenTheStoreCantBeWritten(t *testing.T) {
	home, root, created := setup(t)
	dir := filepath.Dir(FilePath(home, root, "ws-1"))
	if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Add(home, root, "ws-1", created, Head{Repo: "pr-clone", Commit: headA}); err == nil {
		t.Fatal("Add succeeded with the store a file")
	}
}

func TestRemoveDropsTheRecord(t *testing.T) {
	home, root, created := setup(t)
	if err := Add(home, root, "ws-1", created, Head{Repo: "pr-clone", Commit: headA}); err != nil {
		t.Fatal(err)
	}
	if err := Remove(home, root, "ws-1"); err != nil {
		t.Fatal(err)
	}
	if err := Remove(home, root, "ws-1"); err != nil {
		t.Fatalf("second Remove: %v", err)
	}
	if heads, err := Load(home, root, "ws-1", created); err != nil || heads != nil {
		t.Fatalf("Load after Remove = %v, %v", heads, err)
	}
}
