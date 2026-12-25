package testhook

import (
	"fmt"
	"go/ast"
	"go/build"
	"go/build/constraint"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// go test ./... leaves out a test file built only with the niwa_functional
// tag. CI runs those through make test-tagged, which make test-functional
// calls, on Linux and macOS. The guard here is untagged, so the ordinary test
// run fails for a tagged file that target would leave out.
// internal/verificationmap checks the other half: that make test-functional
// calls the target and that the jobs call make test-functional.

// taggedRunners are the platforms of the jobs that run make test-functional.
var taggedRunners = []struct{ goos, goarch string }{{"linux", "amd64"}, {"darwin", "arm64"}}

// builtOn lists the hosted runners that compile the file at path, with or
// without the niwa_functional tag. It reads the name's platform suffix as well
// as the build line.
func builtOn(t *testing.T, path string, tagged bool) (runners []string) {
	t.Helper()
	for _, r := range taggedRunners {
		ctx := build.Default
		ctx.GOOS, ctx.GOARCH, ctx.CgoEnabled = r.goos, r.goarch, true
		ctx.BuildTags = nil
		if tagged {
			ctx.BuildTags = []string{"niwa_functional"}
		}
		ok, err := ctx.MatchFile(filepath.Dir(path), filepath.Base(path))
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		if ok {
			runners = append(runners, r.goos)
		}
	}
	return runners
}

// needsTag reports whether the test file at path is one go test ./... leaves
// out for want of the niwa_functional tag, on either hosted runner:
// make test-tagged asks the same of the platform it runs on.
func needsTag(t *testing.T, path string, expr constraint.Expr) bool {
	t.Helper()
	if !inReleaseBuild(expr) {
		return true
	}
	untagged := builtOn(t, path, false)
	return slices.ContainsFunc(builtOn(t, path, true), func(goos string) bool { return !slices.Contains(untagged, goos) })
}

// taggedFaults lists the tagged test files under root and says what
// make test-tagged, given packages and pattern, would leave out of them.
func taggedFaults(t *testing.T, root string, packages []string, pattern *regexp.Regexp) (files, faults []string) {
	t.Helper()
	for _, path := range goFiles(t, root) {
		if !strings.HasSuffix(path, "_test.go") {
			continue
		}
		src, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !needsTag(t, path, buildConstraint(t, path, src)) {
			continue
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			t.Fatal(err)
		}
		rel = filepath.ToSlash(rel)
		files = append(files, rel)
		if len(builtOn(t, path, true)) == 0 {
			faults = append(faults, fmt.Sprintf("%s: no hosted runner builds it with the niwa_functional tag; change its build line or the platform in its name", rel))
		}
		if pkg := "./" + filepath.ToSlash(filepath.Dir(rel)); !slices.Contains(packages, pkg) {
			faults = append(faults, fmt.Sprintf("%s: add %s to TAGGED_TEST_PACKAGES in the Makefile", rel, pkg))
		}
		f, err := parser.ParseFile(token.NewFileSet(), path, src, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv != nil || fn.Name.Name == "TestMain" {
				continue
			}
			name := fn.Name.Name
			isTest := strings.HasPrefix(name, "Test") || strings.HasPrefix(name, "Example") || strings.HasPrefix(name, "Fuzz")
			if isTest && !pattern.MatchString(name) {
				fix := "rename it"
				if !strings.HasPrefix(name, "Test") {
					fix = "make it a test with such a name"
				}
				faults = append(faults, fmt.Sprintf("%s: %s doesn't match %s, the tests make test-tagged runs; %s", rel, name, pattern, fix))
			}
		}
	}
	return files, faults
}

// makeVariable returns the value the Makefile gives name.
func makeVariable(t *testing.T, root, name string) string {
	t.Helper()
	src, err := os.ReadFile(filepath.Join(root, "Makefile"))
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^`+name+` := (.+)$`).FindAllSubmatch(src, -1)
	if len(m) != 1 {
		t.Fatalf("the Makefile sets %s %d times, want once", name, len(m))
	}
	return string(m[0][1])
}

func TestGuard_CIRunsEveryTaggedTest(t *testing.T) {
	root := moduleRoot(t)
	packages := strings.Fields(makeVariable(t, root, "TAGGED_TEST_PACKAGES"))
	pattern := regexp.MustCompile(makeVariable(t, root, "TAGGED_TEST_PATTERN"))
	files, faults := taggedFaults(t, root, packages, pattern)
	for _, fault := range faults {
		t.Error(fault)
	}
	if len(files) == 0 {
		t.Fatal("no test file built only with the niwa_functional tag was found; the guard reads nothing")
	}
}

func TestGuard_TaggedFaultsAreFound(t *testing.T) {
	const good = "package a\n\nfunc TestFunctional_A(t *testing.T) {}\n"
	for _, tc := range []struct {
		name, file, src string
		tagged          bool
		fault           string
	}{
		{"a tagged test the target runs", "a/a_test.go", "//go:build niwa_functional\n\n" + good, true, ""},
		{"a macOS one", "a/a_darwin_test.go", "//go:build niwa_functional\n\n" + good, true, ""},
		{"a helper file", "a/a_test.go", "//go:build niwa_functional\n\npackage a\n\nfunc helper() {}\n", true, ""},
		{"an untagged test", "b/b_test.go", "package b\n\nfunc TestB(t *testing.T) {}\n", false, ""},
		{"a release test", "b/b_test.go", "//go:build !niwa_functional\n\npackage b\n\nfunc TestB(t *testing.T) {}\n", false, ""},
		{"a release test for Windows", "b/b_windows_test.go", "//go:build !niwa_functional\n\npackage b\n", false, ""},
		{"a test both runners build without the tag", "b/b_test.go", "//go:build unix || niwa_functional\n\npackage b\n\nfunc TestB(t *testing.T) {}\n", false, ""},
		{"a test only macOS needs the tag for", "b/b_test.go", "//go:build linux || niwa_functional\n\n" + good, true, "add ./b to TAGGED_TEST_PACKAGES"},
		{"another package", "b/b_test.go", "//go:build niwa_functional\n\n" + good, true, "add ./b to TAGGED_TEST_PACKAGES"},
		{"a name the pattern misses", "a/a_test.go", "//go:build niwa_functional\n\npackage a\n\nfunc TestA(t *testing.T) {}\n", true, "TestA doesn't match"},
		{"an example the pattern misses", "a/a_test.go", "//go:build niwa_functional\n\npackage a\n\nfunc ExampleA() {}\n", true, "make it a test with such a name"},
		{"a platform no runner has", "a/a_test.go", "//go:build windows && niwa_functional\n\n" + good, true, "no hosted runner builds it"},
		{"a platform suffix no runner has", "a/a_windows_test.go", "//go:build niwa_functional\n\n" + good, true, "no hosted runner builds it"},
		{"a second tag", "a/a_test.go", "//go:build live && niwa_functional\n\n" + good, true, "no hosted runner builds it"},
		{"a tag that stands in for a platform", "b/b_test.go", "//go:build windows || niwa_functional\n\n" + good, true, "add ./b to TAGGED_TEST_PACKAGES"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, filepath.FromSlash(tc.file))
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(tc.src), 0o644); err != nil {
				t.Fatal(err)
			}
			files, faults := taggedFaults(t, root, []string{"./a"}, regexp.MustCompile("^TestFunctional_"))
			if (len(files) == 1) != tc.tagged {
				t.Errorf("tagged files %q, want one: %v", files, tc.tagged)
			}
			if tc.fault == "" && len(faults) != 0 {
				t.Errorf("faults %q, want none", faults)
			}
			if tc.fault != "" && (len(faults) != 1 || !strings.Contains(faults[0], tc.fault)) {
				t.Errorf("faults %q, want one that says %q", faults, tc.fault)
			}
		})
	}
}
