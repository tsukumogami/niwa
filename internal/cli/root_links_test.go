package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/agentplan"
)

// tempDirIgnoresCase reports whether the file system the test's temp dirs are
// on ignores letter case, by making a file and looking it up under another
// case. A name in another case is then the listed name itself.
func tempDirIgnoresCase(t *testing.T) bool {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "CaseProbe"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := os.Lstat(filepath.Join(dir, "caseprobe"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return err == nil
}

// rootLink is a link to put at an instance's root in the place of name, one of
// agentplan.SessionRootNames, under that spelling or another letter case.
type rootLink struct {
	name, spelled string
	// listed is whether a lookup of name finds the link: it has that spelling,
	// or the disk ignores case. The settings digest then sees it, and elsewhere
	// only a listing of the root does.
	listed bool
}

// rootLinks is every name a session loads from its instance's root, as listed
// and in another letter case.
func rootLinks(t *testing.T) []rootLink {
	t.Helper()
	ignoresCase := tempDirIgnoresCase(t)
	var links []rootLink
	for _, name := range agentplan.SessionRootNames {
		other := strings.ToLower(name)
		if other == name {
			other = strings.ToUpper(name)
		}
		links = append(links, rootLink{name, name, true}, rootLink{name, other, ignoresCase})
	}
	return links
}

// put makes the link in inst and returns what takes it back. The link leads to
// a folder in the instance, since the check of the settings files refuses a
// .claude that leads out of it before the root is looked at. A .claude the link
// stands in for is moved to that folder, so that the link is all that is wrong;
// any other file of that name is removed.
func (l rootLink) put(t *testing.T, inst string) (takeBack func()) {
	t.Helper()
	at, link, target := filepath.Join(inst, l.name), filepath.Join(inst, l.spelled), filepath.Join(inst, "elsewhere")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	moved := l.name == ".claude" && l.listed
	if moved {
		must(os.Rename(at, target))
	} else {
		must(os.Mkdir(target, 0o755))
		if l.name != ".claude" {
			must(os.RemoveAll(at))
		}
	}
	must(os.Symlink(target, link))
	return func() {
		t.Helper()
		must(os.Remove(link))
		if moved {
			must(os.Rename(target, at))
		} else {
			must(os.Remove(target))
		}
	}
}
