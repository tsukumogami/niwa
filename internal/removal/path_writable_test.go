package removal

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// A PATH directory anyone can write is one any account could plant a
// program in, so filterPATH drops it (#1603), with the sticky bit or
// without: the sticky bit, as on /tmp, stops others replacing a file that
// is there but not adding a new one, such as /tmp/git. The person's own
// directories under their usual modes survive in their order: 0755 ones
// like /usr/bin, /opt/homebrew/bin and ~/.local/bin, and a 0775 one as
// Ubuntu's umask 002 and Homebrew make. Each fixture sets its mode,
// whatever the umask.
func TestFilterPATHDropsAWorldWritableDirectory(t *testing.T) {
	base := t.TempDir()
	base, _ = filepath.EvalSymlinks(base)
	root := filepath.Join(base, "ws")
	dirs := []struct {
		rel  string
		mode os.FileMode
		kept bool
	}{
		{"home/.local/bin", 0o755, true},
		{"open", 0o777, false},
		{"opt/homebrew/bin", 0o755, true},
		{"usr/local/bin", 0o775, true},
		{"sticky", 0o777 | os.ModeSticky, false},
		{"open-to-others", 0o757, false},
		{"usr/bin", 0o755, true},
	}
	var entries, want []string
	for _, d := range dirs {
		p := filepath.Join(base, d.rel)
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p, d.mode); err != nil {
			t.Fatal(err)
		}
		entries = append(entries, p)
		if d.kept {
			want = append(want, p)
		}
	}
	// A link to a world-writable directory is judged by where it leads.
	link := filepath.Join(base, "alias-open")
	if err := os.Symlink(filepath.Join(base, "open"), link); err != nil {
		t.Fatal(err)
	}
	entries = append(entries, link)

	got := filterPATH(strings.Join(entries, string(os.PathListSeparator)), root)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("filterPATH =\n%q\nwant\n%q", got, want)
	}
	if got, want := FilteredPATH(strings.Join(entries, string(os.PathListSeparator)), root), strings.Join(want, string(os.PathListSeparator)); got != want {
		t.Fatalf("FilteredPATH = %q, want %q", got, want)
	}
}
