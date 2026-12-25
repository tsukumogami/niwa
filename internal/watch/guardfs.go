package watch

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/tsukumogami/niwa/internal/reviewdraft"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// guardFSInput is the subset of the Claude Code PreToolUse hook payload the
// filesystem guard needs. The hook receives the full tool call as JSON on stdin;
// Write/Edit/MultiEdit carry file_path, NotebookEdit carries notebook_path. cwd is
// the session working directory (the review instance root) and is a fallback
// containment root only when the hook did not pass an explicit --root and
// CLAUDE_PROJECT_DIR is unset.
type guardFSInput struct {
	ToolName  string `json:"tool_name"`
	ToolInput struct {
		FilePath     string `json:"file_path"`
		NotebookPath string `json:"notebook_path"`
	} `json:"tool_input"`
	Cwd string `json:"cwd"`
}

// GuardFSDecision is the filesystem-escape guard for a contained review session.
// It reads a PreToolUse hook payload (a Write/Edit/NotebookEdit call) from stdin and
// returns the process exit code the hook contract uses: 0 for a resolved decision, 2
// to block. It is fail-closed by construction -- unreadable input, unparseable JSON,
// a missing target path, or an undeterminable instance root all return 2 (deny), so a
// malformed or adversarial payload can never coax a write through, in either mode.
//
// The OS sandbox cages only Bash subprocesses; the built-in
// Write/Edit/MultiEdit/NotebookEdit tools run outside it, and which of their calls
// pass is this hook's to decide in every containment mode. Without it an injected
// review agent could write outside the instance (~/.ssh/authorized_keys, ~/.bashrc,
// ~/.gitconfig hooksPath) and persist / gain code execution from merely reading an
// untrusted PR. The guard closes that: a write whose resolved target is inside the
// instance is permitted (the agent must write its draft and clone-local files there);
// a write that resolves outside the instance is not.
//
// Four in-instance writes are a hard deny too, in both postures and never an
// operator approval (see classifyWrite): the instance's own .claude/ tree and its
// .mcp.json, which Claude Code loads as the session's settings, hooks, skills,
// agents, commands and MCP servers, so a write there could loosen the review's own
// containment at its next start; the instance's own .niwa/, whose instance.json
// tells the removal rule which files are niwa's, so a write there could make the
// session's work pass as niwa's and be removed with the instance; a path through a
// symlink that can't be resolved;
// and a file with more than one hard link. Oversized input is denied after it is
// read to the end (see readHookInput).
//
// askOutside selects the guard's two postures for the out-of-instance case:
//
//   - askOutside == false (hard-deny posture): an out-of-instance
//     write is a hard deny (exit 2) and an in-instance write is a plain allow (exit 0);
//     no decision object is printed. This is inert-under-bypassPermissions safe -- the
//     exit code is the whole contract.
//   - askOutside == true (operator-approval posture): the guard prints a PreToolUse
//     permission-decision object to stdout -- "allow" for an in-instance write, "ask"
//     for an out-of-instance one -- and exits 0. Under a non-bypass permission mode the
//     harness honors the hook decision, so the out-of-instance write surfaces an
//     operator approval that fails closed if unanswered, while the in-instance write is
//     auto-approved so the review runs without hanging on a prompt.
//
// In both postures every fail-closed path exits 2 with no decision object, so the
// out-of-instance escape can only ever become an ask for a cleanly-resolved target.
//
// rootOverride is the instance path the review-session hook bakes in (via --root). It
// is the authoritative containment root: niwa knows the instance path at settings-write
// time, so the guard does not have to trust an ambient value such as CLAUDE_PROJECT_DIR,
// which could in principle be inherited wider than the instance.
func GuardFSDecision(stdin io.Reader, stdout, stderr io.Writer, rootOverride string, askOutside bool) int {
	return GuardFSDecisionStore(stdin, stdout, stderr, rootOverride, "", askOutside)
}

// GuardFSDecisionStore is GuardFSDecision for a session that may also write
// one koto store's live/ directory outside its instance (a staged document
// session; see KotoStore). storeLive is that directory, the --store the hook
// bakes in, or "" for none. A write that resolves inside it is allowed like an
// in-instance write, except to one of KotoStoreDeniedNames, which is a hard
// deny in both postures. Anything else under the koto stores root (this
// handle's decided/, another handle's store) is a hard deny in both postures
// too (writeStoreOther); any other write outside the instance is decided as
// GuardFSDecision decides it.
func GuardFSDecisionStore(stdin io.Reader, stdout, stderr io.Writer, rootOverride, storeLive string, askOutside bool) int {
	posture := fsHardDeny
	if askOutside {
		posture = fsAskOutside
	}
	return guardFS(stdin, stdout, stderr, rootOverride, storeLive, posture)
}

// The values of guard-fs --approve: which writes the guard approves. Every
// other write is a hard deny.
const (
	// ApproveInside approves a write inside the instance, and inside a
	// document session's koto store. Sandboxed sessions get it.
	ApproveInside = "inside"
	// ApproveDraft approves only the review's two draft files at the instance
	// root. Sessions without the sandbox get it.
	ApproveDraft = "draft"
)

// GuardFSApprove is the filesystem guard as review and document sessions run
// it: a write approve covers gets an explicit "allow", which
// ReviewPermissionMode needs, and every other write is a hard deny. It makes
// the same checks as GuardFSDecisionStore first, so approve never widens what
// those let through. An approve value it doesn't know denies.
//
// GuardFSDecisionStore's two postures stay for the hooks of sessions an older
// niwa staged.
func GuardFSApprove(stdin io.Reader, stdout, stderr io.Writer, rootOverride, storeLive, approve string) int {
	switch approve {
	case ApproveInside:
		return guardFS(stdin, stdout, stderr, rootOverride, storeLive, fsApproveInside)
	case ApproveDraft:
		return guardFS(stdin, stdout, stderr, rootOverride, storeLive, fsApproveDraft)
	}
	_, _ = io.Copy(io.Discard, stdin)
	fmt.Fprintf(stderr, "niwa watch guard-fs: unknown --approve value %q; denying\n", approve)
	return 2
}

// fsPosture is what guardFS does with a write it has classified.
type fsPosture int

const (
	fsHardDeny fsPosture = iota
	fsAskOutside
	fsApproveInside
	fsApproveDraft
)

func guardFS(stdin io.Reader, stdout, stderr io.Writer, rootOverride, storeLive string, posture fsPosture) int {
	data, err := readHookInput(stdin)
	if err != nil {
		fmt.Fprintf(stderr, "niwa watch guard-fs: reading hook input: %v\n", err)
		return 2
	}
	var in guardFSInput
	if err := json.Unmarshal(data, &in); err != nil {
		fmt.Fprintf(stderr, "niwa watch guard-fs: parsing hook input: %v\n", err)
		return 2
	}
	in.ToolInput.FilePath, in.ToolInput.NotebookPath = "", ""
	if err := readToolInput(data, &in.ToolInput, "file_path", "notebook_path"); err != nil {
		fmt.Fprintf(stderr, "niwa watch guard-fs: %v; denying\n", err)
		return 2
	}
	target := in.ToolInput.FilePath
	if target == "" {
		target = in.ToolInput.NotebookPath
	}
	if target == "" {
		// A Write/Edit/MultiEdit/NotebookEdit with no target path is unexpected;
		// deny rather than guess.
		fmt.Fprintln(stderr, "niwa watch guard-fs: no target path in tool input; denying")
		return 2
	}
	root := guardInstanceRoot(rootOverride, in.Cwd)
	if root == "" {
		fmt.Fprintln(stderr, "niwa watch guard-fs: cannot determine the review instance root; denying")
		return 2
	}
	class := classifyWrite(target, root, in.Cwd)
	if class == writeOutside && storeLive != "" {
		if targets, err := absWriteTargets(target, root, in.Cwd); err != nil {
			class = writeUnresolvable
		} else {
			// Each base the target may resolve from is judged; a denied koto
			// file on any wins, then the stricter verdict, as in classifyWrite.
			// classifyWrite's verdict here is always writeOutside, which this
			// replaces (live/ is outside the instance but allowed), so the
			// loop starts from writeInside.
			class = writeInside
			for _, abs := range targets {
				c := classifyStoreWrite(abs, storeLive)
				if c == writeStoreDenied {
					class = c
					break
				}
				class = stricterWrite(class, c)
			}
		}
	}
	switch class {
	case writeStoreDenied:
		fmt.Fprintf(stderr, "niwa watch: writing koto's trust and identity files in the session's koto store is denied (target %q)\n", target)
		return 2
	case writeStoreOther:
		fmt.Fprintf(stderr, "niwa watch: writing a koto store outside the session's own live/ directory is denied (target %q)\n", target)
		return 2
	case writeInside:
		if posture == fsApproveDraft && !isDraftWrite(target, root, in.Cwd) {
			fmt.Fprintf(stderr, "niwa watch: this session may write only its draft files, %s and %s, at the instance root (target %q). Say in the draft what you couldn't do.\n", DefaultDraftRelPath, reviewdraft.DraftFileName, target)
			return 2
		}
		if posture != fsHardDeny {
			emitDecision(stdout, "allow", "in-instance write permitted by niwa watch review guard")
		}
		return 0
	case writeInstanceSettings:
		// A hard deny in both postures: the session's own settings are never an
		// operator-approval question.
		fmt.Fprintf(stderr, "niwa watch: writing the review instance's Claude Code settings (.claude/ or .mcp.json) is denied (target %q)\n", target)
		return 2
	case writeInstanceState:
		// A hard deny in both postures, as for the settings: niwa's records of
		// the instance are never the session's to change.
		fmt.Fprintf(stderr, "niwa watch: writing the instance's niwa records (.niwa/) is denied (target %q)\n", target)
		return 2
	case writeUnresolvable:
		fmt.Fprintf(stderr, "niwa watch guard-fs: cannot resolve the write target through its symlinks; denying (target %q)\n", target)
		return 2
	case writeHardLinked:
		fmt.Fprintf(stderr, "niwa watch guard-fs: the write target has more than one hard link; denying (target %q)\n", target)
		return 2
	}
	if posture == fsAskOutside {
		// Operator-approval posture: surface the anomalous out-of-instance write as an
		// approval the operator can accept or deny in the agents view. An unanswered ask
		// fails closed (the write does not land).
		emitDecision(stdout, "ask", fmt.Sprintf("out-of-instance write to %q; operator approval required", target))
		return 0
	}
	fmt.Fprintf(stderr, "niwa watch: writing outside the review instance is denied (target %q)\n", target)
	return 2
}

// isDraftWrite reports whether a Write/Edit target is one of the review's two
// draft files at the instance root, whichever directory a relative target is
// resolved from. A path with "..", a name in another case, and an existing
// entry that isn't a plain file (a link, say) are not.
func isDraftWrite(target, root, cwd string) bool {
	targets, err := absWriteTargets(target, root, cwd)
	if err != nil {
		return false
	}
	rootReal, err := filepath.EvalSymlinks(root)
	if err != nil {
		return false
	}
	for _, abs := range targets {
		if slices.Contains(strings.Split(abs, string(os.PathSeparator)), "..") {
			return false
		}
		abs = filepath.Clean(abs)
		if base := filepath.Base(abs); base != DefaultDraftRelPath && base != reviewdraft.DraftFileName {
			return false
		}
		if dir, err := filepath.EvalSymlinks(filepath.Dir(abs)); err != nil || dir != rootReal {
			return false
		}
		fi, err := os.Lstat(abs)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			return false
		}
		if !fi.Mode().IsRegular() || hasOtherHardLinks(abs) {
			return false
		}
	}
	return true
}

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
// "FILE_PATH" beside "file_path" would have the guard judge a value the tool
// doesn't use. The fields come from the same object the keys are read from,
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

// preToolUseDecision is the PreToolUse hookSpecificOutput a guard prints on stdout
// to approve or ask. permissionDecision is "allow" or "ask"; the
// harness honors it under a non-bypass permission mode.
type preToolUseDecision struct {
	HookSpecificOutput struct {
		HookEventName            string `json:"hookEventName"`
		PermissionDecision       string `json:"permissionDecision"`
		PermissionDecisionReason string `json:"permissionDecisionReason"`
	} `json:"hookSpecificOutput"`
}

// emitDecision writes a PreToolUse permission-decision object to stdout. A marshal
// failure is silent: the caller still returns exit 0 for an allow (harmless) and, for
// an ask, an absent decision under a non-bypass mode falls through to the normal
// permission flow -- which prompts, so the out-of-instance write still does not
// silently land.
func emitDecision(stdout io.Writer, decision, reason string) {
	var d preToolUseDecision
	d.HookSpecificOutput.HookEventName = "PreToolUse"
	d.HookSpecificOutput.PermissionDecision = decision
	d.HookSpecificOutput.PermissionDecisionReason = reason
	if out, err := json.Marshal(d); err == nil {
		fmt.Fprintln(stdout, string(out))
	}
}

// guardInstanceRoot resolves the review instance root the write is confined to.
// The explicit rootOverride (the --root the review-session hook bakes in) wins --
// it is niwa's own record of the instance path and is not subject to any ambient
// widening. Only when it is empty (a bare `niwa watch guard-fs` invocation) does it
// fall back to CLAUDE_PROJECT_DIR, then the hook payload's cwd, then the process
// working directory. Returns "" only when none is available (caller denies).
func guardInstanceRoot(rootOverride, inputCwd string) string {
	if rootOverride != "" {
		return rootOverride
	}
	if v := os.Getenv("CLAUDE_PROJECT_DIR"); v != "" {
		return v
	}
	if inputCwd != "" {
		return inputCwd
	}
	if wd, err := os.Getwd(); err == nil {
		return wd
	}
	return ""
}

// writeClass is the guard's classification of a write target.
type writeClass int

const (
	// writeInside is a write that resolves inside the instance, to a path the
	// review may write.
	writeInside writeClass = iota
	// writeOutside is a write that resolves outside the instance.
	writeOutside
	// writeInstanceSettings is a write to the instance's own .claude/ directory or
	// its .mcp.json, which Claude Code loads as the review session's project
	// settings, hooks, skills, agents, commands and MCP servers.
	writeInstanceSettings
	// writeInstanceState is a write to the instance's own .niwa directory,
	// whose instance.json holds the managed-file hashes the removal rule
	// trusts. Only niwa writes there, from outside the session.
	writeInstanceState
	// writeUnresolvable is a write whose path passes through a symlink that can't
	// be resolved (dangling, looping or unreadable), so where it lands is unknown.
	writeUnresolvable
	// writeHardLinked is a write to an existing file with more than one hard link,
	// whose other names may be anywhere, the instance's settings included.
	writeHardLinked
	// writeStoreDenied is a write to one of koto's trust and identity files
	// (KotoStoreDeniedNames) in a document session's koto store.
	writeStoreDenied
	// writeStoreOther is a write under the koto stores root outside the
	// session's own live/ directory: its decided/ or another handle's store.
	writeStoreOther
)

// classifyWrite decides where target (as the Write/Edit tool would open it) lands
// relative to the instance root. A relative target is resolved against root; a
// path with ".." is judged both as the kernel walks it and as a lexical clean
// reads it (bothSpellings), the stricter verdict wins, and a path whose part
// before its last ".." can't be resolved is refused; and symlinks on the deepest existing
// ancestor of BOTH target and root are resolved, so an in-instance symlink pointing
// outside cannot be used to escape (and a symlinked root, such as macOS's /var,
// which links into the system's private tree, still compares equal to itself).
//
// Inside the instance, three cases are refused whatever the posture:
//
//   - The instance's own .claude/ tree and its .mcp.json, compared without regard
//     to case because a case-insensitive volume (the macOS default) maps .CLAUDE
//     and .MCP.JSON onto the real files. Both the path as written and the resolved
//     path are checked, so a symlink into .claude/ (or a .claude that is itself a
//     symlink) doesn't get around it. A .claude/ or .mcp.json deeper in the
//     instance, such as the PR clone's own, isn't the session's project settings
//     and stays writable.
//   - The instance's own .niwa/ and anything under it, compared the same way:
//     without regard to case, as written and resolved, so a symlink into .niwa/,
//     a .niwa that is itself a symlink, and a case variant are all refused. A
//     hard link to a file in it is refused by the hard-link rule below. A .niwa
//     deeper in the instance stays writable.
//   - A path through a symlink that can't be resolved. The tool would create the
//     symlink's target, which may be one of the files above or outside the
//     instance.
//   - An existing file with more than one hard link: its path is in the instance,
//     but writing it rewrites every other name it has.
//
// Residual (future hardening, not a blocker): the resolution is time-of-check, so a
// symlink created AFTER this check but before the tool's open() could in principle
// redirect the write (a TOCTOU race). Exploiting it needs a concurrent writer to
// plant the symlink in that window; the only concurrent write surface a review
// session has is Bash, which the OS sandbox cages to the instance -- so this is a
// theoretical residual, tracked separately, not an open hole here.
func classifyWrite(target, root, cwd string) writeClass {
	// A ".." after a symlink climbs out of the link's target as the kernel
	// walks it, but the tool may clean it lexically before it opens the path,
	// so both spellings are judged (bothSpellings) and the stricter verdict
	// wins (stricterWrite): a hard deny on either spelling is never softened
	// to the ask an outside write gets. A relative target is judged against
	// every base it may be resolved from (absWriteTargets) the same way.
	targets, err := absWriteTargets(target, root, cwd)
	if err != nil {
		return writeUnresolvable
	}
	class := writeInside
	for _, abs := range targets {
		spellings, err := bothSpellings(abs)
		if err != nil {
			return writeUnresolvable
		}
		for _, s := range spellings {
			class = stricterWrite(class, classifyCleanWrite(s, root))
		}
	}
	return class
}

// absWriteTargets makes a Write/Edit target absolute. A leading "~" or "~/"
// is the home directory, as the file tools expand it, not a directory named
// "~" in the instance; "~user" is an error, so the caller denies. A relative
// target is joined to the instance root and, when the hook payload names a
// working directory, to that too: the tool resolves it against the session's
// working directory, which a Bash cd can move below the root (with cwd at
// <inst>/.claude, "settings.json" is the instance's own settings). The
// caller judges every result and the stricter verdict wins. A working
// directory that isn't absolute, or a base that isn't in Unicode NFC, is an
// error, so the caller denies, as for what expandTilde refuses. Not
// filepath.Join: it cleans lexically, and the ".." components must reach
// bothSpellings as written.
func absWriteTargets(target, root, cwd string) ([]string, error) {
	target, err := expandTilde(target)
	if err != nil {
		return nil, err
	}
	if filepath.IsAbs(target) {
		return []string{target}, nil
	}
	if err := errors.Join(checkNFC(root), checkNFC(cwd)); err != nil {
		return nil, err
	}
	targets := []string{root + string(os.PathSeparator) + target}
	if cwd != "" {
		if !filepath.IsAbs(cwd) {
			return nil, fmt.Errorf("the working directory %q isn't absolute", cwd)
		}
		if filepath.Clean(cwd) != filepath.Clean(root) {
			targets = append(targets, cwd+string(os.PathSeparator)+target)
		}
	}
	return targets, nil
}

// writeSeverity ranks a verdict: an in-instance write, then an outside write
// (an ask in the operator-approval posture), then every hard deny. Any verdict
// not named here ranks as a hard deny, so a new writeClass fails closed by
// default; keep it that way. Between two hard denies the first spelling's
// (the physical one's) is kept, which only changes the refusal's wording.
func writeSeverity(c writeClass) int {
	switch c {
	case writeInside:
		return 0
	case writeOutside:
		return 1
	}
	return 2
}

// stricterWrite returns the more severe of two verdicts, a when they tie.
func stricterWrite(a, b writeClass) writeClass {
	if writeSeverity(b) > writeSeverity(a) {
		return b
	}
	return a
}

// classifyCleanWrite is classifyWrite for one absolute, cleaned spelling of
// the target.
func classifyCleanWrite(target, root string) writeClass {
	root = filepath.Clean(root)

	rootReal, ok := resolveDeepestExisting(root)
	if !ok {
		return writeUnresolvable
	}
	targetReal, ok := resolveDeepestExisting(target)
	if !ok {
		return writeUnresolvable
	}
	// The instance's settings, as written and resolved, against both spellings
	// of the root, without regard to case: on a case-insensitive volume
	// (the macOS default) /users/x/INST/.claude/settings.json is the same
	// file, and EvalSymlinks keeps the case it was given. The fold only ever
	// moves a verdict to the stricter side.
	for _, p := range []string{target, targetReal} {
		for _, r := range []string{root, rootReal} {
			if !withinFold(p, r) {
				continue
			}
			if isInstanceSettingsPath(strings.ToLower(p), strings.ToLower(r)) {
				return writeInstanceSettings
			}
			if isInstanceStatePath(strings.ToLower(p), strings.ToLower(r)) {
				return writeInstanceState
			}
		}
	}
	if !withinDir(targetReal, rootReal) {
		return writeOutside
	}
	if isInstanceSettingsPath(targetReal, rootReal) {
		return writeInstanceSettings
	}
	if isInstanceStatePath(targetReal, rootReal) {
		return writeInstanceState
	}
	if hasOtherHardLinks(targetReal) {
		return writeHardLinked
	}
	return writeInside
}

// isInstanceSettingsPath reports whether p, a path within root, is root's own
// .claude directory or anything under it, or root's .mcp.json. The comparison
// ignores case.
func isInstanceSettingsPath(p, root string) bool {
	rel, err := filepath.Rel(root, p)
	if err != nil || rel == "." {
		return false
	}
	parts := strings.Split(rel, string(os.PathSeparator))
	if strings.EqualFold(parts[0], ".claude") {
		return true
	}
	return len(parts) == 1 && strings.EqualFold(parts[0], ".mcp.json")
}

// isInstanceStatePath reports whether p, a path within root, is root's own
// .niwa directory or anything under it: instance.json, whose managed-file
// hashes the removal rule trusts, and every other record niwa keeps there.
// The comparison ignores case. A .niwa deeper in the instance, such as a
// clone's own, isn't the instance's.
func isInstanceStatePath(p, root string) bool {
	rel, err := filepath.Rel(root, p)
	if err != nil || rel == "." {
		return false
	}
	first := strings.Split(rel, string(os.PathSeparator))[0]
	return strings.EqualFold(first, workspace.StateDir)
}

// withinDir reports whether p is root itself or a path beneath it.
func withinDir(p, root string) bool {
	if p == root {
		return true
	}
	return strings.HasPrefix(p, root+string(os.PathSeparator))
}

// resolveDeepestExisting walks up p to its deepest existing ancestor, resolves
// that ancestor's symlinks, and re-appends the non-existent remainder. This lets
// the containment check see through a symlinked directory component even when the
// final target file does not exist yet (the common Write case). It reports false
// when the existing ancestor can't be resolved (a dangling or looping symlink), or
// when a component can't be inspected for a reason other than not existing: the
// caller can't know where such a write lands, so it denies.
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

// hasOtherHardLinks reports whether p is an existing non-directory with more than
// one hard link. A file whose link count can't be read counts as linked, so the
// caller denies.
func hasOtherHardLinks(p string) bool {
	fi, err := os.Lstat(p)
	if err != nil {
		return false
	}
	if fi.IsDir() {
		return false
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return true
	}
	return uint64(st.Nlink) > 1
}
