package cli

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"io/fs"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
)

// TestClaudePermissionsHasOneReader pins who touches
// InstanceState.ClaudePermissions. The recorded posture is trusted only for an
// instance the calling process just provisioned, so it has exactly one reader
// in dispatch -- runDispatch, straight after its own Create -- and its only
// writers are the instance pipeline's CreateWith and Apply and the retry's
// RetryRepo, each copying the current run's result.
//
// runResume is the one other reader, and only to tighten a recorded mode,
// never to loosen it: it reads the posture of an instance it just restored,
// as dispatch does, and of an instance that was already there only when that
// posture equals the one the current configuration gives. It also calls
// launchplan.DerivePermissionMode, so the mode it launches with is never more permissive
// than a new dispatch would get.
//
// niwa retask's checkOptionsAndPolicy reads it the same way and for the same
// reason, only to refuse: a worker whose recorded mode is looser than the one
// current policy gives a new dispatch is not woken at all, since a wake keeps
// the recorded mode. It reads the posture of an instance that is already
// there only when it equals the one the configuration gives, as resume does.
//
// launchplan.ProgramPermissionMode and ProgramResumeMode call the derivation
// too, for a launch the library composes for a program: a new session's and a
// resumed one's. Nothing under internal/ may call either: a watch launch that
// did would get a derived mode by another name.
//
// It reads every non-test source under internal/ as a syntax tree, so a
// mention in a comment is not a violation. A field read anywhere else (`niwa
// watch`, `niwa list`, the workspace-root state `niwa init` saves,
// effective-name resolution), a field-level copy from earlier state, or any use
// of launchplan.DerivePermissionMode outside runDispatch and runResume fails it. It matches syntax only: a
// whole-struct copy of loaded state, or a load-modify-save round trip, carries
// the field forward without naming it and is not caught here.
func TestClaudePermissionsHasOneReader(t *testing.T) {
	type site struct{ file, fn, detail string }
	var reads, writes, derives []site

	internalRoot := ".."
	err := filepath.WalkDir(internalRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == "testdata" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		rel, err := filepath.Rel(internalRoot, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			return err
		}
		visit := func(fn string, n ast.Node) {
			ast.Inspect(n, func(n ast.Node) bool {
				switch x := n.(type) {
				case *ast.SelectorExpr:
					if x.Sel.Name == "ClaudePermissions" {
						reads = append(reads, site{rel, fn, types.ExprString(x)})
					}
				case *ast.Ident:
					switch x.Name {
					case "DerivePermissionMode", "ProgramPermissionMode", "ProgramResumeMode":
						derives = append(derives, site{rel, fn, x.Name})
					}
				case *ast.KeyValueExpr:
					if k, ok := x.Key.(*ast.Ident); ok && k.Name == "ClaudePermissions" {
						writes = append(writes, site{rel, fn, types.ExprString(x.Value)})
					}
				}
				return true
			})
		}
		for _, decl := range file.Decls {
			if fd, ok := decl.(*ast.FuncDecl); ok {
				visit(fd.Name.Name, fd)
			} else {
				visit("", decl)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	// A selector read is the only way to reach the field's value, and an
	// assignment through one (x.ClaudePermissions = ...) is a selector too, so
	// this one list covers reads and copies alike.
	var dispatchReads, resumeReads int
	for _, r := range reads {
		switch {
		case r.file == "cli/dispatch.go" && r.fn == "runDispatch":
			dispatchReads++
		case r.file == "cli/resume.go" && r.fn == "runResume":
			resumeReads++
		case r.file == "cli/retask.go" && r.fn == "checkOptionsAndPolicy":
			// retask's refusal-only read, described above.
		default:
			t.Errorf("ClaudePermissions may be read only in runDispatch and runResume; found %s in %s (%s)", r.detail, r.file, r.fn)
		}
	}
	if dispatchReads != 1 {
		t.Errorf("ClaudePermissions must be read in exactly one place in dispatch, runDispatch in cli/dispatch.go; found %v", reads)
	}
	if resumeReads == 0 {
		t.Errorf("runResume no longer reads ClaudePermissions; drop it from this pin")
	}
	for _, r := range reads {
		if strings.HasPrefix(r.file, "watch/") || r.file == "cli/watch.go" {
			t.Errorf("niwa watch must never read ClaudePermissions; found %s in %s (%s)", r.detail, r.file, r.fn)
		}
	}

	// A watch launch must never get a derived mode, whether by reading the
	// recorded posture or by calling the derivation on something it read
	// elsewhere and appending the result after a watch launch helper returns.
	programMode := map[string]int{"ProgramPermissionMode": 0, "ProgramResumeMode": 0}
	for _, d := range derives {
		if d.file == "launchplan/permission.go" && d.fn == "DerivePermissionMode" {
			continue // its own declaration
		}
		if _, ok := programMode[d.fn]; ok && d.file == "launchplan/program_mode.go" && (d.detail == d.fn || d.detail == "DerivePermissionMode") {
			programMode[d.fn]++
			continue // its own declaration, and the derivation inside it
		}
		inDispatch := d.file == "cli/dispatch.go" && d.fn == "runDispatch"
		inResume := d.file == "cli/resume.go" && d.fn == "runResume"
		if d.file == "cli/retask.go" && d.fn == "checkOptionsAndPolicy" {
			// retask derives the current mode only to refuse a looser one.
			continue
		}
		if !inDispatch && !inResume {
			t.Errorf("%s may only be called from runDispatch and runResume; found it in %s (%s)", d.detail, d.file, d.fn)
		}
	}
	for fn, uses := range programMode {
		if uses != 2 {
			t.Errorf("launchplan/program_mode.go declares %s and derives in it once; found %d uses", fn, uses)
		}
	}

	// Each writer runs the instance pipeline and copies that run's result.
	// RetryRepo is one: it runs runPipeline for one repository, and the
	// posture is instance-level, computed in runPipeline from the effective
	// configuration, so it records this run's posture exactly as Apply does.
	writerFile := map[string]string{
		"Apply":      "workspace/apply.go",
		"CreateWith": "workspace/apply.go",
		"RetryRepo":  "workspace/retry.go",
	}
	var fns []string
	for _, w := range writes {
		if file, ok := writerFile[w.fn]; !ok || w.file != file || w.detail != "result.claudePermissions" {
			t.Errorf("ClaudePermissions may only be set from the current run's pipeline result in CreateWith and Apply in workspace/apply.go and RetryRepo in workspace/retry.go; found %q in %s (%s)", w.detail, w.file, w.fn)
		}
		fns = append(fns, w.fn)
	}
	sort.Strings(fns)
	if !slices.Equal(fns, []string{"Apply", "CreateWith", "RetryRepo"}) {
		t.Errorf("ClaudePermissions must be set by exactly CreateWith, Apply and RetryRepo; found it set in %v", fns)
	}
}
