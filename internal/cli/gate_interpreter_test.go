package cli

import (
	"os"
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

// From a repository root, a removal call on ordinary files next to a quoted
// . that isn't the call's argument gets no verdict, for a dispatched session
// and one niwa didn't dispatch; a removal call whose argument is . is
// refused.
func TestGateInterpreterRemovalReadsOnlyTheCallsArguments(t *testing.T) {
	gateTestEnv(t)
	_, inst := gateWorkspace(t, authority.Autonomous)
	repo := filepath.Join(inst, "app")
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".git", "config"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	inRepo := func(session, cmd string) gate.HookDoc {
		return hookDoc(t, inst, gatePayloadJSON(t, session, "Bash", map[string]any{"command": cmd}, "bypassPermissions", repo))
	}
	for _, session := range []string{showSessionA, showSessionB} {
		for _, cmd := range []string{
			`python3 -c "import glob, os; [(os.remove(p), print('.', end='')) for p in glob.glob('*.tmp')]"`,
			`python3 -c "import os; [os.rename(f, f.split('.')[0] + '.txt') for f in os.listdir('src')]"`,
		} {
			wantVerdict(t, session+": "+cmd, inRepo(session, cmd), gate.VerdictNone)
		}
		cmd := `python3 -c "import shutil; shutil.rmtree('.')"`
		wantVerdict(t, session+": "+cmd, inRepo(session, cmd), gate.VerdictDeny, "removes or renames")
	}
}
