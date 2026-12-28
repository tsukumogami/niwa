package shellops

import (
	"strings"
	"testing"
)

// The run a re-run names rides on its unresolved operation, and only when
// the line names it exactly.
func TestRunTargets(t *testing.T) {
	opts := Options{Cwd: "/w/repo"}
	cases := []struct {
		cmd  string
		want *RunTarget
	}{
		{"gh run rerun 123", &RunTarget{ID: "123", Dir: "/w/repo"}},
		{"gh run rerun 123 --failed", &RunTarget{ID: "123", Dir: "/w/repo"}},
		{"gh run rerun --failed 123", &RunTarget{ID: "123", Dir: "/w/repo"}},
		{"gh run rerun --debug 123", &RunTarget{ID: "123", Dir: "/w/repo"}},
		{"gh run rerun 123 -R o/r", &RunTarget{ID: "123", Repo: "o/r"}},
		{"gh -R ghe.example.com/o/r run rerun 123", &RunTarget{ID: "123", Repo: "o/r", Host: "ghe.example.com"}},
		{"gh run rerun --job 77", &RunTarget{ID: "77", Job: true, Dir: "/w/repo"}},
		{"gh run rerun -j 77 --repo o/r", &RunTarget{ID: "77", Job: true, Repo: "o/r"}},
		{"gh run rerun 123 -R o/r > /dev/null 2>&1", &RunTarget{ID: "123", Repo: "o/r"}},
		{"gh run rerun 123 -R o/r 2>&1 >/dev/null", &RunTarget{ID: "123", Repo: "o/r"}},
		{"gh run rerun 123 -R o/r > out 2>&1", nil},
		{"gh workflow run test.yml > .git/HEAD", nil},
		{"gh run rerun 123 -R o/r >> out", nil},
		{"gh run rerun 123 -R o/r 2> err", nil},
		{"gh workflow run test.yml -{R'..'R} o/B", nil},
		{"gh run rerun 123 -R {owner}/r", nil},
		{"gh run rerun 123 -R o/'r'", nil},
		{"gh run rerun 123 -R o/r # again", nil},
		{`gh run rerun "123" -R 'o/r'`, &RunTarget{ID: "123", Repo: "o/r"}},
		// Only a bare gh command keeps its target.
		{"cd sub && gh run rerun 123", nil},
		{"gh run rerun 123 -R o/r; echo done", nil},
		{"gh run rerun 123 -R o/r | cat", nil},
		// A program can't change the shell's variables, but it can move the
		// repository gh finds.
		{"git remote set-url origin https://github.com/o/x; gh workflow run test.yml", nil},
		{"git checkout other; gh run rerun 123", nil},
		{"(gh run rerun 123 -R o/r)", nil},
		{"gh run rerun 123 -R o/r &", nil},
		{`\gh run rerun 123 -R o/r`, nil},
		{"gh run rerun 12? -R o/r", nil},
		{"[[ HOME=1 -eq 1 ]]; gh run rerun 123 -R o/r", nil},
		{"N='HOME=1'; ((N)); gh run rerun 123 -R o/r", nil},
		{"arch -arm64 -e HOME=/x gh run rerun 123 -R o/r", nil},
		{"unshare --wd=/b gh run rerun 123 -R o/r", nil},
		{"exec -c gh run rerun 123 -R o/r", nil},
		{"true {HOME}>/dev/null; gh run rerun 123 -R o/r", nil},
		{"gh run rerun 123 -R o/r {HOME}>/dev/null", nil},
		{"gh api -X POST repos/o/r/actions/runs/123/rerun", &RunTarget{ID: "123", Repo: "o/r"}},
		{"gh api -X POST repos/o/r/actions/runs/123/rerun-failed-jobs --hostname h.example", &RunTarget{ID: "123", Repo: "o/r", Host: "h.example"}},
		{"gh api -X POST repos/{owner}/{repo}/actions/runs/123/rerun", &RunTarget{ID: "123", Dir: "/w/repo"}},
		{"gh api -X POST repos/o/r/actions/jobs/77/rerun", &RunTarget{ID: "77", Job: true, Repo: "o/r"}},
		{"gh workflow run test.yml", &RunTarget{Workflow: "test.yml", Dir: "/w/repo"}},
		{"gh workflow run test.yml -R o/r", &RunTarget{Workflow: "test.yml", Repo: "o/r"}},
		{"gh api -X POST repos/o/r/actions/workflows/test.yml/dispatches", &RunTarget{Workflow: "test.yml", Repo: "o/r"}},
		// Flags before the subcommand, joined, or that take no value.
		{"gh run rerun -d 123", &RunTarget{ID: "123", Dir: "/w/repo"}},
		{"gh run rerun -dj7", &RunTarget{ID: "7", Job: true, Dir: "/w/repo"}},
		{"gh workflow -r dev run test.yml -R o/r", &RunTarget{Workflow: "test.yml", Ref: "dev", Repo: "o/r"}},
		{"gh workflow run test.yml -R o/r --json --ref dev", &RunTarget{Workflow: "test.yml", Ref: "dev", Repo: "o/r"}},
		{"gh workflow run test.yml -R o/r --ref dev --help=false", &RunTarget{Workflow: "test.yml", Ref: "dev", Repo: "o/r"}},
		{"gh api -X POST repos/o/r/actions/workflows/test.yml/dispatches -if ref=dev", &RunTarget{Workflow: "test.yml", Ref: "dev", Repo: "o/r"}},
		{"gh workflow run Nightly", nil},
		{"gh workflow run 4242", nil},
		{"gh workflow run 'te*.yml'", nil},
		{"GH_REPO=x/y gh workflow run test.yml", nil},
		{"gh api -X POST repos/o/r/actions/workflows/4242/dispatches", nil},

		{"gh run rerun", nil},
		{`gh run rerun "$ID"`, nil},
		{"gh run rerun 12a", nil},
		{"gh run rerun 123 -R o/r -R x/y", nil},
		{`gh run rerun 123 -R "$R"`, nil},
		{"gh run rerun 123 -R https://github.com/o/r", nil},
		{"gh run rerun 123 -R o/r/x/y", nil},
		{"gh run rerun 123 -R o/..", nil},
		{"gh run rerun 123 --job 77", nil},
		{"GH_REPO=x/y gh run rerun 123", nil},
		{"env GH_HOST=h gh run rerun 123", nil},
		{"export GH_CONFIG_DIR=/tmp/x; gh run rerun 123", nil},
		{"set -a; GH_REPO=x/y; gh run rerun 123", nil},
		{"GIT_DIR=/b/.git gh run rerun 123", nil},
		{"export GIT_CONFIG_COUNT=1; gh run rerun 123 -R o/r", nil},
		{"HOME=/b gh run rerun 123 -R o/r", nil},
		{"XDG_CONFIG_HOME=/b gh workflow run test.yml -R o/r", nil},
		{"HOME=/b; gh run rerun 123 -R o/r", nil},
		{"declare GH_HOST=h; gh run rerun 123 -R o/r", nil},
		{"for GIT_DIR in /b/.git; do gh run rerun 123; done", nil},
		{"env -C /b gh run rerun 123", nil},
		{"env --chdir=/b gh workflow run test.yml", nil},
		{"env -i gh run rerun 123 -R o/r", nil},
		{"env -u HOME gh run rerun 123 -R o/r", nil},
		{"((HOME=1)); gh run rerun 123 -R o/r", nil},
		{"let HOME=1; gh run rerun 123 -R o/r", nil},
		{": $((GH_HOST=1)); gh run rerun 123 -R o/r", nil},
		{"env --ch=/b gh run rerun 123", nil},
		{"env --ign gh run rerun 123 -R o/r", nil},
		{"env --uns=HOME gh run rerun 123 -R o/r", nil},
		{"env -0 gh run rerun 123 -R o/r", nil},
		{"sudo gh run rerun 123 -R o/r", nil},
		{"sudo -D /b gh workflow run test.yml", nil},
		{"doas gh run rerun 123 -R o/r", nil},
		{"su -c 'gh run rerun 123 -R o/r' other", nil},
		{"runuser -u other -- gh run rerun 123 -R o/r", nil},
		{"pkexec gh run rerun 123 -R o/r", nil},
		{"source f; gh run rerun 123", nil},
		{`cd "$D" && gh run rerun 123`, nil},
		{"gh api -X POST https://api.github.com/repos/o/r/actions/runs/123/rerun", nil},
		{`gh api -X POST repos/o/r/actions/runs/123/rerun --hostname "$H"`, nil},
	}
	for _, tc := range cases {
		res := Classify(tc.cmd, opts)
		var got []*RunTarget
		for _, o := range res.Operations {
			if o.Kind == Unresolved && len(o.CouldBe) == 1 && o.CouldBe[0] == ReleaseWorkflow {
				got = append(got, o.Run)
			}
		}
		if len(got) == 0 {
			t.Errorf("%s: no release-workflow operation in %v", tc.cmd, res.Operations)
			continue
		}
		for _, g := range got {
			if (g == nil) != (tc.want == nil) || g != nil && *g != *tc.want {
				t.Errorf("%s: run %+v, want %+v", tc.cmd, g, tc.want)
			}
		}
	}
}

// A workflow the list doesn't name could still be a release workflow by its
// display name, so it stays unresolved; a literal file carries a target for
// the gate to read (TestRunTargets).
func TestUnlistedWorkflowFile(t *testing.T) {
	opts := Options{ReleaseWorkflows: []string{"prepare-release.yml", "Prepare Release"}}
	for cmd, want := range map[string]string{
		"gh workflow run test.yml": "?release-workflow",
		"gh workflow run CI.YAML":  "?release-workflow",
		"gh api -X POST repos/o/r/actions/workflows/test.yml/dispatches":            "?release-workflow",
		"gh workflow run prepare-release.yml":                                       "release-workflow",
		"gh api -X POST repos/o/r/actions/workflows/prepare-release.yml/dispatches": "release-workflow",
		"gh workflow run 4242":              "?release-workflow",
		`gh workflow run "Prepare Release"`: "release-workflow",
		"gh workflow run Nightly":           "?release-workflow",
		"gh workflow run":                   "?release-workflow",
		"gh workflow run 'te*.yml'":         "?release-workflow",
		"gh workflow run te*.yml":           "?release-workflow",
	} {
		if got := summary(Classify(cmd, opts)); got != want {
			t.Errorf("%s: %q, want %q", cmd, got, want)
		}
	}
}

func TestOptionsIsReleaseWorkflow(t *testing.T) {
	o := Options{ReleaseWorkflows: []string{"prepare-release.yml", "Prepare Release"}}
	for name, want := range map[string]bool{
		"prepare-release.yml":                   true,
		".github/workflows/prepare-release.yml": true,
		"prepare-release":                       true,
		"prepare release":                       true,
		"Prepare Release":                       true,
		"ci.yml":                                false,
		"CI":                                    false,
	} {
		if got := o.IsReleaseWorkflow(name); got != want {
			t.Errorf("IsReleaseWorkflow(%q) = %v, want %v", name, got, want)
		}
	}

	// A list entry written as a path matches its file by base name, and a
	// run path that names its ref matches the file it ran.
	o = Options{ReleaseWorkflows: []string{".github/workflows/release.yml"}}
	for _, name := range []string{"release.yml", ".github/workflows/release.yml", ".github/workflows/release.yml@refs/heads/main", "release"} {
		if !o.IsReleaseWorkflow(name) {
			t.Errorf("path entry: IsReleaseWorkflow(%q) = false, want true", name)
		}
	}
	if got := summary(Classify("gh workflow run release.yml", o)); got != "release-workflow" {
		t.Errorf("gh workflow run release.yml with a path entry: %q, want release-workflow", got)
	}
}

// The ref a dispatch names rides on its target. A dispatch whose ref can't be
// told for certain has no target, so it isn't looked up.
func TestDispatchTargetRef(t *testing.T) {
	run := func(ref string) *RunTarget { return &RunTarget{Workflow: "test.yml", Ref: ref, Repo: "o/r"} }
	const wf = "gh workflow run test.yml -R o/r"
	const api = "gh api -X POST repos/o/r/actions/workflows/test.yml/dispatches"
	for _, tc := range []struct {
		cmd  string
		want *RunTarget
	}{
		{wf, run("")},
		{wf + " --ref dev", run("dev")},
		{wf + " --ref=dev", run("dev")},
		{wf + " -r dev", run("dev")},
		{wf + " -rdev", run("dev")},
		{wf + " -r=dev", run("dev")},
		{"gh workflow run -r dev test.yml -R o/r", run("dev")},
		{wf + " --ref 'rel/1.x'", run("rel/1.x")},
		{wf + " --ref dev -f ref=main", run("dev")},
		{wf + " --ref refs/heads/dev", run("refs/heads/dev")},
		{api, run("")},
		{api + " -f ref=dev", run("dev")},
		{api + " -F ref=dev", run("dev")},
		{api + " --raw-field ref=dev -f 'inputs[a]=b'", run("dev")},
		{"gh api -X POST repos/o/r/actions/workflows/Test.yml/dispatches -f ref=dev", &RunTarget{Workflow: "Test.yml", Ref: "dev", Repo: "o/r"}},

		{wf + " --ref dev --ref main", nil},
		{wf + " -r dev --ref main", nil},
		{wf + " --ref", nil},
		{wf + " --ref ''", nil},
		{wf + ` --ref "$B"`, nil},
		{wf + " --ref 'dev:x'", nil},
		{wf + " --ref 'dev^'", nil},
		{wf + " --ref 'dev~1'", nil},
		{wf + " --ref 'dev@{1}'", nil},
		{wf + " --ref 'a b'", nil},
		{wf + " --ref main..dev", nil},
		{wf + " --ref /dev", nil},
		{wf + " --ref dev/", nil},
		{wf + " --ref dev.", nil},
		{wf + " --ref=-dev", nil},
		{wf + " --ref .dev", nil},
		{wf + " --ref '=dev'", nil},
		{wf + " --ref @dev", nil},
		{wf + " --ref a//b", nil},
		{wf + " --ref " + strings.Repeat("a", 250), run(strings.Repeat("a", 250))},
		{wf + " --ref " + strings.Repeat("a", 251), nil},
		{wf + " --unknown", nil},
		{wf + " --json", run("")},
		{wf + " --json=true", nil},
		{api + " -f ref=dev -f ref=main", nil},
		{api + " -f Ref=dev", nil},
		{api + " -f 'ref[]=dev'", nil},
		{api + " -f ref=", nil},
		{api + " -F ref=123", nil},
		{api + " -F ref=true", nil},
		{api + " -F ref=@name.txt", nil},
		{api + ` -f "ref=$B"`, nil},
		{api + " --input body.json", nil},
		{api + " -F ref=null", nil},
		{"gh api -X POST 'repos/o/r/actions/workflows/test.yml/dispatches?ref=dev'", nil},
		{"gh api -X POST repos/%6F/r/actions/workflows/test.yml/dispatches -f ref=dev", nil},
		{"gh api -X POST 'repos/o/r/actions/workflows/test.yml/dispatches#x' -f ref=dev", nil},
	} {
		found := false
		for _, o := range Classify(tc.cmd, Options{Cwd: "/w/repo"}).Operations {
			if o.Kind != Unresolved {
				continue
			}
			found = true
			if g := o.Run; (g == nil) != (tc.want == nil) || g != nil && *g != *tc.want {
				t.Errorf("%s: target %+v, want %+v", tc.cmd, g, tc.want)
			}
		}
		if !found {
			t.Errorf("%s: no unresolved operation", tc.cmd)
		}
	}
}

// -r is --ref under gh workflow run: under gh pr merge it's --rebase and takes
// no value.
func TestShortRefFlagOnlyUnderWorkflowRun(t *testing.T) {
	for cmd, want := range map[string]string{
		"gh pr merge -r 12": "pr-merge",
		"gh pr merge 12 -r": "pr-merge",
	} {
		if got := summary(Classify(cmd, Options{})); got != want {
			t.Errorf("%s: %q, want %q", cmd, got, want)
		}
	}
}
