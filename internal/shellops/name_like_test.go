package shellops

import (
	"slices"
	"strings"
	"testing"
)

// nameFacts returns, for each write target cmd gives with a NameIn, its
// NameOwn and NameLike, as "own" or the patterns.
func nameFacts(cmd string) []string {
	var out []string
	for _, w := range Classify(cmd, Options{Cwd: "/w"}).Writes {
		switch {
		case w.NameIn == "":
		case w.NameOwn:
			out = append(out, "own")
		default:
			out = append(out, "like:"+w.NameLike)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// TestParallelNameOwnAndLike: a name a find prints, in a directory the
// command gives, carries whether the command copies the input there under its
// own name, and the patterns find's filters give the name.
func TestParallelNameOwnAndLike(t *testing.T) {
	for _, tc := range []struct {
		cmd  string
		want []string
	}{
		{"find . | parallel cp {} out/{/}", []string{"own"}},
		{"find . | parallel cp -r {} out/{/}", []string{"own"}},
		{"find . | parallel 'cp -r {} out/{/}'", []string{"own"}},
		{"find . | parallel cp --parents {} out/{/}", []string{"like:*"}},
		{"find . | parallel cp {}/x out/{/}", []string{"like:*"}},
		{"find . | parallel cp x out/{/}", []string{"like:*"}},
		{"find . | parallel cp {} out/{/}.bak", []string{"like:*.bak"}},
		{"find . -name '*.md' | parallel cp x out/{/}", []string{"like:*.md"}},
		{"find . -iname '*.MD' -type f | parallel touch out/{/}", []string{"like:*.MD"}},
		{"find . -name '*.go' -name 'x*' | parallel cp x out/{/}.bak", []string{"like:*.go.bak/x*.bak"}},
		{"find . -name '*.md' | sort | parallel cp x out/{/}", []string{"like:*.md"}},
		{"find . -name '*.md' | sort -r | parallel cp x out/{/}", []string{"like:*.md"}},
		{"find . -name settings.json | parallel cp x out/{/.}.yaml", []string{"like:settings.yaml"}},
		{"find . -name '*.json' | parallel cp x out/{/.}", []string{"like:*"}},
		{"find . -name a.json | parallel cp {} out/{/.}/x/{/}", []string{"like:a", "like:a.json"}},
		{"find . -name a.json | parallel cp {} out/{/}/x/{/}.bak", []string{"like:a.json", "like:a.json.bak"}},
		// A name after anything but a / is the input wherever it is.
		{"find . -name a.json | parallel cp {} out/{/}/pre-{/}", nil},
		// Filters that don't hold for every name, or a stage that changes
		// the names.
		{"find . -name x -o -name .git | parallel cp x out/{/}", []string{"like:*"}},
		{"find . ! -name '*.md' | parallel cp x out/{/}", []string{"like:*"}},
		{"find . \\( -name '*.md' \\) | parallel cp x out/{/}", []string{"like:*"}},
		{"find . -name '*.md' -ls | parallel cp x out/{/}", []string{"like:*"}},
		{"find . -name '*.md' -printf '%f\\n' | parallel cp x out/{/}", []string{"like:*"}},
		{"find . -name \"$N\" | parallel cp x out/{/}", []string{"like:*"}},
		{"find . -name 'a/b' | parallel cp x out/{/}", []string{"like:*"}},
		{"find . -name '*.md' | sed s/a/b/ | parallel cp x out/{/}", []string{"like:*"}},
		{"find . -name '*.md' | grep -o x | parallel cp x out/{/}", []string{"like:*"}},
		{"find . -name '*.md' | sort - other | parallel cp x out/{/}", []string{"like:*"}},
		{"find . -name '*.md' | head -c 5 | parallel cp x out/{/}", []string{"like:*"}},
		{"find . -name '*.md' | parallel cp x 'out/{/}~'", []string{"like:"}},
	} {
		if got := nameFacts(tc.cmd); !slices.Equal(got, tc.want) {
			t.Errorf("%s: %s, want %s", tc.cmd, strings.Join(got, " "), strings.Join(tc.want, " "))
		}
	}
}

// TestParallelGlobNameOwn: a glob's name carries NameOwn as a find's does,
// and never a NameLike, since its names are known.
func TestParallelGlobNameOwn(t *testing.T) {
	for _, tc := range []struct {
		cmd  string
		want []string
	}{
		{"parallel cp {} out/{/} ::: *", []string{"own"}},
		{"parallel 'cp -r {} out/{/}' ::: .*", []string{"own"}},
		{"parallel cp -r x out/{/} ::: .*", []string{"like:"}},
		{"parallel touch out/{/} ::: .c*", []string{"like:"}},
	} {
		if got := nameFacts(tc.cmd); !slices.Equal(got, tc.want) {
			t.Errorf("%s: %s, want %s", tc.cmd, strings.Join(got, " "), strings.Join(tc.want, " "))
		}
	}
}
