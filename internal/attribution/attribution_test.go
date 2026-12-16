package attribution

import (
	"encoding/json"
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// TestImportsOnlyStandardLibrary: the package stays a leaf any record can
// embed, importing nothing outside the standard library.
func TestImportsOnlyStandardLibrary(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("no source files found (%v)", err)
	}
	fset := token.NewFileSet()
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range f.Imports {
			path, _ := strconv.Unquote(imp.Path.Value)
			if first, _, _ := strings.Cut(path, "/"); strings.Contains(first, ".") {
				t.Errorf("%s imports %s, outside the standard library", name, path)
			}
		}
	}
}

func TestKinds(t *testing.T) {
	for kind, want := range map[Kind]string{Person: "person", Agent: "agent", Unknown: "unknown"} {
		if string(kind) != want {
			t.Errorf("kind %q, want %q", kind, want)
		}
	}
}

func TestAttributionJSON(t *testing.T) {
	for _, tc := range []struct {
		a    Attribution
		want string
	}{
		{Attribution{Kind: Agent, Session: "s1", Evidence: "caller key"}, `{"kind":"agent","session":"s1","evidence":"caller key"}`},
		{Attribution{Kind: Person, Evidence: "controlling terminal, no agent ancestor"}, `{"kind":"person","evidence":"controlling terminal, no agent ancestor"}`},
	} {
		b, err := json.Marshal(tc.a)
		if err != nil {
			t.Fatal(err)
		}
		if string(b) != tc.want {
			t.Errorf("json = %s, want %s", b, tc.want)
		}
	}
	if !(Attribution{Kind: Agent, Session: "s"}).Identified() || (Attribution{Kind: Agent}).Identified() {
		t.Error("Identified is wrong")
	}
	if !(Attribution{Kind: Person}).IsPerson() || (Attribution{Kind: Unknown}).IsPerson() {
		t.Error("IsPerson is wrong")
	}
}
