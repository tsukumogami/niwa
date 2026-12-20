package shellops

import (
	"slices"
	"strings"
	"testing"
)

// nameFacts returns, for each write target cmd gives with a NameIn, its
// NameOwn and NameSuffix, as "own" or "suffix:" and the suffix.
func nameFacts(cmd string) []string {
	var out []string
	for _, w := range Classify(cmd, Options{Cwd: "/w"}).Writes {
		switch {
		case w.NameIn == "":
		case w.NameOwn:
			out = append(out, "own")
		default:
			out = append(out, "suffix:"+w.NameSuffix)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// TestParallelNameOwnAndSuffix: a name a find prints, in a directory the
// command gives, carries whether the command as written is cp {} to a path
// ending in /{/}, and the plain text after the name in its component.
// find's filters say nothing.
func TestParallelNameOwnAndSuffix(t *testing.T) {
	for _, tc := range []struct {
		cmd  string
		want []string
	}{
		{"find . | parallel cp {} out/{/}", []string{"own"}},
		{"find . | parallel cp -r {} out/{/}", []string{"own"}},
		{"find . | parallel cp -a {} out/{/}", []string{"own"}},
		{"find . | parallel cp -rpv {} out/{/}", []string{"own"}},
		{"find . | parallel 'cp -r {} out/{/}'", []string{"own"}},
		{"find . | parallel -q cp {} out/{/}", []string{"own"}},
		{"find . | parallel gcp --archive {} out/{/}", []string{"own"}},
		{"find . | parallel /bin/cp {} out/{/}", []string{"own"}},
		{"find . | parallel command cp {} out/{/}", []string{"own"}},
		// Not cp {} alone to a path ending in /{/}.
		{"find . | parallel cp {.} out/{/}", []string{"suffix:"}},
		{"find . | parallel cp {} {} out/{/}", []string{"suffix:"}},
		{"find . | parallel cp --parents {} out/{/}", []string{"suffix:"}},
		{"find . | parallel cp -S .x {} out/{/}", []string{"suffix:"}},
		{"find . | parallel cp -b {} out/{/}", []string{"suffix:"}},
		{"find . | parallel cp {}/x out/{/}", []string{"suffix:"}},
		{"find . | parallel cp x out/{/}", []string{"suffix:"}},
		// mv removes the input itself, which is no name in a directory.
		{"find . | parallel mv {} out/{/}", nil},
		{"find . | parallel nice cp {} out/{/}", []string{"suffix:"}},
		{"find . | parallel 'mkdir -p out && cp {} out/{/}'", []string{"suffix:"}},
		{"find . | parallel -q 'cp {} out/{/}'", nil},
		{"find . | parallel cp {} out/{#}/{/}", []string{"suffix:"}},
		{"find . | parallel -d , cp {} out/{/}", []string{"suffix:"}},
		{"find . | parallel --delimiter , cp {} out/{/}", []string{"suffix:"}},
		{"find . | parallel -C , cp {} out/{/}", []string{"suffix:"}},
		{"find . | parallel --colsep , cp {} out/{/}", []string{"suffix:"}},
		{"find . | parallel --csv cp {} out/{/}", []string{"suffix:"}},
		{"find . | parallel -N2 cp {} out/{/}", []string{"suffix:"}},
		{"find . | parallel -s 100 cp {} out/{/}", []string{"suffix:"}},
		{"find . | parallel --max-chars=100 cp {} out/{/}", []string{"suffix:"}},
		// A cp the line defines or exports as a function.
		{"cp() { :; }; find . | parallel cp {} out/{/}", []string{"suffix:"}},
		{"export -f cp; find . | parallel cp {} out/{/}", []string{"suffix:"}},
		{"declare -fx gcp; find . | parallel gcp {} out/{/}", []string{"suffix:"}},
		{"lsx() { :; }; export -f lsx; find . | parallel cp {} out/{/}", []string{"own"}},
		// The text after the name.
		{"find . | parallel cp {} out/{/}.bak", []string{"suffix:.bak"}},
		{"find . -name '*.md' | parallel cp x out/{/}", []string{"suffix:"}},
		{"find . -name settings.json | parallel cp x out/{/.}.yaml", []string{"suffix:.yaml"}},
		{"find . -name '*.json' | parallel cp x out/{/.}", []string{"suffix:"}},
		{"find . | parallel cp {} out/{/.}/x/{/}", []string{"suffix:"}},
		{"find . | parallel cp {} out/{/}/x/{/}.bak", []string{"suffix:", "suffix:.bak"}},
		// A name after anything but a / is the input wherever it is.
		{"find . | parallel cp {} out/{/}/pre-{/}", nil},
	} {
		if got := nameFacts(tc.cmd); !slices.Equal(got, tc.want) {
			t.Errorf("%s: %s, want %s", tc.cmd, strings.Join(got, " "), strings.Join(tc.want, " "))
		}
	}
}

// TestParallelGlobNameOwn: a glob's name carries NameOwn as a find's does,
// and never a suffix, since its names are known; with more than one source a
// job may get more than one input in {}'s place.
func TestParallelGlobNameOwn(t *testing.T) {
	for _, tc := range []struct {
		cmd  string
		want []string
	}{
		{"parallel cp {} out/{/} ::: *", []string{"own"}},
		{"parallel 'cp -r {} out/{/}' ::: .*", []string{"own"}},
		{"parallel cp -r x out/{/} ::: .*", []string{"suffix:"}},
		{"parallel touch out/{/} ::: .c*", []string{"suffix:"}},
		{"parallel 'mkdir -p out && cp {} out/{/}' ::: *", []string{"suffix:"}},
		{"parallel cp {.} out/{/} ::: .*", []string{"suffix:"}},
		{"parallel cp {} out/{/} ::: * ::: x", []string{"suffix:"}},
	} {
		if got := nameFacts(tc.cmd); !slices.Equal(got, tc.want) {
			t.Errorf("%s: %s, want %s", tc.cmd, strings.Join(got, " "), strings.Join(tc.want, " "))
		}
	}
}
