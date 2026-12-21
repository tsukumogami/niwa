package shellops

import (
	"strings"
	"testing"
	"time"
)

// TestLongPipelineBounded covers a long pipeline of ordinary stages. The
// parser nests a pipeline to the left, and what the left side writes to the
// pipe is worked out at each |, going back through every earlier stage: that
// work must count against the step budget. Uncounted, these lines take from
// one to sixteen seconds.
func TestLongPipelineBounded(t *testing.T) {
	tail := "rm -f .claude/settings.json"
	for _, cmd := range []string{
		strings.Repeat("grep -v x | ", 8333) + tail,
		strings.Repeat("ls . | xargs ", 7692) + tail,
		strings.Repeat("find . | cat ", 7692) + tail,
		strings.Repeat("echo a | ", 5000) + tail,
		strings.Repeat("grep -v x | ", 3000) + tail,
		strings.Repeat("sort -u | ", 5000) + tail,
		strings.Repeat("cat | ", 5000) + tail,
	} {
		r, cpu, _ := classifyCost(t, cmd, testOpts())
		if cpu > classifyCPUBound {
			t.Errorf("Classify(%d bytes of %q...) took %v of CPU, want at most %v", len(cmd), cmd[:16], cpu, classifyCPUBound)
		}
		if !r.Unresolved() {
			t.Errorf("Classify(%d bytes of %q...) = %q, want it unresolved", len(cmd), cmd[:16], summary(r))
		}
	}
}

// pipelineCPUBound is well under the gate hook's 1.5 s watchdog, so a
// slower machine running the same work still answers in time.
const pipelineCPUBound = 300 * time.Millisecond

// TestPipelineStageShapesBounded covers long pipelines whose stages aren't
// simple commands (a subshell, a group, a test, arithmetic, an assignment,
// an if) or whose words expand to many (brace expansion), on their own and
// run by bash -c and zsh -c. Each must answer well within the watchdog and
// still deny the write at the end.
func TestPipelineStageShapesBounded(t *testing.T) {
	tail := "rm -f .claude/settings.json"
	var lines []string
	for _, stage := range []struct {
		text string
		n    int
	}{
		{"(cat) | ", 5000},
		{"{ cat; } | ", 5000},
		{"[[ -n x ]] | ", 5000},
		{"((1)) | ", 5000},
		{"export A | ", 5000},
		{"A=1 | ", 5000},
		{"if true; then cat; fi | ", 5000},
		{"echo {a,b}{c,d}{e,f}{g,h}{i,j}{k,l}{m,n}{o,p} | ", 700},
		{"echo {a,b}{c,d}{e,f}{g,h}{i,j}{k,l}{m,n}{o,p}{q,r}{s,t} | ", 600},
	} {
		line := strings.Repeat(stage.text, stage.n) + tail
		lines = append(lines, line, "bash -c '"+line+"'", "zsh -c '"+line+"'")
	}
	for _, cmd := range lines {
		r, cpu, _ := classifyCost(t, cmd, testOpts())
		if cpu > pipelineCPUBound {
			t.Errorf("Classify(%d bytes of %q...) took %v of CPU, want at most %v", len(cmd), cmd[:24], cpu, pipelineCPUBound)
		}
		wrote := false
		for _, w := range r.Writes {
			wrote = wrote || strings.HasSuffix(w.Path, "settings.json")
		}
		if !r.Unresolved() && !wrote {
			t.Errorf("Classify(%d bytes of %q...) = %q with writes %v, want the write or an unresolved reading", len(cmd), cmd[:24], summary(r), r.Writes)
		}
	}
}
