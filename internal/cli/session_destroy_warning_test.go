package cli

import (
	"bytes"
	"strings"
	"testing"
)

// A destroy's branch warning names the repository's path, which can hold
// control characters, so it reaches stderr with them stripped, as the
// by-session path prints it. No warning prints nothing.
func TestPrintBranchWarningStripsControlCharacters(t *testing.T) {
	var buf bytes.Buffer
	printBranchWarning(&buf, "branch session/x was not deleted: nothing was asked to show its commits are merged; review it and delete it by hand, in /ws/\x1b[2Jrepo", "")
	got := buf.String()
	if strings.ContainsAny(got, "\x1b\a") {
		t.Errorf("warning %q holds a control character", got)
	}
	if !strings.HasPrefix(got, "warning: branch session/x was not deleted") || !strings.HasSuffix(got, "\n") {
		t.Errorf("warning %q, want one warning: line", got)
	}
	buf.Reset()
	printBranchWarning(&buf, "", "; to delete it: x")
	if buf.Len() != 0 {
		t.Errorf("empty warning printed %q", buf.String())
	}
}
