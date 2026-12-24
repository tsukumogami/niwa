package niwa_test

import (
	"fmt"
	"os"
	"os/user"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/formatdef"
	"github.com/tsukumogami/niwa/internal/modserve"
)

// libraryPage is the guide to the library.
const libraryPage = "docs/guides/library.md"

var (
	coveredSentence = regexp.MustCompile(`The promise covers .*?\.( |$)`)
	quoted          = regexp.MustCompile("`([^`]+)`")
)

// coverageFault compares the packages page calls covered, in the sentence that
// starts "The promise covers", with want. It is empty when they agree.
func coverageFault(page, want string) string {
	var got []string
	for _, sentence := range coveredSentence.FindAllString(strings.Join(strings.Fields(page), " "), -1) {
		for _, name := range quoted.FindAllStringSubmatch(sentence, -1) {
			got = append(got, name[1])
		}
	}
	if slices.Equal(got, []string{want}) {
		return ""
	}
	return fmt.Sprintf("the page's sentence \"The promise covers ...\" names %q, and the compatibility check covers %q", got, want)
}

// planted is page with old replaced by new.
func planted(t *testing.T, page, old, new string) string {
	t.Helper()
	if !strings.Contains(page, old) {
		t.Fatalf("the page doesn't hold %q, which this test replaces", old)
	}
	return strings.Replace(page, old, new, 1)
}

// The package the page calls covered is the one the compatibility check
// covers, which reads its path from go.mod.
func TestTheGuideNamesTheCoveredPackage(t *testing.T) {
	want, err := modserve.ModulePath(t.Context(), ".")
	must(t, err)
	page := string(contents(t, libraryPage))
	if fault := coverageFault(page, want); fault != "" {
		t.Fatal(fault)
	}
	covered := "covers one package, `" + want + "`."
	other := want + "/other"
	for name, c := range map[string]struct {
		now   string
		names []string
	}{
		"another package": {"covers one package, `" + other + "`.", []string{other, want}},
		"one more":        {"covers two packages, `" + want + "` and\n`" + other + "`.", []string{other, want}},
		"none":            {"covers one package.", []string{"names []", want}},
	} {
		fault := coverageFault(planted(t, page, covered, c.now), want)
		for _, n := range c.names {
			if !strings.Contains(fault, n) {
				t.Errorf("on a page that names %s, the test says %q, want %q in it", name, fault, n)
			}
		}
	}
}

// formatsHead is the head of the page's table of definitions.
const formatsHead = "| Format | Version | Definition |\n"

// formatFaults compares the rows of page's table of definitions with want,
// where each version of a format is a row of the same form.
func formatFaults(page string, want []string) []string {
	_, table, _ := strings.Cut(page, formatsHead)
	table, _, _ = strings.Cut(table, "\n\n")
	var rows, found []string
	for i, row := range strings.Split(table, "\n") {
		if i > 0 { // the first is the line under the head
			rows = append(rows, row)
		}
	}
	for _, row := range want {
		if !slices.Contains(rows, row) {
			found = append(found, "the page's table lacks the row "+row+", which formats/index.json gives")
		}
	}
	for i, row := range rows {
		if !slices.Contains(want, row) {
			found = append(found, "the page's table has the row "+row+", which formats/index.json doesn't give")
		} else if slices.Contains(rows[:i], row) {
			found = append(found, "the page's table has the row "+row+" twice")
		}
	}
	return found
}

// The page lists the formats, versions and definitions of formats/index.json.
func TestTheGuideListsThePublishedFormats(t *testing.T) {
	index, err := formatdef.ReadIndex(os.DirFS("formats"))
	must(t, err)
	var want []string
	for _, e := range index.Entries {
		want = append(want, fmt.Sprintf("| `%s` | %d | `formats/%s` |", e.Format, e.Version, e.File))
	}
	page := string(contents(t, libraryPage))
	if faults := formatFaults(page, want); len(faults) != 0 {
		t.Fatal(strings.Join(faults, "\n"))
	}
	last := want[len(want)-1]
	format := index.Entries[len(want)-1].Format
	for name, c := range map[string]struct {
		page   string
		want   []string
		faults int
	}{
		"a version the page lacks":      {planted(t, page, last+"\n", ""), want, 1},
		"a version the index lacks":     {page, want[:len(want)-1], 1},
		"another path":                  {planted(t, page, last, strings.Replace(last, "formats/", "formats/old/", 1)), want, 2},
		"a row twice":                   {planted(t, page, last, last+"\n"+last), want, 1},
		"no table, so every row lacked": {planted(t, page, formatsHead, ""), want, len(want)},
	} {
		got := formatFaults(c.page, c.want)
		if len(got) != c.faults || !strings.Contains(strings.Join(got, "\n"), "`"+format+"`") {
			t.Errorf("with %s, the test finds %q, want %d faults and %s named", name, got, c.faults, format)
		}
	}
}

var (
	homePath = regexp.MustCompile(`/(Users|home)/`)
	uuid     = regexp.MustCompile(`(?i)[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)
)

// allowedIDs is every id shaped like a session's that the outside program, the
// definitions and the page may hold. A made-up one goes here, never a real one.
var allowedIDs []string

// nobodys are accounts that name no person. Their names are ordinary words, so
// they aren't searched for.
var nobodys = []string{"root", "runner"}

// private lists each line of text, the file named path, that holds a home
// directory's path, account as a whole word, or an id that isn't in allowed.
func private(path, text, account string, allowed []string) []string {
	name := regexp.MustCompile(`(?i)(^|\W)` + regexp.QuoteMeta(account) + `(\W|$)`)
	var found []string
	for i, line := range strings.Split(text, "\n") {
		add := func(what string) { found = append(found, fmt.Sprintf("%s:%d holds %s", path, i+1, what)) }
		if homePath.MatchString(line) {
			add("a path in a home directory")
		}
		if account != "" && !slices.Contains(nobodys, account) && name.MatchString(line) {
			add("the name of the account that runs this test")
		}
		for _, id := range uuid.FindAllString(line, -1) {
			if !slices.Contains(allowed, id) {
				add("an id that isn't in allowedIDs, " + id)
			}
		}
	}
	return found
}

// The outside program, the definitions and the page hold no path in a home
// directory and no id but those in allowedIDs. Nor do they name the account
// that runs this test, unless it is one of nobodys.
func TestNothingPrivateIsPublished(t *testing.T) {
	me, err := user.Current()
	must(t, err)
	files := strings.Split(strings.TrimSuffix(git(t, ".", "ls-files", "-z", "--", "compat/consumer", "formats", libraryPage), "\x00"), "\x00")
	for _, holds := range []string{"compat/consumer/main.go", "formats/index.json", libraryPage} {
		if !slices.Contains(files, holds) {
			t.Errorf("the search reads %q, and not %s", files, holds)
		}
	}
	for _, path := range files {
		for _, f := range private(path, string(contents(t, path)), me.Username, allowedIDs) {
			t.Error(f)
		}
	}

	const id = "0a1b2c3d-0000-4000-8000-00000000000a"
	for _, c := range []struct {
		line, account string
		allowed       []string
		want          string
	}{
		{"// see /home/x", "somebody", nil, "a path in a home directory"},
		{"// see /Users/x", "somebody", nil, "a path in a home directory"},
		{"// ask Somebody.", "somebody", nil, "the name of the account that runs this test"},
		{"// ask somebodyelse", "somebody", nil, ""},
		{"// the runner is root", "runner", nil, ""},
		{"// the runner is root", "root", nil, ""},
		{"// " + id, "somebody", nil, "an id that isn't in allowedIDs, " + id},
		{"// " + strings.ToUpper(id), "somebody", nil, "an id that isn't in allowedIDs, " + strings.ToUpper(id)},
		{"// " + id, "somebody", []string{id}, ""},
	} {
		var want []string
		if c.want != "" {
			want = []string{"planted.go:2 holds " + c.want}
		}
		if got := private("planted.go", "package p\n"+c.line+"\n", c.account, c.allowed); !slices.Equal(got, want) {
			t.Errorf("in a file with the line %q, run by %s, the test finds %q, want %q", c.line, c.account, got, want)
		}
	}
}
