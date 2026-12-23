package gate

import "testing"

// zsh/stat's stat writes the array -A names or the hash -H names, so a
// variable assigned before one with either option isn't known after it.
// sysread, syswrite and zuntie, builtins of modules too, always count so.
func TestVariableBeforeAStatThatAssignsIsUnknown(t *testing.T) {
	env, _ := protectFixture(t)
	const run, unknown = `; $X -f .claude/settings.json`, `; $U -f .claude/settings.json`
	var pairs []struct{ line, like string }
	for _, cmd := range []string{
		`stat -A X f`,
		`stat -H X f`,
		`stat -AX f`,
		`stat -LA X f`,
		`stat -LsHX f`,
		`stat -L -A X f`,
		`stat +mtime -A X f`,
		`stat -f 3 -A X`,
		`stat -f3 -A X`,
		`stat -F %s -A X f`,
		// -f's value is read as a number: blanks and a sign may come before
		// its digits, and with none it is 0.
		`stat -f "" -A X`,
		`stat -f '' -H X`,
		`stat -f "" -LA X`,
		`stat -f +3 -A X`,
		`stat -f -3 -A X`,
		`stat -f -3 -H X`,
		`stat -f+3 -A X`,
		`stat -f-3 -H X`,
		`stat -f " 3" -A X`,
		`stat -f "	3" -H X`,
		`stat -f" 3" -A X`,
		`stat -f " -3" -A X`,
		`stat -f - -A X`,
		`stat -f - -H X`,
		`stat -f- -A X`,
		`stat -f-- -H X`,
		`stat -f " " -A X`,
		`stat -Lf "" -A X`,
		`builtin stat -f "" -A X`,
		`a() { stat -f "" -A X; }; a`,
		`a() { stat -f -3 -H X; }; a`,
		`a() { stat -f " 3" -A X; }; a`,
		`a() { stat -f- -A X; }; a`,
		`a() { stat -f - -H X; }; a`,
		`stat "-A" X f`,
		`builtin stat -A X f`,
		`command stat -A X f`,
		`noglob stat -A X f`,
		`builtin noglob stat -LA X f`,
		`true | stat -A X f`,
		`true | builtin stat -A X f`,
		// An option known only at run time may be either.
		`stat $o X f`,
		`stat -$o X f`,
		`stat -[A] X f`,
		`stat -L[AH] X f`,
		`stat -? X f`,
		`stat -L* X f`,
		`stat [-]A X f`,
		`stat -"$o" X f`,
		`stat -L"$o" X f`,
		`stat +$o X f`,
		`stat -f$o X f`,
		`stat -L -[A] X f`,
		`a() { stat -[A] X f; }; a`,
		`a() { stat -L? X f; }; a`,
		`a() { stat [-]A X f; }; a`,
		// Most words that aren't all literal may expand to none in zsh, and
		// the options after one are read then. The gate doesn't tell which.
		`stat -c*(N) -A X f`,
		`stat -c*(N) -H X f`,
		`stat src/*(N) -A X f`,
		`stat src/*(N) -H X f`,
		`stat --*(N) -A X f`,
		`stat src/*(N) -f "" -A X`,
		`stat -c*(N) -f "" -A X`,
		`stat src/*(N) -c*(N) -A X f`,
		`stat src/*(N) lib/*(N) -LH X f`,
		`stat src/${^a} -A X f`,
		`stat -c${^a} -A X f`,
		`stat src/$^a -H X f`,
		`stat src/* -A X f`,
		`stat "src/$f" -A X f`,
		`stat -c"$f" -A X f`,
		`a() { stat -c*(N) -A X f; }; a`,
		`a() { stat src/*(N) -H X f; }; a`,
		`a() { stat src/*(N) -c*(N) -A X f; }; a`,
		`a() { stat src/${^b} -A X f; }; a`,
		`a() { stat \-A X f; }; a`,
		`a() { stat -\A X f; }; a`,
		`a() { stat -L"$1" X f; }; a A`,
		`a() { stat -A X f; }; a`,
		`a() { stat "-A" X f; }; a`,
		`a() { builtin stat -LH X f; }; a`,
		`a() { stat "$1" X f; }; a -A`,
		`syswrite -c X y`,
		`zuntie X`,
	} {
		pairs = append(pairs, struct{ line, like string }{`X=echo; ` + cmd + run, cmd + unknown})
	}
	positionalTwins(t, env, false, pairs)
}

// Without -A or -H, stat is the program, or prints as it does.
func TestVariableKeepsItsValueAcrossStat(t *testing.T) {
	env, _ := protectFixture(t)
	var pairs []struct{ line, like string }
	for _, cmd := range []string{
		`stat f`,
		`stat -c %s f`,
		`stat -c %A f`,
		`stat -c%A f`,
		`stat -c '%A %H' f`,
		`stat --format=%A f`,
		`stat --printf=%H f`,
		`stat -f %z f`,
		`stat -f %HT f`,
		`stat -f%HT f`,
		`stat -L -f %A f`,
		`stat -Lf %z f`,
		`stat -f " %z" f`,
		`stat -f "-%z" f`,
		`stat --version`,
		`stat -- -A X f`,
		`stat -c "$f" f`,
		`stat --format="$f" f`,
		`stat src/*`,
		`stat "src/$f"`,
		`stat -c$f f`,
		`stat -c"$f" f`,
		`stat src/*(N) f -A`,
		`stat src/* lib/*`,
		`a() { stat -c"$1" f; }; a %s`,
		`a() { stat -Lf %z "$1"; }; a f`,
		`a() { stat -- -A X f; }; a`,
		`a() { stat --format="$1" f; }; a %A`,
		`a() { stat src/*; }; a`,
		`stat -c %s "$f"`,
		`stat -f %z "$f"`,
		`stat f -A`,
		`command stat -c %s f`,
		`stat -c %s f | cat`,
		`a() { stat -c %s "$1"; }; a f`,
		`a() { stat -f %z "$1" 2>/dev/null || stat -c '%s' "$1"; }; a f`,
	} {
		pairs = append(pairs, struct{ line, like string }{`X=echo; ` + cmd + `; $X hi`, cmd + `; echo hi`})
	}
	positionalTwins(t, env, true, pairs)
}
