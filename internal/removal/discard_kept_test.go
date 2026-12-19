package removal

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/diskspace"
)

// A due discarded/ part that doesn't match entry.json stays and is reported,
// by a pass and by both clears, as files/ does: one with a file entry.json
// doesn't list, a file whose content changed, and one entry.json lists no
// file for.
func TestKeptRemovalHoldsADiscardedPartThatDoesNotMatch(t *testing.T) {
	for _, tc := range []struct {
		name  string
		want  string
		spoil func(t *testing.T, dir string)
	}{
		{"unlisted file", "holds extra.txt, which entry.json doesn't list", func(t *testing.T, dir string) {
			writeFile(t, filepath.Join(dir, "discarded", "extra.txt"), "extra\n")
		}},
		{"hash mismatch", "gone.log doesn't match entry.json (its SHA-256 differs)", func(t *testing.T, dir string) {
			writeFile(t, filepath.Join(dir, "discarded", "gone.log"), "x\n")
		}},
		{"no file listed", "entry.json lists no file for discarded/", func(t *testing.T, dir string) {
			rec := readEntry(t, dir)
			rec.Discarded = []KeptEntryFile{}
			b, err := json.Marshal(rec)
			if err != nil {
				t.Fatal(err)
			}
			writeFile(t, filepath.Join(dir, keptEntryName), string(b))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			k := testKeptSet(t)
			moved := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
			inst := keptInstance(t, map[string]string{"gone.log": "g\n"})
			dir, err := k.Move(context.Background(), KeptMove{Base: Base{Instance: inst}, Instance: "ws-1",
				Discarded: []string{"gone.log"}, Now: moved, Window: 24 * time.Hour})
			if err != nil {
				t.Fatal(err)
			}
			due := moved.Add(24 * time.Hour)
			tc.spoil(t, dir)
			name := "ws-1/" + filepath.Base(dir)
			for i, run := range []func() (KeptExpiry, error){
				func() (KeptExpiry, error) { return k.Expire(context.Background(), due.Add(time.Minute)) },
				func() (KeptExpiry, error) { return k.Expire(context.Background(), due.Add(48*time.Hour)) },
				func() (KeptExpiry, error) { return k.ClearDue(context.Background(), due.Add(72*time.Hour)) },
				func() (KeptExpiry, error) {
					return k.ClearNamed(context.Background(), moved, []string{name}, confirmedAt(t, k, moved))
				},
			} {
				res, err := run()
				if err != nil || len(res.Removed) != 0 {
					t.Fatalf("run %d removed %+v %v", i, res, err)
				}
				// The first pass only shows the part due.
				if i > 0 && (len(res.Held) != 1 || !strings.Contains(res.Held[0], tc.want)) {
					t.Fatalf("run %d held %+v, want %q", i, res.Held, tc.want)
				}
			}
			if _, err := os.Lstat(filepath.Join(dir, "discarded")); err != nil {
				t.Fatalf("discarded/ went: %v", err)
			}
			if got := readRemovals(t, k.LogPath); len(got) != 0 {
				t.Fatalf("logged %+v", got)
			}
		})
	}
}

// Discarded files count against the free-disk floor as named files do: a
// move that would take the volume under it moves nothing.
func TestKeptMoveDiskFloorCountsDiscardedFiles(t *testing.T) {
	prev := diskspace.Free
	t.Cleanup(func() { diskspace.Free = prev })
	const floor = 15 << 30
	k := testKeptSet(t)
	k.FloorBytes, k.FloorFrom = floor, "built-in default"
	inst := keptInstance(t, map[string]string{"gone.log": "0123456789"})
	m := KeptMove{Base: Base{Instance: inst}, Instance: "ws-1",
		Discarded: []string{"gone.log"}, Now: time.Now(), Window: time.Hour}

	diskspace.Free = func(string) (uint64, error) { return floor + 5, nil }
	var r *KeptRefusal
	if dir, err := k.Move(context.Background(), m); !errors.As(err, &r) || !strings.Contains(r.Evidence, "free-disk floor") || !strings.Contains(r.Evidence, "nothing was moved") {
		t.Fatalf("move %q %v; want it refused for the floor", dir, err)
	}
	if _, err := os.Lstat(filepath.Join(inst, "gone.log")); err != nil {
		t.Fatalf("the source left: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(k.Dir, "ws-1")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("an entry was made for the refused move: %v", err)
	}

	diskspace.Free = func(string) (uint64, error) { return floor + 1<<20, nil }
	if dir, err := k.Move(context.Background(), m); err != nil || dir == "" {
		t.Fatalf("move %q %v; want it to go ahead above the floor", dir, err)
	}
}
