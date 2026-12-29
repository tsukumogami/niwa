package removalpass_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/sessionlist"
	"github.com/tsukumogami/niwa/internal/testutil/fixturews"
)

// inOwnFolder is a fixture workspace built inside this test's own temporary
// folder, with the fixture's environment as the process's. A pass that
// removes runs on nothing else, so it fails the test when the workspace or
// the home directory a pass would use is anywhere but there.
func inOwnFolder(t *testing.T) *fixturews.Workspace {
	t.Helper()
	own, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", own)
	w := fixturews.New(t)
	w.Use(t)
	// Claude Code has this folder wherever it has job entries, and a pass keeps
	// every instance without it.
	if err := os.MkdirAll(filepath.Join(w.Home, ".claude", "sessions"), 0o700); err != nil {
		t.Fatal(err)
	}
	for what, path := range map[string]string{
		"workspace": w.Root, "other workspace": w.Other, "home directory": os.Getenv("HOME"),
		"finished instance": w.Stopped.Dir, "needed instance": w.Running.Dir,
	} {
		at, err := filepath.EvalSymlinks(path)
		if err != nil {
			t.Fatal(err)
		}
		if rel, err := filepath.Rel(own, at); err != nil || !filepath.IsLocal(rel) || rel == "." {
			t.Fatalf("the %s is %s, outside the test's folder %s: nothing was run", what, at, own)
		}
	}
	return w
}

// claudeThatRemoves lists the fixture's sessions and, asked to remove the
// stopped one, takes its job directory and its row away as Claude Code does.
// It refuses everything else.
const claudeThatRemoves = `#!/bin/sh
here=$(dirname "$0")
echo "$*" >> "$here/claude.log"
case "$*" in
"agents --json --all") cat "$here/agents.json" ;;
"rm SHORT") rm -r "JOB" && mv "$here/agents-after.json" "$here/agents.json" ;;
*) exit 1 ;;
esac
`

// One acting pass, called with no command around it, removes the instance
// whose work is over and leaves the one a session still runs in untouched.
func TestRun_RemovesAFinishedUnitAndKeepsANeededOne(t *testing.T) {
	w := inOwnFolder(t)
	bin := filepath.Join(filepath.Dir(w.Home), "bin")
	short := w.Stopped.ID[:8]
	script := strings.NewReplacer("SHORT", short, "JOB", filepath.Dir(w.JobPath(w.Stopped))).Replace(claudeThatRemoves)
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	var rows, left []map[string]any
	listing, err := os.ReadFile(filepath.Join(bin, "agents.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(listing, &rows); err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if r["sessionId"] != w.Stopped.ID {
			left = append(left, r)
		}
	}
	if listing, err = json.Marshal(left); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "agents-after.json"), listing, 0o600); err != nil {
		t.Fatal(err)
	}
	needed, other := files(t, w.Running.Dir), files(t, w.Other)
	jobs, err := removal.ResolveJobsRoot(os.LookupEnv, w.Home)
	if err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	res, err := removalpass.Run(context.Background(), w.Root, removalpass.PassActAll, removalpass.PassScope{
		JobsDir: jobs, Now: time.Now(), Out: &out, Grace: &sessionlist.GraceWarning{Out: &out},
	})
	if err != nil {
		t.Fatalf("the pass failed: %v\n%s", err, &out)
	}
	if res.Reaped != 1 {
		t.Errorf("the pass removed %d instances, want 1: %+v\n%s", res.Reaped, res.Outcomes, &out)
	}
	if _, err := os.Lstat(w.Stopped.Dir); !os.IsNotExist(err) {
		t.Errorf("the finished instance is still there: %v", err)
	}
	if _, err := os.Lstat(fixturews.MappingPath(w.Stopped)); !os.IsNotExist(err) {
		t.Errorf("the finished instance's session record is still there: %v", err)
	}
	for what, c := range map[string]struct{ before, after map[string]string }{
		"needed instance": {needed, files(t, w.Running.Dir)}, "other workspace": {other, files(t, w.Other)},
	} {
		if !maps.Equal(c.before, c.after) {
			t.Errorf("the pass changed the %s: it held %v and holds %v", what, slices.Sorted(maps.Keys(c.before)), slices.Sorted(maps.Keys(c.after)))
		}
	}
	if _, err := os.Lstat(fixturews.MappingPath(w.Running)); err != nil {
		t.Errorf("the needed instance's session record: %v", err)
	}
	log, err := os.ReadFile(filepath.Join(bin, "claude.log"))
	if err != nil || strings.Count(string(log), "rm ") != 1 || !strings.Contains(string(log), "rm "+short+"\n") {
		t.Errorf("Claude Code was asked %q (%v), want one removal, of the finished session", log, err)
	}
}

// files is every file under dir with what it holds.
func files(t *testing.T, dir string) map[string]string {
	t.Helper()
	held := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		data, err := os.ReadFile(p)
		held[p] = string(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return held
}
