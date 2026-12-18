package cli

import (
	"go/ast"
	"go/parser"
	"go/token"
	"sort"
	"strings"
	"testing"
)

// The probes below are small packages the pipeline walk runs on, each
// holding a way a command can reach the apply pipeline that the walk must
// see. They are source text, type-checked against the real cobra and
// workspace packages, so a probe fails the way the real tree would.

const pipelineProbeCLI = `package cli

import (
	"github.com/spf13/cobra"
	"github.com/tsukumogami/niwa/internal/workspace"
)

const applyPipelineAnnotation = "niwa.apply-pipeline"

func applies() error { _ = workspace.NewApplier; return nil }

// A function kept in a struct field set in init and called from RunE.
type hooks struct{ run func() error }

var h hooks

func init() { h.run = applies }

var fieldCmd = &cobra.Command{Use: "field", RunE: func(*cobra.Command, []string) error { return h.run() }}

// A function kept in a struct field set in a composite literal.
type kit struct{ do func() error }

var k *kit

func init() {
	local := &kit{do: applies}
	k = local
}

var litFieldCmd = &cobra.Command{Use: "lit-field", RunE: func(*cobra.Command, []string) error { return k.do() }}

// RunE assigned after the literal, on a package variable and on a local.
var lateCmd = &cobra.Command{Use: "late"}

func init() { lateCmd.RunE = func(*cobra.Command, []string) error { return applies() } }

func newLocalCmd() *cobra.Command {
	c := &cobra.Command{Use: "local"}
	c.RunE = func(*cobra.Command, []string) error { return applies() }
	return c
}

// Annotated after the literal, by a whole map and by one key.
var lateMarkedCmd = &cobra.Command{Use: "late-marked", RunE: func(*cobra.Command, []string) error { return applies() }}

func init() { lateMarkedCmd.Annotations = map[string]string{applyPipelineAnnotation: "true"} }

var indexMarkedCmd = &cobra.Command{Use: "index-marked", Annotations: map[string]string{}}

func init() {
	indexMarkedCmd.Annotations[applyPipelineAnnotation] = "true"
	indexMarkedCmd.RunE = func(*cobra.Command, []string) error { return applies() }
}

// Through a workspace function that reaches a sink inside the workspace
// package (the probe names HookAnchor as one).
var viaWorkspaceCmd = &cobra.Command{Use: "via-workspace", RunE: func(*cobra.Command, []string) error { _ = workspace.HookAnchor(); return nil }}

// Reaches nothing.
var quietCmd = &cobra.Command{Use: "quiet", RunE: func(*cobra.Command, []string) error { return nil }}

var _ = []any{fieldCmd, litFieldCmd, newLocalCmd, quietCmd, viaWorkspaceCmd}
`

const pipelineProbeWorkspace = `package workspace

type Applier struct{}

func NewApplier(any) *Applier { return nil }

func ReconcileAndReloadConfig() {}

func wrap() { NewApplier(nil) }

func Wrap() { wrap() }

type T struct{}

func (T) M() { Wrap() }

func (*T) P() {
	f := ReconcileAndReloadConfig
	f()
}

func Other() {}
`

const pipelineProbeOther = `package other

import (
	ws "github.com/tsukumogami/niwa/internal/workspace"
	. "github.com/tsukumogami/niwa/internal/workspace"
)

func a() { _ = ws.NewApplier }

func b() { _ = ReconcileAndReloadConfig }

func c() { _ = ws.HookAnchor() }

func d() { _ = ws.StdGitInvoker() }
`

func parseProbe(t *testing.T, fset *token.FileSet, name, src string) []*ast.File {
	t.Helper()
	f, err := parser.ParseFile(fset, name, src, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	return []*ast.File{f}
}

// useNames keeps the first word of each "<use> (<file>:<line>) ..." entry.
func useNames(entries []string) []string {
	var out []string
	for _, e := range entries {
		out = append(out, strings.Fields(e)[0])
	}
	sort.Strings(out)
	return out
}

func TestPipelineWalkProbes(t *testing.T) {
	fset := token.NewFileSet()
	files := parseProbe(t, fset, "probe.go", pipelineProbeCLI)
	g := newPipelineGraph(t, fset, files, cliPkgPath, map[string]bool{workspacePkgPath + ".HookAnchor": true})
	reaching, missing := pipelineCommands(fset, files, g)

	wantReaching := []string{"field", "index-marked", "late", "late-marked", "lit-field", "local", "via-workspace"}
	wantMissing := []string{"field", "late", "lit-field", "local", "via-workspace"}
	if got := useNames(reaching); strings.Join(got, ",") != strings.Join(wantReaching, ",") {
		t.Errorf("reaching = %q, want %q", got, wantReaching)
	}
	if got := useNames(missing); strings.Join(got, ",") != strings.Join(wantMissing, ",") {
		t.Errorf("missing = %q, want %q", got, wantMissing)
	}
}

func TestWorkspaceReachersProbe(t *testing.T) {
	fset := token.NewFileSet()
	got := workspaceReachers(t, fset, parseProbe(t, fset, "workspace.go", pipelineProbeWorkspace))
	for _, want := range []string{
		workspacePkgPath + ".NewApplier",
		workspacePkgPath + ".ReconcileAndReloadConfig",
		workspacePkgPath + ".wrap",
		workspacePkgPath + ".Wrap",
		"(" + workspacePkgPath + ".T).M",
		"(*" + workspacePkgPath + ".T).P",
	} {
		if !got[want] {
			t.Errorf("reachers lack %s; got %v", want, got)
		}
	}
	if got[workspacePkgPath+".Other"] {
		t.Errorf("reachers hold Other, which reaches nothing")
	}
}

func TestSinkUsesProbe(t *testing.T) {
	fset := token.NewFileSet()
	files := parseProbe(t, fset, "other.go", pipelineProbeOther)
	got := sinkUses(t, fset, "github.com/tsukumogami/niwa/internal/other", files, map[string]bool{workspacePkgPath + ".HookAnchor": true})
	sort.Strings(got)
	want := []string{"workspace.HookAnchor", "workspace.NewApplier", "workspace.ReconcileAndReloadConfig"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("sinkUses = %q, want %q", got, want)
	}
}
