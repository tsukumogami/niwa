package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// ask runs release-notes in the repository at root on a file that holds notes,
// or on a file that isn't there when notes is absent.
func ask(t *testing.T, root, notes string) (status int, stdout, stderr string) {
	t.Helper()
	file := filepath.Join(t.TempDir(), "draft.md")
	if notes != absent {
		if err := os.WriteFile(file, []byte(notes), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return runIn(t, root, "release-notes", "--notes", file)
}

const absent = "no file"

func runIn(t *testing.T, root string, args ...string) (status int, stdout, stderr string) {
	t.Helper()
	t.Chdir(root)
	var out, errs strings.Builder
	status = command(t.Context(), args, &out, &errs)
	return status, out.String(), errs.String()
}

// lacks fails the test unless the check refuses notes for leaving out exactly
// names.
func lacks(t *testing.T, root, when, notes string, names ...string) {
	t.Helper()
	status, stdout, stderr := ask(t, root, notes)
	_, list, _ := strings.Cut(stderr, "It leaves out:\n")
	if want := "  example.com/lib." + strings.Join(names, "\n  example.com/lib.") + "\n"; status != 1 || stdout != "" || list != want {
		t.Errorf("%s: the check exited %d and printed %q and\n%s\nwant it to leave out\n%s", when, status, stdout, stderr, want)
	}
	for _, s := range []string{"Breaking changes", "draft.md", ledgerFile} {
		if !strings.Contains(stderr, s) {
			t.Errorf("%s: the check doesn't say %q:\n%s", when, s, stderr)
		}
	}
}

// carries fails the test unless the check takes notes.
func carries(t *testing.T, root, when, notes string) {
	t.Helper()
	if status, stdout, stderr := ask(t, root, notes); status != 0 || stderr != "" || !strings.HasPrefix(stdout, "the notes name every break declared since the last release") || strings.Contains(stdout, "did not run") {
		t.Errorf("%s: the check exited %d and printed %q and\n%s", when, status, stdout, stderr)
	}
}

const (
	answerLine = "example.com/lib.Answer: renamed to example.com/lib.Reply.\n"
	fieldLine  = "example.com/lib.T.F: removed.\n"

	answerNote = "## Breaking changes\n\n- `example.com/lib.Answer` is example.com/lib.Reply now.\n"
	fieldNote  = "- example.com/lib.T.F\n"
)

func TestTheNotesNameEveryDeclaredBreak(t *testing.T) {
	root := released(t, nil)
	for _, notes := range []string{absent, "", "# v1.2.0\n"} {
		carries(t, root, "with nothing declared", notes)
	}

	commit(t, root, map[string]string{ledgerFile: answerLine + fieldLine})
	for _, notes := range []string{absent, "", "# v1.2.0\n\nQuoted text.\n"} {
		lacks(t, root, "with both left out", notes, "Answer", "T.F")
	}
	if _, _, stderr := ask(t, root, "Quoted text.\n"); strings.Contains(stderr, "Quoted") {
		t.Errorf("the check quotes the notes:\n%s", stderr)
	}
	lacks(t, root, "with the field left out", answerNote, "T.F")
	lacks(t, root, "with the function left out", "## Breaking changes\n\n"+fieldNote, "Answer")
	carries(t, root, "with both", answerNote+fieldNote)

	// The answer is the same once the release is tagged.
	run(t, root, "tag", "v1.2.0")
	lacks(t, root, "tagged, with the field left out", answerNote, "T.F")
	carries(t, root, "tagged, with both", answerNote+fieldNote)

	// Now v1.2.0 has shipped the two lines.
	commit(t, root, nil)
	carries(t, root, "after the release", "")
	commit(t, root, map[string]string{ledgerFile: "example.com/lib.Answer: back, with a parameter.\n" + fieldLine})
	lacks(t, root, "declared again", "", "Answer")
	carries(t, root, "declared again and named", answerNote)
}

func TestWithNoEarlierReleaseEveryLineIsAskedFor(t *testing.T) {
	root := newClone(t, nil)
	carries(t, root, "with no ledger", absent)
	commit(t, root, map[string]string{ledgerFile: "\n"})
	carries(t, root, "with an empty ledger", absent)
	commit(t, root, map[string]string{ledgerFile: answerLine})
	lacks(t, root, "with a line", "", "Answer")
	carries(t, root, "with a line, named", answerNote)
	run(t, root, "tag", "v1.1.0")
	lacks(t, root, "with a line, tagged", "", "Answer")
}

func TestWhatTheNotesCantBeHeldTo(t *testing.T) {
	lost := released(t, nil)
	run(t, lost, "rm", "-rq", consumerDir)
	commit(t, lost, nil)
	run(t, lost, "tag", "v1.2.0")
	commit(t, lost, nil)

	moved := released(t, map[string]string{ledgerFile: answerLine})
	commit(t, moved, map[string]string{"go.mod": "module example.com/moved\n\ngo 1.26\n"})

	malformed := newClone(t, map[string]string{ledgerFile: "Answer: renamed.\n"})
	double := released(t, nil)
	commit(t, double, map[string]string{ledgerFile: answerLine + answerLine})

	noTags := newClone(t, nil)
	run(t, noTags, "tag", "-d", "v1.0.0")

	for want, root := range map[string]string{
		"v1.2.0, the last release, has no compat/consumer":                   lost,
		"the library is example.com/lib at v1.1.0 and example.com/moved now": moved,
		"compat/breaking.txt:1: \"Answer: renamed.\" isn't":                  malformed,
		"compat/breaking.txt:2: line 1 declares example.com/lib.Answer too":  double,
		"fetch the full history and the release tags":                        noTags,
	} {
		if status, stdout, stderr := ask(t, root, answerNote); status != 1 || stdout != "" || !strings.Contains(stderr, want) {
			t.Errorf("the check exited %d and printed %q and\n%s\nwant %q", status, stdout, stderr, want)
		}
	}
}

// The answer comes from the ledger and the tags alone, so a tree that can't be
// built has one too.
func TestReleaseNotesBuildsNothing(t *testing.T) {
	root := released(t, nil)
	commit(t, root, map[string]string{ledgerFile: answerLine, "lib.go": "package lib\n\nfunc Answer( {\n"})
	lacks(t, root, "with a library that doesn't build", "", "Answer")
	carries(t, root, "with a library that doesn't build, named", answerNote)
}

func TestReleaseNotesLeavesNothingBehind(t *testing.T) {
	root := released(t, nil)
	commit(t, root, map[string]string{ledgerFile: answerLine})
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	carries(t, root, "with a line, named", answerNote)
	lacks(t, root, "with a line", "", "Answer")
	if left, err := os.ReadDir(tmp); err != nil || len(left) > 0 {
		t.Errorf("the check left %v in the temporary directory (%v)", left, err)
	}
	if changed, err := git(t.Context(), root, "status", "--porcelain", "--ignored"); err != nil || changed != "" {
		t.Errorf("the check left the repository with %q (%v)", changed, err)
	}
}

func TestWhereANameCounts(t *testing.T) {
	const name = "example.com/lib.Answer"
	for notes, want := range map[string]bool{
		"## Breaking changes\n" + name:                                   true,
		"## Breaking changes ##\n" + name:                                true,
		"## Breaking changes\r\n\r\n* `" + name + "`\r\n":                true,
		"## Fixes\r\n## Breaking changes\r\n" + name + "\r\n## More\r\n": true,
		"## Breaking changes\n### Go\n#### `" + name + "`\n":             true,
		"## Breaking changes\n```sh\n# a comment\n```\n" + name:          true,
		"## Breaking changes\n  ~~~~\n# x\n~~~\n# y\n  ~~~~\n" + name:    true,
		"## Breaking changes\n``` is a fence ``` here\n" + name:          true,
		"## Breaking changes\n#1 is fixed\n" + name:                      true,
		"## Breaking changes\n## Breaking changes\n" + name:              true,

		"- ```sh\n  # x\n  ```\n## Breaking changes\n" + name:        true,
		"## Breaking changes\n2. > ~~~\n   > # x\n   > ~~~\n" + name: true,
		"## Breaking changes\n```\n- ```\n# x\n```\n" + name:         true,

		name:                                                               false,
		name + "\n## Breaking changes\n":                                   false,
		"## Breaking changes\n## Fixes\n" + name:                           false,
		"## Breaking changes\n# Next\n" + name:                             false,
		"## Breaking changes\r\n##\r\n" + name:                             false,
		"## Breaking changes\n```\n```\n## Fixes\n" + name:                 false,
		"## Breaking changes\n- ```sh\n  x\n  ```\n## Fixes\n" + name:      false,
		"## Breaking changes\n1. ```\n   x\n   ```\n## Fixes\n" + name:     false,
		"## Breaking changes\n> ```\n> x\n> ```\n## Fixes\n" + name:        false,
		"### Breaking changes\n" + name:                                    false,
		"# Breaking changes\n" + name:                                      false,
		"##Breaking changes\n" + name:                                      false,
		"## No breaking changes\n" + name:                                  false,
		"```\n## Breaking changes\n" + name + "\n```\n":                    false,
		"## Breaking changes\n## Fixes\n```\n## Breaking changes\n" + name: false,
	} {
		if got := names(breakingSection(notes), name); got != want {
			t.Errorf("in %q the name counts: %t, want %t", notes, got, want)
		}
	}
}

func TestANameCountsWhole(t *testing.T) {
	const name = "example.com/lib.Answer"
	for text, want := range map[string]bool{
		name:                              true,
		name + ".":                        true,
		name + ". It is gone.":            true,
		name + "()":                       true,
		"**" + name + "**":                true,
		"(" + name + "), " + name + "All": true,
		name + "All, " + name:             true,
		name + "All " + name:              true,

		name + "All":             false,
		name + "_2":              false,
		name + "é":               false,
		name + ".Field":          false,
		"my" + name:              false,
		"www." + name:            false,
		"example.org/" + name:    false,
		"my-" + name:             false,
		"exampleXcom/lib.Answer": false,
		"example.com/libXAnswer": false,
		"lib.Answer":             false,
		"example.com/lib.answer": false,
	} {
		if got := names(text, name); got != want {
			t.Errorf("%q holds the name: %t, want %t", text, got, want)
		}
	}
}

func TestWrongUsage(t *testing.T) {
	const all = "usage: go run ./compat/check compatibility\n       go run ./compat/check release-notes --notes <file>\n       go run ./compat/check formats-frozen\n"
	for _, args := range [][]string{
		{}, {"formats"}, {"--notes", "f"}, {"compatibility", "--notes", "f"}, {"compatibility", "more"},
		{"release-notes"}, {"release-notes", "--notes"}, {"release-notes", "--notes", ""}, {"release-notes", "f"},
		{"release-notes", "--notes", "f", "more"}, {"release-notes", "--other", "f"},
		{"formats-frozen", "more"}, {"formats-frozen", "--notes", "f"},
	} {
		if status, stdout, stderr := runIn(t, t.TempDir(), args...); status != 2 || stdout != "" || stderr != all {
			t.Errorf("%q: the check exited %d and printed %q and %q", args, status, stdout, stderr)
		}
	}
}

// compatibility prints and exits as it did when it was the only command.
func TestCompatibilityThroughTheCommand(t *testing.T) {
	root := released(t, nil)
	want, err := check(t, root)
	if status, stdout, stderr := runIn(t, root, "compatibility"); err != nil || status != 0 || stdout != want || stderr != "" {
		t.Errorf("the command exited %d and printed\n%s\nand %q, want\n%s(%v)", status, stdout, stderr, want, err)
	}
	commit(t, root, map[string]string{ledgerFile: answerLine})
	_, err = check(t, root)
	if status, _, stderr := runIn(t, root, "compatibility"); err == nil || status != 1 || stderr != "compat/check: "+err.Error()+"\n" {
		t.Errorf("the command exited %d and printed %q, want the check's %v", status, stderr, err)
	}
}

// It runs just before a tag, so a missing program fails it in CI and outside.
func TestReleaseNotesNeedsItsPrograms(t *testing.T) {
	root := released(t, nil)
	for _, has := range [][]string{nil, {"git"}, {"go"}} {
		for _, ci := range []string{"true", ""} {
			t.Run(fmt.Sprintf("with %q, CI=%s", has, ci), func(t *testing.T) {
				installed(t, has, nil)
				t.Setenv("CI", ci)
				if status, stdout, stderr := ask(t, root, answerNote); status != 1 || stdout != "" || !strings.Contains(stderr, "executable file not found") {
					t.Errorf("the check exited %d and printed %q and %q", status, stdout, stderr)
				}
			})
		}
	}
}
