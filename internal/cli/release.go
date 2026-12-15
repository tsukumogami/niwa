package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/buildinfo"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/github"
	"github.com/tsukumogami/niwa/internal/release"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/workspace"
)

const (
	verbRelease = "release"

	releaseRepoFlag      = "repo"
	releaseBranchFlag    = "branch"
	releasePRFlag        = "pr"
	releaseWorkspaceFlag = "workspace"

	// The words a release add refuses with that aren't the forge's
	// contradictions (release.Reason*).
	releaseItemUnknown  = "release-item-unknown"
	releaseProofInvalid = "release-proof-invalid"
	releaseUnchecked    = "release-unchecked"
	releaseUnwritten    = "release-unwritten"
)

func init() {
	rootCmd.AddCommand(newReleaseCmd())
}

// newReleaseCmd builds the niwa release command group.
func newReleaseCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "release",
		Short: "Let a removal go past work a merged pull request holds",
		Long: `Record that a branch's commits are safe to lose because a merged pull
request holds them, and read the record of the removals that let such work go.

A squash merge lands a branch's changes as a new commit, so the branch's own
commits are in no remote branch and the default branch may not match them by
content either. The unpushed-work check then keeps the instance. A release
names the pull request that holds the commits; niwa asks the forge whether it
merged into the default branch with the branch's commit in it, and records the
release only when the forge confirms it.`,
	}
	cmd.AddCommand(newReleaseAddCmd(), newReleaseLogCmd())
	return cmd
}

func newReleaseAddCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "add <instance> --repo <repo> --branch <branch> --pr <url-or-number>",
		Short: "Release one branch of an instance on a merged pull request's proof",
		Long: `Release one branch of an instance, pinned to the commit it points at now.

--repo is the repository's path inside the instance, as niwa cleanup names it.
--pr is the pull request's URL on github.com or its number in that repository.
niwa reads the pull request and two compare answers from GitHub: the pull
request must be merged into the repository's default branch, and the branch's
commit must be in the history of its last head and not already in its base.
When the forge confirms all of that the release is recorded and a later
removal lets the branch go, as long as it still points at the same commit.
When the forge contradicts it, or can't be asked, nothing is recorded.`,
		Args: cobra.ExactArgs(1),
		RunE: runReleaseAdd,
	}
	cmd.Flags().String(releaseRepoFlag, "", "repository path inside the instance")
	cmd.Flags().String(releaseBranchFlag, "", "branch to release")
	cmd.Flags().String(releasePRFlag, "", "the merged pull request that holds the branch's commits: its URL or number")
	cmd.Flags().StringP(releaseWorkspaceFlag, "w", "", "workspace root or registered name")
	return cmd
}

func newReleaseLogCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "log [<instance>]",
		Short: "List the removals that let released work go",
		Long: `List the record of every removal that let released work go, newest first,
one line per released item. Records are kept for 30 days after the removal and
outlive the instance they name.`,
		Args: cobra.MaximumNArgs(1),
		RunE: runReleaseLog,
	}
	cmd.Flags().StringP(releaseWorkspaceFlag, "w", "", "workspace root or registered name")
	return cmd
}

// releaseRefusal is a release command that refused, with its reason word.
type releaseRefusal struct {
	Target string
	Word   string
	Detail string
}

func (e *releaseRefusal) Error() string {
	return fmt.Sprintf("niwa: error: cannot release %q: %s: %s", e.Target, e.Word, e.Detail)
}

func (e *releaseRefusal) RefusalReason() string { return e.Word }

func releaseRefuse(target, word, format string, args ...any) error {
	return &releaseRefusal{Target: target, Word: word, Detail: fmt.Sprintf(format, args...)}
}

// releaseForge is the forge release add checks proofs against. A variable
// so tests can hand it a fake; the real one is the GitHub API, with the
// token the removal environment resolves on first use.
var releaseForge = func(token func() string) release.Forge {
	return &githubReleaseForge{token: token}
}

// githubReleaseForge answers the proof check from the GitHub API.
type githubReleaseForge struct {
	token  func() string
	client *github.APIClient
}

func (f *githubReleaseForge) api() *github.APIClient {
	if f.client == nil {
		f.client = github.NewAPIClient(f.token())
	}
	return f.client
}

// releaseForgeErr turns a GitHub status error into the check's.
func releaseForgeErr(err error) error {
	var se *github.StatusError
	if errors.As(err, &se) {
		return &release.StatusError{Code: se.StatusCode, Err: err}
	}
	return err
}

func (f *githubReleaseForge) Repo(ctx context.Context, owner, repo string) (release.RepoInfo, error) {
	r, err := f.api().GetRepoDefault(ctx, owner, repo)
	if err != nil {
		return release.RepoInfo{}, releaseForgeErr(err)
	}
	return release.RepoInfo{DefaultBranch: r.DefaultBranch, Fork: r.Fork, Parent: r.Parent}, nil
}

func (f *githubReleaseForge) Pull(ctx context.Context, owner, repo string, n int) (release.PullInfo, error) {
	p, err := f.api().GetPullProof(ctx, owner, repo, n)
	if err != nil {
		return release.PullInfo{}, releaseForgeErr(err)
	}
	return release.PullInfo{
		Merged: p.Merged, BaseRef: p.BaseRef, BaseSHA: p.BaseSHA,
		BaseRepo: p.BaseRepo, BaseDefault: p.BaseDefault, HeadSHA: p.HeadSHA,
	}, nil
}

func (f *githubReleaseForge) Compare(ctx context.Context, owner, repo, base, head string) (string, error) {
	st, err := f.api().CompareStatus(ctx, owner, repo, base, head)
	return st, releaseForgeErr(err)
}

// releaseInstancePath resolves the instance a release command names: an
// instance directly under the workspace root by name first, then any target
// the session commands take.
func releaseInstancePath(root, arg string) (string, error) {
	if arg != "" && !strings.ContainsAny(arg, `/\`) && arg != "." && arg != ".." {
		dir := filepath.Join(root, arg)
		if _, err := removal.InstanceCreated(dir); err == nil {
			return dir, nil
		}
	}
	c, err := resolveSessionTarget(root, verbRelease, arg)
	if err != nil {
		return "", err
	}
	if c.InstancePath == "" {
		return "", releaseRefuse(arg, releaseItemUnknown, "the target names no instance in this workspace")
	}
	return c.InstancePath, nil
}

func runReleaseAdd(cmd *cobra.Command, args []string) error {
	repo, _ := cmd.Flags().GetString(releaseRepoFlag)
	branch, _ := cmd.Flags().GetString(releaseBranchFlag)
	proof, _ := cmd.Flags().GetString(releasePRFlag)
	wsValue, _ := cmd.Flags().GetString(releaseWorkspaceFlag)
	wsSet := cmd.Flags().Changed(releaseWorkspaceFlag)
	target := args[0]

	if repo == "" || branch == "" || proof == "" {
		return usageError("niwa: error: release add needs --%s, --%s and --%s", releaseRepoFlag, releaseBranchFlag, releasePRFlag)
	}
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	root, err := sessionWorkspaceRoot(verbRelease+" add", releaseWorkspaceFlag, wsSet, wsValue)
	if err != nil {
		return err
	}
	dir, err := releaseInstancePath(root, target)
	if err != nil {
		return err
	}
	instance := filepath.Base(dir)
	item := release.Item{Repo: path.Clean(filepath.ToSlash(repo)), Kind: release.KindBranch, Name: branch}
	if err := release.ValidateItem(item); err != nil {
		return releaseRefuse(instance, releaseItemUnknown, "%v", err)
	}

	unlock, err := takeInstanceLock(dir, "release add")
	if err != nil {
		return err
	}
	defer unlock()

	created, err := removal.InstanceCreated(dir)
	if err != nil {
		return releaseRefuse(instance, releaseItemUnknown, "instance %s records no creation time, so a release can't be bound to it", instance)
	}

	home := userHomeDir()
	env := newRemovalEnv(root, home, os.Getenv("PATH"))
	defer env.Close()
	branches, err := env.ReadBranches(ctx, dir)
	if err != nil {
		return releaseRefuse(instance, releaseItemUnknown, "the branches of instance %s couldn't be read: %v", instance, err)
	}
	commit := ""
	for _, b := range branches {
		if b.Repo == item.Repo && b.Name == item.Name {
			commit = b.Head
			break
		}
	}
	if commit == "" {
		return releaseRefuse(instance, releaseItemUnknown, "instance %s has no branch %s in repository %s", instance, item.Name, item.Repo)
	}

	// The repository on the forge is the one the workspace configuration
	// names, read from the root and never from the clone's own remote,
	// which the instance's agent can rewrite.
	cfg, err := loadWorkspaceConfig(root)
	if err != nil {
		return releaseRefuse(instance, releaseUnchecked, "the workspace configuration can't be read, so the repository's forge isn't known: %v", err)
	}
	cloneURL, _ := cloneURLsFromConfig(cfg)(path.Base(item.Repo))

	forge := releaseForge(func() string { return env.GitHubToken(ctx) })
	rel, err := releaseCheckAndPut(ctx, forge, home, root, instance, created, item, commit, cloneURL, proof)
	if err != nil {
		return err
	}
	fmt.Fprintf(cmd.OutOrStdout(), "niwa: released branch %s in %s of instance %s at %s on %s, checked\n", item.Name, item.Repo, instance, commit, rel.Proof)
	return nil
}

// releaseCheckAndPut asks forge whether proof holds item at commit and
// writes the release only when the forge confirms it. Every refusal leaves
// the instance's release set as it was, a release already in place for the
// item included, since nothing is written before the check passes.
func releaseCheckAndPut(ctx context.Context, forge release.Forge, home, root, instance string, created time.Time, item release.Item, commit, cloneURL, proof string) (release.Release, error) {
	verdict, err := release.Verify(ctx, forge, cloneURL, proof, commit)
	if err != nil {
		if errors.Is(err, release.ErrProofInvalid) {
			return release.Release{}, releaseRefuse(instance, releaseProofInvalid, "--%s takes a pull request URL on github.com or a pull request number", releasePRFlag)
		}
		return release.Release{}, releaseRefuse(instance, releaseItemUnknown, "%v", err)
	}
	// A contradiction is refused here, before anything that looks at
	// verdict.Cause. No uncheckable or acknowledged path may come ahead of
	// this check: the --unchecked acknowledgement only ever answers a proof
	// niwa couldn't check, never one the forge contradicted, and its tests
	// rely on this order. Verify's Detail names the pull request.
	if verdict.Contradiction != "" {
		return release.Release{}, releaseRefuse(instance, verdict.Contradiction, "%s; nothing was recorded", verdict.Detail)
	}
	if verdict.Cause != "" {
		return release.Release{}, releaseRefuse(instance, releaseUnchecked, "%s: %s; nothing was recorded", verdict.Cause, verdict.Detail)
	}

	rel := release.Release{
		Item:        item,
		Commit:      commit,
		Proof:       verdict.Proof,
		APIBase:     os.Getenv("NIWA_GITHUB_API_URL"),
		Checked:     true,
		ReleasedBy:  releaseAttribution(root),
		NiwaVersion: buildinfo.Version(),
		ReleasedAt:  time.Now().UTC(),
	}
	if err := release.Put(home, root, instance, created, rel); err != nil {
		return release.Release{}, releaseRefuse(instance, releaseUnwritten, "the release couldn't be written: %v", err)
	}
	return rel, nil
}

// releasePlace places release add's caller. A variable so tests can fix the
// placement.
var releasePlace = func(root string) attribution.Attribution { return callerplace.Place(root) }

// releaseAttribution is released_by for a new release: the kind, session
// and evidence callerplace.Place gives for the caller. A placement that
// can't stand in a record reads unknown with evidenceUnrecordablePlacement,
// so the release says niwa couldn't tell rather than say nothing.
func releaseAttribution(root string) release.Attribution {
	a := releasePlace(root)
	if a.Check(workspace.ValidSessionID) != nil {
		a = attribution.Attribution{Kind: attribution.Unknown, Evidence: evidenceUnrecordablePlacement}
	}
	r := release.Attribution{Kind: string(a.Kind), Session: a.Session, Evidence: []string{}}
	if a.Evidence != "" {
		r.Evidence = append(r.Evidence, a.Evidence)
	}
	return r
}

func runReleaseLog(cmd *cobra.Command, args []string) error {
	wsValue, _ := cmd.Flags().GetString(releaseWorkspaceFlag)
	wsSet := cmd.Flags().Changed(releaseWorkspaceFlag)
	root, err := sessionWorkspaceRoot(verbRelease+" log", releaseWorkspaceFlag, wsSet, wsValue)
	if err != nil {
		return err
	}
	instance := ""
	if len(args) == 1 {
		instance = args[0]
	}
	recs, err := release.Removals(userHomeDir(), root, time.Now(), instance)
	if err != nil {
		return fmt.Errorf("niwa: error: reading the removal records: %w", err)
	}
	writeReleaseLog(cmd.OutOrStdout(), recs)
	return nil
}

// writeReleaseLog prints one line per released item of every record, newest
// removal first.
func writeReleaseLog(w io.Writer, recs []release.Removal) {
	if len(recs) == 0 {
		fmt.Fprintln(w, "niwa: no removal let released work go in the last 30 days")
		return
	}
	for _, r := range recs {
		for _, rel := range r.Released {
			check := "checked"
			if !rel.Checked {
				check = "unchecked (" + rel.Cause + ")"
			}
			fmt.Fprintf(w, "%s  instance %s  %s %s %s at %s  %s  %s  released by %s\n",
				r.RemovedAt.UTC().Format(time.RFC3339), r.Instance, rel.Item.Repo, rel.Item.Kind, rel.Item.Name,
				rel.Commit, rel.Proof, check, rel.ReleasedBy.Kind)
		}
	}
}
