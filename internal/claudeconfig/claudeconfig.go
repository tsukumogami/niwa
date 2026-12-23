// Package claudeconfig names the directory Claude Code keeps a person's own
// data in -- transcripts, session records, the daemon log, plugins -- so every
// niwa reader of those files resolves it the same way.
//
// It is a leaf package on purpose: worktree, plugin and the observer's runner
// package all need it, and none of them may import package cli or anything
// that does.
package claudeconfig

import (
	"path/filepath"
	"strings"
)

// EnvVar is the variable Claude Code reads its config directory from. When it
// is set, Claude Code keeps everything it would otherwise keep under ~/.claude
// there instead.
const EnvVar = "CLAUDE_CONFIG_DIR"

// Dir returns the directory Claude Code keeps a person's sessions in: the
// value of CLAUDE_CONFIG_DIR, read through getenv, when it is an absolute
// path, and <homeDir>/.claude otherwise. It is "" when that value doesn't
// apply and homeDir is empty, since then there is no directory to name.
//
// A relative value is read as unset. Claude Code's documentation says only to
// write the path as an absolute one, and doesn't say what it does with a
// relative value; even resolved against the Claude Code process's own working
// directory, which differs per session, it is a directory niwa couldn't
// reproduce from its own. Taking it as given would resolve it against niwa's
// working directory, which names nothing Claude Code wrote. A value starting
// with "~" is relative too: nothing expands it. A reader whose answer decides
// whether something is removed must not fall back this way; it checks
// IgnoredRelative and keeps what it would otherwise remove.
//
// The variable is read from niwa's own environment, the same rule niwa reads
// a worker's job entry under (removal.ResolveJobsRoot): a dispatched worker
// inherits the dispatcher's CLAUDE_CONFIG_DIR unchanged, because
// [session.dispatch_env] can't unset a CLAUDE_ name, and resume, retask and
// attach start the session again from the calling shell, so the transcript
// sits under the same directory as the job entry niwa finds it by. A niwa run
// with a different value can't see that job entry either.
func Dir(homeDir string, getenv func(string) string) string {
	if v := absoluteValue(getenv); v != "" {
		return v
	}
	if homeDir == "" {
		return ""
	}
	// The one place niwa spells Claude Code's default config directory.
	return filepath.Join(homeDir, ".claude")
}

// IgnoredRelative reports whether CLAUDE_CONFIG_DIR, read through getenv, is
// set to a value Dir reads as unset: not blank, and not an absolute path.
func IgnoredRelative(getenv func(string) string) bool {
	if getenv == nil {
		return false
	}
	v := strings.TrimSpace(getenv(EnvVar))
	return v != "" && !filepath.IsAbs(v)
}

// absoluteValue is CLAUDE_CONFIG_DIR, cleaned, when it is set to an absolute
// path, and "" otherwise.
func absoluteValue(getenv func(string) string) string {
	if getenv == nil {
		return ""
	}
	v := strings.TrimSpace(getenv(EnvVar))
	if v == "" || !filepath.IsAbs(v) {
		return ""
	}
	return filepath.Clean(v)
}

// EncodeProjectDir applies Claude Code's project-dir encoding rule: every
// character that is not [A-Za-z0-9] is replaced with '-'. The leading '/'
// of an absolute CWD becomes a leading '-' under this rule. Empirically
// verified against claude v2.1.138.
func EncodeProjectDir(cwd string) string {
	var b strings.Builder
	b.Grow(len(cwd))
	for _, r := range cwd {
		switch {
		case r >= 'A' && r <= 'Z',
			r >= 'a' && r <= 'z',
			r >= '0' && r <= '9':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	return b.String()
}

// ProjectDir is the directory Claude Code keeps the transcripts of sessions
// started in cwd in: <claudeDir>/projects/<EncodeProjectDir(cwd)>. It is ""
// when claudeDir is.
func ProjectDir(claudeDir, cwd string) string {
	if claudeDir == "" {
		return ""
	}
	return filepath.Join(claudeDir, "projects", EncodeProjectDir(cwd))
}

// TranscriptPath is where Claude Code writes the transcript of the session
// sessionID started in cwd: <sessionID>.jsonl under ProjectDir. It is "" when
// claudeDir is.
func TranscriptPath(claudeDir, cwd, sessionID string) string {
	if claudeDir == "" {
		return ""
	}
	return filepath.Join(ProjectDir(claudeDir, cwd), sessionID+".jsonl")
}
