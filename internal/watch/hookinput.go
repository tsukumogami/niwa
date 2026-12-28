package watch

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// hookInputLimit caps how much of a hook payload a guard decodes.
const hookInputLimit = 32 << 20

// readHookInput reads a PreToolUse hook payload from stdin. It always reads stdin to
// the end, even when the payload is over hookInputLimit or the read fails part way:
// a hook that exits without draining leaves Claude Code writing into a closed pipe,
// which its hook runner reports as a non-blocking result, so the tool call would go
// through. An oversized payload is an error, so the caller denies.
func readHookInput(stdin io.Reader) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(stdin, hookInputLimit+1))
	if err != nil {
		_, _ = io.Copy(io.Discard, stdin)
		return nil, err
	}
	if len(data) > hookInputLimit {
		_, _ = io.Copy(io.Discard, stdin)
		return nil, fmt.Errorf("hook input is larger than %d bytes", hookInputLimit)
	}
	return data, nil
}

// readToolInput decodes a hook payload's tool_input into fields, and refuses a
// payload that spells tool_input or one of keys, the ones the guard judges, in
// another case. encoding/json fills a field from any spelling of its key, so
// "SKILL" beside "skill" would have the guard judge a value the tool doesn't
// use. The fields come from the same object the keys are read from,
// the last one when tool_input is there twice.
func readToolInput(data []byte, fields any, keys ...string) error {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(data, &doc); err != nil {
		return fmt.Errorf("parsing hook input: %w", err)
	}
	for name := range doc {
		if name != "tool_input" && strings.EqualFold(name, "tool_input") {
			return fmt.Errorf("the hook input spells tool_input as %q", name)
		}
	}
	raw, ok := doc["tool_input"]
	if !ok {
		return nil
	}
	var input map[string]json.RawMessage
	if err := json.Unmarshal(raw, &input); err != nil {
		return fmt.Errorf("parsing the tool input: %w", err)
	}
	for name := range input {
		for _, key := range keys {
			if name != key && strings.EqualFold(name, key) {
				return fmt.Errorf("the tool input spells %s as %q", key, name)
			}
		}
	}
	if err := json.Unmarshal(raw, fields); err != nil {
		return fmt.Errorf("parsing the tool input: %w", err)
	}
	return nil
}

// emitAllow writes the PreToolUse hookSpecificOutput that approves a call,
// which ReviewPermissionMode needs. A marshal failure is silent: without a
// decision that mode refuses the call.
func emitAllow(stdout io.Writer, reason string) {
	var d struct {
		HookSpecificOutput struct {
			HookEventName            string `json:"hookEventName"`
			PermissionDecision       string `json:"permissionDecision"`
			PermissionDecisionReason string `json:"permissionDecisionReason"`
		} `json:"hookSpecificOutput"`
	}
	d.HookSpecificOutput.HookEventName = "PreToolUse"
	d.HookSpecificOutput.PermissionDecision = "allow"
	d.HookSpecificOutput.PermissionDecisionReason = reason
	if out, err := json.Marshal(d); err == nil {
		fmt.Fprintln(stdout, string(out))
	}
}

// withinDir reports whether p is root itself or a path beneath it.
func withinDir(p, root string) bool {
	if p == root {
		return true
	}
	return strings.HasPrefix(p, root+string(os.PathSeparator))
}

// withinFold is withinDir compared without regard to case, so a
// case-insensitive volume's other spellings of a path to refuse are refused
// too. The filesystem root holds every path.
func withinFold(p, root string) bool {
	if root == string(os.PathSeparator) {
		return filepath.IsAbs(p)
	}
	return withinDir(strings.ToLower(p), strings.ToLower(root))
}

// resolveDeepestExisting walks up p to its deepest existing ancestor, resolves
// that ancestor's symlinks, and re-appends the non-existent remainder, so a
// path that doesn't exist yet still resolves through the links above it. It
// reports false when the existing ancestor can't be resolved (a dangling or
// looping symlink), or when a component can't be inspected for a reason other
// than not existing.
func resolveDeepestExisting(p string) (string, bool) {
	cur := p
	for {
		_, err := os.Lstat(cur)
		if err == nil {
			resolved, err := filepath.EvalSymlinks(cur)
			if err != nil {
				return "", false
			}
			rest := strings.TrimPrefix(p, cur)
			return filepath.Clean(resolved + rest), true
		}
		if !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, syscall.ENOTDIR) {
			return "", false
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return p, true
		}
		cur = parent
	}
}
