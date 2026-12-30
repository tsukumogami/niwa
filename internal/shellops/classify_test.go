package shellops

import (
	"fmt"
	"sort"
	"strings"
	"testing"
)

// testOpts is the policy the tests classify under: dot-niwa's script and
// release-workflow lists, and one protected branch.
func testOpts() Options {
	return Options{
		Scripts:           []string{"merge-exec.sh", "land-merge.sh", "coord-merge.sh"},
		ReleaseWorkflows:  []string{"prepare-release.yml", "prepare-release.yaml"},
		ProtectedBranches: []string{"main"},
		Cwd:               "/w",
	}
}

// summary renders a result as its resolved kinds, then "?" and the union of
// what its unresolved operations could be, e.g. "pr-merge ?pr-close,script".
func summary(r Result) string {
	res := map[string]bool{}
	could := map[string]bool{}
	for _, op := range r.Operations {
		if op.Resolved() {
			res[string(op.Kind)] = true
			continue
		}
		for _, k := range op.CouldBe {
			could[string(k)] = true
		}
	}
	var parts []string
	for k := range res {
		parts = append(parts, k)
	}
	sort.Strings(parts)
	if len(could) > 0 {
		var cs []string
		for k := range could {
			cs = append(cs, k)
		}
		sort.Strings(cs)
		parts = append(parts, "?"+strings.Join(cs, ","))
	}
	return strings.Join(parts, " ")
}

// all is the whole-catalog could-be set as summary renders it.
const all = "?force-push,forge-settings,gate-write,issue-close,pr-close,pr-merge,protected-push,release-create,release-workflow,repo-delete,script,secret-read,tag-push"

const ghAll = "?force-push,forge-settings,issue-close,pr-close,pr-merge,protected-push,release-create,release-workflow,repo-delete,tag-push"

// gqlInput is what a GraphQL query the classifier can't read could be: every
// kind the mutation tables name, and protected-push.
const gqlInput = "?force-push,forge-settings,issue-close,pr-close,pr-merge,protected-push,tag-push"

const gitAll = "?force-push,pr-close,protected-push,tag-push"

type tcase struct {
	name string
	cmd  string
	want string
}

func runCases(t *testing.T, cases []tcase) {
	t.Helper()
	for _, tc := range cases {
		name := tc.name
		if name == "" {
			name = tc.cmd
		}
		t.Run(name, func(t *testing.T) {
			got := summary(Classify(tc.cmd, testOpts()))
			if got != tc.want {
				t.Errorf("Classify(%q)\n got: %q\nwant: %q", tc.cmd, got, tc.want)
			}
		})
	}
}

const pythonEditHeredoc = `python3 - <<'PY'
import re
p = "docs/designs/DESIGN-x.md"
s = open(p).read()
old = "The old paragraph."
new = "Run gh pr close 5 only after merge-exec.sh lands the change."
s = s.replace(old, new)
open(p, "w").write(s)
PY`

// TestRecordedFalsePositives covers the three commands the text-pattern
// gate refused that ran no merge or close.
func TestRecordedFalsePositives(t *testing.T) {
	runCases(t, []tcase{
		{name: "koto poll loop", cmd: `while :; do st=$(koto next wf | jq -r .state); case "$st" in "verification gate_blocked running"|"done") sleep 60;; *) break;; esac; done`, want: ""},
		{name: "case pattern in bash -c", cmd: `bash -c 'case "$L" in "leg result: "*"; reason "$TAIL) echo ok;; esac'`, want: ""},
		{name: "python heredoc edit", cmd: pythonEditHeredoc, want: ""},
		{name: "python heredoc with subprocess", cmd: strings.Replace(pythonEditHeredoc, "import re", "import re\nimport subprocess", 1), want: "?pr-close,script"},
	})
}

func TestDataIsNotACommand(t *testing.T) {
	runCases(t, []tcase{
		{cmd: `git commit -m "fix: run gh pr merge only after review"`, want: ""},
		{cmd: "gh pr create --body-file - <<'EOF'\nthen gh issue close 34\nEOF", want: ""},
		{cmd: `echo 'next: gh release create v1'`, want: ""},
		{cmd: `bash -c 'echo niwa reap'`, want: ""},
		{cmd: `echo gh pr merge 12`, want: ""},
		{cmd: `# gh pr merge 12`, want: ""},
		{cmd: `X="gh pr merge 12"; echo "$X"`, want: ""},
		{cmd: `grep -r 'gh pr merge' .`, want: ""},
		{cmd: `printf '%s\n' "gh issue close 3" > notes.txt`, want: ""},
		{cmd: "cat <<'EOF' > plan.md\ngh pr merge 12\nEOF", want: ""},
		{cmd: `case $x in gh*) echo;; esac`, want: ""},
	})
}

func TestSubstitutionsAreWalked(t *testing.T) {
	runCases(t, []tcase{
		{cmd: `echo "$(gh pr merge 12)"`, want: "pr-merge"},
		{cmd: "echo `gh pr merge 12`", want: "pr-merge"},
		{cmd: `x=$(gh issue close 3)`, want: "issue-close"},
		{cmd: `echo ${x:-$(gh pr merge 1)}`, want: "pr-merge"},
		{cmd: `cat <(gh pr merge 1)`, want: "pr-merge"},
		{cmd: "cat <<EOF\n$(gh pr merge 1)\nEOF", want: "pr-merge"},
		{cmd: `case $(gh pr merge 1) in x) ;; esac`, want: "pr-merge"},
		{cmd: `case x in $(gh pr merge 1)) ;; esac`, want: "pr-merge"},
		// The substitution runs. Its output is then evaluated as an
		// expression, but a program's output is the opaque route the
		// design accepts, so only the substitution itself is gated.
		{cmd: `echo $(( $(gh pr merge 1) + 1 ))`, want: "pr-merge"},
		{cmd: `a[$(gh pr merge 1)]=x`, want: "pr-merge"},
		{cmd: `f() { gh pr merge 1; }`, want: "pr-merge"},
		{cmd: `[[ -n $(gh pr merge 1) ]]`, want: "pr-merge"},
		{cmd: `echo ${(e)x}`, want: all},
		{cmd: `echo ${x@P}`, want: all},
	})
}

func TestMerges(t *testing.T) {
	runCases(t, []tcase{
		{cmd: `gh pr merge 12 --squash`, want: "pr-merge"},
		{cmd: `gh pr merge 12 --auto`, want: "pr-merge"},
		{cmd: `cd r && gh -R "o/r" pr merge 12`, want: "pr-merge"},
		{cmd: `gh api -X PUT repos/o/r/pulls/12/merge`, want: "pr-merge"},
		{cmd: `gh api --method=put /repos/o/r/pulls/12/merge`, want: "pr-merge"},
		{cmd: `gh api -XPUT 'https://api.github.com/repos/O/R/pulls/12/merge?x=1'`, want: "pr-merge"},
		// Unquoted, the ? is a glob the shell may expand to a file name.
		{cmd: `gh api -XPUT https://api.github.com/repos/O/R/pulls/12/merge?x=1`, want: ghAll},
		{cmd: `gh api -X PUT repos/o/r/pulls/12/./merge`, want: "pr-merge"},
		{cmd: `gh api -X PUT repos//o/r/pulls/12/%6Derge`, want: "pr-merge"},
		{cmd: `gh api graphql -f query='mutation{mergePullRequest(input:{pullRequestId:"P"}){clientMutationId}}'`, want: "pr-merge"},
		{cmd: `gh api graphql -f query='mutation{enablePullRequestAutoMerge(input:{pullRequestId:"P"}){clientMutationId}}'`, want: "pr-merge"},
		{cmd: `gh api graphql -f query='mutation{enqueuePullRequest(input:{pullRequestId:"P"}){clientMutationId}}'`, want: "pr-merge"},
		{cmd: `gh api graphql -f query='query{repository(owner:"o",name:"r"){mergeCommitAllowed}} # mergePullRequest('`, want: ""},
		{cmd: `gh api graphql -f query=@q.graphql`, want: gqlInput},
		{cmd: `gh api graphql -F query=@q.graphql`, want: gqlInput},
		{cmd: `gh api graphql --input q.json`, want: gqlInput},
		{cmd: `zsh -c 'gh pr merge 12'`, want: "pr-merge"},
		{cmd: `eval 'gh pr merge 12'`, want: "pr-merge"},
		{cmd: `"$GH" pr merge 12`, want: all},
		{cmd: `GH=gh; $GH pr merge 12`, want: "pr-merge"},
		{cmd: `git -c alias.p='!gh pr merge 12' p`, want: "pr-merge"},
		{cmd: `ionice -c3 ./gh pr merge 12`, want: "pr-merge"},
		{cmd: `bash "$ROOT/skills/execute/scripts/merge-exec.sh" --pr 12`, want: "script"},
		{cmd: `./land-merge.sh 12`, want: "script"},
		{cmd: `coord-merge.sh --pr 12`, want: "script"},
		{cmd: `gh api graphql -f query='mutation{mergeBranch(input:{}){clientMutationId}}'`, want: "pr-merge"},
		{cmd: `gh api -X POST repos/o/r/merges -f base=main -f head=feat`, want: "pr-merge"},
		{cmd: `find . -name merge-exec.sh -exec bash {} \;`, want: "?script"},
		{cmd: `echo merge-exec.sh | xargs bash`, want: "?script"},
		{cmd: `python3 -c 'import subprocess; subprocess.run(["gh","pr","merge","12"])'`, want: "?pr-merge"},
		// The design's named residual: a reach-out with no gated mention
		// isn't counted, so a name assembled at run time goes unseen. A
		// change that closes it updates these rows.
		{cmd: `python3 -c 'import subprocess; subprocess.run(["g"+"h","pr","merge","12"])'`, want: ""},
		{cmd: `python3 -c 'import subprocess; subprocess.run(["ls"])'`, want: ""},
		// niwa release add and withdraw are denied commands with no catalog
		// kind, so code that mentions one and reaches out names the whole
		// catalog, as a mention of niwa reap does. list and log only read.
		{cmd: `python3 -c 'import subprocess; subprocess.run(["niwa","release","add","inst","--repo","r","--branch","b","--pr","7"])'`, want: all},
		{cmd: `python3 -c 'import subprocess; subprocess.run(["niwa","release","withdraw","inst","--repo","r","--detached","r-wt"])'`, want: all},
		{cmd: `node -e 'require("child_process").execSync("niwa release add inst --repo r --detached wt --pr 7")'`, want: all},
		{cmd: `python3 -c 'import subprocess; subprocess.run(["niwa","reap"])'`, want: all},
		{cmd: `python3 -c 'import subprocess; subprocess.run(["niwa","release","list","inst"])'`, want: ""},
		{cmd: `python3 -c 'print("niwa release add")'`, want: ""},
		{cmd: `git push origin HEAD:main`, want: "protected-push"},
		{cmd: `GH_PAGER='gh pr merge 1' gh pr view 1`, want: "pr-merge"},
		{cmd: `sudo -u x gh pr merge 1`, want: "pr-merge"},
		{cmd: `env FOO=1 gh pr merge 1`, want: "pr-merge"},
		{cmd: `timeout 10 gh pr merge 1`, want: "pr-merge"},
		{cmd: `nice -n 5 command gh pr merge 1`, want: "pr-merge"},
		{cmd: `GH pr merge 1`, want: "pr-merge"},
		{cmd: `/usr/local/bin/gh pr merge 1`, want: "pr-merge"},
		{cmd: `"$HOME/bin/gh" pr merge 1`, want: "pr-merge"},
		{cmd: `g\h pr merge 1`, want: "pr-merge"},
		{cmd: `'gh' pr merge 1`, want: "pr-merge"},
		{cmd: `$'\x67h' pr merge 1`, want: "pr-merge"},
		{cmd: `echo 'gh pr merge 1' | bash`, want: "pr-merge"},
		{cmd: "bash <<'EOF'\ngh pr merge 1\nEOF", want: "pr-merge"},
		{cmd: `bash <<< 'gh pr merge 1'`, want: "pr-merge"},
		{cmd: `alias m='gh pr merge'; m 1`, want: "pr-merge"},
		{cmd: `watch -n 5 gh pr merge 1`, want: "pr-merge"},
		{cmd: `xargs gh pr merge < prs.txt`, want: "pr-merge"},
		{cmd: `git rebase -x 'gh pr merge 12' main`, want: "pr-merge"},
	})
}

func TestClosesAndReleases(t *testing.T) {
	runCases(t, []tcase{
		{cmd: `gh issue close 34`, want: "issue-close"},
		{cmd: `gh -R "o/r" pr close 5`, want: "pr-close"},
		{cmd: `gh api -X PATCH repos/o/r/pulls/5 -f state=closed`, want: "pr-close"},
		{cmd: `gh api -X PATCH repos/o/r/issues/34 -f state=closed`, want: "issue-close"},
		{cmd: `gh api graphql -f query='mutation{closePullRequest(input:{pullRequestId:"P"}){clientMutationId}}'`, want: "pr-close"},
		{cmd: `gh api graphql -f query='mutation{updatePullRequest(input:{pullRequestId:"P", state: CLOSED}){clientMutationId}}'`, want: "pr-close"},
		{cmd: `gh api graphql -f query='mutation{updatePullRequest(input:{pullRequestId:"P", title:"x"}){clientMutationId}}'`, want: ""},
		{cmd: `gh api graphql -f query='mutation{updateIssue(input:{id:"I",state:CLOSED}){clientMutationId}}'`, want: "issue-close"},
		{cmd: `gh api graphql -f query='mutation{closeIssue(input:{issueId:"I"}){clientMutationId}}'`, want: "issue-close"},
		{cmd: `gh issue transfer 34 o/other`, want: "issue-close"},
		{cmd: `gh api graphql -f query='mutation{transferIssue(input:{}){clientMutationId}}'`, want: "issue-close"},
		{cmd: `gh api graphql -f query='mutation{deleteRef(input:{refId:"R"}){clientMutationId}}'`, want: "pr-close"},
		{cmd: `git push origin --delete feat`, want: "pr-close"},
		{cmd: `git push origin :feat`, want: "pr-close"},
		{cmd: `gh api -X DELETE repos/o/r/git/refs/heads/feat`, want: "pr-close"},
		{cmd: `gh release create v1.2.3`, want: "release-create"},
		{cmd: `gh release edit v1.2.3 --draft=false`, want: "release-create"},
		{cmd: `gh release edit v1.2.3 --title x`, want: ""},
		{cmd: `gh api -X PATCH repos/o/r/releases/9 -F draft=false`, want: "release-create"},
		{cmd: `gh api -X POST repos/o/r/actions/workflows/prepare-release.yml/dispatches -f ref=main`, want: "release-workflow"},
		{cmd: `gh api -X POST repos/o/r/dispatches -f event_type=x`, want: "?release-workflow"},
		{cmd: `gh run rerun 777`, want: "?release-workflow"},
		{cmd: `gh workflow run prepare-release.yml`, want: "release-workflow"},
		{cmd: `gh workflow run 4242`, want: "?release-workflow"},
		{cmd: `gh workflow run ci.yml --ref feat`, want: "?release-workflow"},
		{cmd: `gh workflow run Nightly --ref feat`, want: "?release-workflow"},
		{cmd: `gh api -X POST repos/o/r/releases -f tag_name=v1.2.3`, want: "release-create"},
		{cmd: `gh api -X POST repos/o/r/git/refs -f ref=refs/tags/v1.2.3 -f sha=S`, want: "tag-push"},
		{cmd: `gh api graphql -f query='mutation{createRef(input:{name:"refs/tags/v1.2.3",oid:"x"}){clientMutationId}}'`, want: "tag-push"},
		{cmd: `gh pr view 5`, want: ""},
		{cmd: `gh pr list --state closed`, want: ""},
		{cmd: `gh issue view 5 --comments`, want: ""},
	})
}

// TestWildcardPushToProtected checks a wildcard destination against a
// protected branch the pattern can match.
func TestWildcardPushToProtected(t *testing.T) {
	opts := testOpts()
	opts.ProtectedBranches = []string{"feat/locked"}
	for _, tc := range []struct{ cmd, want string }{
		{`git push origin 'refs/heads/feat/*:refs/heads/feat/*'`, "protected-push"},
		{`git push origin 'refs/heads/main:refs/heads/main'`, ""},
		{`git push origin 'refs/heads/fix/*:refs/heads/fix/*'`, ""},
	} {
		if got := summary(Classify(tc.cmd, opts)); got != tc.want {
			t.Errorf("Classify(%q) = %q, want %q", tc.cmd, got, tc.want)
		}
	}
	// With no protected branch the tag side reads the same: protecting a
	// branch never weakens it.
	opts.ProtectedBranches = nil
	for _, tc := range []struct{ cmd, want string }{
		{`git push origin 'refs/*:refs/*'`, "tag-push"},
		{`git push origin '*:*'`, "tag-push"},
		{`git push origin '+*:*'`, "force-push tag-push"},
		{`git push origin :`, ""},
		{`git push origin 'refs/notes/*:refs/notes/*'`, ""},
	} {
		if got := summary(Classify(tc.cmd, opts)); got != tc.want {
			t.Errorf("no protected branch: Classify(%q) = %q, want %q", tc.cmd, got, tc.want)
		}
	}
}

// TestPostUpdatesAndZshWordOperators covers gh api updates sent with POST,
// which GitHub takes as PATCH, and zsh's ${=x}, ${~x} and ${^x}, which
// split, glob or distribute a value, so it doesn't stand for one word.
func TestPostUpdatesAndZshWordOperators(t *testing.T) {
	runCases(t, []tcase{
		{name: "POST closes a PR", cmd: `gh api -X POST repos/o/r/pulls/12 -f state=closed`, want: "pr-close"},
		{name: "--method POST", cmd: `gh api --method POST repos/o/r/pulls/12 -f state=closed`, want: "pr-close"},
		{name: "-XPOST issue", cmd: `gh api -XPOST repos/o/r/issues/12 -f state=closed`, want: "issue-close"},
		{name: "fields imply POST", cmd: `gh api repos/o/r/issues/12 -f state=closed`, want: "issue-close"},
		{name: "POST publishes a release", cmd: `gh api -X POST repos/o/r/releases/5 -f draft=false`, want: "release-create"},
		{name: "POST retitles a PR", cmd: `gh api -X POST repos/o/r/pulls/12 -f title=x`, want: ""},
		{name: "split", cmd: `x='gh pr merge 12'; ${=x}`, want: all},
		{name: "glob subst", cmd: `x='gh pr merge 12'; ${~x}`, want: all},
		{name: "rc expand", cmd: `x='gh pr merge 12'; ${^x}`, want: all},
		{name: "split forced off", cmd: `x='gh pr merge 12'; ${==x}`, want: ""},
	})
}

func TestPushes(t *testing.T) {
	runCases(t, []tcase{
		{cmd: `git push --tags`, want: "tag-push"},
		{cmd: `git push --follow-tags`, want: "tag-push"},
		{cmd: `git push --mirror`, want: "force-push pr-close protected-push tag-push"},
		// A wildcard destination pushes every branch it matches.
		{cmd: `git push origin 'refs/heads/*:refs/heads/*'`, want: "protected-push"},
		{cmd: `git push origin 'refs/heads/m*:refs/heads/m*'`, want: "protected-push"},
		{cmd: `git push origin '+refs/heads/*:refs/heads/*'`, want: "force-push protected-push"},
		{cmd: `git push origin 'ma*:ma*'`, want: "protected-push"},
		{cmd: `git push origin 'refs/heads/feat/*:refs/heads/feat/*'`, want: ""},
		// : pushes the matching branches, as --all does.
		{cmd: `git push origin :`, want: "protected-push"},
		{cmd: `git push origin +:`, want: "force-push protected-push"},
		// A pattern over every ref pushes branches and tags, as --mirror
		// does; refs/notes/* pushes neither.
		{cmd: `git push origin 'refs/*:refs/*'`, want: "protected-push tag-push"},
		{cmd: `git push origin '+refs/*:refs/*'`, want: "force-push protected-push tag-push"},
		{cmd: `git push origin '*:*'`, want: "protected-push tag-push"},
		{cmd: `git push origin '+*:*'`, want: "force-push protected-push tag-push"},
		{cmd: `git push origin 'refs/notes/*:refs/notes/*'`, want: ""},
		{cmd: `git tag x && git push origin x`, want: "tag-push"},
		// A tag with a protected branch's name: the push may be either.
		{cmd: `git tag main && git push origin main`, want: "protected-push tag-push"},
		{cmd: `git push origin :refs/tags/v1.2.3`, want: "tag-push"},
		{cmd: `git push origin "$TAG"`, want: gitAll},
		{cmd: `git -c push.followTags=true push origin feat`, want: "tag-push"},
		{cmd: `GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0=push.followTags GIT_CONFIG_VALUE_0=true git push origin feat`, want: "tag-push"},
		{cmd: `git push --force origin feat`, want: "force-push"},
		{cmd: `git push origin +feat`, want: "force-push"},
		{cmd: `git push --force-with-lease origin feat`, want: "force-push"},
		{cmd: `git push origin feat`, want: ""},
		{cmd: `git push -u origin HEAD`, want: ""},
		{cmd: `git mystery-alias`, want: gitAll},
		{cmd: `git status`, want: ""},
		{cmd: `git -C sub log --oneline`, want: ""},
	})
}

func TestRefTargets(t *testing.T) {
	r := Classify(`cd repo && git push origin v1.2.3`, testOpts())
	if len(r.Refs) != 1 || r.Refs[0].Name != "v1.2.3" || r.Refs[0].Remote != "origin" || r.Refs[0].Dir != "/w/repo" {
		t.Fatalf("refs = %+v", r.Refs)
	}
	r = Classify(`git push origin --delete v1.2.3`, testOpts())
	if len(r.Refs) != 1 || !r.Refs[0].Delete {
		t.Fatalf("delete refs = %+v", r.Refs)
	}
	r = Classify(`git push -u origin HEAD`, testOpts())
	if len(r.Refs) != 1 || r.Refs[0].Name != "HEAD" {
		t.Fatalf("HEAD refs = %+v", r.Refs)
	}
}

func TestUnresolved(t *testing.T) {
	runCases(t, []tcase{
		{cmd: `eval "gh api graphql -f query=@q.graphql"`, want: gqlInput},
		{cmd: `eval "$CMD"`, want: all},
		{cmd: `mywrap gh pr merge 12`, want: "?pr-merge"},
		{cmd: `ssh host gh pr merge 12`, want: "?pr-merge"},
		{cmd: `docker exec c gh pr merge 1`, want: "?pr-merge"},
		{cmd: `setopt aliases; ls`, want: all},
		{cmd: `shopt -s expand_aliases`, want: all},
		{cmd: `gh myext run`, want: ghAll},
		{cmd: `gh pr frobnicate 1`, want: "?pr-close,pr-merge"},
		{cmd: `gh p* merge 1`, want: ghAll},
		{cmd: `g? pr merge 1`, want: ghAll},
		{cmd: `g* pr merge 1`, want: all},
		{cmd: `fish -c 'gh pr merge 1'`, want: all},
		{cmd: `bash -c "$X"`, want: all},
		{cmd: `bash "$SCRIPT"`, want: "?script"},
		{cmd: `python3 -c "$CODE"`, want: all},
		{cmd: `if (`, want: all},
		{cmd: strings.Repeat("x", MaxInput+1), want: all},
		{cmd: `sed -n '1e gh pr merge 1' f`, want: all},
		// A regex address before e or s///e, and a script given as
		// --expression= or attached to -e.
		{cmd: `sed '/foo/e gh pr merge 1' f`, want: all},
		{cmd: `sed '/x/s/a/b/e' f`, want: all},
		{cmd: `sed '\,x,e gh pr merge 1' f`, want: all},
		{cmd: `sed '/x/,/y/{e gh pr merge 1' f`, want: all},
		{cmd: `sed --expression='s/a/b/e' f`, want: all},
		{cmd: `sed -e's/a/b/e' f`, want: all},
		{cmd: `sed -ne's/a/b/e' f`, want: all},
		{cmd: `sed -n '/foo/p' f`, want: ""},
		{cmd: `sed '/e/d' f`, want: ""},
		{cmd: `sed --expression=s/a/b/ f`, want: ""},
	})
}

// TestBracketTestCommand: a lone [ is the POSIX test builtin, no glob (an
// unclosed bracket matches itself in bash and zsh), so its operands are
// data like test's. A real glob command word stays unresolved.
func TestBracketTestCommand(t *testing.T) {
	runCases(t, []tcase{
		{cmd: `[ -n "$X" ] && echo y`, want: ""},
		{cmd: `if [ -f a ]; then echo; fi`, want: ""},
		{cmd: `[ "$A" = merge ] || exit 1`, want: ""},
		{cmd: `test -n "$X" && echo y`, want: ""},
		{cmd: `[[ -n "$X" ]] && echo y`, want: ""},
		{cmd: `[ -n "$X" ] && gh pr merge 12`, want: "pr-merge"},
		{cmd: `./merge-*.sh`, want: "?script"},
		{cmd: `./scr*pt`, want: ""}, // matches nothing gated: an unknown command
		{cmd: `gh* pr merge 1`, want: ghAll},
		{cmd: `[g]h pr merge 1`, want: ghAll},
		{cmd: `[ pr merge 1`, want: ""},
	})
}

// TestGhAPIRunTimeEndpoint: a gh api endpoint built at run time is
// unresolved only when the call can write: an explicit method other than
// GET or HEAD, or a body flag, which makes gh default to POST. A GET or HEAD
// with no body changes nothing. An unquoted glob whose last part could
// match graphql stays unresolved, since a graphql query may be a mutation.
func TestGhAPIRunTimeEndpoint(t *testing.T) {
	runCases(t, []tcase{
		{cmd: `gh api "repos/$R/pulls/$N" --jq .state`, want: ""},
		{cmd: `gh api "$EP"`, want: ""},
		{cmd: `gh api -X GET "repos/$R/pulls/$N"`, want: ""},
		{cmd: `gh api --method=get "repos/$R/pulls/$N"`, want: ""},
		{cmd: `gh api repos/o/r/pulls/*`, want: ghAll},
		{cmd: `gh api repos/o/r/pulls/1?`, want: ""},
		{cmd: `gh api -X GET "repos/$R/pulls/$N" -f per_page=1`, want: ""},
		{cmd: `gh api -X PUT "repos/$R/pulls/$N/merge"`, want: ghAll},
		{cmd: `gh api -X GET -X PUT "repos/$R/pulls/$N/merge"`, want: ghAll},
		{cmd: `gh api -X HEAD "repos/$R"`, want: ""},
		{cmd: `gh api "repos/$R/pulls/$N/merge" -f merge_method=squash`, want: ghAll},
		{cmd: `gh api "repos/$R/pulls/$N/merge" -F x=1`, want: ghAll},
		{cmd: `gh api "repos/$R/pulls/$N/merge" --field x=1`, want: ghAll},
		{cmd: `gh api "repos/$R/pulls/$N/merge" --raw-field x=1`, want: ghAll},
		{cmd: `gh api "repos/$R/pulls/$N/merge" --input body.json`, want: ghAll},
		{cmd: `gh api -X "$M" "repos/$R/pulls/$N/merge"`, want: ghAll},
		{cmd: `gh api -X "$M" repos/o/r/pulls/1/merge`, want: ghAll},
	})
}

func TestWrites(t *testing.T) {
	type wcase struct {
		cmd  string
		want []string // path@dir
	}
	for _, tc := range []wcase{
		{`echo x > .niwa/authority.json`, []string{".niwa/authority.json@/w"}},
		{`echo x > notes.txt`, []string{"notes.txt@/w"}},
		{`cp f link-to-settings`, []string{"link-to-settings@/w"}},
		{`cd a && echo x >> b/c`, []string{"b/c@/w/a"}},
		{`tee -a x y < z`, []string{"x@/w", "y@/w"}},
		{`mv .claude/hooks /tmp/h`, []string{".claude/hooks@/w", "/tmp/h@/w"}},
		{`sed -i s/a/b/ .claude/hooks/gate-online.sh`, []string{".claude/hooks/gate-online.sh@/w"}},
		// An attached script fills the script slot, so the next word is
		// a file.
		{`sed -i --expression=s/a/b/ .claude/hooks/gate-online.sh`, []string{".claude/hooks/gate-online.sh@/w"}},
		{`sed -i -es/a/b/ f`, []string{"f@/w"}},
		{`sed -n -i.bak -e s/a/b/ f`, []string{"f@/w"}},
		{`sed -ei f`, nil},
		{`dd if=a of=b`, []string{"b@/w"}},
		// perl and ruby edit in place only for the cluster's own -i: an i
		// inside an option's value (-Ilib, -Mstrict) is not one.
		{`perl -Ilib -e 'print 1' f`, nil},
		{`perl -Mstrict -e 'print 1' f`, nil},
		{`ruby -rjson -e 'p 1' f`, nil},
		{`perl -i -pe 's/a/b/' f`, []string{"f@/w"}},
		{`perl -pi -e 's/a/b/' f`, []string{"f@/w"}},
		{`perl -pi.bak -e 's/a/b/' f`, []string{"f@/w"}},
		{`perl -i.bak -pe 's/a/b/' f`, []string{"f@/w"}},
		{`ruby -i -pe '$_.upcase!' f`, []string{"f@/w"}},
		{`echo x > "$F"`, nil},
		{`echo x 2>&1`, nil},
	} {
		r := Classify(tc.cmd, testOpts())
		var got []string
		for _, w := range r.Writes {
			if IsInterpreterVia(w.Via) {
				continue // TestInterpreterCodeWrites
			}
			got = append(got, w.Path+"@"+w.Dir)
		}
		if strings.Join(got, " ") != strings.Join(tc.want, " ") {
			t.Errorf("Classify(%q).Writes = %v, want %v", tc.cmd, got, tc.want)
		}
	}
}

// TestInterpreterCodeWrites checks the path-like words read from code handed
// to an interpreter, and from the literal arguments after its code or
// script, each recorded once as an interpreter-code write target (#1144). A
// leading ~ or $HOME is also recorded with the line's home read. A script's
// body is never read.
func TestInterpreterCodeWrites(t *testing.T) {
	for _, tc := range []struct {
		cmd  string
		want []string
	}{
		{`python3 -c "open('/x/.claude/settings.json', 'w')"`, []string{"/x/.claude/settings.json"}},
		{`python3 -c "open('a/b'); open('a/b')"`, []string{"a/b"}},
		{`python3 -c "open('.claude.json')"`, []string{".claude.json"}},
		{`python3 -c "open(os.path.expanduser('~/.claude/x'))"`, []string{"~/.claude/x", "/home/u/.claude/x"}},
		{`perl -e 'open(F, ">", "$HOME/.gitconfig")'`, []string{"$HOME/.gitconfig", "/home/u/.gitconfig"}},
		{`node -e "require('fs').writeFileSync('/y/z', 1)"`, []string{"/y/z"}},
		{`ruby -e "File.write('/y/z', 1)"`, []string{"/y/z"}},
		{"python3 - <<'EOF'\nopen('/y/z', 'w')\nEOF", []string{"/y/z"}},
		{`echo "open('/y/z')" | python3 -`, []string{"/y/z"}},
		{`python3 -c 'import sys' /y/z`, []string{"/y/z"}},
		{`python3 tools/gen.py /y/z`, []string{"/y/z"}},
		{`python3 tools/gen.py ~/.claude/x`, []string{"/home/u/.claude/x"}}, // the shell's own ~
		{`python3 -m mod /y/z`, []string{"/y/z"}},
		{`python3 -m pytest`, nil},
		{`awk '{print}' /y/z`, nil},                // awk's operands are files it reads
		{`awk -f prog.awk /y/z`, []string{"/y/z"}}, // a program file's body isn't read (#1471)
		{`awk 'BEGIN{print "x" > "/y/z"}'`, []string{"/y/z"}},
		{`python3 tools/gen.py`, nil},
		{`python3 -c "print(1 / 2)"`, nil},
		{`python3 -c "print('..', './')"`, nil},
		{`python3 -c "x = 1"`, nil},
	} {
		opts := testOpts()
		opts.Home = "/home/u"
		opts.HomeOf = func(string) (string, bool) { return "", false }
		r := Classify(tc.cmd, opts)
		var got []string
		for _, w := range r.Writes {
			if IsInterpreterVia(w.Via) {
				got = append(got, w.Path)
			}
		}
		if strings.Join(got, " ") != strings.Join(tc.want, " ") {
			t.Errorf("Classify(%q) interpreter-code writes = %v, want %v", tc.cmd, got, tc.want)
		}
	}
}

// TestResultKinds checks Kinds lists each resolved kind once, sorted, and
// leaves unresolved operations out.
func TestResultKinds(t *testing.T) {
	r := Classify(`gh pr merge 12; git push --force origin x; gh pr merge 13; eval "$X"`, testOpts())
	got := fmt.Sprint(r.Kinds())
	if want := "[force-push pr-merge]"; got != want {
		t.Errorf("Kinds() = %s, want %s", got, want)
	}
	if !r.Unresolved() {
		t.Error("the eval should leave an unresolved operation")
	}
	if k := (Result{}).Kinds(); len(k) != 0 {
		t.Errorf("empty result Kinds() = %v", k)
	}
}

// TestProducersAndExecSlots covers commands that run another command: the
// producers that feed it words at run time, and each program's slot that
// takes shell text or a program to run.
func TestProducersAndExecSlots(t *testing.T) {
	runCases(t, []tcase{
		// xargs: which word is the command, and where the input goes.
		{cmd: `echo 12 | xargs -I{} gh pr merge {}`, want: "pr-merge"},
		{cmd: `echo 12 | xargs -I % gh pr merge %`, want: "pr-merge"},
		{cmd: `echo pr | xargs -I{} gh {} merge 12`, want: ghAll},
		{cmd: `echo 12 | xargs -i gh pr merge {}`, want: "pr-merge"},
		{cmd: `echo 12 | xargs -ti{} gh pr merge {}`, want: "pr-merge"},
		{cmd: `echo 12 | xargs --replace gh pr merge {}`, want: "pr-merge"},
		{cmd: `echo 12 | xargs --replace=% gh pr merge %`, want: "pr-merge"},
		{cmd: `echo 12 | xargs -l gh pr merge`, want: "pr-merge"},
		{cmd: `echo 12 | xargs -e gh pr merge`, want: "pr-merge"},
		{cmd: `echo 12 | xargs --max-lines gh pr merge`, want: "pr-merge"},
		{cmd: `echo 12 | xargs --max-a 1 gh pr merge`, want: "pr-merge"},
		{cmd: `echo 12 | xargs --max-args=1 gh pr merge`, want: "pr-merge"},
		{cmd: `echo 12 | xargs -tn1 gh pr merge`, want: "pr-merge"},
		{cmd: `echo 12 | xargs -J % gh pr merge %`, want: "pr-merge"},
		{cmd: `echo 12 | xargs --frobnicate gh pr merge`, want: all},
		{cmd: `echo 12 | xargs --max gh pr merge`, want: all},
		{cmd: `echo 12 | xargs -I "$R" gh pr merge`, want: all},
		{cmd: `echo 12 | xargs gh pr view`, want: ""},
		// find, fd and parallel.
		{cmd: `find . -name x -exec gh pr merge {} \;`, want: "pr-merge"},
		{cmd: `find . -execdir gh pr merge 12 +`, want: "pr-merge"},
		{cmd: `find . -ok gh issue close {} \;`, want: "issue-close"},
		{cmd: `fd -x gh pr merge`, want: "pr-merge"},
		{cmd: `parallel gh pr merge ::: 12 13`, want: "pr-merge"},
		// Programs whose option runs shell text.
		{cmd: `vim -c '!gh pr merge 12' notes.txt`, want: "pr-merge"},
		{cmd: `vim +'!gh pr merge 12' notes.txt`, want: "pr-merge"},
		{cmd: `nvim --cmd 'r !gh pr merge 12'`, want: "pr-merge"},
		{cmd: `vim -c 'set number' notes.txt`, want: ""},
		{cmd: `gdb -ex 'shell gh pr merge 12' ./a.out`, want: "pr-merge"},
		{cmd: `gdb -batch -ex '!gh pr merge 12'`, want: "pr-merge"},
		{cmd: `gdb -ex "$CMD" ./a.out`, want: all},
		{cmd: `gdb -ex 'break main' ./a.out`, want: ""},
		{cmd: `lldb -o 'platform shell gh pr merge 12'`, want: "pr-merge"},
		{cmd: `sqlite3 db.sqlite '.shell gh pr merge 12'`, want: "pr-merge"},
		{cmd: `sqlite3 -cmd '.system gh pr merge 12' db.sqlite`, want: "pr-merge"},
		{cmd: `emacs --batch --eval '(shell-command "gh pr merge 12")'`, want: all},
		{cmd: `tar -xf a.tar --to-command='gh pr merge 12'`, want: "pr-merge"},
		{cmd: `tar -cf a.tar --checkpoint-action=exec='gh pr merge 12' .`, want: "pr-merge"},
		{cmd: `tar -cf a.tar -I 'gh pr merge 12' .`, want: "pr-merge"},
		{cmd: `rsync -e 'gh pr merge 12' a b:c`, want: "pr-merge"},
		{cmd: `rsync --rsync-path='gh pr merge 12' a b:c`, want: "pr-merge"},
		{cmd: `rg --pre 'gh pr merge 12' needle`, want: "pr-merge"},
		{cmd: `ssh -o ProxyCommand='gh pr merge 12' host true`, want: "pr-merge"},
		{cmd: `ex -c '!gh pr merge 1'`, want: "pr-merge"},
		{cmd: `view +'!gh pr merge 1' f`, want: "pr-merge"},
		{cmd: `less +'!gh pr merge 1' f`, want: "pr-merge"},
		{cmd: `less +G notes.txt`, want: ""},
		{cmd: `less "+$CMD" notes.txt`, want: all},
		{cmd: `man -P 'gh pr merge 1' ls`, want: "pr-merge"},
		{cmd: `man -P'gh pr merge 1' ls`, want: "pr-merge"},
		{cmd: `man --pager='gh pr merge 1' ls`, want: "pr-merge"},
		{cmd: `MANPAGER='gh pr merge 1' man ls`, want: "pr-merge"},
		{cmd: `LESSOPEN='|gh pr merge 1 %s' less f`, want: "pr-merge"},
		{cmd: `git fetch --upload-pack='gh pr merge 1' x`, want: "pr-merge"},
		{cmd: `git pull --upload-pack='gh pr merge 1' x`, want: "pr-merge"},
		{cmd: `git clone -u'gh pr merge 1' x`, want: "pr-merge"},
		{cmd: `git ls-remote -u 'gh pr merge 1' x`, want: "pr-merge"},
		{cmd: `git fetch -u origin`, want: ""},
		{cmd: `git grep -O'gh pr merge 1' x`, want: "pr-merge"},
		{cmd: `git grep --open-files-in-pager='gh pr merge 1' x`, want: "pr-merge"},
		{cmd: `busybox sh -c 'gh pr merge 1'`, want: "pr-merge"},
		{cmd: `busybox gh pr merge 1`, want: "pr-merge"},
		// Sourcing or running standard input runs the text it's given.
		{cmd: `. /dev/stdin <<< 'gh pr merge 1'`, want: "pr-merge"},
		{cmd: `source /dev/fd/0 <<< 'gh pr merge 1'`, want: "pr-merge"},
		{cmd: `bash /dev/stdin <<< 'gh pr merge 1'`, want: "pr-merge"},
		{cmd: `echo 'gh pr merge 1' | source /dev/stdin`, want: "pr-merge"},
		{cmd: `. /dev/stdin < "$F"`, want: all},
	})
}

// TestWordSplitting covers bash splitting an unquoted expansion into words,
// and both shells dropping one that comes out empty.
func TestWordSplitting(t *testing.T) {
	runCases(t, []tcase{
		{cmd: `x="gh pr merge"; $x 1`, want: "pr-merge"},
		{cmd: `x="gh pr"; $x merge 1`, want: "pr-merge"},
		// The zsh reading keeps "pr merge" one word, which gh doesn't
		// know as a subcommand; the union keeps that reading's unresolved.
		{cmd: `x="pr merge"; gh $x 1`, want: "pr-merge " + ghAll},
		{cmd: `x="push --force"; git $x origin feature`, want: "force-push ?force-push,pr-close,protected-push,tag-push"},
		{cmd: `x=; $x gh pr merge 1`, want: "pr-merge"},
		{cmd: `x=" "; $x gh pr merge 1`, want: "pr-merge ?pr-merge"},
		{cmd: `x="gh pr merge"; "$x" 1`, want: ""},
		{cmd: `x="gh pr merge"; echo $x`, want: ""},
		{cmd: `x=""; gh pr "$x" merge 1`, want: "?pr-close,pr-merge"},
	})
}

// TestShellExpansions covers the expansions the shell makes before it runs a
// command: braces, zsh's =cmd, glob qualifiers that run code, and the
// precommands and option clusters that hide a command.
func TestShellExpansions(t *testing.T) {
	runCases(t, []tcase{
		{cmd: `gh pr {merge,view} 12`, want: "pr-merge"},
		{cmd: `{gh,} pr merge 12`, want: "pr-merge"},
		{cmd: `gh pr mer{g,}e 12`, want: "pr-merge"},
		{cmd: `gh pr 'mer{g,}e' 12`, want: "?pr-close,pr-merge"},
		{cmd: `git push {--force,} origin feature`, want: "force-push"},
		{cmd: `echo {1..3}`, want: ""},
		{cmd: `gh pr merg{{e,x} 12`, want: "?pr-close,pr-merge"},
		{cmd: `gh {{pr,x} merge 12`, want: ghAll},
		{cmd: `gh pr {x{merge,view}} 12`, want: "?pr-close,pr-merge"},
		{cmd: `=gh pr merge 12`, want: "pr-merge"},
		{cmd: `- gh pr merge 12`, want: "pr-merge"},
		// Qualifier code is read as shell text, and is unresolved too: it
		// can set reply to any words.
		{cmd: `ls *(e:'gh pr merge 12':)`, want: "pr-merge " + all},
		{cmd: `ls *(e:x:)`, want: all},
		{cmd: `ls *(+myfunc)`, want: all},
		{cmd: `ls *(.)`, want: ""},
		// A shell in a process substitution reads what its pipe form would.
		{cmd: `echo gh pr merge 12 > >(sh)`, want: "pr-merge"},
		{cmd: `echo "$Y" > >(sh)`, want: all},
		{cmd: `echo gh pr merge 12 2> >(sh)`, want: all},
		{cmd: `echo gh pr merge 12 | tee >(sh)`, want: "pr-merge"},
		{cmd: `echo gh pr merge 12 | cat <(sh)`, want: "pr-merge"},
		{cmd: `echo gh pr merge 12 > >(cat)`, want: ""},
		{cmd: `diff <(ls a) <(ls b)`, want: ""},
		{cmd: `script -qc 'gh pr merge 12' /dev/null`, want: "pr-merge"},
		{cmd: `env -iS 'gh pr merge 12'`, want: "pr-merge"},
		{cmd: `echo 'gh pr merge 12' | bash -euo pipefail`, want: "pr-merge"},
		// A qualifier filters what the pattern before it matches, and a
		// group is read as a star: neither hides the program a word names.
		{cmd: `gi?(.) push --force origin main`, want: "?force-push,pr-close,protected-push,tag-push"},
		{cmd: `gi@(t) push --force origin main`, want: "?force-push,pr-close,protected-push,tag-push"},
		{cmd: `s?(N) -c "$X"`, want: all},
		{cmd: `./merge-exec.s*(.) x`, want: "?script"},
		// A glob command word may expand to an unlisted program too.
		{cmd: `./merge-exec.s* pr merge 12`, want: "?pr-merge,script"},
		{cmd: `echo 12 | xargs -tn 1 gh pr merge`, want: "pr-merge"},
		{cmd: `gh api -X GET -X PUT repos/o/r/pulls/12/merge`, want: "pr-merge " + ghAll},
		{cmd: `gh api -X PUT -X GET repos/o/r/pulls/12/merge`, want: "pr-merge " + ghAll},
		{cmd: `gh api --method=put repos/o/r/pulls/12/merge`, want: "pr-merge"},
		{cmd: `noglob gh api repos/o/r/pulls?state=open`, want: ""},
	})
}

func TestWordCouldBe(t *testing.T) {
	cases := []struct {
		cmd  string
		i    int
		want string
		ok   bool
	}{
		{"cu*l https://example.com", 0, "curl", true},
		{"unset GH_TOK?N", 1, "GH_TOKEN", true},
		{"unset GH_TOKE[[:upper:]]", 1, "GH_TOKEN", true},
		{"niwa ^list", 1, "reap", true},
		{"gh auth sw?tch", 2, "switch", true},
		{"gh auth sw?tch", 2, "status", false},
		{"curl x", 0, "curl", true},
		{"ls x*", 0, "curl", false},
	}
	for _, tc := range cases {
		r := Classify(tc.cmd, testOpts())
		if len(r.Commands) == 0 {
			t.Errorf("%q: no command", tc.cmd)
			continue
		}
		if got := r.Commands[0].WordCouldBe(tc.i, tc.want); got != tc.ok {
			t.Errorf("%q word %d could be %q: got %v, want %v", tc.cmd, tc.i, tc.want, got, tc.ok)
		}
	}
}
