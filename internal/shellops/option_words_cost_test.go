package shellops

import (
	"strings"
	"testing"
	"time"
)

// TestOptionWordsBounded: a command of thousands of option words costs
// about what one of as many plain words does. Gathering the option letters
// before the command's name was checked joined every option word to the
// letters so far, so a 256 KiB line of --long took about a second where
// one of xlong took a twentieth of that, and over the package's bound on a
// slower machine.
func TestOptionWordsBounded(t *testing.T) {
	for _, prog := range []string{"echo", "cat", "sed", "read", "declare", "printf"} {
		for _, w := range []string{"--long ", "-x=y ", "--file=fix.sed "} {
			n := (MaxInput - 32) / len(w)
			plain := prog + " " + strings.Repeat("x"+w[1:], n) + "x"
			opts := prog + " " + strings.Repeat(w, n) + "x"
			_, base, _ := classifyCost(t, plain, testOpts())
			_, cpu, _ := classifyCost(t, opts, testOpts())
			if limit := 3*base + 100*time.Millisecond; cpu > limit {
				t.Errorf("%s with %d bytes of %q: %v of CPU, %v for as many plain words; want at most %v", prog, len(opts), w, cpu, base, limit)
			}
		}
	}
}
