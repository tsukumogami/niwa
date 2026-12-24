package apisurface

import (
	"fmt"
	"go/types"
	"slices"
	"strings"
)

// writer writes types so that two identical ones read the same whatever their
// source calls them. types.TypeString keeps the names of parameters, type
// parameters and aliases, and changing one of those breaks no caller. A type
// of pkg is written by its name alone, and any other by its import path too.
type writer struct{ pkg *types.Package }

func (w writer) typ(t types.Type) string {
	switch t := types.Unalias(t).(type) {
	case *types.Basic:
		// byte and rune are other names of uint8 and int32.
		return types.Typ[t.Kind()].String()
	case *types.Named:
		name := t.Obj().Name()
		if p := t.Obj().Pkg(); p != nil && p != w.pkg {
			name = p.Path() + "." + name
		}
		if t.TypeArgs().Len() == 0 {
			return name
		}
		var args []string
		for a := range t.TypeArgs().Types() {
			args = append(args, w.typ(a))
		}
		return name + "[" + strings.Join(args, ", ") + "]"
	case *types.TypeParam:
		return fmt.Sprintf("$%d", t.Index())
	case *types.Pointer:
		return "*" + w.typ(t.Elem())
	case *types.Slice:
		return "[]" + w.typ(t.Elem())
	case *types.Array:
		return fmt.Sprintf("[%d]%s", t.Len(), w.typ(t.Elem()))
	case *types.Map:
		return "map[" + w.typ(t.Key()) + "]" + w.typ(t.Elem())
	case *types.Chan:
		return map[types.ChanDir]string{types.SendRecv: "chan ", types.SendOnly: "chan<- ", types.RecvOnly: "<-chan "}[t.Dir()] +
			"(" + w.typ(t.Elem()) + ")"
	case *types.Signature:
		return "func" + w.signature(t)
	case *types.Struct:
		var fields []string
		for i := range t.NumFields() {
			f := t.Field(i)
			fields = append(fields, fmt.Sprintf("%s %s %q", f.Name(), w.typ(f.Type()), t.Tag(i)))
		}
		return "struct{" + strings.Join(fields, "; ") + "}"
	case *types.Interface:
		return w.iface(t)
	case *types.Union:
		var terms []string
		for i := range t.Len() {
			term := w.typ(t.Term(i).Type())
			if t.Term(i).Tilde() {
				term = "~" + term
			}
			terms = append(terms, term)
		}
		return strings.Join(terms, " | ")
	}
	// Every kind of type a package can export is above.
	panic(fmt.Sprintf("apisurface: a %T", t))
}

// iface writes the whole of t: the methods it has itself and through the
// interfaces it embeds, and any limit on the types that meet it.
func (w writer) iface(t *types.Interface) string {
	var parts []string
	unexported := false
	for m := range t.Methods() {
		if m.Exported() {
			parts = append(parts, m.Name()+w.signature(m.Signature()))
		} else {
			unexported = true
		}
	}
	slices.Sort(parts)
	if unexported {
		// No other package can implement it, however many there are.
		parts = append(parts, "unexported methods")
	}
	parts = append(parts, w.limits(t)...)
	return "interface{" + strings.Join(parts, "; ") + "}"
}

// limits is what t embeds that is no method: a union, or comparable.
func (w writer) limits(t *types.Interface) []string {
	if t.IsComparable() && t.NumEmbeddeds() == 0 {
		return []string{"comparable"}
	}
	var all []string
	for e := range t.EmbeddedTypes() {
		if i, ok := e.Underlying().(*types.Interface); ok {
			all = append(all, w.limits(i)...)
		} else {
			all = append(all, w.typ(e))
		}
	}
	return all
}

func (w writer) signature(s *types.Signature) string {
	var params, results []string
	for v := range s.Params().Variables() {
		params = append(params, w.typ(v.Type()))
	}
	if s.Variadic() {
		last := &params[len(params)-1]
		*last = "..." + strings.TrimPrefix(*last, "[]")
	}
	for v := range s.Results().Variables() {
		results = append(results, w.typ(v.Type()))
	}
	line := w.typeParams(s.TypeParams()) + "(" + strings.Join(params, ", ") + ")"
	switch len(results) {
	case 0:
		return line
	case 1:
		return line + " " + results[0]
	}
	return line + " (" + strings.Join(results, ", ") + ")"
}

func (w writer) typeParams(list *types.TypeParamList) string {
	if list.Len() == 0 {
		return ""
	}
	var params []string
	for p := range list.TypeParams() {
		params = append(params, w.typ(p)+" "+w.typ(p.Constraint()))
	}
	return "[" + strings.Join(params, ", ") + "]"
}
