// Package apisurface lists what a Go package exports, one line per name, so
// two versions of the package can be compared line by line. A line holds what
// a caller compiles against and nothing else: a parameter's name isn't in it,
// and an alias reads as the type it stands for.
package apisurface

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/build"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Feature is one name a package exports. A field and a method have a feature
// of their own beside their type's, and one a struct has through an embedded
// type is a feature of both types.
type Feature struct {
	Name string // Name, or Type.Member
	Line string

	obj types.Object
}

// Module runs the go command in a module that can import the package.
type Module interface {
	Go(ctx context.Context, env []string, args ...string) ([]byte, error)
}

// Features lists what the package at the root of the module path exports when
// it is built for platform, such as linux/amd64, with cgo off. ok is false
// when no program can import that package there: it has no Go file for the
// platform, or it is a command.
func Features(ctx context.Context, m Module, path, platform string) (features []Feature, ok bool, err error) {
	out, err := m.Go(ctx, nil, "mod", "download", "-json", path)
	if err != nil {
		return nil, false, err
	}
	var module struct{ Dir string }
	if err := json.Unmarshal(out, &module); err != nil {
		return nil, false, err
	}
	on := build.Default
	on.GOOS, on.GOARCH, _ = strings.Cut(platform, "/")
	on.CgoEnabled = false
	var none *build.NoGoError
	switch p, err := on.ImportDir(module.Dir, 0); {
	case errors.As(err, &none):
		return nil, false, nil
	case err != nil:
		return nil, false, err
	case p.IsCommand(), len(p.GoFiles) == 0: // or it holds tests alone
		return nil, false, nil
	}
	built, err := list(ctx, m, platform, path)
	if err != nil {
		return nil, false, err
	}
	pkg, err := importerOf(built).Import(path)
	if err != nil {
		return nil, false, err
	}
	return featuresOf(pkg), true, nil
}

// Uses names the features of the package path that the programs in m refer to
// when they are built for platform, fields and methods included.
func Uses(ctx context.Context, m Module, path, platform string) ([]string, error) {
	built, err := list(ctx, m, platform, "./...")
	if err != nil {
		return nil, err
	}
	imports := importerOf(built)
	pkg, err := imports.Import(path)
	if err != nil {
		return nil, err
	}
	names := map[types.Object][]string{}
	for _, f := range featuresOf(pkg) {
		names[f.obj] = append(names[f.obj], f.Name)
	}
	var used []string
	for _, p := range built {
		if !p.Module.Main {
			continue
		}
		fset := token.NewFileSet()
		var files []*ast.File
		for _, name := range p.GoFiles {
			f, err := parser.ParseFile(fset, filepath.Join(p.Dir, name), nil, parser.SkipObjectResolution)
			if err != nil {
				return nil, err
			}
			files = append(files, f)
		}
		info := types.Info{Uses: map[*ast.Ident]types.Object{}}
		_, arch, _ := strings.Cut(platform, "/")
		conf := types.Config{Importer: imports, Sizes: types.SizesFor("gc", arch)}
		if _, err := conf.Check(p.ImportPath, fset, files, &info); err != nil {
			return nil, err
		}
		for _, obj := range info.Uses {
			used = append(used, names[origin(obj)]...)
		}
	}
	slices.Sort(used)
	return slices.Compact(used), nil
}

// origin is the declared object obj is an instance of, when its type is an
// instance of a generic one.
func origin(obj types.Object) types.Object {
	switch obj := obj.(type) {
	case *types.Var:
		return obj.Origin()
	case *types.Func:
		return obj.Origin()
	}
	return obj
}

// builtPackage is what the go command says of a package it built.
type builtPackage struct {
	ImportPath, Dir, Export string
	GoFiles                 []string
	Module                  struct{ Main bool }
}

// list builds the packages pattern names and all they import for platform.
func list(ctx context.Context, m Module, platform, pattern string) ([]builtPackage, error) {
	goos, goarch, _ := strings.Cut(platform, "/")
	out, err := m.Go(ctx, []string{"GOOS=" + goos, "GOARCH=" + goarch, "CGO_ENABLED=0"},
		"list", "-trimpath", "-export", "-deps", "-json=ImportPath,Dir,Export,GoFiles,Module", pattern)
	if err != nil {
		return nil, err
	}
	var all []builtPackage
	for d := json.NewDecoder(strings.NewReader(string(out))); ; {
		var p builtPackage
		if err := d.Decode(&p); errors.Is(err, io.EOF) {
			return all, nil
		} else if err != nil {
			return nil, err
		}
		all = append(all, p)
	}
}

// importerOf imports the packages in built from what the compiler wrote.
func importerOf(built []builtPackage) types.Importer {
	export := map[string]string{}
	for _, p := range built {
		export[p.ImportPath] = p.Export
	}
	return importer.ForCompiler(token.NewFileSet(), "gc", func(path string) (io.ReadCloser, error) {
		if export[path] == "" {
			return nil, fmt.Errorf("the go command built no package %s", path)
		}
		return os.Open(export[path])
	})
}

// featuresOf lists what pkg exports, sorted by name.
func featuresOf(pkg *types.Package) []Feature {
	var all []Feature
	w := writer{pkg}
	for _, name := range pkg.Scope().Names() {
		obj := pkg.Scope().Lookup(name)
		if !obj.Exported() {
			continue
		}
		add := func(line string) { all = append(all, Feature{name, line, obj}) }
		switch obj := obj.(type) {
		case *types.Func:
			add("func " + name + w.signature(obj.Signature()))
		case *types.Const:
			add("const " + name + " " + w.typ(obj.Type()) + " = " + obj.Val().ExactString())
		case *types.Var:
			add("var " + name + " " + w.typ(obj.Type()))
		case *types.TypeName:
			if obj.IsAlias() {
				add("type " + name + " = " + w.typ(obj.Type()))
				continue
			}
			t := obj.Type().(*types.Named)
			kind := "struct"
			if _, ok := t.Underlying().(*types.Struct); !ok {
				kind = w.typ(t.Underlying())
			}
			add("type " + name + w.typeParams(t.TypeParams()) + " " + kind)
			if !types.IsInterface(t) {
				all = append(all, w.methods(name, t)...)
				all = append(all, w.fields(name, t)...)
			}
		}
	}
	slices.SortStableFunc(all, func(a, b Feature) int { return cmp.Compare(a.Name, b.Name) })
	return all
}

// methods lists the exported methods a value of t has or, where the receiver
// is a pointer, a variable of it.
func (w writer) methods(name string, t *types.Named) []Feature {
	var all []Feature
	onValue := types.NewMethodSet(t)
	for m := range types.NewMethodSet(types.NewPointer(t)).Methods() {
		f := m.Obj().(*types.Func)
		if !f.Exported() {
			continue
		}
		recv := name
		if onValue.Lookup(f.Pkg(), f.Name()) == nil {
			recv = "*" + name
		}
		all = append(all, Feature{name + "." + f.Name(), "method (" + recv + ") " + f.Name() + w.signature(f.Signature()), f.Origin()})
	}
	return all
}

// fields lists the exported fields a value of t has. The line of one it has
// through an embedded type says so, since a literal of t can't set it.
func (w writer) fields(name string, t *types.Named) []Feature {
	var all []Feature
	seen := map[types.Type]bool{}
	var walk func(types.Type, string)
	walk = func(in types.Type, through string) {
		in = deref(in)
		s, ok := in.Underlying().(*types.Struct)
		if !ok || seen[in] {
			return
		}
		seen[in] = true
		for f := range s.Fields() {
			// A field a nearer one hides isn't t's.
			got, _, _ := types.LookupFieldOrMethod(t, true, w.pkg, f.Name())
			if f.Exported() && got == f {
				all = append(all, Feature{name + "." + f.Name(), "field " + name + "." + f.Name() + " " + w.typ(f.Type()) + through, f.Origin()})
			}
			if f.Embedded() {
				walk(f.Type(), " of an embedded type")
			}
		}
	}
	walk(t, "")
	return all
}

// deref is what t points to, or t itself.
func deref(t types.Type) types.Type {
	if p, ok := types.Unalias(t).(*types.Pointer); ok {
		t = p.Elem()
	}
	return types.Unalias(t)
}
