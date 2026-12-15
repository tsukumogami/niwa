package watch

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

func TestWaitingKey(t *testing.T) {
	if got := WaitingKey(SourceGitHub, "acme/widget#7"); got != "github|acme/widget#7" {
		t.Fatalf("WaitingKey = %q", got)
	}
}

func TestPause_MissingFileIsNotPaused(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	p, err := LoadPause(home, root)
	if err != nil || p != nil {
		t.Fatalf("LoadPause = %+v, %v; want nil, nil", p, err)
	}
	if err := ClearPause(home, root); err != nil {
		t.Fatalf("ClearPause on a missing file: %v", err)
	}
}

func TestPause_SaveLoadClear(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	want := Pause{Since: "2026-12-14T10:00:00Z", Waiting: map[string]WaitingItem{
		"github|a/x#1": {Kind: WaitingNew, LastSeen: "2026-12-14T10:05:00Z"},
	}}
	if err := SavePause(home, root, want); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(PausePath(home, root))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("pause file mode %v, want 0600", info.Mode().Perm())
	}
	got, err := LoadPause(home, root)
	if err != nil {
		t.Fatal(err)
	}
	if got.Since != want.Since || len(got.Waiting) != 1 || got.Waiting["github|a/x#1"].Kind != WaitingNew {
		t.Fatalf("loaded %+v", got)
	}
	if err := ClearPause(home, root); err != nil {
		t.Fatal(err)
	}
	if p, err := LoadPause(home, root); err != nil || p != nil {
		t.Fatalf("after clear: %+v, %v", p, err)
	}
}

func TestPause_UnparsableFileNamesItsPath(t *testing.T) {
	for name, body := range map[string]string{
		"not json":  "{not json",
		"bad since": `{"paused_since":"yesterday","waiting":{}}`,
	} {
		t.Run(name, func(t *testing.T) {
			home, root := t.TempDir(), t.TempDir()
			if err := SavePause(home, root, Pause{Since: "2026-12-14T10:00:00Z"}); err != nil {
				t.Fatal(err)
			}
			path := PausePath(home, root)
			if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			_, err := LoadPause(home, root)
			var pe *PauseError
			if !errors.As(err, &pe) || !strings.Contains(err.Error(), path) {
				t.Fatalf("LoadPause error = %v; want a PauseError naming %s", err, path)
			}
		})
	}
}

func TestPause_ObserveKeysByIdentityAndDropsUnpolled(t *testing.T) {
	p := &Pause{Since: "2026-12-14T10:00:00Z"}
	polled := map[string]bool{"github|a/x#1": true, "github|a/x#2": true}
	seen := []Seen{{Key: "github|a/x#1", Kind: WaitingNew}, {Key: "github|a/x#2", Kind: WaitingUpdate, Head: "abc"}}
	now := time.Date(2026, 12, 14, 11, 0, 0, 0, time.UTC)
	for i := 0; i < 3; i++ {
		p.Observe(seen, polled, now.Add(time.Duration(i)*time.Minute))
	}
	if len(p.Waiting) != 2 {
		t.Fatalf("three passes over the same two requests left %d waiting", len(p.Waiting))
	}
	if got := p.Waiting["github|a/x#2"].LastSeen; got != "2026-12-14T11:02:00Z" {
		t.Fatalf("last_seen %q", got)
	}

	// #2 closed: the poll no longer returns it.
	p.Observe(seen[:1], map[string]bool{"github|a/x#1": true}, now.Add(time.Hour))
	if _, ok := p.Waiting["github|a/x#2"]; ok || len(p.Waiting) != 1 {
		t.Fatalf("a request the poll no longer returns stayed: %+v", p.Waiting)
	}
}

func TestPause_ObserveCapsDroppingLeastRecentlySeen(t *testing.T) {
	p := &Pause{Since: "2026-12-14T10:00:00Z", Waiting: map[string]WaitingItem{}}
	polled := map[string]bool{}
	for i := 0; i < MaxWaiting; i++ {
		k := fmt.Sprintf("github|a/x#%d", i)
		polled[k] = true
		p.Waiting[k] = WaitingItem{Kind: WaitingNew, LastSeen: "2026-12-14T10:00:00Z"}
	}
	// One entry refreshed later, and a new one arriving: the cap drops one of
	// the oldest, never the refreshed or the new one.
	polled["github|a/x#new"] = true
	p.Observe([]Seen{{Key: "github|a/x#0", Kind: WaitingNew}, {Key: "github|a/x#new", Kind: WaitingNew}}, polled, time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC))
	if len(p.Waiting) != MaxWaiting || !p.Truncated {
		t.Fatalf("len %d truncated %v", len(p.Waiting), p.Truncated)
	}
	for _, k := range []string{"github|a/x#0", "github|a/x#new"} {
		if _, ok := p.Waiting[k]; !ok {
			t.Fatalf("%s was dropped", k)
		}
	}
}

func TestCountArrivals(t *testing.T) {
	p := &Pause{Waiting: map[string]WaitingItem{
		"github|a/x#1": {Kind: WaitingNew},                 // never staged
		"github|a/x#2": {Kind: WaitingUpdate, Head: "new"}, // staged at an older head
		"github|a/x#3": {Kind: WaitingUpdate, Head: "cur"}, // staged at the head seen
	}}
	recs := []StagedRecord{
		{Owner: "a", Repo: "x", Number: 2, DispatchedSHA: "old"},
		{Owner: "a", Repo: "x", Number: 3, DispatchedSHA: "cur"},
	}
	a := CountArrivals(p, recs)
	if a.New != 1 || a.Updates != 1 || a.Total() != 2 {
		t.Fatalf("CountArrivals = %+v", a)
	}
}

// A document record carries its head in Commit, so a waiting document staged
// at the commit the pass saw isn't counted, and one staged at another is an
// update.
func TestCountArrivals_Documents(t *testing.T) {
	same := StagedRecord{Kind: RecordKindDocument, Owner: "a", Repo: "x", Path: "docs/briefs/BRIEF-a.md", Commit: "cur"}
	moved := StagedRecord{Kind: RecordKindDocument, Owner: "a", Repo: "x", Path: "docs/briefs/BRIEF-b.md", Commit: "old"}
	p := &Pause{Waiting: map[string]WaitingItem{
		WaitingKey(SourceDocuments, RequestIdentity(same)):  {Kind: WaitingNew, Head: "cur"},
		WaitingKey(SourceDocuments, RequestIdentity(moved)): {Kind: WaitingNew, Head: "new"},
	}}
	a := CountArrivals(p, []StagedRecord{same, moved})
	if a.New != 0 || a.Updates != 1 {
		t.Fatalf("CountArrivals = %+v, want 0 new and 1 update", a)
	}
}
