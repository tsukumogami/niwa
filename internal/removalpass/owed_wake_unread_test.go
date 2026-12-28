package removalpass_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/testutil/fixturews"
	"github.com/tsukumogami/niwa/internal/workspace"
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
		{name: "not hidden by a transcript under the same id", setup: func(t *testing.T, c *cut) []string {
			c.folders(t)
			c.breakMapping(t, strayID, "{")
			return []string{"session " + strayID + ": its transcript can't be read: " + claudePath(c, "projects", "-another", strayID+".jsonl")}
		}, want: []string{"/" + strayID + ".json"}},
		{name: "every transcript of a session that also worked elsewhere", setup: func(t *testing.T, c *cut) []string {
			c.folders(t)
			c.stray(t)
			away := t.TempDir()
			c.inFolder(t, away, away)
			unreadable(t, claudePath(c, "projects", "-another", strayID+".jsonl"))
			unreadable(t, claudePath(c, "projects", "-third", strayID+".jsonl"))
			return nil
		}, want: []string{"/-another/", "/-third/"}},
		{name: "every transcript of the instance's other sessions", setup: func(t *testing.T, c *cut) []string {
			c.folders(t)
			c.stray(t)
			writeFile(t, claudePath(c, "jobs", strayID[:8], "state.json"), marshal(t, map[string]any{"sessionId": strayID, "cwd": c.w.Stopped.Dir}))
			c.remap(t, func(m *workspace.SessionMapping) { m.SessionID = newID })
			c.remapped(t, newID, midID)
			for _, id := range []string{newID, midID, c.w.Running.ID} {
				unreadable(t, claudePath(c, "projects", "-another", id+".jsonl"))
			}
			return nil
		}, want: []string{midID + ".jsonl", newID + ".jsonl"}},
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
		}, want: []string{"put it back with what it held, as an empty one can lose the wake: "}},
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

// unreadable puts a directory where the file at path would be.
func unreadable(t *testing.T, path string) {
	t.Helper()
	remove(t, path)
	if err := os.MkdirAll(path, 0o700); err != nil {
		t.Fatal(err)
	}
}

// remapped registers session id in the instance that session of is mapped to.
func (c *cut) remapped(t *testing.T, of, id string) {
	t.Helper()
	m, err := workspace.ReadSessionMapping(c.w.Root, of)
	if err != nil {
		t.Fatal(err)
	}
	m.SessionID = id
	if err := workspace.WriteSessionMapping(c.w.Root, m); err != nil {
		t.Fatal(err)
	}
}

const launchUnread = "a launch record can't be read"
