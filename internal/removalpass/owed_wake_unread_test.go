package removalpass_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/testutil/fixturews"
)

// What a look for owed wakes can stop at is named once for the whole workspace, each
// file by itself, less what the reasons somebody has already name.
func TestOwedWakesUnread(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, c *cut) (told []string)
		want  []string
	}{
		{name: "all of it can be read", setup: func(t *testing.T, c *cut) []string {
			c.folders(t)
			c.owe(t, c.w.Stopped.ID)
			return nil
		}},
		{name: "every record of a kind", setup: func(t *testing.T, c *cut) []string {
			c.folders(t)
			breakLaunch(t, c.w.Stopped)
			breakLaunch(t, c.w.Running)
			c.breakMapping(t, newID, "{")
			c.breakMapping(t, midID, "{}")
			return nil
		}, want: []string{launchUnread, launchUnread, midID + ".json", newID + ".json"}},
		{name: "not what a reason names", setup: func(t *testing.T, c *cut) []string {
			c.folders(t)
			c.breakMapping(t, newID, "{")
			c.breakMapping(t, midID, "{")
			return []string{"parsing session record " + newID + ".json: unexpected end"}
		}, want: []string{midID + ".json"}},
		{name: "every transcript with a broken line", setup: func(t *testing.T, c *cut) []string {
			c.folders(t)
			c.stray(t)
			c.brokenLine(t)
			writeFile(t, claudePath(c, "projects", "-another", strayID+".jsonl"), "{\n")
			return nil
		}, want: []string{"a line of its transcript doesn't parse", "a line of its transcript doesn't parse"}},
		{name: "a state file of a session in another workspace", setup: func(t *testing.T, c *cut) []string {
			c.folders(t)
			c.stray(t)
			away := t.TempDir()
			c.inFolder(t, away, away)
			writeFile(t, filepath.Join(observe.UnstickDir(c.w.Home), strayID+".json"), "{")
			return nil
		}},
		{name: "a state file of a session nothing places", setup: func(t *testing.T, c *cut) []string {
			c.folders(t)
			c.stray(t)
			writeFile(t, filepath.Join(observe.UnstickDir(c.w.Home), strayID+".json"), "{")
			return nil
		}, want: []string{strayID + ".json"}},
		{name: "a missing folder of Claude Code's", setup: func(t *testing.T, c *cut) []string {
			c.folders(t)
			c.stray(t)
			remove(t, claudePath(c, "sessions"))
			return nil
		}, want: []string{"/sessions"}},
		{name: "a missing folder that no wake depends on", setup: func(t *testing.T, c *cut) []string {
			c.folders(t)
			remove(t, claudePath(c, "sessions"))
			return nil
		}},
		{name: "a session store that can't be read", setup: func(t *testing.T, c *cut) []string {
			c.folders(t)
			store := filepath.Dir(fixturews.MappingPath(c.w.Stopped))
			remove(t, store)
			if err := os.WriteFile(store, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			return nil
		}, want: []string{"the session store can't be read"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := fixturews.New(t)
			w.Use(t)
			c := newCut(t, w)
			told := tc.setup(t, c)
			found := removalpass.OwedWakesUnread(w.Root, told)
			if len(found) != len(tc.want) {
				t.Fatalf("got %d reasons, want %d: %+v", len(found), len(tc.want), found)
			}
			seen := map[string]bool{}
			for i, it := range found {
				if !strings.Contains(it.Reason, tc.want[i]) {
					t.Errorf("reason %d is %q, want one with %q", i, it.Reason, tc.want[i])
				}
				if seen[it.Reason] {
					t.Errorf("%q comes twice", it.Reason)
				}
				seen[it.Reason] = true
			}
		})
	}
}

const launchUnread = "a launch record can't be read"
