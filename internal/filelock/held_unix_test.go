//go:build unix

package filelock

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

// takers are the calls that refuse a held lock with a *HeldError.
var takers = map[string]func(path string) error{
	"TryFileLock": func(path string) error {
		_, err := TryFileLock(path, "loser")
		return err
	},
	"TryFileLockShared": func(path string) error {
		_, err := TryFileLockShared(path)
		return err
	},
	"WaitFileLock": func(path string) error {
		_, err := WaitFileLock(context.Background(), path, "loser", time.Millisecond)
		return err
	},
}

func TestHeldError_CarriesTheHolderLine(t *testing.T) {
	long := strings.Repeat("x", lockHolderMax+40)
	cases := map[string]struct {
		file, holder, line string
	}{
		"plain":   {"other (pid 12)\n", "other (pid 12)", "other (pid 12)"},
		"none":    {"", "another niwa command", ""},
		"control": {"a\x1b[2J\x07b\u202e\xff\nsecond\n", "a[2Jb", "a\x1b[2J\x07b\u202e\xff"},
		"long":    {long + "\n", long[:lockHolderMax], long[:lockHolderMax]},
	}
	for name, tc := range cases {
		for taker, take := range takers {
			t.Run(name+"/"+taker, func(t *testing.T) {
				path := lockFixture(t)
				if err := os.WriteFile(path, []byte(tc.file), 0o600); err != nil {
					t.Fatal(err)
				}
				rawFlock(t, path)

				err := take(path)
				if !errors.Is(err, ErrLockHeld) {
					t.Fatalf("error = %v, want ErrLockHeld", err)
				}
				var held *HeldError
				if !errors.As(err, &held) {
					t.Fatalf("error = %#v, want a *HeldError", err)
				}
				if held.Holder != tc.holder || held.Line != tc.line {
					t.Errorf("held = %q, %q, want %q, %q", held.Holder, held.Line, tc.holder, tc.line)
				}
				want := "lock is held by " + tc.holder
				if taker == "WaitFileLock" {
					want += " after waiting 1ms"
				}
				if err.Error() != want {
					t.Errorf("message = %q, want %q", err, want)
				}
			})
		}
	}
}

func TestProbeFileLock_NamesTheCleanedHolder(t *testing.T) {
	path := lockFixture(t)
	if err := os.WriteFile(path, []byte("a\x1bb\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	rawFlock(t, path)
	held, holder, err := ProbeFileLock(path)
	if err != nil || !held || holder != "ab" {
		t.Fatalf("ProbeFileLock = %v, %q, %v, want held by \"ab\"", held, holder, err)
	}
}
