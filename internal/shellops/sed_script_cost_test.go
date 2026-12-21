package shellops

import (
	"strings"
	"testing"
	"time"
)

// TestSedScriptFilesBounded: a sed line of thousands of -f words records one
// unresolved operation and each distinct listed script once, so reading its
// script files adds little to what the walk spends on a line that long.
// Recording one operation per word, each with the whole argv, made a 64 KiB
// line take over a second, where the same line read without sed's script
// reading takes under a tenth of that.
func TestSedScriptFilesBounded(t *testing.T) {
	defer func() { readSedWrites = true }()
	listed := testOpts()
	listed.Scripts = append(append([]string{}, listed.Scripts...), "fix.sed")
	for _, c := range []struct {
		word string
		opts Options
		// script is the Script operation the line must hold, or "".
		script     string
		unresolved bool
	}{
		{"-f fix.sed ", listed, "fix.sed", false},
		{"--file=fix.sed ", listed, "fix.sed", false},
		{"-f fix.sed ", testOpts(), "", true},
		{"-f d*/fix.sed ", listed, "", true},
		{"-f fix.sed -f other.sed ", listed, "fix.sed", true},
	} {
		// 64 KiB stays under the walk's word limits, so the operations
		// are the ones sed records.
		cmd := "sed " + strings.Repeat(c.word, (64<<10)/len(c.word)) + "x"
		readSedWrites = false
		_, off, _ := classifyCost(t, cmd, c.opts)
		readSedWrites = true
		r, on, _ := classifyCost(t, cmd, c.opts)
		if limit := 3*off + 50*time.Millisecond; on > limit {
			t.Errorf("%q (%d bytes): %v of CPU with sed's script reading, %v without; want at most %v", c.word, len(cmd), on, off, limit)
		}
		var scripts, unresolved int
		for _, op := range r.Operations {
			switch {
			case op.Kind == Script && op.Script == c.script:
				scripts++
			case op.Kind == Unresolved && op.Reason == ReasonSedScriptFile:
				unresolved++
			}
		}
		if want := btoi(c.script != ""); scripts != want {
			t.Errorf("%q: %d Script operations for %s, want %d", c.word, scripts, c.script, want)
		}
		if want := btoi(c.unresolved); unresolved != want {
			t.Errorf("%q: %d sed-script-file operations, want %d", c.word, unresolved, want)
		}
		t.Logf("%q (%d bytes): %v CPU, %v without the script reading", c.word, len(cmd), on, off)

		// The largest line is held to the same measure. Its walk alone
		// costs more than the package's bound on a slow machine, so it is
		// compared with itself read without sed's script reading.
		big := "sed " + strings.Repeat(c.word, (MaxInput-16)/len(c.word)) + "x"
		readSedWrites = false
		_, bigOff, _ := classifyCost(t, big, c.opts)
		readSedWrites = true
		_, bigOn, _ := classifyCost(t, big, c.opts)
		if limit := 3*bigOff + 50*time.Millisecond; bigOn > limit {
			t.Errorf("%q (%d bytes): %v of CPU with sed's script reading, %v without; want at most %v", c.word, len(big), bigOn, bigOff, limit)
		}
	}
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}
