package cli

import (
	"strings"
	"testing"
)

// The help says what retask does to a worker waiting on a person: it declines
// the open calls and names them under the block's two headings, a worker can
// hold itself with niwa wait set, and retask refuses a held worker with
// held-for-person. The old warning against resuming such a worker by hand is
// gone, since retask does the decline itself.
func TestRetaskHelp_DescribesDeclineAndHold(t *testing.T) {
	help := retaskCmd.Long
	for _, want := range []string{
		// The block's two headings, as the block prints them.
		"Declined while waiting for approval (not run)",
		"Cut while running (may have partly run",
		"niwa wait set",
		"niwa wait clear --session",
		"held-for-person",
		"never approves, denies or answers",
		"byte for byte",
	} {
		if !strings.Contains(help, want) {
			t.Errorf("the retask help doesn't say %q", want)
		}
	}
	// The cut heading's full text is what the block prints.
	if !strings.Contains(help, "Cut while running (may have partly run;") {
		t.Errorf("the retask help doesn't give the cut heading")
	}
	for _, gone := range []string{
		"Don't resume such a",
		"carries on without the person's answer",
		"refuses with\nawaiting-input",
		"A worker waiting for a person is\nstill refused",
	} {
		if strings.Contains(help, gone) {
			t.Errorf("the retask help still says %q", gone)
		}
	}
	if strings.Contains(help, "awaiting-input") {
		t.Errorf("the retask help still names the retired state word awaiting-input")
	}
}
