package shellops

import (
	"strings"
	"testing"
	"time"
)

// TestOwnStdinPipelineBounded: under zsh a stage reads its pipe input and
// its own here-strings joined, so in a long pipe of cat <<<x stages each
// stage's text is longer than the last, and the joined text is built again
// for every stage after it. That text is charged to the expansion budget,
// and built in one buffer, so reading a statement's own input costs about
// what the old reading of the last input alone did, plus the text of the
// other inputs, on the line and inside bash -c, rather than growing
// eightfold each time the line doubles. A line the old reading
// finds unresolved stays unresolved.
func TestOwnStdinPipelineBounded(t *testing.T) {
	defer func() { readOwnStdin = true }()
	// A pipe of stages is 20 KB: the old reading already goes back through
	// every earlier stage at each |, which takes seconds at 46 KB on its
	// own. One command's words are 46 KB.
	stages := func(a, b string) string {
		n := 20 << 10 / 2 / len(a)
		return strings.Repeat(a, n) + strings.Repeat(b, n) + "sh"
	}
	words := func(a, b string) string {
		n := 46 << 10 / 2 / len(a)
		return "cat" + strings.Repeat(a, n) + " | cat" + strings.Repeat(b, n) + " | sh"
	}
	var lines []string
	for _, line := range []string{
		stages("cat <<<x | ", "cat <<<y | "),
		stages("cat <<<x <<<x | ", "cat <<<y | "),
		words(" <<<x", " <<<y"),
	} {
		lines = append(lines, line, "bash -c '"+line+"'")
	}
	for _, line := range lines {
		for _, shell := range []string{"/bin/bash", "/bin/zsh"} {
			opts := testOpts()
			opts.Shell = shell
			readOwnStdin = false
			old, oldCPU, oldBytes := classifyCost(t, line, opts)
			readOwnStdin = true
			r, cpu, bytes := classifyCost(t, line, opts)
			// Every input's text is read where the old reading read one,
			// so the bound allows a kibibyte for each byte of the line.
			if limit := 2*oldBytes + 1024*uint64(len(line)); bytes > limit {
				t.Errorf("%s: Classify(%d bytes of %q...) allocated %d bytes, want at most %d: twice the %d of the last input alone and 1 KiB a byte", shell, len(line), line[:16], bytes, limit, oldBytes)
			}
			if cpu > 2*oldCPU+200*time.Millisecond {
				t.Errorf("%s: Classify(%d bytes of %q...) took %v of CPU, want at most twice the %v of the last input alone", shell, len(line), line[:16], cpu, oldCPU)
			}
			if old.Unresolved() && !r.Unresolved() {
				t.Errorf("%s: Classify(%d bytes of %q...) = %q, want it unresolved as the last input alone reads", shell, len(line), line[:16], summary(r))
			}
		}
	}
}
