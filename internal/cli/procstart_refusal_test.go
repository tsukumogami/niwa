package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/clidoc"
)

// asKeylessClaudeWithoutProcStart is asKeylessClaude with a session record
// that names session but has no procStart field, as a Claude Code that
// stopped writing it would leave.
func asKeylessClaudeWithoutProcStart(t *testing.T, session string) {
	t.Helper()
	asKeylessClaude(t, "")
	dir := filepath.Join(t.TempDir(), "sessions")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf(`{"pid":%d,"sessionId":%q,"cwd":"/somewhere","kind":"bg"}`, lineageClaudePID, session)
	if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("%d.json", lineageClaudePID)), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(callerplace.StubSessionRecord(lineageClaudePID, dir))
}

// A keyless manager whose session record has no procStart is placed as
// nobody, and niwa stop's refusal names the missing field, so the manager
// can tell why.
func TestStopRefusalNamesAMissingProcStart(t *testing.T) {
	f := stopLineageFixture(t)
	asKeylessClaudeWithoutProcStart(t, lineageManagerA)
	out, err := f.run(t, "--json", tgtAlpha.sessionID)
	if err == nil {
		t.Fatalf("stop ran for a caller its record can't place (output %s)", out)
	}
	wr := assertStopRefused(t, f, out, err, tgtAlpha.sessionID, clidoc.ReasonUnboundSession)
	if !strings.Contains(wr.Detail, "no procStart field") {
		t.Errorf("refusal %q doesn't name the session record's missing procStart", wr.Detail)
	}
}

// The same for niwa retire.
func TestRetireRefusalNamesAMissingProcStart(t *testing.T) {
	f := newRetireFixture(t, true)
	f.asKeylessManager(t, retireCoordSession)
	asKeylessClaudeWithoutProcStart(t, retireCoordSession)
	doc, _ := f.refusal(t, "test-ws-pass")
	if doc.Reason != clidoc.ReasonUnboundSession || !strings.Contains(doc.Detail, "no procStart field") {
		t.Fatalf("refusal %+v; want unbound-session naming the session record's missing procStart", doc)
	}
	f.unmarked(t)
}
