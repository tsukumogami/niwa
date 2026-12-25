package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The release reads its draft notes in a job that can write to the repository
// and so runs none of its code. These tests hold that job's script to the
// check's answers. library-checks.yml runs them by the start of their names,
// TestTheReleaseWorkflow.
const (
	releaseWorkflow = "../../.github/workflows/prepare-release.yml"
	notesStep       = "      - name: Look for each declared break in the draft\n"

	// notesEnv is all the step has besides its name and its script. A condition
	// or continue-on-error there would let a release pass unread.
	notesEnv = `        env:
          GH_TOKEN: ${{ github.token }}
          TAG: ${{ inputs.tag }}
          BREAKS: ${{ needs.library.outputs.breaks }}`
)

// draftText stands in the notes of the cases. The script never prints it. It is
// short, because jq cuts what its errors quote.
const draftText = "unshown"

// notesScript is the script of the workflow's notesStep.
func notesScript(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(releaseWorkflow)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(data), notesStep); n != 1 {
		t.Fatalf("%s has %d steps that start %q, want 1: if the step was renamed, rename it here too", releaseWorkflow, n, notesStep)
	}
	_, step, _ := strings.Cut(string(data), notesStep)
	step, _, _ = strings.Cut(step, "\n      - ")
	keys, block, found := strings.Cut(step, "\n        run: |\n")
	if !found {
		t.Fatalf("the step %q in %s has no script", notesStep, releaseWorkflow)
	}
	if keys != notesEnv {
		t.Errorf("before its script the step has\n%s\nwant only\n%s", keys, notesEnv)
	}
	var script strings.Builder
	for line := range strings.Lines(block) {
		text, inside := strings.CutPrefix(line, "          ")
		if !inside && strings.TrimSpace(line) != "" {
			if strings.HasPrefix(line, "        ") {
				t.Errorf("after its script the step has %q", line)
			}
			break
		}
		script.WriteString(text)
	}
	if strings.Contains(script.String(), "${{") {
		t.Errorf("the script holds an expression, which GitHub would paste into it:\n%s", script.String())
	}
	return script.String()
}

// draftReader returns a function that runs the script for tag, with a
// gh that prints listing and exits with status.
func draftReader(t *testing.T, tag string) func(breaks, listing, status string) (passed bool, printed string) {
	t.Helper()
	script := notesScript(t)
	for _, program := range []string{"bash", "jq"} {
		if _, err := exec.LookPath(program); err != nil {
			t.Fatal(err)
		}
	}
	bin, work := t.TempDir(), t.TempDir()
	gh := "#!/bin/sh\n[ \"$*\" = \"api --paginate repos/o/r/releases?per_page=100\" ] || exit 9\ncat \"$LISTING\"\nexit \"$STATUS\"\n"
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte(gh), 0o755); err != nil {
		t.Fatal(err)
	}
	return func(breaks, listing, status string) (bool, string) {
		t.Helper()
		file := filepath.Join(work, "listing")
		if err := os.WriteFile(file, []byte(listing), 0o644); err != nil {
			t.Fatal(err)
		}
		cmd := exec.CommandContext(t.Context(), "bash", "-e", "-c", script)
		cmd.Dir = work
		cmd.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
			"GITHUB_REPOSITORY=o/r", "TAG="+tag, "BREAKS="+breaks, "LISTING="+file, "STATUS="+status)
		out, err := cmd.CombinedOutput()
		if strings.Contains(string(out), draftText) {
			t.Errorf("the script prints the draft's text:\n%s", out)
		}
		return err == nil, string(out)
	}
}

// listed is a release as GitHub lists it.
type listed struct {
	Tag   string `json:"tag_name"`
	Draft bool   `json:"draft"`
	Body  any    `json:"body"`
}

// page is one page of GitHub's list.
func page(t *testing.T, releases ...listed) string {
	t.Helper()
	data, err := json.Marshal(releases)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

const oneBreak = `["` + answerName + `"]`

func TestTheReleaseWorkflowReadsNotesAsTheCheckDoes(t *testing.T) {
	read := draftReader(t, "v1.2.0")
	same := func(notes string, want bool) {
		t.Helper()
		passed, printed := read(oneBreak, page(t, listed{"v1.2.0", true, draftText + "\n" + notes}), "0")
		if passed != want || !want && !strings.HasPrefix(printed, answerName+"\n::error::") {
			t.Errorf("in %q the name counts: %t, want %t. The script printed\n%s", notes, passed, want, printed)
		}
	}
	for notes, want := range whereANameCounts {
		same(notes, want)
	}
	for text, want := range aNameCountsWhole {
		same("## Breaking changes\n"+text, want)
	}
}

func TestTheReleaseWorkflowStopsAReleaseAndSaysWhy(t *testing.T) {
	read := draftReader(t, "v1.2.0")
	const two = `["example.com/lib.Answer","example.com/lib.T.F"]`
	draft := func(notes any) listed { return listed{"v1.2.0", true, notes} }
	other := listed{"v1.1.0", true, answerNote + fieldNote}
	for _, c := range []struct {
		when, breaks, listing, status string
		passes                        bool
		says                          string
	}{
		{"nothing declared, and no list of releases", "[]", "", "1", true, "No break is declared"},
		{"both named", two, page(t, other, draft(draftText+"\n"+answerNote+fieldNote)), "0", true, "name every break"},
		{"both named, on a later page", two, page(t, other) + page(t, draft(answerNote+fieldNote)), "0", true, "name every break"},
		{"one left out", two, page(t, draft(draftText+"\n"+answerNote)), "0", false, "example.com/lib.T.F\n::error::The draft notes of v1.2.0 leave out"},
		{"both left out", two, page(t, draft(draftText)), "0", false, "example.com/lib.Answer\nexample.com/lib.T.F\n::error::"},
		{"a draft with no text", oneBreak, page(t, draft(nil)), "0", false, "under the heading '## Breaking changes'"},
		{"no draft for the tag", oneBreak, page(t, other), "0", false, "::error::No draft release was found for v1.2.0"},
		{"only a published release", oneBreak, page(t, listed{"v1.2.0", false, answerNote}), "0", false, "No draft release was found"},
		{"no release at all", oneBreak, "[]", "0", false, "No draft release was found"},
		{"a listing that fails", oneBreak, page(t, draft(draftText+"\n"+answerNote)), "1", false, "GitHub didn't list the releases"},
		{"a listing that isn't JSON", oneBreak, `[{"body": "` + draftText, "0", false, "couldn't be read"},
		{"a listing of another shape", oneBreak, `{"body": "` + draftText + `"}`, "0", false, "couldn't be read"},
		{"a listing that jq's error quotes", oneBreak, `"` + draftText + `"`, "0", false, "couldn't be read"},
		{"no list of breaks", "", page(t, draft(answerNote)), "0", false, "couldn't be read"},
	} {
		if passed, printed := read(c.breaks, c.listing, c.status); passed != c.passes || !strings.Contains(printed, c.says) {
			t.Errorf("with %s: the script passed: %t, want %t, and printed\n%s\nwant %q", c.when, passed, c.passes, printed, c.says)
		}
	}
}

// A line break in the tag would start another workflow command.
func TestTheReleaseWorkflowTakesOnlyAReleaseTag(t *testing.T) {
	for _, tag := range []string{"", "1.2.0", "v1.2.0\n::stop-commands::x", "v1.2.0 "} {
		passed, printed := draftReader(t, tag)(oneBreak, page(t, listed{tag, true, answerNote}), "0")
		if want := "::error::The tag isn't a release tag, such as v1.2.3.\n"; passed || printed != want {
			t.Errorf("for the tag %q the script passed: %t, and printed %q, want %q", tag, passed, printed, want)
		}
	}
}
