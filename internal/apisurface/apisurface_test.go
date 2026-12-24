package apisurface

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"slices"
	"testing"
)

// lines lists what a package with the declarations src exports, one line for
// each feature.
func lines(t *testing.T, src string) []string {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "lib.go", "package lib\n\n"+src, 0)
	if err != nil {
		t.Fatal(err)
	}
	pkg, err := (&types.Config{}).Check("example.com/lib", fset, []*ast.File{f}, nil)
	if err != nil {
		t.Fatalf("%s: %v", src, err)
	}
	var all []string
	for _, f := range featuresOf(pkg) {
		all = append(all, f.Name+": "+f.Line)
	}
	return all
}

func TestTheLinesOfEachKind(t *testing.T) {
	got := lines(t, `
const C uint8 = 1 << 3
const Untyped = "a"
var V map[string]*S
func F(ctx S, rest ...byte) (n int, err error) { return }
func G[T ~int | ~string, U comparable](t T, u U) []T { return nil }
func hidden() {}
type Kind string
type Alias = S
type S struct {
	A, b int
	Inner
	*hiddenInner
}
func (S) M() {}
func (*S) P(x interface{ Do(int) }) <-chan int { return nil }
func (S) hidden() {}
type Inner struct{ Deep bool; A string }
type hiddenInner struct{ Far []error }
type I interface { Z(); a(); A(x int) }
type Pair[K any] struct{ Key K }
func (p Pair[K]) Get() K { return p.Key }
func Use(Pair[int]) {}
`)
	want := []string{
		"Alias: type Alias = S",
		"C: const C uint8 = 8",
		"F: func F(S, ...uint8) (int, error)",
		"G: func G[$0 interface{~int | ~string}, $1 comparable]($0, $1) []$0",
		"I: type I interface{A(int); Z(); unexported methods}",
		"Inner: type Inner struct",
		"Inner.A: field Inner.A string",
		"Inner.Deep: field Inner.Deep bool",
		"Kind: type Kind string",
		"Pair: type Pair[$0 interface{}] struct",
		"Pair.Get: method (Pair) Get() $0",
		"Pair.Key: field Pair.Key $0",
		"S: type S struct",
		"S.A: field S.A int",
		"S.Deep: field S.Deep bool of an embedded type",
		"S.Far: field S.Far []error of an embedded type",
		"S.Inner: field S.Inner Inner",
		"S.M: method (S) M()",
		"S.P: method (*S) P(interface{Do(int)}) <-chan (int)",
		`Untyped: const Untyped untyped string = "a"`,
		"Use: func Use(Pair[int])",
		"V: var V map[string]*S",
	}
	if !slices.Equal(got, want) {
		for i := range max(len(got), len(want)) {
			at := func(all []string) string {
				if i < len(all) {
					return all[i]
				}
				return ""
			}
			if at(got) != at(want) {
				t.Errorf("line %d is\n%s\nwant\n%s", i, at(got), at(want))
			}
		}
	}
}

// What no caller can tell apart has the same lines, and what one can has not.
func TestWhichChangesShow(t *testing.T) {
	for _, c := range []struct {
		name, was, now string
		same           bool
	}{
		{"parameter names", "func F(a int) (b error) { return }", "func F(x int) error { return nil }", true},
		{"type parameter names", "func F[T any](T) {}", "func F[U interface{}](U) {}", true},
		{"byte for uint8", "var V []byte", "var V []uint8", true},
		{"an alias for its type", "type a = int; func F(a) {}", "func F(int) {}", true},
		{"the order of an interface's methods", "type I interface{ A(); B() }", "type I interface{ B(); A() }", true},
		{"methods through an embedded interface", "type I interface{ A(); B() }", "type b interface{ B() }; type I interface{ A(); b }", true},
		{"an unexported field", "type S struct{ A int }", "type S struct{ A int; b int }", true},
		{"the order of fields", "type S struct{ A, B int }", "type S struct{ B, A int }", true},
		{"variadic for a slice", "func F(...int) {}", "func F([]int) {}", false},
		{"a pointer receiver", "type S struct{}; func (S) M() {}", "type S struct{}; func (*S) M() {}", false},
		{"a channel's direction", "var V chan int", "var V <-chan int", false},
		{"a struct for a named kind", "type S struct{}", "type S int", false},
		{"a typed constant", "const C = 1", "const C int = 1", false},
		{"a tag in a type literal", "var V struct{ A int }", "var V struct{ A int `x:\"y\"` }", false},
		{"a tighter constraint", "func F[T any](T) {}", "func F[T comparable](T) {}", false},
		{"a field moved into an embedded struct", "type S struct{ A int }", "type E struct{ A int }; type S struct{ E }", false},
	} {
		was, now := lines(t, c.was), lines(t, c.now)
		kept := !slices.ContainsFunc(was, func(l string) bool { return !slices.Contains(now, l) })
		if kept != c.same {
			t.Errorf("%s: the lines were %q and are %q", c.name, was, now)
		}
	}
}
