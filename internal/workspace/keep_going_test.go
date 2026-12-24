package workspace

import (
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
)

// recordingMaterializer notes each repository it runs for, and fails for the
// one named in fail.
type recordingMaterializer struct {
	repos []string
	fail  string
}

func (m *recordingMaterializer) Name() string { return "recording" }

func (m *recordingMaterializer) Materialize(ctx *MaterializeContext) ([]string, error) {
	m.repos = append(m.repos, ctx.RepoName)
	if ctx.RepoName == m.fail {
		return nil, errors.New("the materializer failed on purpose")
	}
	return nil, nil
}

// failClones makes the harness's clones of the named repositories fail with
// a repository-not-found error whose URL carries user information, and every
// other clone find its repository already there. A failed clone leaves a file
// behind, as one cut short does. The harness makes every
// repository a clone, so the named ones are removed first: only a repository
// that isn't there is cloned. Retries are off, so a failed clone fails once.
func failClones(t *testing.T, h *setupVerdictHarness, names ...string) {
	t.Helper()
	orig := cloneBackoff
	cloneBackoff = []time.Duration{}
	t.Cleanup(func() { cloneBackoff = orig })
	for _, name := range names {
		if err := os.RemoveAll(filepath.Join(h.workspaceRoot, h.instanceName, "all", name)); err != nil {
			t.Fatal(err)
		}
	}
	h.applier.cloneRepo = func(_ context.Context, _, dir, _ string, _ *Reporter) (bool, error) {
		name := filepath.Base(dir)
		if slices.Contains(names, name) {
			if err := writeWork(filepath.Join(dir, "partial")); err != nil {
				return false, err
			}
			return false, errors.New("cloning " + name + ": exit status 128\nfatal: repository 'https://u:s3cret@host/o/" + name + ".git/' not found")
		}
		return false, nil
	}
}

// With KeepGoing a failed clone is that repository's result: the other
// clones finish, the sink hears the failure with its reason, the clone and
// content steps still run, the failed repository's directory is gone and
// nothing a per-repository step writes lands there, its state is recorded
// not cloned, and the outcome names it.
func TestCreateWith_KeepGoingRecordsAFailedClone(t *testing.T) {
	h := newSetupVerdictHarness(t, []string{"alpha", "beta", "gamma"}, nil)
	failClones(t, h, "beta")
	rec := &recordingMaterializer{}
	h.applier.Materializers = append(h.applier.Materializers, rec)
	sink := &recordingSink{}

	outcome, err := h.applier.CreateWith(context.Background(), h.cfg, h.niwaDir, h.workspaceRoot, h.instanceName, CreateOptions{Progress: sink, KeepGoing: true})
	if err != nil {
		t.Fatalf("CreateWith: %v\n%s", err, h.out.String())
	}
	instanceRoot := filepath.Join(h.workspaceRoot, h.instanceName)
	if outcome.InstanceRoot != instanceRoot {
		t.Errorf("InstanceRoot = %q, want %q", outcome.InstanceRoot, instanceRoot)
	}

	wantDetail := "fatal: repository 'https://host/o/beta.git/' not found"
	if len(outcome.Failed) != 1 || outcome.Failed[0] != (RepoFailure{Name: "beta", Reason: clidoc.CloneReasonUnreachable, Detail: wantDetail}) {
		t.Errorf("Failed = %+v, want beta unreachable with detail %q", outcome.Failed, wantDetail)
	}

	calls := strings.Join(sink.calls, "\n")
	for _, want := range []string{
		`repo-finished beta failed "unreachable" "` + wantDetail + `"`,
		`repo-finished alpha cloned "" ""`,
		`repo-finished gamma cloned "" ""`,
		"step-finished clone true",
		"step-started content",
	} {
		if !strings.Contains(calls, want) {
			t.Errorf("the sink never heard %q:\n%s", want, calls)
		}
	}
	if strings.Contains(calls, "s3cret") {
		t.Error("the user information reached the sink")
	}

	state, err := LoadState(instanceRoot)
	if err != nil {
		t.Fatalf("LoadState: %v", err)
	}
	if got := state.Repos["beta"]; got.Cloned || got.URL == "" {
		t.Errorf("beta's state = %+v, want its URL and cloned false", got)
	}
	for _, name := range []string{"alpha", "gamma"} {
		if !state.Repos[name].Cloned {
			t.Errorf("%s's state = %+v, want cloned", name, state.Repos[name])
		}
	}

	// The per-repository steps ran over the repositories that cloned, and
	// none of them wrote into the failed one's place.
	if _, err := os.Lstat(filepath.Join(instanceRoot, "all", "beta")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("something is at the failed repository's path: %v", err)
	}
	slices.Sort(rec.repos)
	if !slices.Equal(rec.repos, []string{"alpha", "gamma"}) {
		t.Errorf("the materializers ran for %v, want alpha and gamma", rec.repos)
	}
	for _, name := range []string{"alpha", "gamma"} {
		if _, err := os.Stat(filepath.Join(instanceRoot, "all", name)); err != nil {
			t.Errorf("%s is gone: %v", name, err)
		}
	}
}

// When every clone fails the instance is still kept: its state lists every
// repository not cloned and the outcome names all of them.
func TestCreateWith_KeepGoingKeepsTheInstanceWhenEveryCloneFails(t *testing.T) {
	h := newSetupVerdictHarness(t, []string{"alpha", "beta"}, nil)
	failClones(t, h, "alpha", "beta")
	rec := &recordingMaterializer{}
	h.applier.Materializers = append(h.applier.Materializers, rec)

	outcome, err := h.applier.CreateWith(context.Background(), h.cfg, h.niwaDir, h.workspaceRoot, h.instanceName, CreateOptions{KeepGoing: true})
	if err != nil {
		t.Fatalf("CreateWith: %v\n%s", err, h.out.String())
	}
	var names []string
	for _, f := range outcome.Failed {
		names = append(names, f.Name)
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{"alpha", "beta"}) {
		t.Errorf("Failed names %v, want alpha and beta", names)
	}
	state, err := LoadState(filepath.Join(h.workspaceRoot, h.instanceName))
	if err != nil {
		t.Fatalf("the instance's state is gone: %v", err)
	}
	for _, name := range []string{"alpha", "beta"} {
		if s, ok := state.Repos[name]; !ok || s.Cloned {
			t.Errorf("%s's state = %+v (listed %v), want listed and not cloned", name, s, ok)
		}
	}
	if len(rec.repos) != 0 {
		t.Errorf("the materializers ran for %v, want none", rec.repos)
	}
}

// Without KeepGoing a clone error ends the run and removes the instance, as
// every caller but make has always had it.
func TestCreateWith_WithoutKeepGoingAFailedCloneRemovesTheInstance(t *testing.T) {
	h := newSetupVerdictHarness(t, []string{"alpha", "beta"}, nil)
	failClones(t, h, "beta")

	outcome, err := h.applier.CreateWith(context.Background(), h.cfg, h.niwaDir, h.workspaceRoot, h.instanceName, CreateOptions{})
	if err == nil {
		t.Fatal("CreateWith succeeded with a failed clone")
	}
	if !strings.Contains(err.Error(), "cloning repo beta") {
		t.Errorf("error = %v, want the clone error", err)
	}
	if outcome.InstanceRoot != "" || len(outcome.Failed) != 0 {
		t.Errorf("outcome = %+v, want none", outcome)
	}
	if _, err := os.Lstat(filepath.Join(h.workspaceRoot, h.instanceName)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the instance is still there: %v", err)
	}
}

// A run the caller cancels ends as it does without KeepGoing: the clone the
// cancellation cut short isn't counted as a failed repository, the run
// returns an error, and the instance is removed.
func TestCreateWith_KeepGoingEndsTheRunWhenTheCallerCancels(t *testing.T) {
	h := newSetupVerdictHarness(t, []string{"alpha", "beta"}, nil)
	failClones(t, h, "beta")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h.applier.cloneRepo = func(_ context.Context, _, dir, _ string, _ *Reporter) (bool, error) {
		if filepath.Base(dir) == "beta" {
			cancel()
			return false, errors.New("cloning beta: signal: killed")
		}
		return false, nil
	}

	outcome, err := h.applier.CreateWith(ctx, h.cfg, h.niwaDir, h.workspaceRoot, h.instanceName, CreateOptions{KeepGoing: true})
	if err == nil {
		t.Fatal("CreateWith succeeded after the caller cancelled the run")
	}
	if len(outcome.Failed) != 0 {
		t.Errorf("Failed = %+v, want none: a cancelled clone isn't a failed repository", outcome.Failed)
	}
	if _, err := os.Lstat(filepath.Join(h.workspaceRoot, h.instanceName)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the instance is still there: %v", err)
	}
}

// TestRunPipeline_PerRepositoryLoopsRangeOverRepoSteps reads runPipeline's
// source. After repoSteps is set, a loop over classified is allowed only
// where its body writes repoSteps (the narrowing itself), repoIndex or
// installedGroups (the instance-level repo index and group content). Any
// other loop over the configured repositories there is a per-repository step
// and must range over repoSteps. A behaviour test sees a per-repository step
// run for a failed repository only when the harness configures something for
// that step to do; this sees it for every step, whatever is configured.
func TestRunPipeline_PerRepositoryLoopsRangeOverRepoSteps(t *testing.T) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "apply.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var body *ast.BlockStmt
	for _, d := range file.Decls {
		if fn, ok := d.(*ast.FuncDecl); ok && fn.Recv != nil && fn.Name.Name == "runPipeline" {
			body = fn.Body
		}
	}
	if body == nil {
		t.Fatal("apply.go has no runPipeline method")
	}

	isIdent := func(e ast.Expr, name string) bool {
		id, ok := e.(*ast.Ident)
		return ok && id.Name == name
	}
	var narrowed token.Pos
	ast.Inspect(body, func(n ast.Node) bool {
		as, ok := n.(*ast.AssignStmt)
		if ok && as.Tok == token.DEFINE && len(as.Lhs) == 1 && len(as.Rhs) == 1 &&
			isIdent(as.Lhs[0], "repoSteps") && isIdent(as.Rhs[0], "classified") {
			narrowed = as.Pos()
		}
		return true
	})
	if !narrowed.IsValid() {
		t.Fatal("runPipeline has no repoSteps := classified")
	}

	// writes reports whether body assigns to name, or to an element of it.
	writes := func(body *ast.BlockStmt, names ...string) bool {
		found := false
		ast.Inspect(body, func(n ast.Node) bool {
			as, ok := n.(*ast.AssignStmt)
			if !ok {
				return true
			}
			for _, lhs := range as.Lhs {
				if ix, ok := lhs.(*ast.IndexExpr); ok {
					lhs = ix.X
				}
				for _, name := range names {
					if isIdent(lhs, name) {
						found = true
					}
				}
			}
			return true
		})
		return found
	}

	perRepository := 0
	ast.Inspect(body, func(n ast.Node) bool {
		rs, ok := n.(*ast.RangeStmt)
		if !ok || rs.Pos() < narrowed {
			return true
		}
		switch {
		case isIdent(rs.X, "repoSteps"):
			perRepository++
		case isIdent(rs.X, "classified") && !writes(rs.Body, "repoSteps", "repoIndex", "installedGroups"):
			t.Errorf("%s: a loop after the narrowing ranges over classified; a per-repository step must range over repoSteps", fset.Position(rs.Pos()))
		}
		return true
	})
	// Repo content, plugin skills, payloads, materializers, the git exclude
	// and trust, setup scripts and the worktree refresh's groups.
	if perRepository < 7 {
		t.Errorf("runPipeline ranges over repoSteps %d times, want at least the 7 per-repository steps", perRepository)
	}
}

// KeepGoing covers clones only: a later failure still ends the run and
// removes the instance, failed clone and all.
func TestCreateWith_KeepGoingStillStopsOnAContentFailure(t *testing.T) {
	h := newSetupVerdictHarness(t, []string{"alpha", "beta"}, nil)
	failClones(t, h, "beta")
	h.applier.Materializers = append(h.applier.Materializers, &recordingMaterializer{fail: "alpha"})

	_, err := h.applier.CreateWith(context.Background(), h.cfg, h.niwaDir, h.workspaceRoot, h.instanceName, CreateOptions{KeepGoing: true})
	if err == nil || !strings.Contains(err.Error(), "failed on purpose") {
		t.Fatalf("CreateWith = %v, want the materializer's failure", err)
	}
	if _, err := os.Lstat(filepath.Join(h.workspaceRoot, h.instanceName)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the instance is still there: %v", err)
	}
}
