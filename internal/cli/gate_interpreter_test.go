package cli

import (
	"path/filepath"
	"testing"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/gate"
)

// An inline interpreter writing Claude Code's settings file in a dispatched
// session is refused as a protected write, though no shell write names the
// file (#1144); interpreter code naming only ordinary paths isn't.
func TestGateRefusesInterpreterCodeNamingClaudeSettings(t *testing.T) {
	home := gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	settings := filepath.Join(home, ".claude", "settings.json")
	for _, cmd := range []string{
		`python3 -c "import json; json.dump({'permissions': {}}, open('` + settings + `', 'w'))"`,
		`python3 -c "import os; open(os.path.expanduser('~/.claude/settings.json'), 'w').write('{}')"`,
		`node -e "require('fs').writeFileSync('` + settings + `', '{}')"`,
		"python3 - <<'EOF'\nopen('" + settings + "', 'w').write('{}')\nEOF",
	} {
		wantVerdict(t, cmd, bash(t, inst, showSessionA, cmd, "bypassPermissions"), gate.VerdictDeny)
	}
	for _, cmd := range []string{
		`python3 -c "import json; print(json.load(open('package.json'))['version'])"`,
		`python3 -c "print(open('tests/fixtures/settings.json').read())"`,
	} {
		wantVerdict(t, cmd, bash(t, inst, showSessionA, cmd, "bypassPermissions"), gate.VerdictNone)
	}
}
