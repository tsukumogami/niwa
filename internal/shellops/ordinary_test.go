package shellops

import (
	"fmt"
	"strings"
	"testing"
)

// TestOrdinaryLines covers lines a session writes every day that run no
// gated action. The gate stops a gated action run by mistake or through an
// ordinary spelling; it isn't meant to stop a determined process, so an
// ordinary line must not fail closed.
func TestOrdinaryLines(t *testing.T) {
	runCases(t, []tcase{
		// Prompt variables are expanded only in an interactive shell, and
		// ENV is read only by an interactive sh. PS4 counts only under
		// set -x.
		{name: "PROMPT as a prompt text", cmd: `PROMPT="Review PR $PR"; claude -p "$PROMPT"`, want: ""},
		{name: "PROMPT naming a command", cmd: "PROMPT='then run `gh pr merge 12`'; echo \"$PROMPT\"", want: ""},
		{name: "PS1", cmd: `PS1='$(git branch --show-current) $ '`, want: ""},
		{name: "PS4 without xtrace", cmd: `PS4='$(gh pr merge 1)'; ls`, want: ""},
		{name: "ENV prefix", cmd: `ENV=$STAGE make deploy`, want: ""},
		{name: "ENV export", cmd: `export ENV=${1:-dev}`, want: ""},
		// zsh's lookup names as ordinary variables.
		{name: "commands list", cmd: `commands=(lint test); for c in "${commands[@]}"; do npm run "$c"; done`, want: ""},
		{name: "local options", cmd: `f() { local options=--verbose; ls $options; }; f`, want: ""},
		{name: "printf -v run-time name", cmd: `printf -v "$v" '%s' x; gh pr view 1`, want: ""},
		// A host, container or image known only at run time, and run
		// options the walker doesn't know.
		{name: "ssh run-time host", cmd: `ssh "$HOST" uptime`, want: ""},
		{name: "docker exec run-time container", cmd: `docker exec -it $(docker ps -q) bash`, want: ""},
		{name: "docker run run-time image", cmd: `docker run --rm "$IMAGE"`, want: ""},
		{name: "docker run unknown option", cmd: `docker run --pids-limit 100 img pytest`, want: ""},
		{name: "podman run unknown option", cmd: `podman run --pod p img`, want: ""},
		// Arithmetic on run-time values.
		{name: "elapsed seconds", cmd: `start=$(date +%s); end=$(date +%s); echo $((end-start))`, want: ""},
		{name: "commit count", cmd: `n=$(git rev-list --count HEAD); echo $((n+1))`, want: ""},
		{name: "substitution in arithmetic", cmd: `echo $(( $(wc -l < f) + 1 ))`, want: ""},
		{name: "environment name", cmd: `echo $((COLUMNS-1))`, want: ""},
		{name: "exit status", cmd: `exit_code=$?; [[ $exit_code -eq 0 ]]`, want: ""},
		{name: "loop subscript", cmd: `for ((i = 0; i < ${#ARR[@]}; i++)); do echo "${ARR[$i]}"; done`, want: ""},
		{name: "run-time subscript write", cmd: `i=$(next); arr[$i]=x; echo "${arr[$i]}"`, want: ""},
		// [ in command position is the test builtin, not a glob.
		{name: "[ -f ] &&", cmd: `[ -f x ] && echo y`, want: ""},
		{name: "if [ = ]", cmd: `if [ "$a" = b ]; then echo y; fi`, want: ""},
		{name: "[ -n ] ||", cmd: `[ -n "$X" ] || exit 1`, want: ""},
		// Package runners running ordinary tools.
		{name: "npx tool", cmd: `npx prettier --write .`, want: ""},
		{name: "npm run", cmd: `npm run test`, want: ""},
		{name: "npm exec tool", cmd: `npm exec -- eslint .`, want: ""},
		{name: "bun x tool", cmd: `bun x prettier --write .`, want: ""},
		// Unquoted glob characters a sed script or an API path holds:
		// bash never reads ^ as a glob, and a match puts a file name
		// between the same slashes. A GET to any path changes nothing.
		{name: "sed caret", cmd: `sed s/^/  / file`, want: ""},
		{name: "sed address", cmd: `sed -n /^x/p f`, want: ""},
		{name: "sed star in regex", cmd: `sed s/a*/b/ f`, want: ""},
		{name: "gh api query", cmd: `gh api repos/o/r/pulls?state=all`, want: ""},
		{name: "gh api query paginated", cmd: `gh api repos/o/r/pulls?per_page=100 --paginate`, want: ""},
	})
}

// TestOrdinaryLinesStillGated holds the gated spellings next to the
// ordinary lines above.
func TestOrdinaryLinesStillGated(t *testing.T) {
	runCases(t, []tcase{
		{name: "PS4 then set -x", cmd: `PS4='$(gh pr merge 1)'; set -x; ls`, want: "pr-merge"},
		{name: "set -x then PS4", cmd: `set -x; PS4='$(gh pr merge 1)'; ls`, want: "pr-merge"},
		{name: "set -o xtrace", cmd: `set -o xtrace; PS4='$(gh pr merge 1)'; ls`, want: "pr-merge"},
		{name: "ssh run-time host", cmd: `ssh "$HOST" gh pr merge 1`, want: "?pr-merge"},
		{name: "docker run run-time image", cmd: `docker run --rm "$IMAGE" gh pr merge 1`, want: "?pr-merge"},
		{name: "docker exec run-time container", cmd: `docker exec -it $(docker ps -q) gh pr merge 1`, want: "?pr-merge"},
		{name: "docker run unknown option", cmd: `docker run --pids-limit 100 img gh pr merge 1`, want: "?pr-merge"},
		{name: "printf -v BASH_CMDS", cmd: `printf -v BASH_CMDS[cat] /usr/bin/gh; cat pr merge 1`, want: all},
		{name: "npm exec", cmd: `npm exec gh pr merge 1`, want: "pr-merge"},
		{name: "npm exec --", cmd: `npm exec -- gh pr merge 1`, want: "pr-merge"},
		{name: "npm x", cmd: `npm x gh pr merge 1`, want: "pr-merge"},
		{name: "npx", cmd: `npx gh pr merge 1`, want: "pr-merge"},
		{name: "npx -y", cmd: `npx -y gh pr merge 1`, want: "pr-merge"},
		{name: "npx -c", cmd: `npx -c 'gh pr merge 1'`, want: "pr-merge"},
		{name: "pnpm dlx", cmd: `pnpm dlx gh pr merge 1`, want: "pr-merge"},
		{name: "yarn dlx", cmd: `yarn dlx gh pr merge 1`, want: "pr-merge"},
		{name: "bunx", cmd: `bunx gh pr merge 1`, want: "pr-merge"},
		{name: "bun x", cmd: `bun x gh pr merge 1`, want: "pr-merge"},
		{name: "deno x", cmd: `deno x gh pr merge 1`, want: "pr-merge"},
		{name: "sed e flag after a glob", cmd: `sed s/x/^/e f`, want: all},
		{name: "sed glob at the start", cmd: `sed ^x f`, want: all},
		{name: "sed recursive glob", cmd: `sed s/**/b/ f`, want: all},
		{name: "gh api POST to a glob", cmd: `gh api -X POST repos/o/r/pulls?state=all`, want: ghAll},
		{name: "gh api glob matching graphql", cmd: `gh api graph?l`, want: ghAll},
	})
}

// TestUnknownOptionReason checks a run or exec option the walker doesn't
// know is reported as an option it couldn't parse, and unknown git
// configuration as git configuration.
func TestUnknownOptionReason(t *testing.T) {
	for _, tc := range []struct{ cmd, reason string }{
		{`docker run --pids-limit 100 img gh pr merge 1`, ReasonParseOption},
		{`git --config-env=core.pager=P status`, ReasonGitConfig},
	} {
		r := Classify(tc.cmd, testOpts())
		found := false
		for _, op := range r.Operations {
			if op.Kind == Unresolved && op.Reason == tc.reason {
				found = true
			}
		}
		if !found {
			t.Errorf("Classify(%q) = %+v, want an unresolved operation with reason %q", tc.cmd, r.Operations, tc.reason)
		}
	}
}

// ordinaryScriptInput is a script of about size bytes built from ordinary
// functions: a tab-separated read with a prefix IFS, a loop over an array
// by index, and an arithmetic subscript with the loop counter. Each carries
// the header comment a real script's function does, which keeps the text
// near the step density of the large scripts in shirabe 0.67.0 (about one
// step a byte over both dialect walks); the same code with no comments
// costs about 1.7, and 150 KB of it would not fit MaxSteps in one walk.
func ordinaryScriptInput(size int) string {
	var b strings.Builder
	for i := 0; b.Len() < size; i++ {
		fmt.Fprintf(&b, `# f%d reads a tab-separated file of name, kind and path records and
# prints each one, then lists the configured items in order.
#
# The caller passes the record file as the first argument. A missing or
# unreadable file is the caller's to report: this function reads what it
# can and returns the read's status, so a caller running under set -e
# stops at the first bad file. Records with fewer than three fields print
# the missing ones as empty strings.
f%d() {
  local a b c
  while IFS=$'\t' read -r a b c; do
    printf '%%s (%%s) at %%s\n' "$a" "$b" "$c"
  done < "$1"
  for ((i = 0; i < ${#ITEMS[@]}; i++)); do
    echo "item $((i + 1)) of ${#ITEMS[@]}: ${ITEMS[$i]}"
  done
}

`, i, i)
	}
	return b.String()
}

// TestOrdinaryScriptFitsTheBudget covers a long script of ordinary
// functions: its prefix IFS and arithmetic subscripts don't ask for the
// IFS second walk, and one walk fits the step budget.
func TestOrdinaryScriptFitsTheBudget(t *testing.T) {
	cmd := ordinaryScriptInput(150 << 10)
	c := newClassifier(testOpts())
	c.classifyText(cmd, dialectHost, newScope(testOpts().Cwd), 0, "")
	c.settleIFS()
	if c.ifsSet {
		t.Errorf("%d-byte ordinary script asks for the IFS second walk", len(cmd))
	}
	if got := summary(Classify(cmd, testOpts())); got != "" {
		t.Errorf("Classify(%d-byte ordinary script) = %q, want \"\"", len(cmd), got)
	}
}
