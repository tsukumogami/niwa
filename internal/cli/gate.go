package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/spf13/cobra"
	"github.com/tsukumogami/niwa/internal/authcheck"
	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/gate"
	"github.com/tsukumogami/niwa/internal/gaterecord"
	"github.com/tsukumogami/niwa/internal/shellops"
	"github.com/tsukumogami/niwa/internal/workspace"
	"github.com/tsukumogami/niwa/internal/worktree"
)

// The gate's seams. Production uses a 1.5 s watchdog, which a look through a
// folder being removed may stretch to 2.7 s (deepLook), a 1 MiB payload cap
// and the stores' own readers; tests stall a read or swap the reader to see
// whether binding happened. Tests reach the verdict log through HOME.
var (
	gateWatchdog    = 1500 * time.Millisecond
	gateDeepLimit   = 2700 * time.Millisecond
	gatePayloadCap  = int64(1 << 20)
	gateBindReader  = func(p *authcheck.LoadedPolicy) authority.BindReader { return authcheck.BindReader{Policy: p} }
	gatePanicNotice = "niwa gate: recovered from an internal error; printed the failure verdict"
)

// gateLogFile is the verdict log's file name under ~/.niwa.
const gateLogFile = "gate.log"

// defaultGateLogPath is ~/.niwa/gate.log under the home niwa's other state
// uses, or "" when there is no home.
func defaultGateLogPath() string {
	home := enginebase.HomeDir()
	if home == "" || !filepath.IsAbs(home) {
		return ""
	}
	return filepath.Join(home, ".niwa", gateLogFile)
}

// The tools the gate routes. Bash and Monitor carry a command; the edit
// tools and Read a path; a tool-server call is named mcp__<server>__<tool>.
var (
	gateCommandTools = map[string]bool{"Bash": true, "Monitor": true}
	gateEditTools    = map[string]bool{"Edit": true, "Write": true, "MultiEdit": true, "NotebookEdit": true}
	// gateReadTool prints a file whole.
	gateReadTool = "Read"
)

// gatePoints are the decision points a gate binds with: the authorities'
// own names, as merge-exec.sh asks for merge-pr.
var gatePoints = authority.AuthorityNames()

var gateCmd = &cobra.Command{
	Use:   "gate",
	Short: "Decide whether a session may run a command or tool call",
	Long: `Decide whether a session may run a command or tool call, from the
workspace's [gate] policy and the authority the session's dispatch holds.

hook is what a PreToolUse hook calls: it reads Claude Code's payload on stdin
and prints one ` + gate.HookSchemaV1 + ` verdict. explain runs the same decision on
commands or a tool call it is given and prints ` + gate.ExplainSchemaV1 + `.
record shows what the hook decided for a session's guarded steps, beside what
niwa authority check answered about it.`,
	// No persistent pre-run of its own: one would shadow the root's and keep
	// NIWA_RESPONSE_FILE in the environment of everything the gate starts.
	// The root's hook skips its setup for the gate instead (isGateCommand).
	SilenceErrors: true,
	SilenceUsage:  true,
}

// isGateCommand reports whether cmd is `niwa gate` or one of its
// subcommands.
func isGateCommand(cmd *cobra.Command) bool {
	for c := cmd; c != nil; c = c.Parent() {
		if c == gateCmd {
			return true
		}
	}
	return false
}

func init() {
	gateCmd.AddCommand(newGateHookCmd(), newGateExplainCmd(), newGateRecordCmd())
	gateCmd.SetFlagErrorFunc(func(_ *cobra.Command, err error) error {
		return &exitCodeError{code: 2, err: err}
	})
}

// newGateHookCmd builds `niwa gate hook`. Each call returns a command with
// its own flag state, so a test can run it more than once.
func newGateHookCmd() *cobra.Command {
	var dir string
	cmd := &cobra.Command{
		Use:   "hook",
		Short: "Print the gate's verdict for a PreToolUse payload on stdin",
		Long: `Print the gate's verdict for one Claude Code PreToolUse payload read on stdin
(session_id, tool_name, tool_input, permission_mode, cwd; at most 1 MiB).

-C names a directory in the instance the hook is installed in; the instance
comes from there, never from the payload's cwd. A Bash or Monitor command is
classified into operations; an Edit, Write, MultiEdit or NotebookEdit call is
checked against the gate's protected paths; a Read call is refused for a
file that can hold a secret; an mcp__ tool-server call is
matched against [gate.tools]; any other tool gets none. The session is bound
to its dispatch only when an operation needs it.

It prints one ` + gate.HookSchemaV1 + ` line: verdict none, ask or deny, a reason
built from niwa's own vocabularies and the operation kinds. Of the command's
text, a reason shows only the path of a refused write and the program or
option that stopped a role's lift. A dispatched session's ask is turned to
deny unless the payload's permission mode, and the one recorded at launch,
prompt.

The payload's keys are read exactly: a duplicate key, a key matching a field
the gate reads only when case is ignored, a Bash or Monitor command that
isn't a string, or an edit tool's or Read's path that is missing, empty or
not a string make the payload one it can't read. A NotebookEdit call's path is
notebook_path; a Write, Edit, MultiEdit or Read call's is file_path. The other key,
present with a different value, makes the payload unreadable too.

When niwa can't decide (a payload it can't read, a [gate] policy that can't
load for a call that could be gated, a binding the call needed that failed,
a stall past 1.5 s, or 2.7 s with a look through a folder a command removes,
or an internal error) it prints verdict deny with "failure" set, for every
session. A policy failure carries "cause", the error
that stopped the policy loading. While the policy can't load, niwa version
and niwa gate explain still get none, so a blocked session can read why, and
so do a fixed set of exact read-only git, gh and niwa forms unless the
machine config sets [global] on_gate_policy_failure = "closed".

Ask and deny verdicts are appended to ~/.niwa/gate.log. A call with a guarded
step, one that passed included, also leaves an entry in the session's record,
which niwa gate record shows.

In a dispatched instance the hook also keeps the permission mode the session
is in, for niwa dispatch to hold the session's workers to. It writes only when
the mode has changed or an earlier change was missed. A call whose payload
carries agent_id, which a subagent's does, isn't counted.

The mode and the entry are written side by side after the verdict is printed.
The hook waits at most 100 ms for the two together, and a failed write changes
nothing about the verdict.

Exit codes: 0 printed a document, 2 usage or a bad -C.`,
		Args: usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := gateAnchor(cmd, dir); err != nil {
				return err
			}
			stdin := cmd.InOrStdin()
			seen := make(chan seenMode, 1)
			step, err := runGateUnderWatchdog(cmd, gate.LogCallHook, func(deep *deepLook) ([]byte, gate.LogEntry, *gaterecord.Entry, error) {
				doc, entry, step := gateHook(dir, stdin, seen, deep)
				b, err := json.Marshal(doc)
				if err != nil {
					return nil, entry, nil, err
				}
				return append(b, '\n'), entry, step, nil
			})
			keepAfterVerdict(seen, step)
			return err
		},
	}
	cmd.Flags().StringVarP(&dir, "dir", "C", "", "an absolute directory in the instance the hook is installed in")
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, err error) error {
		return &exitCodeError{code: 2, err: err}
	})
	return cmd
}

// newGateExplainCmd builds `niwa gate explain`.
func newGateExplainCmd() *cobra.Command {
	var sessionID, dir, tool, input string
	var commands []string
	var jsonOut bool
	cmd := &cobra.Command{
		Use:   "explain",
		Short: "Explain the gate's verdict for commands or a tool call",
		Long: `Run the gate's decision for each --command, or for one --tool call with its
--input JSON object, as session --session in the instance holding -C, and
print one ` + gate.ExplainSchemaV1 + ` document: per command or tool call, the
operations with kind, resolved, could_be, via and argv, the verdict (none, ask
or deny), the rule that produced it, the reason, and the check answer used
(null when no call needed the binding).

There is no payload, so the verdict is the one before the ask rule: an ask a
dispatched session would see turned to deny in a mode that doesn't prompt
carries ask_needs_prompting_mode. Relative paths resolve against -C. A
result that failed because the policy can't load carries the load error as
its cause.

Every explain call is appended to ~/.niwa/gate.log.

Exit codes: 0 printed a document, 2 usage or a bad -C.`,
		Args: usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, args []string) error {
			if !jsonOut {
				return usageError("--json is required: explain prints only %s", gate.ExplainSchemaV1)
			}
			if !cmd.Flags().Changed("session") {
				return usageError("--session is required")
			}
			if err := gateAnchor(cmd, dir); err != nil {
				return err
			}
			toolSet := cmd.Flags().Changed("tool")
			if cmd.Flags().Changed("input") && !toolSet {
				return usageError("--input needs --tool")
			}
			if len(commands) == 0 && !toolSet {
				return usageError("pass at least one --command, or --tool")
			}
			if toolSet && tool == "" {
				return usageError("--tool is empty")
			}
			toolInput := map[string]any{}
			if input != "" {
				if err := json.Unmarshal([]byte(input), &toolInput); err != nil || toolInput == nil {
					return usageError("--input must be a JSON object")
				}
			}
			diags := make(chan []authority.RoleDiagnostic, 1)
			_, err := runGateUnderWatchdog(cmd, gate.LogCallExplain, func(deep *deepLook) ([]byte, gate.LogEntry, *gaterecord.Entry, error) {
				doc, entry, d := gateExplain(sessionID, dir, commands, tool, toolInput, deep)
				diags <- d
				b, err := json.Marshal(doc)
				if err != nil {
					return nil, entry, nil, err
				}
				return append(b, '\n'), entry, nil, nil
			})
			// The role diagnostics of the policy the verdicts were
			// decided on, when the work finished in time.
			select {
			case d := <-diags:
				for _, line := range d {
					fmt.Fprintf(cmd.ErrOrStderr(), "warning: %s\n", line.String())
				}
			default:
			}
			return err
		},
	}
	cmd.Flags().BoolVar(&jsonOut, "json", false, "print one "+gate.ExplainSchemaV1+" JSON document (required)")
	cmd.Flags().StringVar(&sessionID, "session", "", "the session id to decide for (a lowercase UUID)")
	cmd.Flags().StringVarP(&dir, "dir", "C", "", "an absolute directory in the instance to decide in")
	cmd.Flags().StringArrayVar(&commands, "command", nil, "a Bash command line to decide (repeatable)")
	cmd.Flags().StringVar(&tool, "tool", "", "a tool name to decide (an mcp__ tool, an edit tool, Read, Bash or Monitor)")
	cmd.Flags().StringVar(&input, "input", "", "the --tool call's input, a JSON object")
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, err error) error {
		return &exitCodeError{code: 2, err: err}
	})
	return cmd
}

// gateAnchor checks -C: given, absolute, an existing directory. A bad anchor
// is the caller's mistake, so it is a usage error with nothing on stdout.
func gateAnchor(cmd *cobra.Command, dir string) error {
	if !cmd.Flags().Changed("dir") {
		return usageError("-C is required")
	}
	if err := checkAnchorDir(dir); err != nil {
		return usageError("%v", unwrapExit(err))
	}
	return nil
}

// deepLook measures the time a call spends looking through whole folders
// (gate.TakeWrites and gate.TreeWrites). The watchdog doesn't count it, up to
// gateDeepLimit in all, so a large folder leaves every other check its time.
type deepLook struct {
	mu    sync.Mutex
	since time.Time
	spent time.Duration
}

// begin starts the time and returns what ends it. A nil d measures nothing.
func (d *deepLook) begin() (end func()) {
	if d == nil {
		return func() {}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.since = time.Now()
	return func() {
		d.mu.Lock()
		defer d.mu.Unlock()
		d.spent, d.since = d.spent+time.Since(d.since), time.Time{}
	}
}

// limit is what the watchdog allows the call as of now.
func (d *deepLook) limit() time.Duration {
	d.mu.Lock()
	defer d.mu.Unlock()
	spent := d.spent
	if !d.since.IsZero() {
		spent += time.Since(d.since)
	}
	return max(gateWatchdog, min(gateDeepLimit, gateWatchdog+spent))
}

// runGateUnderWatchdog runs work under the gate's watchdog. work's document
// is printed, and logged when gate.ShouldLog says so, and its step, if any, is
// returned for the session's record once the document is out. A stall past
// gateWatchdog (deepLook.limit) or a panic prints the failure document
// instead and still exits 0: the hook's caller reads a document, never a
// missing answer. A panic's value is never printed; stderr gets a fixed line.
// Work the watchdog gave up on keeps running; a test waits for it through
// watchdogWorkStarted.
func runGateUnderWatchdog(cmd *cobra.Command, call string, work func(deep *deepLook) ([]byte, gate.LogEntry, *gaterecord.Entry, error)) (*gaterecord.Entry, error) {
	type result struct {
		out      []byte
		entry    gate.LogEntry
		step     *gaterecord.Entry
		err      error
		panicked bool
	}
	done := make(chan result, 1)
	finished := make(chan struct{})
	if watchdogWorkStarted != nil {
		watchdogWorkStarted(finished)
	}
	deep := &deepLook{}
	start := time.Now()
	timer := time.NewTimer(gateWatchdog)
	defer timer.Stop()
	go func() {
		defer close(finished)
		defer func() {
			if recover() != nil {
				done <- result{panicked: true}
			}
		}()
		out, entry, step, err := work(deep)
		done <- result{out: out, entry: entry, step: step, err: err}
	}()
	for {
		select {
		case r := <-done:
			switch {
			case r.panicked:
				fmt.Fprintln(cmd.ErrOrStderr(), gatePanicNotice)
				return nil, printGateFailure(cmd, call, gate.FailurePanic, "")
			case r.err != nil:
				return nil, printGateFailure(cmd, call, gate.FailureInternal, "")
			}
			if _, err := cmd.OutOrStdout().Write(r.out); err != nil {
				return nil, readError("writing the verdict: %v", err)
			}
			gateLog(r.entry)
			return r.step, nil
		case <-timer.C:
			limit, waited := deep.limit(), time.Since(start)
			if waited >= limit {
				return nil, printGateFailure(cmd, call, gate.FailureTimeout, timeoutCause(waited, limit))
			}
			timer.Reset(max(limit-waited, 10*time.Millisecond))
		}
	}
}

// timeoutCause is a timeout's cause: how long the gate waited and what the
// watchdog allows, so a busy machine reads apart from a broken policy.
func timeoutCause(waited, limit time.Duration) string {
	return fmt.Sprintf("no verdict after %d ms; the watchdog allows %d ms (a stalled read or a busy machine)",
		waited.Milliseconds(), limit.Milliseconds())
}

// printGateFailure prints the failure document for failure, with cause when
// it isn't empty, and logs it.
func printGateFailure(cmd *cobra.Command, call, failure, cause string) error {
	doc := gate.FailureDocCause(failure, cause)
	b, err := json.Marshal(doc)
	if err != nil {
		return readError("encoding the failure verdict: %v", err)
	}
	fmt.Fprintf(cmd.OutOrStdout(), "%s\n", b)
	gateLog(gate.LogEntry{Call: call, Verdict: doc.Verdict, Reason: doc.Reason, Failure: failure, Cause: doc.Cause})
	return nil
}

// gateLog appends e to the verdict log when it is one the log keeps. Every
// failure is ignored: the log never changes a verdict.
func gateLog(e gate.LogEntry) {
	if e.Call == "" || !gate.ShouldLog(e.Call, e.Verdict) && !roleLiftedWrite(e) {
		return
	}
	path := defaultGateLogPath()
	if path == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return
	}
	gate.AppendLog(path, e)
}

// roleLiftedWrite reports whether e is a call a role's writes entry let
// through: the hook logs it, though it logs no other allowed call, so every
// write to a .niwa directory a role lifted is on the record with its role
// and entry.
func roleLiftedWrite(e gate.LogEntry) bool {
	return strings.HasPrefix(e.Rule, gate.RuleRolePrefix) && slices.Contains(e.Operations, shellops.GateWrite)
}

// gatePayload is the part of a PreToolUse payload the gate reads.
type gatePayload struct {
	SessionID      string          `json:"session_id"`
	ToolName       string          `json:"tool_name"`
	ToolInput      json.RawMessage `json:"tool_input"`
	PermissionMode string          `json:"permission_mode"`
	Cwd            string          `json:"cwd"`
	// HasAgentID says the call may be a subagent's (hasAgentID). It decides
	// nothing about the call, only that the call's mode isn't kept.
	HasAgentID bool `json:"-"`
	// Subagent is set when the call names an agent inside the session, for
	// the step record: a subagent's calls carry the session's own id, so
	// nothing else tells the two apart. It is read apart from the fields
	// above, which must be exact: whatever agent_id holds, it never makes a
	// payload unreadable.
	Subagent bool `json:"-"`
}

// gatePayloadFields are the top-level keys the gate reads by their exact name.
// A payload with one of them in another case, or with any key twice, can't be
// read and is denied. agent_id is left out on purpose: it is read too, for
// HasAgentID and Subagent, but neither its case nor its value may change a
// verdict.
var gatePayloadFields = []string{"session_id", "tool_name", "tool_input", "permission_mode", "cwd"}

// gateInputFields are the tool_input keys the gate reads for a command tool
// and for an edit tool.
var (
	gateCommandFields = []string{"command"}
	gateEditFields    = []string{"file_path", "notebook_path"}
)

// readGatePayload reads at most gatePayloadCap bytes of payload. A payload
// over the cap, one that isn't a JSON object, one with no tool name or a
// tool_input that isn't an object is unreadable. So is one the gate can't
// read exactly: a duplicate key, at the top level or in tool_input, or a key
// that differs from a field the gate reads only by case (encoding/json would
// let either override the field); a command tool's command that is missing,
// null or not a string; and an edit tool's or Read's path that gateEditPath can't read.
// Other unknown keys are allowed, since Claude Code adds fields.
func readGatePayload(r io.Reader) (gatePayload, map[string]any, bool) {
	raw, err := io.ReadAll(io.LimitReader(r, gatePayloadCap+1))
	if err != nil || int64(len(raw)) > gatePayloadCap {
		return gatePayload{}, nil, false
	}
	top, ok := exactObject(raw, gatePayloadFields)
	if !ok {
		return gatePayload{}, nil, false
	}
	var p gatePayload
	for key, dst := range map[string]*string{
		"session_id": &p.SessionID, "tool_name": &p.ToolName,
		"permission_mode": &p.PermissionMode, "cwd": &p.Cwd,
	} {
		if v, present := top[key]; present {
			if err := json.Unmarshal(v, dst); err != nil {
				return gatePayload{}, nil, false
			}
		}
	}
	if p.ToolName == "" {
		return gatePayload{}, nil, false
	}
	p.ToolInput = top["tool_input"]
	p.HasAgentID = hasAgentID(top)
	var agent string
	p.Subagent = json.Unmarshal(top["agent_id"], &agent) == nil && agent != ""
	var read []string
	switch {
	case gateCommandTools[p.ToolName]:
		read = gateCommandFields
	case gateEditTools[p.ToolName], p.ToolName == gateReadTool:
		read = gateEditFields
	}
	input := map[string]any{}
	if t := bytes.TrimSpace(p.ToolInput); len(t) > 0 && !bytes.Equal(t, []byte("null")) {
		if _, ok := exactObject(t, read); !ok {
			return gatePayload{}, nil, false
		}
		if err := json.Unmarshal(t, &input); err != nil || input == nil {
			return gatePayload{}, nil, false
		}
	}
	switch {
	case gateCommandTools[p.ToolName]:
		if _, ok := input["command"].(string); !ok {
			return gatePayload{}, nil, false
		}
	case gateEditTools[p.ToolName], p.ToolName == gateReadTool:
		if _, ok := gateEditPath(p.ToolName, input); !ok {
			return gatePayload{}, nil, false
		}
	}
	return p, input, true
}

// gateEditPath returns the path an edit tool writes, or Read reads:
// notebook_path for NotebookEdit, file_path for Write, Edit, MultiEdit and
// Read. It must be a non-empty string. The other key, when present, must be
// the same string:
// a different value, or one that isn't a string, could be a decoy the check
// would read in place of the path the tool writes, so the call is unreadable.
func gateEditPath(tool string, input map[string]any) (string, bool) {
	key, other := "file_path", "notebook_path"
	if tool == "NotebookEdit" {
		key, other = other, key
	}
	p, ok := input[key].(string)
	if !ok || p == "" {
		return "", false
	}
	if v, present := input[other]; present {
		if s, ok := v.(string); !ok || s != p {
			return "", false
		}
	}
	return p, true
}

// trimEditPath is p without the space around it, U+FEFF included: a tool
// written in JavaScript trims that too.
func trimEditPath(p string) string {
	return strings.TrimFunc(p, func(r rune) bool { return unicode.IsSpace(r) || r == '\ufeff' })
}

// exactObject decodes raw as one JSON object and returns its members. It
// fails on anything else, on trailing data, on a duplicate key, and on a key
// that differs from one of read only by case, as encoding/json would match it.
func exactObject(raw []byte, read []string) (map[string]json.RawMessage, bool) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return nil, false
	}
	out := map[string]json.RawMessage{}
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			return nil, false
		}
		key, ok := t.(string)
		if !ok {
			return nil, false
		}
		if _, dup := out[key]; dup {
			return nil, false
		}
		for _, f := range read {
			if key != f && strings.EqualFold(key, f) {
				return nil, false
			}
		}
		var v json.RawMessage
		if err := dec.Decode(&v); err != nil {
			return nil, false
		}
		out[key] = v
	}
	if t, err := dec.Token(); err != nil || t != json.Delim('}') {
		return nil, false
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, false
	}
	return out, true
}

// gateHook decides one payload and returns the hook document, its log entry
// and, for a call with a guarded step, the entry for the session's record.
// What the call shows of its session's permission mode goes to seen, which has
// room for it.
func gateHook(dir string, stdin io.Reader, seen chan<- seenMode, deep *deepLook) (gate.HookDoc, gate.LogEntry, *gaterecord.Entry) {
	p, input, ok := readGatePayload(stdin)
	if !ok {
		doc := gate.FailureDoc(gate.FailurePayload)
		return doc, gate.LogEntry{Call: gate.LogCallHook, Verdict: doc.Verdict, Reason: doc.Reason, Failure: gate.FailurePayload}, nil
	}
	g := newGateContext(dir, p.SessionID)
	g.deep = deep
	if s, ok := g.seenMode(p); ok {
		seen <- s
	}
	cwd := ""
	if filepath.IsAbs(p.Cwd) {
		cwd = filepath.Clean(p.Cwd)
	}
	g.cwdUp = gate.HasDotDot(p.Cwd)
	entry := gate.LogEntry{Call: gate.LogCallHook, Session: p.SessionID, Instance: g.instanceName(), Tool: p.ToolName}
	r := g.route(p.ToolName, input, cwd)
	if r.failure != "" {
		doc := gate.FailureDocCause(r.failure, r.cause)
		entry.Verdict, entry.Reason, entry.Failure, entry.Cause = doc.Verdict, doc.Reason, r.failure, doc.Cause
		return doc, entry, nil
	}
	_, v := g.decide(r.in, gate.PayloadMode(p.PermissionMode))
	step := g.recordStep(v, p.Subagent)
	if v.Failure != "" {
		doc := gate.FailureDoc(v.Failure)
		entry.Verdict, entry.Reason, entry.Failure, entry.Operations = doc.Verdict, doc.Reason, v.Failure, v.Operations
		return doc, entry, step
	}
	entry.Verdict, entry.Rule, entry.Reason, entry.Operations = v.Verdict, v.Rule, v.LogReason, v.Operations
	return gate.NewHookDoc(v), entry, step
}

// gateExplain decides each command and the tool call as sessionID would see
// them, before the ask rule, and returns the explain document, one log
// entry for the call (its most restrictive verdict) and the role
// diagnostics of the policy it decided on.
func gateExplain(sessionID, dir string, commands []string, tool string, input map[string]any, deep *deepLook) (gate.ExplainDoc, gate.LogEntry, []authority.RoleDiagnostic) {
	g := newGateContext(dir, sessionID)
	g.deep = deep
	g.cwdUp = gate.HasDotDot(dir)
	doc := gate.NewExplainDoc(sessionID)
	entry := gate.LogEntry{Call: gate.LogCallExplain, Session: sessionID, Instance: g.instanceName(), Tool: tool, Verdict: gate.VerdictNone}
	kinds := map[shellops.Kind]bool{}
	add := func(command, tool string, r gateRoute) {
		var v gate.Verdict
		if r.failure != "" {
			f := gate.FailureDocCause(r.failure, r.cause)
			v = gate.Verdict{Verdict: f.Verdict, Reason: f.Reason, LogReason: f.Reason}
			entry.Failure, entry.Cause = r.failure, f.Cause
		} else {
			r.in, v = g.decide(r.in, gate.ModeUnknown)
			if v.Failure != "" {
				entry.Failure = v.Failure
			}
		}
		doc.AddCause(command, tool, r.in.Operations, v, r.cause)
		for _, k := range v.Operations {
			kinds[k] = true
		}
		// The most restrictive verdict wins; at the same verdict the first
		// that names a rule does, so a role's lift is named in the log.
		if gateRank(v.Verdict) > gateRank(entry.Verdict) || gateRank(v.Verdict) == gateRank(entry.Verdict) && entry.Rule == "" {
			entry.Verdict, entry.Rule, entry.Reason = v.Verdict, v.Rule, v.LogReason
		}
	}
	for _, c := range commands {
		add(c, "", g.route("Bash", map[string]any{"command": c}, dir))
	}
	if tool != "" {
		add("", tool, g.route(tool, input, dir))
	}
	for k := range kinds {
		entry.Operations = append(entry.Operations, k)
	}
	slices.Sort(entry.Operations)
	var diags []authority.RoleDiagnostic
	if g.auth != nil {
		diags = g.auth.Policy.RoleDiagnostics
	}
	return doc, entry, diags
}

// gateRank orders verdicts so the log keeps the most restrictive.
func gateRank(v string) int {
	switch v {
	case gate.VerdictDeny:
		return 2
	case gate.VerdictAsk:
		return 1
	}
	return 0
}

// gateContext is what every decision in one call shares: the instance, the
// policies from one config load, the dispatch marker and the binding, read
// at most once.
type gateContext struct {
	// started is when the call's work began, for lineDirLimit and
	// takeLimit, and to order the modes that calls of one session keep
	// (seenMode); deep is the time it looks through folders.
	started   time.Time
	deep      *deepLook
	sessionID string
	found     workspace.FoundInstance
	inInst    bool
	root      string
	// cwdUp: the call's directory was given with a .. in it.
	cwdUp bool

	policy    gate.Policy
	policyErr error
	// failureMode is [global] on_gate_policy_failure as it applies while
	// the policy can't load: gate.PolicyFailureReads or Closed.
	failureMode    string
	auth           *authcheck.LoadedPolicy
	defaultHarness string
	marker         bool

	bound bool
	// readAt is when the lookup of the session's grant began.
	readAt  time.Time
	binding gate.Binding
	bindErr error
}

// newGateContext finds the instance holding dir and loads the config once
// for both policies. Nothing here binds the session.
func newGateContext(dir, sessionID string) *gateContext {
	g := &gateContext{started: time.Now(), sessionID: sessionID}
	if found, ok, err := workspace.FindInstance(dir); err == nil && ok {
		g.found, g.inInst = found, true
	}
	policyDir := dir
	if g.inInst {
		policyDir = g.found.Instance
		g.root = g.found.WorkspaceRoot
	}
	env := os.Getenv(harnessEnvName)
	layers, err := authcheck.LoadPolicyLayers(policyDir)
	if err != nil {
		g.policyErr = err
		g.auth = &authcheck.LoadedPolicy{Err: err}
		g.defaultHarness = env
		// The machine config is read on its own here, since the setting
		// for this case lives there. A missing file gives the default; one
		// that exists and can't be read or parsed closes the reads, since
		// it may hold "closed". A dangling symlink at the path exists too,
		// though the load reads it as missing, so the path is checked with
		// Lstat first.
		g.failureMode = gate.PolicyFailureClosed
		if path, perr := config.GlobalConfigPath(); perr == nil && !machineConfigDangling(path) {
			if global, gerr := config.LoadGlobalConfigFrom(path); gerr == nil && global != nil {
				g.failureMode = gate.PolicyFailureMode(global.Global.OnGatePolicyFailure)
			}
		}
	} else {
		if g.root == "" {
			g.root = layers.WorkspaceRoot
		}
		g.policy, _, g.policyErr = config.GatePolicy(layers.Config, layers.Overlay, layers.Global)
		g.failureMode = gate.PolicyFailureReads
		if layers.Global != nil {
			g.failureMode = gate.PolicyFailureMode(layers.Global.Global.OnGatePolicyFailure)
		}
		// The layers read a dangling symlink at the machine config path as
		// a missing file; it isn't one, and it may point at "closed".
		if path, perr := config.GlobalConfigPath(); perr == nil && machineConfigDangling(path) {
			g.failureMode = gate.PolicyFailureClosed
		}
		ap, warnings, aerr := config.AuthorityPolicy(layers.Config, layers.Overlay, layers.Global)
		g.auth = &authcheck.LoadedPolicy{Policy: ap, Warnings: warnings, Err: aerr}
		g.defaultHarness = gateDefaultHarness(env, layers)
	}
	g.marker = os.Getenv(config.DispatchModeEnv) != ""
	if g.inInst {
		if _, err := os.Lstat(workspace.AuthorityRecordPath(g.found.Instance)); err == nil {
			g.marker = true
		}
	}
	return g
}

// machineConfigDangling reports whether something exists at path or at a
// directory above it (a symlink, say) though it can't be followed: the load
// would read the file as missing and give the default, but it may not be.
// The directories are checked up to the account's home, or to the
// filesystem root for a path outside it, so a dangling ~/.config or
// $XDG_CONFIG_HOME counts as one at the file does.
func machineConfigDangling(path string) bool {
	home, _ := os.UserHomeDir()
	for p := filepath.Clean(path); ; p = filepath.Dir(p) {
		if home != "" && p == filepath.Clean(home) {
			return false
		}
		if _, err := os.Lstat(p); err == nil {
			if _, err := os.Stat(p); os.IsNotExist(err) {
				return true
			}
		}
		if parent := filepath.Dir(p); parent == p {
			return false
		}
	}
}

// harnessEnvName is the variable niwa dispatch reads its harness from.
const harnessEnvName = "NIWA_DISPATCH_HARNESS"

// gateDefaultHarness is the harness a niwa dispatch with no --harness would
// launch, by dispatch's own precedence after the flag: the variable, the
// workspace's default_agent, the machine's default_dispatch_harness. ""
// reads as claude.
func gateDefaultHarness(env string, layers authcheck.PolicyLayers) string {
	if env != "" {
		return env
	}
	if layers.Config != nil && layers.Config.Workspace.DefaultAgent != "" {
		return layers.Config.Workspace.DefaultAgent
	}
	return layers.Global.DefaultDispatchHarness()
}

func (g *gateContext) instanceName() string {
	if !g.inInst {
		return ""
	}
	return filepath.Base(g.found.Instance)
}

// errGateSession is the bind error for a session id that isn't a valid one:
// no path is built from it, and the gate can't place the session.
var errGateSession = errors.New("gate: invalid session id")

// decide decides a routed input, reading the workflow of a re-run or
// dispatch with gh only when that could change the verdict (see
// gate.DecideRuns). It returns the operations the verdict was decided on.
func (g *gateContext) decide(in gate.Input, mode gate.Mode) (gate.Input, gate.Verdict) {
	return gate.DecideRuns(in, g.policy, g.bind, mode, ghRunLookup)
}

// bind binds the session at most once per call. A session id that isn't
// valid, or a lookup that fails, is an error, which Decide turns into the
// failure verdict (failure bind) for a call that needed the binding. A
// directory in no instance has no dispatch to bind to, so the session is
// not-dispatched there, and the marker still turns that into
// record-unusable.
//
// The gate reads points only from a bound answer, so a session with no
// dispatch marker is bound without points for a not-dispatched answer: an
// [authority] table that can't load doesn't fail a session the gate judges
// by the undispatched verdicts. A session carrying a marker is asked them
// there too, so that table fails it, as it fails a bound session.
func (g *gateContext) bind() (gate.Binding, error) {
	if g.bound {
		return g.binding, g.bindErr
	}
	g.bound, g.readAt = true, time.Now()
	if !workspace.ValidSessionID(g.sessionID) {
		g.bindErr = errGateSession
		return g.binding, g.bindErr
	}
	var doc authority.CheckDoc
	if g.inInst {
		inst := authority.Instance{WorkspaceRoot: g.found.WorkspaceRoot, Path: g.found.Instance}
		bindFn := authority.BindDispatchedPoints
		if g.marker {
			bindFn = authority.Bind
		}
		d, err := bindFn(g.sessionID, inst, gatePoints, gateBindReader(g.auth))
		if err != nil {
			g.bindErr = err
			return g.binding, g.bindErr
		}
		doc = d
	} else {
		doc = authority.CheckNotDispatched(authority.ReasonNoMapping, nil)
	}
	g.binding = gate.BindingFromCheck(doc, g.marker)
	if doc.State == authority.StateBound && g.auth != nil && g.auth.Err == nil {
		// A bound session holds its launch record's roles, each read from
		// the policy as it stands now, so an edit to a role's commands
		// reaches the running session on its next call.
		g.binding.RoleCommands = authority.RoleCommandsFor(g.auth.Policy, doc.RoleCommandRoles(), authority.SourceLaunchRecord)
		g.binding.RoleWrites = authority.RoleWritesFor(g.auth.Policy, doc.RoleCommandRoles(), authority.SourceLaunchRecord)
		g.binding.RoleGlobWrites = authority.RoleGlobWritesFor(g.auth.Policy, doc.RoleCommandRoles(), authority.SourceLaunchRecord)
	}
	if g.auth != nil && g.auth.Err == nil {
		// Every declared writes and glob_writes entry, so a refused write
		// can name the role that would lift it.
		g.binding.DeclaredWrites = authority.DeclaredRoleWrites(g.auth.Policy)
		g.binding.DeclaredGlobWrites = authority.DeclaredRoleGlobWrites(g.auth.Policy)
	}
	if doc.State == authority.StateNotDispatched && !g.marker && g.inInst && g.auth != nil && g.auth.Err == nil {
		// A session no dispatch started holds the machine config's roles
		// only as the session a person bound at this instance root, by the
		// payload's session id and the project directory Claude Code sets.
		// MachineRoles reads the binding, instance.json and the host's
		// identity only once the cheaper checks pass.
		roles := authority.MachineRoles(authority.MachineRoleQuery{
			SessionID:    g.sessionID,
			ProjectDir:   os.Getenv("CLAUDE_PROJECT_DIR"),
			InstanceRoot: g.found.Instance,
			Marker:       g.marker,
			Entries:      g.auth.Policy.InstanceRoles,
			Reads:        authcheck.MachineRoleReads(),
		})
		if len(roles) > 0 {
			g.binding.RoleCommands = authority.RoleCommandsFor(g.auth.Policy, roles, authority.SourceMachineSetting)
			g.binding.RoleWrites = authority.RoleWritesFor(g.auth.Policy, roles, authority.SourceMachineSetting)
			g.binding.RoleGlobWrites = authority.RoleGlobWritesFor(g.auth.Policy, roles, authority.SourceMachineSetting)
		}
	}
	return g.binding, nil
}

// gateRoute is one call routed to the decision: its input, or the failure
// that stops it being decided.
type gateRoute struct {
	in      gate.Input
	failure string
	cause   string
}

// policyFailure is the route for a call a policy that can't load fails:
// failure policy, with the load error as its cause.
func (g *gateContext) policyFailure() gateRoute {
	return gateRoute{failure: gate.FailurePolicy, cause: g.policyErr.Error()}
}

// parallelConfigDirs are the config directories GNU parallel would take
// from the hook's environment, which is the session's: $PARALLEL_HOME,
// $XDG_CONFIG_HOME/parallel and each $XDG_CONFIG_DIRS entry's parallel.
// Relative and empty values are skipped.
func parallelConfigDirs() []string {
	var out []string
	add := func(p string) {
		if filepath.IsAbs(p) {
			out = append(out, filepath.Clean(p))
		}
	}
	add(os.Getenv("PARALLEL_HOME"))
	if x := os.Getenv("XDG_CONFIG_HOME"); filepath.IsAbs(x) {
		add(filepath.Join(x, "parallel"))
	}
	for _, d := range filepath.SplitList(os.Getenv("XDG_CONFIG_DIRS")) {
		if filepath.IsAbs(d) {
			add(filepath.Join(d, "parallel"))
		}
	}
	return out
}

// gatePathHomes returns the hook's home and the account's home from the
// user database, "" for one that can't be read. It is a package variable so
// a test can leave both unknown without changing where records are read.
var gatePathHomes = func() (home, account string) {
	account, _ = callerplace.AccountHome()
	return enginebase.HomeDir(), account
}

// pathEnv is what the protected-path resolver needs about this host.
func (g *gateContext) pathEnv(cwd string) gate.PathEnv {
	niwaBin, _ := os.Executable()
	if v := os.Getenv("NIWA_BIN"); filepath.IsAbs(v) {
		niwaBin = v
	}
	niwaConfigDir := ""
	if p, err := config.GlobalConfigPath(); err == nil {
		niwaConfigDir = filepath.Dir(p)
	}
	home, accountHome := gatePathHomes()
	return gate.PathEnv{
		ParallelConfigDirs: parallelConfigDirs(),
		AccountHome:        accountHome,
		SessionID:          g.sessionID,
		NiwaConfigDir:      niwaConfigDir,
		WorkspaceRoot:      g.root,
		Instance:           g.found.Instance,
		Home:               home,
		ClaudeConfigDir:    os.Getenv("CLAUDE_CONFIG_DIR"),
		PATH:               filepath.SplitList(os.Getenv("PATH")),
		NiwaBin:            niwaBin,
		Cwd:                cwd,
		CwdUp:              g.cwdUp,
		WorktreeRepo:       gateWorktreeRepo(g.found.Instance),
	}
}

// gateWorktreeRepo maps a directory name under instance's .niwa/worktrees/
// to the instance-relative checkout of the repository niwa's worktree record
// names for it: an active record in the instance's .niwa/sessions/ whose
// worktree path is that directory and passes the record checks, and whose
// repository is a checkout two levels under the instance. The records are
// read on first use only, when a role could lift a write.
func gateWorktreeRepo(instance string) func(string) (string, bool) {
	if instance == "" {
		return nil
	}
	return func(name string) (string, bool) {
		states, err := worktree.ListSessionLifecycleStates(filepath.Join(instance, ".niwa", "sessions"))
		if err != nil {
			return "", false
		}
		want := filepath.Join(instance, ".niwa", "worktrees", name)
		for _, s := range states {
			if s.Status != worktree.SessionStatusActive || !strings.EqualFold(filepath.Clean(s.WorktreePath), want) {
				continue
			}
			if worktree.ValidateRecordFields(instance, s.WorktreePath, s.EffectiveBranchName()) != nil {
				continue
			}
			repo, err := worktree.FindRepoInWorkspace(instance, s.Repo)
			if err != nil {
				return "", false
			}
			rel, err := filepath.Rel(instance, repo)
			if err != nil {
				return "", false
			}
			return rel, true
		}
		return "", false
	}
}

// lineDirLimit is the time gate.LineDirWrites, and then
// gate.UnknownNameWrites with what is left, may take: a fifth of the
// watchdog's, and never more than half of what the watchdog leaves, so that a
// slow reading leaves the decision after it time of its own. The first adds
// nothing once it is out of time; the second then refuses a line that names a
// protected folder and isn't plainly read-only.
func (g *gateContext) lineDirLimit() time.Duration {
	return min(gateWatchdog/5, (gateWatchdog-time.Since(g.started))/2)
}

// takeLimit is the time gate.TakeWrites and then gate.TreeWrites, the last of
// the readings with a limit, may take together: gate.TreeLimit, or less when a
// tenth of a second wouldn't be left after it for gate.SecretReads and the
// verdict.
func (g *gateContext) takeLimit() time.Duration {
	return min(gate.TreeLimit, max(gateWatchdog, gateDeepLimit)-100*time.Millisecond-time.Since(g.started))
}

// route turns a tool call into the gate's input: a Bash or Monitor command
// through the classifier and the write and ref resolvers, an edit tool's
// path through the protected-path check, Read's through the check for files
// that can hold a secret, a tool-server call through [gate.tools]. Any other tool gives no operation. With a policy that can't
// load, a call that could be gated fails and any other gives none.
func (g *gateContext) route(tool string, input map[string]any, cwd string) gateRoute {
	in := gate.Input{Instance: g.found.Instance, DefaultHarness: g.defaultHarness, NiwaFlags: niwaFlagTable()}
	env := g.pathEnv(cwd)
	switch {
	case gateCommandTools[tool]:
		text, _ := input["command"].(string)
		policy := g.policy
		if g.policyErr != nil {
			policy = gate.Floor()
		}
		opts := policy.ShellopsOptions()
		opts.Identify = shellops.NewFileIdentify(os.Getenv("PATH"), cwd)
		opts.Cwd = cwd
		if len(opts.SourcedKeepsDir) > 0 {
			opts.RepoRoot = gate.RepoRoot(cwd)
		}
		opts.Home = env.Home
		opts.HomeOf = gate.LookupHome
		opts.Shell = os.Getenv("CLAUDE_CODE_SHELL")
		if opts.Shell == "" {
			opts.Shell = os.Getenv("SHELL")
		}
		res := gate.ClassifyLine(text, opts)
		targets := append(append([]shellops.WriteTarget(nil), res.Writes...), gate.LineGlobWrites(res)...)
		writes := gate.ResolveWrites(targets, func() ([]shellops.LiftTarget, string) { return shellops.LiftLine(text, res) }, env)
		// Four more readings that can only add a refusal. Their operations
		// come after all others: a line refused without them keeps its reason.
		until := time.Now().Add(g.lineDirLimit())
		added := gate.LineDirWrites(text, opts, res, targets, env, time.Until(until))
		added = append(added, gate.UnknownNameWrites(text, opts, res, env, time.Until(until))...)
		looked := g.deep.begin()
		until = time.Now().Add(g.takeLimit())
		added = append(added, gate.TakeWrites(text, opts, res, env, time.Until(until))...)
		added = append(added, gate.TreeWrites(res, slices.Concat(writes, added), env, time.Until(until))...)
		looked()
		// Reads come last, so a line that also writes there keeps the
		// write's reason.
		added = append(added, gate.SecretReads(text, opts, res, env)...)
		in.Commands = res.Commands
		in.Text = text
		if g.policyErr != nil {
			// The bind-root deny reads no policy, so a table that can't
			// load still gives it, with its own rule, rather than a failure
			// a shim may read as its own verdict.
			bindRoot := gate.Input{Instance: in.Instance, Commands: in.Commands, Text: in.Text, Operations: res.Operations}
			if gate.BindRootDenied(bindRoot) {
				return gateRoute{in: bindRoot}
			}
			// The two commands a session needs to learn why it is
			// blocked get through: they change nothing, and refusing them
			// leaves the session no way to read the cause.
			if len(writes)+len(added) == 0 && gate.NiwaDiagnostic(res, env.NiwaBin) {
				return gateRoute{in: in}
			}
			// With the machine setting at reads (its default), the exact
			// read-only forms get through too: they change nothing, and
			// refusing them leaves a session unable to read its own work.
			// Every write, the gate's own files and the machine config
			// among them, still fails below.
			if g.failureMode == gate.PolicyFailureReads && len(writes)+len(added) == 0 && gate.PolicyFailureRead(res, env.NiwaBin) {
				in.Commands, in.Text = nil, ""
				return gateRoute{in: in}
			}
			// A write to the gate's own files, or a read of one that can
			// hold a secret, is gated whatever the policy says, so it
			// fails too.
			if gate.CouldBeGated(res, tool) || len(writes)+len(added) > 0 {
				return g.policyFailure()
			}
			in.Commands, in.Text = nil, ""
			return gateRoute{in: in}
		}
		// A re-run or dispatch keeps its target here; gateContext.decide
		// reads its workflow only when that could change the verdict.
		in.Operations = append(append(append(in.Operations, res.Operations...), writes...), gate.ResolveRefs(res.Refs)...)
		in.Operations = append(in.Operations, added...)
	case gateEditTools[tool]:
		// The hook has already refused an unreadable path; explain's input
		// hasn't been through readGatePayload, so it's checked here too.
		p, ok := gateEditPath(tool, input)
		if !ok {
			return gateRoute{failure: gate.FailurePayload}
		}
		// A path starting with ~ is expanded as the shell would; one whose
		// tilde can't be expanded counts as protected. The path as given is
		// checked too, against the working directory, since a tool may take
		// it literally: a directory named ~ there is then where it writes.
		expanded, known := gate.ExpandTilde(p, env)
		if !known || gate.ProtectedWrite(expanded, env) || expanded != p && gate.ProtectedWrite(p, env) {
			if g.policyErr != nil {
				return g.policyFailure()
			}
			op := shellops.Operation{Kind: shellops.GateWrite, Argv: []string{tool}, Shown: gate.ShownPath(p, env)}
			switch {
			case !known:
				// The path may or may not be protected: say why it is
				// refused rather than that it names the gate's files.
				op.Reason = gate.ReasonTildeUnexpanded
			case gate.WakeWrite(expanded, env):
				op.Reason = gate.ReasonWakeFiles
			default:
				// GNU parallel's configuration under the hook's home is
				// lifted like a repository's .niwa, by a ~/ entry, when
				// the path is given in full (gate.LiftPath).
				if known && gate.ParallelConfigWrite(expanded, env) {
					op.Reason = gate.ReasonParallelConfig
					op.Unplaced = !filepath.IsAbs(expanded) && !filepath.IsAbs(env.Cwd)
				}
				// No role lifts a path starting with ~: the tool may take
				// it literally, and the lift is judged on the path as given.
				// When the expanded path could be lifted, the reason says to
				// write it in full. A path with space around it may be
				// trimmed first.
				q := trimEditPath(p)
				if strings.HasPrefix(q, "~") {
					if known && q == p && (gate.LiftPath(expanded, env) != "" || gate.FullLiftPath(expanded, env, false) != "") {
						op.LiftStop = gate.StopTilde
					}
					break
				}
				lift := gate.LiftPath(q, env)
				switch {
				case q != p:
					if lift != "" {
						op.Reason = gate.ReasonPathSpace
					}
				case lift != "":
					op.LiftPaths = []string{lift}
				default:
					if full := gate.FullLiftPath(q, env, false); full != "" {
						op.LiftFull = []string{full}
					}
				}
			}
			// Claude Code's session-env or sessions directory, which no role
			// lifts: where nothing else set a reason or a lift, the reason
			// names it.
			if known && op.Reason == "" && op.LiftPaths == nil && op.LiftFull == nil {
				op.Reason = gate.ClaudeSessionWrite(expanded, env)
			}
			if known && op.Reason == "" && op.LiftStop == "" && op.LiftPaths == nil && op.LiftFull == nil {
				if op.Reason = gate.SecretFileWrite(expanded, env); op.Reason == "" && gate.LinkUnread(expanded, env) {
					op.Reason = gate.ReasonLinkUnread
				}
			}
			in.Operations = []shellops.Operation{op}
		} else if gate.HomeUnreadParallel(expanded, env) || expanded != p && gate.HomeUnreadParallel(p, env) {
			// Neither home can be read, so parallel's configuration under
			// one isn't protected by place: a path named like it is
			// unresolved.
			if g.policyErr != nil {
				return g.policyFailure()
			}
			in.Operations = []shellops.Operation{{Kind: shellops.Unresolved, CouldBe: []shellops.Kind{shellops.GateWrite}, Reason: gate.ReasonHomeUnread, Argv: []string{tool}}}
		}
	case tool == gateReadTool:
		p, ok := gateEditPath(tool, input)
		if !ok {
			return gateRoute{failure: gate.FailurePayload}
		}
		in.Operations = gate.SecretFileRead(p, env)
		if g.policyErr != nil && len(in.Operations) > 0 {
			return g.policyFailure()
		}
	case strings.HasPrefix(tool, "mcp__"):
		if g.policyErr != nil {
			return g.policyFailure()
		}
		in.Operations = gate.ClassifyTool(tool, input, g.policy)
	}
	return gateRoute{in: in}
}
