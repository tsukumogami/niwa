package functional

import (
	"path/filepath"

	"github.com/tsukumogami/niwa/internal/cli/sessionattach"
)

// transcriptPath is where the niwa binary a scenario runs looks for a
// session's transcript: under the scenario's CLAUDE_CONFIG_DIR override when
// it sets one, and under the sandbox home's .claude otherwise, since buildEnv
// drops an inherited CLAUDE_CONFIG_DIR. It doesn't read the suite's own
// environment, so a suite run from a shell with the variable set writes its
// fixtures where the binary reads them.
func (s *testState) transcriptPath(cwd, sessionID string) string {
	dir := filepath.Join(s.homeDir, ".claude")
	if v := s.envOverrides["CLAUDE_CONFIG_DIR"]; v != "" {
		dir = v
	}
	return sessionattach.TranscriptPathIn(dir, cwd, sessionID)
}
