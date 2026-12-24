package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/checkrun"
	"github.com/tsukumogami/niwa/internal/formatdef"
)

const (
	noteV1    = "formats/note/v1.schema.json"
	noteV2    = "formats/note/v2.schema.json"
	unlisted  = "formats/spare/v3.schema.json"
	indexFile = "formats/index.json"

	noteV1Body = `{"type": "object", "properties": {"text": {"type": "string"}}, "additionalProperties": false}` + "\n"
	editedBody = `{"type": "object", "properties": {"body": {"type": "string"}}, "additionalProperties": false}` + "\n"
	noteV1Line = `{"format": "note", "version": 1, "states": null, "file": "note/v1.schema.json", "status": "written"}`
	noteV2Line = `{"format": "note", "version": 2, "states": "note/v2", "file": "note/v2.schema.json", "status": "written"}`
)

func index(lines ...string) string {
	return `{"formats": [` + strings.Join(lines, ", ") + "]}\n"
}

// published is a clone whose last release, v1.1.0, holds one listed
// definition and one the index leaves out.
func published(t *testing.T) string {
	t.Helper()
	root := newClone(t, map[string]string{indexFile: index(noteV1Line), noteV1: noteV1Body, unlisted: "{}\n"})
	run(t, root, "tag", "v1.1.0")
	commit(t, root, nil)
	return root
}

func frozen(t *testing.T, root string) (status int, stdout, stderr string) {
	t.Helper()
	return runIn(t, root, "formats-frozen")
}

func TestAReleasedDefinitionIsFrozen(t *testing.T) {
	for name, c := range map[string]struct {
		changes map[string]string
		deleted string
		// want is what the check's error says, or "" for a pass.
		want []string
	}{
		"nothing changed":      {},
		"a definition edited":  {map[string]string{noteV1: editedBody}, "", []string{"note version 1: " + noteV1 + " was edited since v1.1.0"}},
		"a definition deleted": {nil, noteV1, []string{"note version 1: " + noteV1 + " was deleted since v1.1.0"}},
		// The index is what a definition is found by, but one it leaves out
		// was published all the same.
		"an unlisted definition edited":  {map[string]string{unlisted: "{ }\n"}, "", []string{"spare version 3: " + unlisted + " was edited"}},
		"an unlisted definition deleted": {nil, unlisted, []string{"spare version 3: " + unlisted + " was deleted"}},
		"an entry gone":                  {map[string]string{indexFile: index()}, "", []string{"note version 1: its entry is gone from " + indexFile}},
		"the index gone":                 {nil, indexFile, []string{"note version 1: its entry is gone from " + indexFile}},
		"what an entry states changed": {map[string]string{indexFile: index(strings.Replace(noteV1Line, "null", `"note/v1"`, 1))}, "",
			[]string{"note version 1: its entry in " + indexFile + " was changed"}},
		"a definition moved": {map[string]string{indexFile: index(strings.Replace(noteV1Line, "note/v1.schema.json", "note/one.schema.json", 1)), "formats/note/one.schema.json": noteV1Body}, noteV1,
			[]string{"note version 1: its entry in " + indexFile + " was changed", "note version 1: " + noteV1 + " was deleted"}},
		"a status changed":    {map[string]string{indexFile: index(strings.Replace(noteV1Line, "written", "read", 1))}, "", nil},
		"a new version added": {map[string]string{indexFile: index(noteV2Line, noteV1Line), noteV2: editedBody}, "", nil},
	} {
		root := published(t)
		if c.deleted != "" {
			run(t, root, "rm", "-q", c.deleted)
		}
		commit(t, root, c.changes)
		status, stdout, stderr := frozen(t, root)
		if len(c.want) == 0 {
			if status != 0 || stdout != "every definition v1.1.0 holds is as it was released (2)\n" || stderr != "" {
				t.Errorf("%s: the check exited %d and printed %q and\n%s", name, status, stdout, stderr)
			}
			continue
		}
		if status != 1 || stdout != "" || strings.Count(stderr, "\n") != len(c.want) {
			t.Errorf("%s: the check exited %d and printed %q and\n%s", name, status, stdout, stderr)
		}
		for _, want := range c.want {
			if !strings.Contains(stderr, want) {
				t.Errorf("%s: the check printed\n%s\nwant %q", name, stderr, want)
			}
		}
	}
}

// A writer changed together with the old version's definition leaves files
// that match, so the format check passes. This is the check that catches it.
// The writer and the format are stand-ins, since no test may edit niwa's own.
func TestAWriterChangedWithItsDefinition(t *testing.T) {
	type note struct {
		Text string `json:"text,omitempty"`
		Body string `json:"body,omitempty"`
	}
	matches := func(root string, n note) bool {
		t.Helper()
		x, err := formatdef.ReadIndex(os.DirFS(filepath.Join(root, "formats")))
		if err != nil {
			t.Fatal(err)
		}
		file, err := json.Marshal(n)
		if err != nil {
			t.Fatal(err)
		}
		_, err = x.Check("note", file)
		return err == nil
	}
	root := published(t)
	if !matches(root, note{Text: "x"}) || matches(root, note{Body: "x"}) {
		t.Fatal("the released definition doesn't tell the two writers apart")
	}
	commit(t, root, map[string]string{noteV1: editedBody})
	if !matches(root, note{Body: "x"}) {
		t.Error("the changed writer's file doesn't match the changed definition")
	}
	if status, _, stderr := frozen(t, root); status != 1 || !strings.Contains(stderr, "note version 1: "+noteV1+" was edited") {
		t.Errorf("the check exited %d and printed\n%s", status, stderr)
	}
}

func TestWithNothingToCompareTheDefinitionsWith(t *testing.T) {
	t.Setenv("CI", "true")
	definitions := map[string]string{indexFile: index(noteV1Line), noteV1: noteV1Body, checkrun.ListFile: "formats-frozen no-earlier-release\n"}
	first := newClone(t, definitions)
	made := newClone(t, definitions)
	run(t, made, "tag", "v1.1.0")
	noTags := newClone(t, definitions)
	run(t, noTags, "tag", "-d", "v1.0.0")
	shallow := filepath.Join(t.TempDir(), "clone")
	run(t, t.TempDir(), "clone", "-q", "--depth", "1", "file://"+first, shallow)
	run(t, shallow, "tag", "v1.0.0")
	for name, c := range map[string]struct {
		root, why string
		status    int
	}{
		"no release holds the index":      {first, "no-earlier-release", 0},
		"the commit is the first to":      {made, "no-earlier-release", 0},
		"no release tag":                  {noTags, "release-unfetchable", 1},
		"a clone without all its history": {shallow, "release-unfetchable", 1},
	} {
		if status, stdout, stderr := frozen(t, c.root); status != c.status || stdout != "formats-frozen: did not run: "+c.why+"\n" {
			t.Errorf("%s: the check exited %d and printed %q and %q, want %d and %s", name, status, stdout, stderr, c.status, c.why)
		}
	}

	lost := published(t)
	run(t, lost, "rm", "-q", indexFile)
	commit(t, lost, nil)
	run(t, lost, "tag", "v1.2.0")
	commit(t, lost, definitions)
	if status, stdout, stderr := frozen(t, lost); status != 1 || stdout != "" || !strings.Contains(stderr, "v1.2.0, the last release, has no "+indexFile+", which v1.1.0 has") {
		t.Errorf("with the index lost, the check exited %d and printed %q and\n%s", status, stdout, stderr)
	}
}

// It builds nothing, so a tree that can't be built has an answer.
func TestFormatsFrozenLeavesNothingBehind(t *testing.T) {
	root := published(t)
	commit(t, root, map[string]string{"lib.go": "package lib\n\nfunc Answer( {\n"})
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	if status, _, stderr := frozen(t, root); status != 0 {
		t.Errorf("the check exited %d and printed\n%s", status, stderr)
	}
	if left, err := os.ReadDir(tmp); err != nil || len(left) > 0 {
		t.Errorf("the check left %v in the temporary directory (%v)", left, err)
	}
	if changed, err := git(t.Context(), root, "status", "--porcelain", "--ignored"); err != nil || changed != "" {
		t.Errorf("the check left the repository with %q (%v)", changed, err)
	}
}
