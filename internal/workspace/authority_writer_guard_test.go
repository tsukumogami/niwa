package workspace

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// The guard keeps RewriteAuthorityRecord's write path the only way an
// authority record reaches disk. It parses every non-test Go file in the
// module and reports any function that both names the record's location and
// writes a file. A writer that bypassed the helper would drop the members
// it has no typed field for, which other features and later niwa builds
// keep in the record; this test is what stops one landing.

// recordLocationNames are the identifiers and string literals that name
// where an authority record lives.
var (
	recordLocationIdents = map[string]bool{
		"AuthorityRecordPath":  true,
		"AuthorityCopyPath":    true,
		"AuthorityRecordFile":  true,
		"AuthorityCopyDirName": true,
	}
	recordLocationLiterals = map[string]bool{
		"authority.json":          true,
		".niwa-lineage-authority": true,
	}
)

// fileWriteCalls are the package functions that write a file. os.OpenFile
// counts only with a write flag (see opensForWrite).
var fileWriteCalls = map[string]map[string]bool{
	"os":     {"WriteFile": true, "Create": true, "CreateTemp": true, "Rename": true, "Link": true, "Symlink": true, "Truncate": true},
	"ioutil": {"WriteFile": true, "TempFile": true},
}

// isWriteHelperName reports whether a bare or selected function name is one
// of the repo's own write helpers: the record's byte writer and launch
// writer, and any atomic-write or write-file helper, whose names the repo's
// helpers share (writeFileAtomic, atomicWrite, writeAtomic, atomicWriteFile).
func isWriteHelperName(name string) bool {
	lower := strings.ToLower(name)
	return name == "writeRecordBytes" || name == "writeRecordAt" ||
		strings.Contains(lower, "atomic") || strings.Contains(lower, "writefile")
}

// guardAllowed are the functions that make up the write path, by file and
// name: the launch writers and the rewrite helper. Nothing else may both
// name the record's location and write.
var guardAllowed = map[string]bool{
	"internal/workspace/authority_record.go:WriteAuthorityRecord":    true,
	"internal/workspace/authority_record.go:WriteAuthorityCopy":      true,
	"internal/workspace/authority_rewrite.go:RewriteAuthorityRecord": true,
	// The restore and the repair copy the root copy's bytes to the instance
	// unchanged, under the same lock: the restore for resume and reset, the
	// repair for a change whose instance write failed.
	"internal/workspace/authority_rewrite.go:copyRootToInstance": true,
}

// recordWriters returns "file:function" for every function in file's source
// that names the record's location and writes a file.
func recordWriters(fset *token.FileSet, file string, f *ast.File) []string {
	var out []string
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}
		names, writes := false, false
		// Closures are walked as part of their enclosing function, so a
		// write hidden in a func literal is the function's.
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.Ident:
				if recordLocationIdents[x.Name] {
					names = true
				}
			case *ast.BasicLit:
				if x.Kind == token.STRING {
					if s, err := strconv.Unquote(x.Value); err == nil && recordLocationLiterals[s] {
						names = true
					}
				}
			case *ast.CallExpr:
				if callWrites(x) {
					writes = true
				}
			}
			return true
		})
		if names && writes {
			out = append(out, file+":"+fn.Name.Name)
		}
	}
	return out
}

// callWrites reports whether call writes a file.
func callWrites(call *ast.CallExpr) bool {
	switch fun := call.Fun.(type) {
	case *ast.Ident:
		return isWriteHelperName(fun.Name)
	case *ast.SelectorExpr:
		pkg, ok := fun.X.(*ast.Ident)
		if ok && fileWriteCalls[pkg.Name][fun.Sel.Name] {
			return true
		}
		if ok && pkg.Name == "os" && fun.Sel.Name == "OpenFile" {
			return opensForWrite(call)
		}
		return isWriteHelperName(fun.Sel.Name)
	}
	return false
}

// opensForWrite reports whether an os.OpenFile call's flags name a write
// flag. A flag argument the guard can't read (a variable) counts as a write.
func opensForWrite(call *ast.CallExpr) bool {
	if len(call.Args) < 2 {
		return true
	}
	found, readable := false, true
	ast.Inspect(call.Args[1], func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.SelectorExpr:
			switch x.Sel.Name {
			case "O_WRONLY", "O_RDWR", "O_CREATE", "O_TRUNC", "O_APPEND":
				found = true
			}
			return false
		case *ast.Ident:
			readable = false
		}
		return true
	})
	return found || !readable
}

func moduleRoot(t *testing.T) string {
	t.Helper()
	dir, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "go.mod")); err != nil {
		t.Fatalf("no go.mod at %s: %v", dir, err)
	}
	return dir
}

func TestAuthorityRecordHasOneWritePath(t *testing.T) {
	root := moduleRoot(t)
	fset := token.NewFileSet()
	var found []string
	allowedSeen := map[string]bool{}
	scanned := 0
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path != root && (strings.HasPrefix(d.Name(), ".") || d.Name() == "testdata" || d.Name() == "vendor" || d.Name() == "node_modules") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		scanned++
		rel, _ := filepath.Rel(root, path)
		for _, w := range recordWriters(fset, filepath.ToSlash(rel), f) {
			if !guardAllowed[w] {
				found = append(found, w)
			}
			allowedSeen[w] = true
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if scanned < 100 {
		t.Fatalf("scanned only %d files; the walk didn't reach the module", scanned)
	}
	// The allow list stays exact: an entry the scan no longer reports is
	// stale and would let a later function of that name through unseen.
	for w := range guardAllowed {
		if !allowedSeen[w] {
			t.Errorf("%s is allowed but no longer writes the record; take it off the list", w)
		}
	}
	for _, w := range found {
		t.Errorf("%s names the authority record's location and writes a file; write the record through workspace.RewriteAuthorityRecord", w)
	}
}

// The guard finds a planted writer, so it can't pass by finding nothing.
func TestAuthorityRecordGuardFindsAWriter(t *testing.T) {
	for name, src := range map[string]string{
		"direct":  `package x; func f(p string) { os.WriteFile(AuthorityRecordPath(p), nil, 0o600) }`,
		"closure": `package x; func f(p string) { g := func() { os.Rename("a", filepath.Join(p, ".niwa-lineage-authority")) }; g() }`,
		"helper":  `package x; func f(r, id string) { writeFileAtomic(workspace.AuthorityCopyPath(r, id), nil) }`,
		"open":    `package x; func f(p string) { os.OpenFile(AuthorityRecordPath(p), os.O_WRONLY|os.O_TRUNC, 0) }`,
	} {
		t.Run(name, func(t *testing.T) {
			fset := token.NewFileSet()
			f, err := parser.ParseFile(fset, "planted.go", src, 0)
			if err != nil {
				t.Fatal(err)
			}
			if got := recordWriters(fset, "planted.go", f); len(got) != 1 || got[0] != "planted.go:f" {
				t.Errorf("findings = %v, want planted.go:f", got)
			}
		})
	}
	// Reading the record isn't writing it.
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "reader.go", `package x; func f(p string) { os.OpenFile(AuthorityRecordPath(p), os.O_RDONLY|syscall.O_NOFOLLOW, 0); os.Remove(AuthorityCopyPath(p, "x")) }`, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := recordWriters(fset, "reader.go", f); len(got) != 0 {
		t.Errorf("a reader was reported: %v", got)
	}
}
