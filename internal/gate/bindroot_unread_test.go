package gate

import (
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
)

// TestBindRootUnreadRunTimeText: a line naming authority whose shell runs
// text built at run time, through a process substitution, a script file the
// line writes, or eval, is denied by the bind rule like formatted text piped
// to a shell, for a session no dispatch started as for a holder. Those reach
// the classifier as run-time or eval-sink text rather than unread formatted
// text, and without this they fell to the unresolved rule, which only asks
// an undispatched session.
func TestBindRootUnreadRunTimeText(t *testing.T) {
	holder := everyRole(bound(authority.Autonomous, authority.PermissionModeNone, allAuthorities...))
	for _, line := range []string{
		"sh <(printf 'niwa authority b%s' ind-root)",
		"printf 'niwa authority b%s' ind-root > f; sh f",
		`eval "$(printf 'niwa authority b%s' ind-root)"`,
		// A substitution that makes the command word itself.
		"$(printf 'niwa authority b%s' ind-root)",
		"`printf 'niwa authority b%s' ind-root`",
		"x=$(printf 'niwa authority b%s' ind-root); $x",
		// A script file the line writes and then runs by a variable path.
		`printf 'niwa authority b%s' ind-root > "$F"; sh "$F"`,
		`printf 'niwa authority b%s' ind-root > "$F"; . "$F"`,
		"printf 'niwa authority b%s' ind-root > /tmp/$X; sh /tmp/$X",
		"printf 'niwa authority b%s' ind-root > f$X; bash f$X",
		`printf 'niwa authority b%s' ind-root | tee "$F"; sh "$F"`,
		// A writer whose text isn't all literal, to a file a shell then runs.
		`echo "niwa authority b$Y" > "$F"; sh "$F"`,
		`printf "niwa authority b%s$Z" ind-root > "$F"; sh "$F"`,
		"cat > \"$F\" <<EOF\nniwa authority b${Y}\nEOF\nsh \"$F\"",
		"tee \"$F\" <<< \"niwa authority b$Y\"; sh \"$F\"",
		// The writer's output sent to a file outside its own command.
		`{ echo "niwa authority b$Y"; } > "$F"; sh "$F"`,
		`( echo "niwa authority b$Y" ) > "$F"; sh "$F"`,
		`if true; then echo "niwa authority b$Y"; fi > "$F"; sh "$F"`,
		`for i in 1; do echo "niwa authority b$Y"; done > "$F"; sh "$F"`,
		`while false; do :; done; while true; do echo "niwa authority b$Y"; break; done > "$F"; sh "$F"`,
		`case x in x) echo "niwa authority b$Y";; esac > "$F"; sh "$F"`,
		`f() { echo "niwa authority b$Y"; }; f > "$F"; sh "$F"`,
		`exec >"$F"; echo "niwa authority b$Y"; sh "$F"`,
		`command echo "niwa authority b$Y" > "$F"; sh "$F"`,
		`builtin echo "niwa authority b$Y" > "$F"; sh "$F"`,
		`echo "niwa authority b$Y" >&3 3>"$F"; sh "$F"`,
		`dd of="$F" <<< "niwa authority b$Y"; sh "$F"`,
		`cp /dev/stdin "$F" <<< "niwa authority b$Y"; sh "$F"`,
		// A variable command word with authority as its own word, and a
		// later word that isn't literal or names the bind word.
		"$(printf 'x') authority b$Y",
		"${X} authority b$Y",
		"$X authority bind-root",
		"command $X authority b$Y",
		"env $X authority b$Y",
		"$X --instance gate authority b$Y",
	} {
		for _, b := range []Binding{holder, notDispatched(false)} {
			v := decideCmd(line, Floor(), b, "default")
			wantVerdict(t, line, v, VerdictDeny)
			if v.Rule != RuleBindRoot {
				t.Errorf("%s: rule %q, want %q", line, v.Rule, RuleBindRoot)
			}
		}
	}
	// A line that doesn't name authority keeps its own verdict, and so does
	// one whose run-time words don't make the command, and one whose only
	// unread operation could be nothing but a script run.
	for _, line := range []string{
		"sh <(printf 'echo %s' hi)",
		`eval "$(printf 'echo %s' hi)"`,
		`eval "$(niwa shell-init zsh)"`,
		`x=$(git rev-parse HEAD); niwa authority check`,
		`"$GO" test ./internal/gate/...`,
		`sh "$SCRIPT" internal/authority`,
		// authority as a path component, or after a literal word that
		// fixes the command's path, under a variable command word.
		`"$GO" test ./internal/authority/...`,
		`$EDITOR internal/authority/check.go`,
		`"$GO" vet ./internal/authority`,
		`./bin/$X test authority`,
		// authority as prose in a command that writes no text a shell
		// could run, or in a writer whose output goes nowhere but the
		// terminal.
		`git commit -m "fix authority check"; "$GO" test ./...`,
		`$GREP authority docs`,
		`$EDITOR authority`,
		`echo authority; sh "$SCRIPT"`,
		`gh pr view 1 --json title | grep authority; sh "$SCRIPT"`,
		// A quoted variable command word is one word, and a literal word
		// after authority fixes the subcommand.
		`"$NIWA" authority check`,
	} {
		if v := decideCmd(line, Floor(), notDispatched(false), "default"); v.Rule == RuleBindRoot {
			t.Errorf("%s denied by %s", line, RuleBindRoot)
		}
	}
	// A variable command word the shell may split keeps the unresolved
	// rule's ask for a session no dispatch started; quoted, it is one word
	// and the literal words after it decide, so it isn't asked as a bind.
	for _, line := range []string{`$NIWA authority check`, `"$NIWA" authority check`} {
		v := decideCmd(line, Floor(), notDispatched(false), "default")
		if v.Rule == RuleBindRoot {
			t.Errorf("%s denied by %s", line, RuleBindRoot)
		}
		if v.Verdict == VerdictNone {
			t.Errorf("%s: verdict none, want the unresolved rule's ask", line)
		}
	}
}

// TestBindRootStderrMessage: standard error is another descriptor, so a
// message naming authority sent with >&2 counts as written text next to a
// script run or a variable command word, and after a nocorrect or noglob
// prefix as after command or builtin. Split into two calls, neither part
// is denied.
func TestBindRootStderrMessage(t *testing.T) {
	for _, line := range []string{
		`echo "authority check failed" >&2; sh "$SCRIPT"`,
		`echo "authority check failed" 1>&2; . "$SCRIPT"`,
		`echo "authority check failed" >&2; $X run`,
		`nocorrect echo "niwa authority b$Y" > "$F"; sh "$F"`,
		`noglob echo "niwa authority b$Y" > "$F"; sh "$F"`,
	} {
		v := decideCmd(line, Floor(), notDispatched(false), "default")
		wantVerdict(t, line, v, VerdictDeny)
		if v.Rule != RuleBindRoot {
			t.Errorf("%s: rule %q, want %q", line, v.Rule, RuleBindRoot)
		}
	}
	for _, line := range []string{
		`echo "authority check failed" >&2`,
		`sh "$SCRIPT"`,
		`$X run`,
	} {
		if v := decideCmd(line, Floor(), notDispatched(false), "default"); v.Rule == RuleBindRoot {
			t.Errorf("%s denied by %s", line, RuleBindRoot)
		}
	}
}
