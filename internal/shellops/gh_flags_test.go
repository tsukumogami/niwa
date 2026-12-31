package shellops

import (
	"strings"
	"testing"
)

// Each guarded gh command reads the same with its flags as words of their
// own, joined in one word, and written --flag=value. A command with nothing to
// join has another order of its words in place of the joined form.
func TestGhGuardedCommandForms(t *testing.T) {
	const rerun = "?release-workflow"
	for _, tc := range []struct{ plain, joined, equals, want string }{
		{"gh pr merge 1 -s -d -t x -R o/r", "gh pr merge 1 -sdtx -Ro/r", "gh pr merge 1 --squash=true --subject=x --repo=o/r", "pr-merge"},
		{"gh pr close 1 -d -c x", "gh pr close 1 -dcx", "gh pr close 1 --comment=x", "pr-close"},
		{"gh pr comment 1 -b x", "gh pr comment 1 -bx", "gh pr comment 1 --body=x", "posting"},
		{"gh pr review 1 -a -b x", "gh pr review 1 -abx", "gh pr review 1 --approve --body=x", "posting"},
		{"gh issue comment 1 -b x", "gh issue comment 1 -bx", "gh issue comment 1 --body=x", "posting"},
		{"gh issue close 1 -r completed", "gh issue close 1 -rcompleted", "gh issue close 1 --reason=completed", "issue-close"},
		{"gh issue transfer 1 o/x -R o/r", "gh issue transfer 1 o/x -Ro/r", "gh issue transfer 1 o/x --repo=o/r", "issue-close"},
		{"gh release create v1 -d -t x", "gh release create v1 -dtx", "gh release create v1 --draft=true --title=x", "release-create"},
		{"gh release new v1 -d -t x", "gh release new v1 -dtx", "gh release new v1 --title=x", "release-create"},
		{"gh release edit v1 -n x --draft=false", "gh release edit v1 -nx --draft=false", "gh release edit v1 --notes=x --draft=false", "release-create"},
		{"gh workflow run prepare-release.yml -r main", "gh workflow run prepare-release.yml -rmain", "gh workflow run prepare-release.yml --ref=main", "release-workflow"},
		{"gh workflow run -f a=1 prepare-release.yml", "gh workflow run -fa=1 prepare-release.yml", "gh workflow run --raw-field=a=1 prepare-release.yml", "release-workflow"},
		{"gh run rerun -d -j 7", "gh run rerun -dj7", "gh run rerun --debug --job=7", rerun},
		{"gh repo delete o/r --yes", "gh repo delete --yes o/r", "gh repo delete o/r --yes=true", "repo-delete"},
		{"gh repo edit -d x -h https://x", "gh repo edit -dx -hhttps://x", "gh repo edit --description=x --homepage=https://x", "forge-settings"},
		{"gh repo archive o/r -y", "gh repo archive -y o/r", "gh repo archive o/r --yes=true", "forge-settings"},
		{"gh repo rename x -y -R o/r", "gh repo rename x -yRo/r", "gh repo rename x --yes --repo=o/r", "forge-settings"},
		{"gh repo sync -b main --force", "gh repo sync -bmain --force", "gh repo sync --branch=main --force=true", "force-push"},
		{"gh alias set -s x 'gh pr merge 1'", "gh alias set x -s 'gh pr merge 1'", "gh alias set --shell=true x 'gh pr merge 1'", "pr-merge"},

		{"gh api -i -X PUT repos/o/r/pulls/1/merge", "gh api -iXPUT repos/o/r/pulls/1/merge", "gh api -i --method=PUT repos/o/r/pulls/1/merge", "pr-merge"},
		{"gh api -i -X PUT repos/o/r/pulls/1/merge", "gh api -iX PUT repos/o/r/pulls/1/merge", "gh api -iX=PUT repos/o/r/pulls/1/merge", "pr-merge"},
		{"gh api -i -X DELETE repos/o/r", "gh api -iXDELETE repos/o/r", "gh api --method=DELETE repos/o/r", "repo-delete"},
		{"gh api -i -X PATCH repos/o/r", "gh api -iXPATCH repos/o/r", "gh api --method=PATCH repos/o/r", "forge-settings"},
		{"gh api -i -f state=closed repos/o/r/pulls/1", "gh api -ifstate=closed repos/o/r/pulls/1", "gh api --raw-field=state=closed repos/o/r/pulls/1", "pr-close"},
		{"gh api -i -F state=closed repos/o/r/issues/1", "gh api -iF state=closed repos/o/r/issues/1", "gh api -iF=state=closed repos/o/r/issues/1", "issue-close"},
		{"gh api -i -f body=x repos/o/r/issues/1/comments", "gh api -ifbody=x repos/o/r/issues/1/comments", "gh api --field=body=x repos/o/r/issues/1/comments", "posting"},
		{"gh api -i -f tag_name=v1 repos/o/r/releases", "gh api -iftag_name=v1 repos/o/r/releases", "gh api --raw-field=tag_name=v1 repos/o/r/releases", "release-create"},
		{"gh api -X PATCH -F draft=false repos/o/r/releases/1", "gh api -iXPATCH -Fdraft=false repos/o/r/releases/1", "gh api --method=PATCH --field=draft=false repos/o/r/releases/1", "release-create"},
		{"gh api -i -f ref=main repos/o/r/actions/workflows/prepare-release.yml/dispatches", "gh api -ifref=main repos/o/r/actions/workflows/prepare-release.yml/dispatches", "gh api --raw-field=ref=main repos/o/r/actions/workflows/prepare-release.yml/dispatches", "release-workflow"},
		{"gh api -i -X POST repos/o/r/actions/runs/5/rerun", "gh api -iXPOST repos/o/r/actions/runs/5/rerun", "gh api --method=POST repos/o/r/actions/runs/5/rerun", rerun},
		{"gh api -f ref=refs/tags/v1 repos/o/r/git/refs", "gh api -ifref=refs/tags/v1 repos/o/r/git/refs", "gh api --raw-field=ref=refs/tags/v1 repos/o/r/git/refs", "tag-push"},
		{"gh api -X PATCH -F force=true repos/o/r/git/refs/heads/x", "gh api -iXPATCH -Fforce=true repos/o/r/git/refs/heads/x", "gh api --method=PATCH --field=force=true repos/o/r/git/refs/heads/x", "force-push"},
		{"gh api -X PUT -f branch=main repos/o/r/contents/a", "gh api -iXPUT -fbranch=main repos/o/r/contents/a", "gh api --method=PUT --raw-field=branch=main repos/o/r/contents/a", "protected-push"},
	} {
		for form, cmd := range map[string]string{"plain": tc.plain, "joined": tc.joined, "equals": tc.equals} {
			opts := testOpts()
			opts.Posting = tc.want == "posting"
			if got := summary(Classify(cmd, opts)); got != tc.want {
				t.Errorf("%s: %s\n got: %q\nwant: %q", form, cmd, got, tc.want)
			}
		}
	}
}

// Flags are read by the rules of gh's flag library.
func TestGhFlagRules(t *testing.T) {
	runCases(t, []tcase{
		{name: "a value in the next word is no flag", cmd: "gh pr merge 1 -t --help", want: "pr-merge"},
		{name: "a joined letter takes the next word", cmd: "gh pr merge 1 -sb --help", want: "pr-merge"},
		{name: "a joined help letter", cmd: "gh pr merge 1 -sh", want: ""},
		{name: "help beside a short flag", cmd: "gh pr merge 1 -s -h", want: ""},
		{name: "the help letter of repo edit", cmd: "gh repo edit o/r -h", want: ""},
		{name: "the homepage letter of repo edit", cmd: "gh repo edit o/r -h https://x --enable-wiki", want: "forge-settings"},
		{name: "joined flags before the subcommand", cmd: "gh pr -db merge view 1", want: "pr-merge"},
		{name: "a repository before the subcommand", cmd: "gh pr -R o/r merge 1", want: "pr-merge"},
		{name: "a run-time flag before the subcommand", cmd: `gh pr "-$X" view merge 1`, want: "pr-merge"},
		{name: "a run-time repository after = before the group", cmd: `gh --repo="$R" pr merge 1`, want: "pr-merge"},
		{name: "a run-time repository joined before the group", cmd: `gh -R"$R" pr merge 1`, want: "pr-merge"},
		{name: "a run-time repository without quotes before the group", cmd: `gh --repo=$R pr view 1`, want: ghAll},
		{name: "a run-time repository joined, then a flag before the group", cmd: `gh -R"$R" -- pr view 1`, want: ghAll},
		{name: "a run-time repository joined, then a flag before the group", cmd: `gh -R"$R" -R o/r pr view 1`, want: ghAll},
		{name: "a flag's name with a run-time end before the group", cmd: `gh --re"$X"=o/r pr view 1`, want: ghAll},
		{name: "a run-time word before the group", cmd: `gh "$X" pr view 1`, want: ghAll},

		{name: "true and false: false", cmd: "gh release edit v1 --draft=false", want: "release-create"},
		{name: "true and false: 0", cmd: "gh release edit v1 --draft=0", want: "release-create"},
		{name: "true and false: F", cmd: "gh release edit v1 --draft=F", want: "release-create"},
		{name: "true and false: 1", cmd: "gh release edit v1 --draft=1", want: ""},
		{name: "true and false: T", cmd: "gh release edit v1 --draft=T", want: ""},
		{name: "true and false: neither", cmd: "gh release edit v1 --draft=no", want: "?release-create"},
		{name: "force off", cmd: "gh repo sync --force=false", want: ""},
		{name: "shell off", cmd: "gh alias set --shell=false x 'pr merge 1'", want: "pr-merge"},

		{name: "draft twice", cmd: "gh release edit v1 --draft --draft=false", want: "release-create ?release-create"},
		{name: "draft twice alike", cmd: "gh release edit v1 --draft --draft", want: "?release-create"},
		{name: "force twice", cmd: "gh repo sync --force --force=false", want: "force-push ?force-push"},
		{name: "shell twice", cmd: "gh alias set -s --shell=false x y", want: ghAll},
		{name: "method twice", cmd: "gh api -X GET --method=GET repos/o/r", want: ghAll},
		{name: "state twice", cmd: "gh api -f state=open -f state=closed repos/o/r/pulls/1", want: "pr-close ?pr-close"},
		{name: "query twice", cmd: "gh api graphql -f query='{ a }' -f query='{ b }'", want: gqlInput},
		{name: "labels twice", cmd: "gh api -f 'labels[]=a' -f 'labels[]=b' repos/o/r/issues/1", want: ""},
		{name: "a nested state", cmd: "gh api -f 'state[=closed' repos/o/r/issues/1", want: "?issue-close"},

		{name: "a state gh fills in", cmd: "gh api -F state={branch} repos/o/r/issues/1", want: "?issue-close"},
		{name: "a ref gh fills in", cmd: "gh api -F ref=refs/heads/:branch repos/o/r/git/refs", want: "?protected-push,tag-push"},
		{name: "a branch gh fills in the path", cmd: "gh api -XPATCH repos/{owner}/{repo}/git/refs/heads/{branch}", want: "?protected-push"},
		{name: "a branch gh fills in and force", cmd: "gh api -XPATCH -F force=true repos/{owner}/{repo}/git/refs/heads/{branch}", want: "force-push ?protected-push"},
		{name: "a DELETE of a branch gh fills in", cmd: "gh api -X DELETE repos/{owner}/{repo}/git/refs/heads/{branch}", want: "pr-close"},
		{name: "a DELETE of a ref gh fills in", cmd: "gh api -X DELETE repos/{owner}/{repo}/git/refs/{branch}", want: ghAll},
		{name: "a tag gh fills in the path", cmd: "gh api -X DELETE repos/{owner}/{repo}/git/refs/tags/{branch}", want: "tag-push"},
		{name: "a branch gh fills in under pulls", cmd: "gh api -XPUT repos/{owner}/{repo}/pulls/1/{branch}", want: ghAll},
		{name: "a branch gh fills in under runs", cmd: "gh api -XPOST repos/{owner}/{repo}/actions/runs/1/{branch}", want: ghAll},
		{name: "a branch gh fills in under branches", cmd: "gh api -XPUT repos/{owner}/{repo}/branches/x/{branch}", want: ghAll},
		{name: "a branch gh fills in as a pull request", cmd: "gh api -XPATCH repos/{owner}/{repo}/pulls/{branch}", want: ghAll},
		{name: "a branch gh fills in as an issue", cmd: "gh api -XPATCH repos/{owner}/{repo}/issues/{branch}", want: ghAll},
		{name: "a branch gh fills in under issues", cmd: "gh api -XPOST repos/{owner}/{repo}/issues/1/{branch}", want: ghAll},
		{name: "a branch gh fills in under actions", cmd: "gh api -XPOST repos/{owner}/{repo}/actions/{branch}", want: ghAll},
		{name: "a branch gh fills in as a run", cmd: "gh api -XPOST repos/{owner}/{repo}/actions/runs/{branch}", want: ghAll},
		{name: "a branch gh fills in as a job", cmd: "gh api -XPOST repos/{owner}/{repo}/actions/jobs/{branch}", want: ghAll},
		{name: "a branch gh fills in under jobs", cmd: "gh api -XPOST repos/{owner}/{repo}/actions/jobs/1/{branch}", want: ghAll},
		{name: "a branch gh fills in as a workflow", cmd: "gh api -XPOST repos/{owner}/{repo}/actions/workflows/{branch}", want: ghAll},
		{name: "a branch gh fills in under workflows", cmd: "gh api -XPOST repos/{owner}/{repo}/actions/workflows/ci.yml/{branch}", want: ghAll},
		{name: "a branch gh fills in under git", cmd: "gh api -XPOST repos/{owner}/{repo}/git/{branch}", want: ghAll},
		{name: "a branch gh fills in as an owner", cmd: "gh api -XPOST repos/{branch}/r/labels", want: ghAll},
		{name: "a branch gh fills in as a repository", cmd: "gh api -XPOST repos/o/{branch}/labels", want: ghAll},
		{name: "a new name for a branch gh fills in", cmd: "gh api repos/{owner}/{repo}/branches/{branch}/rename -f new_name=y", want: ""},
		{name: "the protection of a branch gh fills in", cmd: "gh api -XPUT repos/{owner}/{repo}/branches/{branch}/protection", want: "forge-settings"},
		{name: "a comment on a branch gh fills in", cmd: "gh api repos/{owner}/{repo}/commits/{branch}/comments -f body=x", want: ""},
		{name: "a status of a branch gh fills in", cmd: "gh api -X POST repos/{owner}/{repo}/statuses/{branch} -f state=success", want: ""},
		{name: "a label gh fills in", cmd: "gh api -XDELETE repos/{owner}/{repo}/labels/{branch}", want: ""},
		{name: "a repository gh fills in outside repos", cmd: "gh api -XPUT user/starred/{owner}/{repo}", want: ""},
		{name: "an owner gh fills in under orgs", cmd: "gh api orgs/{owner}/repos -f name=x", want: ""},
		{name: "a package gh fills in under orgs", cmd: "gh api -XDELETE orgs/{owner}/packages/container/{repo}/versions/5", want: ""},
		{name: "a segment gh fills in under orgs", cmd: "gh api -XPOST orgs/o/{repo}", want: ghAll},
		{name: "a branch gh fills in as an org", cmd: "gh api -XPOST orgs/{branch}/x", want: ghAll},
		{name: "a first segment gh fills in", cmd: "gh api -XPOST {branch}", want: ghAll},
		{name: "a full address with a repository gh fills in", cmd: "gh api -XPOST https://api.github.com/repos/{owner}/{repo}/issues/1/labels", want: ""},
		{name: "a full address with a branch gh fills in", cmd: "gh api -XPOST https://api.github.com/repos/{owner}/{repo}/{branch}", want: ghAll},
		{name: "a repository gh fills in the path", cmd: "gh api -XPUT repos/{owner}/{repo}/pulls/1/merge", want: "pr-merge"},
		{name: "draft as 0", cmd: "gh api -XPATCH -F draft=0 repos/o/r/releases/1", want: "?release-create"},
		{name: "draft as True", cmd: "gh api -XPATCH -F draft=True repos/o/r/releases/1", want: ""},
		{name: "force as 1", cmd: "gh api -XPATCH -F force=1 repos/o/r/git/refs/heads/x", want: "?force-push"},
		{name: "force as FALSE", cmd: "gh api -XPATCH -F force=FALSE repos/o/r/git/refs/heads/x", want: ""},
		{name: "two endpoints and a write", cmd: "gh api -XDELETE user repos/o/r", want: ghAll},
		{name: "two endpoints and a field", cmd: "gh api -f a=b user repos/o/r", want: ghAll},
		{name: "two endpoints and an input", cmd: "gh api --input x user repos/o/r", want: ghAll},
		{name: "two endpoints, graphql second", cmd: "gh api user graphql", want: ghAll},
		{name: "two endpoints, graphql first", cmd: "gh api graphql user", want: ghAll},
		{name: "two endpoints, one run-time", cmd: `gh api user "repos/$X"`, want: ghAll},
		{name: "two endpoints and a read", cmd: "gh api user repos/o/r", want: ""},
		{name: "two endpoints and a GET with a field", cmd: "gh api -XGET -f a=b user repos/o/r", want: ""},
		{name: "a helper's own api word", cmd: "q api a b c d e", want: ""},
		{name: "a helper's own api word and a run-time one", cmd: `q api deploy "$X"`, want: ""},
		{name: "a helper's own api word and its flags", cmd: "q api run -v -f conf.yml", want: ""},
		{name: "a helper's own api word and a joined flag", cmd: "q api -Pversion=1 test", want: ""},
		{name: "a helper's api word and a run-time method", cmd: `q api -X "$X" y`, want: ghAll},
		{name: "a helper's api word and two methods, one run-time", cmd: `q api -X GET -X "$X" y`, want: ghAll},
		{name: "a helper's own api word and three joined flags", cmd: "q api tests -x -q -v", want: ""},
		{name: "a helper's own api word and a run-time host", cmd: `q api up -H "$X" -p 8080`, want: ""},
		{name: "a helper's own api word, a switch and a method", cmd: "q api users --debug -X POST -f a=b", want: ""},
		{name: "a helper's own api word and a field twice", cmd: "q api repos/o/r/issues/1 -XPATCH -f state=open -f state=x", want: ""},
		{name: "a helper's own api word and a filled-in branch", cmd: "q api -X DELETE projects/:id/repository/branches/:branch", want: ""},
		{name: "a helper's own api word and a filled-in branch under heads", cmd: "q api -XPATCH repos/o/r/git/refs/heads/{branch}", want: ""},
		{name: "a run-time word beside an alias", cmd: `gh alias set "$X" 'pr view' 'pr merge 1'`, want: ghAll},

		{name: "an unknown flag of release edit", cmd: "gh release edit v1 --other", want: "?release-create"},
		{name: "an unknown letter of release edit", cmd: "gh release edit v1 -zn x", want: "?release-create"},
		{name: "a run-time word of repo sync", cmd: `gh repo sync "$X"`, want: "?force-push"},
		{name: "a run-time word beside a branch", cmd: "gh repo sync -b main ${X:+--force}", want: "?force-push"},
		{name: "a run-time branch", cmd: `gh repo sync o/r -b "$X"`, want: ""},
		{name: "help of a subcommand the gate knows", cmd: "gh pr merge 1 --help", want: ""},
		{name: "help after a word that is no subcommand", cmd: "gh pr other 1 --help", want: "?pr-close,pr-merge"},
		{name: "an unknown flag of repo sync", cmd: "gh repo sync --other", want: "?force-push"},
		{name: "an unknown flag of a write", cmd: "gh api --other -X DELETE repos/o/r/labels/x", want: ghAll},
		{name: "an unknown letter with others", cmd: "gh api -zi repos/o/r", want: ghAll},
		{name: "a run-time flag", cmd: `gh api "-$X" repos/o/r`, want: ghAll},
		{name: "a run-time word beside the path", cmd: `gh api "$X" repos/o/r`, want: ghAll},
		{name: "a run-time word beside the tag", cmd: `gh release edit v1 "$X"`, want: "?release-create"},
		{name: "a run-time value", cmd: `gh release edit v1 --draft="$X"`, want: "?release-create"},
		{name: "a run-time value that may be empty", cmd: `gh api -q"$Q" -XGET -f state=closed repos/o/r/issues/1`, want: ghAll},
		{name: "an alias from standard input", cmd: "gh alias set x -", want: ghAll},
	})
}

// A branch gh fills in under git/refs/heads says nothing where no branch is
// protected.
func TestGhFilledBranchNoneProtected(t *testing.T) {
	opts := testOpts()
	opts.ProtectedBranches = nil
	const cmd = "gh api -XPATCH repos/{owner}/{repo}/git/refs/heads/{branch}"
	if got := summary(Classify(cmd, opts)); got != "" {
		t.Errorf("Classify(%q) = %q, want no operation", cmd, got)
	}
}

// An unquoted glob stands for the names of files, so one that starts with a
// glob character may be a flag.
func TestGhGlobMayBeAFlag(t *testing.T) {
	runCases(t, []tcase{
		{name: "a star beside repo sync", cmd: "gh repo sync *", want: "?force-push"},
		{name: "a question mark beside repo sync", cmd: "gh repo sync ?-force", want: "?force-push"},
		{name: "a bracket beside repo sync", cmd: "gh repo sync [-]-force", want: "?force-push"},
		{name: "a star beside a branch", cmd: "gh repo sync -b main *force", want: "?force-push"},
		{name: "a glob beside force written out", cmd: "gh repo sync --force *", want: "force-push ?force-push"},
		{name: "a star beside the tag", cmd: "gh release edit v1 *", want: "?release-create"},
		{name: "a question mark beside the tag", cmd: "gh release edit v1 ?-draft=false", want: "?release-create"},
		{name: "a glob before the tag", cmd: "gh release edit *draft=false v1", want: "?release-create"},
		{name: "a glob beside an alias", cmd: "gh alias set x 'pr view' ?-shell", want: ghAll},
		{name: "a long brace word beside repo sync", cmd: "gh repo sync {--force" + strings.Repeat(",", 70) + "}", want: "gate-write ?force-push"},
		{name: "a long brace word beside the tag", cmd: "gh release edit v1 {--draft=false" + strings.Repeat(",", 70) + "}", want: "gate-write ?release-create"},

		{name: "a glob whose start is written out, repo sync", cmd: "gh repo sync o/r-*", want: ""},
		{name: "a glob whose start is written out, release edit", cmd: "gh release edit v* -n x", want: ""},
		{name: "a glob as a branch", cmd: "gh repo sync o/r -b *", want: ""},
		{name: "a quoted glob beside repo sync", cmd: "gh repo sync '*'", want: ""},
		{name: "a quoted glob beside the tag", cmd: `gh release edit v1 "?-draft=false"`, want: ""},
		{name: "a quoted glob beside an alias", cmd: "gh alias set x 'pr view' '*'", want: ""},
	})
}

// A word that may be a flag or the value of the one before it, and a field
// beside a body or a field whose name isn't on the line.
func TestGhFlagBesideOpenWord(t *testing.T) {
	runCases(t, []tcase{
		{name: "notes joined, then draft", cmd: `gh release edit v1 -n"$X" -n --draft=false`, want: "?release-create"},
		{name: "notes in the next word, then draft", cmd: `gh release edit v1 -n "$X" --draft=false`, want: "release-create"},
		{name: "notes joined, then notes", cmd: `gh release edit v1 -n"$X" -n text`, want: ""},
		{name: "a branch joined, then force", cmd: `gh repo sync -b"$X" -b --force`, want: "?force-push"},
		{name: "a branch in the next word, then force", cmd: `gh repo sync -b "$X" --force`, want: "force-push"},
		{name: "a branch joined, then a branch", cmd: `gh repo sync -b"$X" -b main`, want: ""},
		{name: "a filter joined, then a method", cmd: `gh api -q"$Q" -q -XDELETE repos/o/r`, want: ghAll},
		{name: "a filter in the next word, then a method", cmd: `gh api -q "$Q" -XDELETE repos/o/r`, want: "repo-delete"},
		{name: "a filter joined, then a filter", cmd: `gh api -q"$Q" -q .name repos/o/r`, want: ""},

		{name: "a filter joined, then a run-time cache time", cmd: `gh api repos/o/r/actions/runs -q"$Q" --cache "$C"`, want: ""},
		{name: "a filter joined, then a run-time host", cmd: `gh api repos/o/r -q"$Q" --hostname "$H"`, want: ""},
		{name: "notes joined, then a run-time title", cmd: `gh release edit v1 -n"$N" -t "$T"`, want: ""},
		{name: "a branch joined, then a run-time source", cmd: `gh repo sync o/r -b"$B" -s "$S"`, want: ""},

		{name: "a repository joined, then notes from standard input", cmd: `gh release edit v1 -R"$R" -F -`, want: ""},
		{name: "a repository joined, then notes that start with a dash", cmd: `gh release edit v1 -R"$R" -n '- fix a'`, want: ""},
		{name: "a filter joined, then a body from standard input", cmd: `gh api repos/o/r/labels -q"$Q" --input -`, want: ""},
		{name: "a repository joined, then a word with a run-time end", cmd: `gh release edit v1 -R"$R" -n "-$X"`, want: "?release-create"},

		{name: "draft written out, then a number as notes", cmd: `gh release edit v1 --draft=false -t"$T" -n '-5 a'`, want: "release-create ?release-create"},
		{name: "draft written out, then a flag as notes", cmd: `gh release edit v1 --draft=false -t"$T" -n --x`, want: "release-create ?release-create"},
		{name: "draft written out after a dash word", cmd: `gh release edit v1 -n"$X" -n -- --draft=false`, want: "release-create ?release-create"},
		{name: "force written out, then a flag as source", cmd: `gh repo sync --force -b"$B" -s -x`, want: "force-push ?force-push"},

		{name: "a state beside a body", cmd: "gh api -X PATCH repos/o/r/pulls/1 -f state=open --input body.json", want: "?pr-close"},
		{name: "a color beside a body", cmd: "gh api -X PATCH repos/o/r/labels/x -f color=fff --input body.json", want: ""},
		{name: "a force beside a body", cmd: "gh api -X PATCH repos/o/r/git/refs/heads/x -F force=false --input body.json", want: "?force-push"},
		{name: "a force beside a run-time sha", cmd: `gh api -X PATCH repos/o/r/git/refs/heads/x -F force=false -f sha="$X"`, want: ""},
		{name: "a query beside a body", cmd: "gh api graphql -f query='{ viewer { login } }' --input m.json", want: gqlInput},
		{name: "a query beside a run-time variable", cmd: `gh api graphql -f query='{ viewer { login } }' -F owner="$O"`, want: ""},
		{name: "a state beside a run-time field", cmd: `gh api -X PATCH repos/o/r/pulls/1 -f state=open -f "$X"`, want: "?pr-close"},
		{name: "a state beside a run-time title", cmd: `gh api -X PATCH repos/o/r/pulls/1 -f state=open -f title="$X"`, want: ""},
		{name: "a query beside a run-time field", cmd: `gh api graphql -f query='{ a }' -f "$X"`, want: gqlInput},
		{name: "a query beside a numbered variable", cmd: `gh api graphql -f query='{ a }' -F "ids[$i]=x" -F "n$i=1"`, want: ""},
		{name: "a state beside a numbered label", cmd: `gh api -X PATCH repos/o/r/issues/1 -f state=open -f "labels[$i]=x"`, want: ""},
		{name: "a state beside a field that starts alike", cmd: `gh api -X PATCH repos/o/r/issues/1 -f state=open -f "ST$i=x"`, want: "?issue-close"},
		{name: "a query beside a named field", cmd: `gh api graphql -f query='{ a }' -f "name=$X"`, want: ""},
	})
}

// A step that a flag or field written out on the line gives stays, also where
// another word can't be told from the line.
func TestGhStepWrittenOut(t *testing.T) {
	const merge = `gh api graphql -f query='mutation { mergePullRequest(input: {a: 1}) { x } }' `
	var cases []tcase
	for _, open := range []string{`-f "$k=$v"`, "--input body.json"} {
		for _, tc := range []struct{ cmd, want string }{
			{"gh api -X PATCH repos/o/r/pulls/1 -f state=closed ", "pr-close ?pr-close"},
			{"gh api -X PATCH repos/o/r/issues/1 -f state=closed ", "issue-close ?issue-close"},
			{"gh api -X PATCH repos/o/r/releases/1 -F draft=false ", "release-create ?release-create"},
			{"gh api -X PATCH repos/o/r/git/refs/heads/x -F force=true ", "force-push ?force-push"},
			{"gh api repos/o/r/git/refs -f ref=refs/tags/v1 ", "tag-push ?protected-push,tag-push"},
			{"gh api repos/o/r/git/refs -f ref=refs/heads/main ", "protected-push ?protected-push,tag-push"},
			{"gh api repos/o/r/git/refs -f ref=refs/heads/x ", "?protected-push,tag-push"},
			{"gh api -X PUT repos/o/r/contents/a -f branch=main ", "protected-push ?protected-push"},
			{merge, "pr-merge " + gqlInput},
		} {
			cases = append(cases, tcase{cmd: tc.cmd + open, want: tc.want})
		}
	}
	runCases(t, append(cases, []tcase{
		{name: "a merge beside a numbered field", cmd: merge + `-F "q$i=1"`, want: "pr-merge " + gqlInput},
		{name: "a merge beside another query", cmd: merge + "-f query='{ a }'", want: "pr-merge " + gqlInput},
		{name: "a merge beside a named field", cmd: merge + `-f "name=$X"`, want: "pr-merge"},
		{name: "a branch twice", cmd: "gh api -X PUT repos/o/r/contents/a -f branch=x -f branch=main", want: "protected-push ?protected-push"},
		{name: "a ref twice", cmd: "gh api repos/o/r/git/refs -f ref=refs/heads/x -f ref=refs/tags/v1", want: "tag-push ?protected-push,tag-push"},

		{name: "draft twice alike", cmd: "gh release edit v1 --draft=false --draft=false", want: "release-create ?release-create"},
		{name: "draft and a run-time draft", cmd: `gh release edit v1 --draft=false --draft="$D"`, want: "release-create ?release-create"},
		{name: "notes joined, then draft", cmd: `gh release edit v1 -n"$X" --draft=false`, want: "release-create ?release-create"},
		{name: "force twice alike", cmd: "gh repo sync --force --force", want: "force-push ?force-push"},
		{name: "a run-time force", cmd: `gh repo sync --force="$F"`, want: "force-push ?force-push"},
		{name: "force with neither true nor false", cmd: "gh repo sync --force=yes", want: "force-push ?force-push"},
		{name: "a branch joined, then force", cmd: `gh repo sync -b"$B" --force`, want: "force-push ?force-push"},

		{name: "shell twice", cmd: "gh alias set --shell --shell x 'gh pr merge 1'", want: "pr-merge " + ghAll},
		{name: "a run-time shell, gh's words", cmd: `gh alias set --shell="$S" x 'pr merge 1'`, want: "pr-merge " + ghAll},
		{name: "a run-time shell, a shell text", cmd: `gh alias set --shell="$S" x 'gh pr merge 1'`, want: "pr-merge " + ghAll},
		{name: "an unknown flag beside an alias", cmd: "gh alias set --other x 'pr merge 1'", want: "pr-merge " + ghAll},
		{name: "a run-time name beside another word", cmd: `gh alias set -s "$X" 'gh pr merge 1' y`, want: "pr-merge " + ghAll},
		{name: "a shell text in the alias", cmd: "gh alias set --other x '!gh pr merge 1'", want: "pr-merge " + ghAll},
	}...))
}

// Every method written out with -X counts, also beside one only known at run
// time, in any order.
func TestGhAPIEachMethodWrittenOut(t *testing.T) {
	runCases(t, []tcase{
		{name: "a run-time method, then PUT", cmd: `gh api -X "$M" -X PUT repos/o/r/pulls/1/merge`, want: "pr-merge " + ghAll},
		{name: "PUT, then a run-time method", cmd: `gh api -X PUT -X "$M" repos/o/r/pulls/1/merge`, want: "pr-merge " + ghAll},
		{name: "a run-time method joined, then PUT joined", cmd: `gh api -iX"$M" -iXPUT repos/o/r/pulls/1/merge`, want: "pr-merge " + ghAll},
		{name: "a run-time method, then --method=", cmd: `gh api --method="$M" --method=put repos/o/r/pulls/1/merge`, want: "pr-merge " + ghAll},
		{name: "two methods around a run-time one", cmd: `gh api -X DELETE -X "$M" -X PATCH repos/o/r`, want: "forge-settings repo-delete " + ghAll},
		{name: "two methods", cmd: "gh api -X DELETE -X PATCH repos/o/r", want: "forge-settings repo-delete " + ghAll},
		{name: "two methods of a branch", cmd: "gh api -X DELETE -X PATCH -F force=true repos/o/r/git/refs/heads/x", want: "force-push pr-close " + ghAll},
		{name: "a run-time method, then GET", cmd: `gh api -X "$M" -X GET repos/o/r/pulls/1/merge`, want: ghAll},
		{name: "a run-time method alone", cmd: `gh api -X "$M" repos/o/r/pulls/1/merge`, want: ghAll},
	})
}

// A field in which gh fills in a name is judged by what is written out, and
// stays unresolved.
func TestGhAPIFieldGhFillsIn(t *testing.T) {
	runCases(t, []tcase{
		{name: "a mutation with an owner", cmd: `gh api graphql -F query='mutation { mergePullRequest(input: {a: ":owner"}) { x } }'`, want: "pr-merge " + gqlInput},
		{name: "a mutation with a branch in braces", cmd: `gh api graphql -F query='mutation { mergePullRequest(input: {a: "{branch}"}) { x } }'`, want: "pr-merge " + gqlInput},
		{name: "a query with an owner", cmd: `gh api graphql -F query='{ repository(owner: ":owner") { id } }'`, want: gqlInput},
		{name: "a query from a file", cmd: "gh api graphql -F query=@{branch}.txt", want: gqlInput},
		{name: "a raw mutation", cmd: `gh api graphql -f query='mutation { mergePullRequest(input: {a: ":owner"}) { x } }'`, want: "pr-merge"},
		{name: "a tag with a branch", cmd: "gh api repos/o/r/git/refs -F ref=refs/tags/{branch}", want: "tag-push ?protected-push,tag-push"},
		{name: "a tag with a repository", cmd: "gh api repos/o/r/git/refs -F ref=refs/tags/:repo-1", want: "tag-push ?protected-push,tag-push"},
		{name: "a branch", cmd: "gh api repos/o/r/git/refs -F ref=refs/heads/{branch}", want: "?protected-push,tag-push"},
		{name: "a protected branch beside a sha", cmd: "gh api repos/o/r/git/refs -F ref=refs/heads/main -F sha={branch}", want: "protected-push"},
		{name: "a ref from a file", cmd: "gh api repos/o/r/git/refs -F ref=@refs/tags/{branch}", want: "?protected-push,tag-push"},
	})
}

// gh api takes a method by name from -X only: a header that names one is
// refused.
func TestGhAPIMethodFromXOnly(t *testing.T) {
	var cases []tcase
	for _, name := range []string{"X-HTTP-Method-Override", "x-http-method", "X-METHOD-OVERRIDE"} {
		for _, form := range []string{
			"-H '%: PUT'", "-H'%: PUT'", "-H='%: PUT'", "-iH '%:PUT'", "-iH'% : PUT'",
			"--header '%: PUT'", "--header='%: PUT'", "-H 'Accept: a' -H '%: PUT'", `-H "%: $X"`,
		} {
			cases = append(cases, tcase{cmd: "gh api " + strings.ReplaceAll(form, "%", name) + " repos/o/r", want: ghAll})
		}
	}
	cases = append(cases,
		tcase{name: "a run-time header", cmd: `gh api -H "$X" repos/o/r`, want: ghAll},
		tcase{name: "a run-time header, joined", cmd: `gh api -iH"$X" repos/o/r`, want: ghAll},
		tcase{name: "a header name with a run-time part", cmd: `gh api -H "X-$X: a" repos/o/r`, want: ghAll},
		tcase{name: "a run-time header value", cmd: `gh api -H "Accept: $X" repos/o/r`, want: ""},
		tcase{name: "ordinary headers", cmd: "gh api -H 'Accept: a' -iH 'X-A: b' repos/o/r", want: ""},
	)
	runCases(t, cases)
}

// Each flag of a set is there by its long name too, and one that decides a step
// is in the set of the command it decides.
func TestGhFlagSets(t *testing.T) {
	for key, set := range ghFlags {
		group, sub, _ := strings.Cut(key, " ")
		if sub != "" && group != "alias" && !ghGated[group][sub] {
			t.Errorf("%s: no such command", key)
		}
		for spelling, d := range set {
			if set[d.name] != d {
				t.Errorf("%s: %s has no long spelling", key, spelling)
			}
		}
	}
	for key, names := range map[string][]string{
		"release edit": {"--draft"}, "repo sync": {"--force"}, "alias set": {"--shell"},
		"run rerun": {"--job", "--repo"}, "workflow run": {"--repo"},
		"api": {"--method", "--field", "--raw-field", "--input", "--hostname"},
	} {
		for _, n := range names {
			if _, ok := ghFlags[key][n]; !ok {
				t.Errorf("%s: %s is missing", key, n)
			}
		}
	}
}
