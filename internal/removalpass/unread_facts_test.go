package removalpass

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/removal"
)

// writerFunc is a function as the writer a facts read warns on.
type writerFunc func(p []byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

// A facts read a limit ended says which limit and how long it was.
func TestUnreadFactsNameTheLimitThatEndedTheRead(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".niwa"), 0o700); err != nil {
		t.Fatal(err)
	}
	limited, cancel := removal.WithLimit(context.Background(), time.Nanosecond, removal.LimitInstance)
	defer cancel()
	<-limited.Done()
	ctx := withStoreNote(limited)
	if _, read := UnitSessionFacts(ctx, root, filepath.Join(root, "unit"), t.TempDir(), time.Now(), nil); read {
		t.Fatal("the read went through; want it ended by its limit")
	}
	reason, limit := unreadFacts(ctx)
	if want := "reading its sessions' facts timed out: the checks of this instance have 1ns together"; reason != want || limit == nil {
		t.Errorf("reason %q, limit %v; want %q and the limit", reason, limit, want)
	}
}

// A session store that can't be read isn't put down to a limit, not even to
// one that runs out before the caller looks.
func TestUnreadFactsNameNoLimitWhenTheStoreCannotBeRead(t *testing.T) {
	const want = "its sessions' facts could not be read"
	for _, after := range []bool{false, true} {
		d := time.Hour
		if after {
			d = 3 * time.Second
		}
		limited, cancel := removal.WithLimit(context.Background(), d, removal.LimitInstance)
		defer cancel()
		ctx := withStoreNote(limited)
		root := t.TempDir() // no .niwa, so the store can't be read
		var said strings.Builder
		warn := writerFunc(func(p []byte) (int, error) {
			if after {
				<-limited.Done()
			}
			return said.Write(p)
		})
		if _, read := UnitSessionFacts(ctx, root, filepath.Join(root, "unit"), t.TempDir(), time.Now(), warn); read {
			t.Fatal("the read went through; want the store unreadable")
		}
		if !strings.Contains(said.String(), "can't be read") {
			t.Fatalf("the read warned %q; want the store named as unreadable", said.String())
		}
		if reason, limit := unreadFacts(ctx); reason != want || limit != nil {
			t.Errorf("limit run out %v: reason %q, limit %v; want %q and no limit", after, reason, limit, want)
		}
	}
}
