package shellops

import "testing"

func TestPlainCalls(t *testing.T) {
	plain := []string{
		`cp [!.]* "$dest"`,
		`ls -d a* "${x}" 2>&1`,
		"cp [!.]* \"$x\"\nls -d [!.]* \"$y\"",
		`cp [!.]* "$x" && ls | grep y || echo 'n' > out`,
		`echo $'a\tb' "x $y"`,
		// A job in the background runs the same command later.
		`ls a* &`,
		`cp a* "$X" & ls -d a* "$y"`,
		`cd "$D" && cp a* "$X" &`,
	}
	notPlain := []string{
		`PATH=. cp a* "$X"`,
		`LD_PRELOAD=./x.so cp a* "$X"`,
		`PATH=.; cp a* "$X"`,
		`path=(. $path); cp a* "$X"`,
		`export PATH=.; cp a* "$X"`,
		`declare -x PATH=.; cp a* "$X"`,
		`cp "${PATH:=.}" y`,
		`cp "${#x}" y`,
		`cp "${x/a/b}" y`,
		`ls a* > >(sh)`,
		`cp a* >(sh)`,
		`cp <(sh) y`,
		`cp "$(sh)" y`,
		"cp `sh` y",
		`cp $((x=1)) y`,
		`cp() { ./x "$@"; }; cp a* "$X"`,
		`function cp { ./x; }`,
		`coproc sh`,
		`coproc ls a*`,
		// zsh's disowned jobs, which bash's grammar can't read.
		`ls a* &|`,
		`ls a* &!`,
		`ls a* & >(sh)`,
		`ls a* &> >(sh)`,
		`ls a* &;`,
		`CDPATH=. cd "$D" && cp a* "$X" &`,
		`{ ls a*; } &`,
		`(ls a*) &`,
		`! ls a*`,
		`(cp a* "$X")`,
		`{ cp a* "$X"; }`,
		`if true; then cp a* "$X"; fi`,
		`for f in a*; do cp "$f" y; done`,
		"cat <<EOF\nx\nEOF",
		`[[ -n $x ]]`,
		`cp a* "$X" {fd}>f`,
		`cp 'unclosed`,
		// zsh glob qualifiers: bash's grammar reads *(...) as an extended
		// glob, which isn't plain, so the line isn't either.
		`ls -d [!.]*(e:'sh':) "$X"`,
		`ls [!.]*(e:x:)`,
		`ls *(+x)`,
		`cp [!.]*(.) "$X"`,
		``,
	}
	for _, line := range plain {
		if !PlainCalls(line) {
			t.Errorf("%q: not plain, want plain", line)
		}
	}
	for _, line := range notPlain {
		if PlainCalls(line) {
			t.Errorf("%q: plain, want not plain", line)
		}
	}
}
