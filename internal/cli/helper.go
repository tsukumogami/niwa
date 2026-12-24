package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/instancelock"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// niwa helper registers a background process a unit's own program started,
// so the reap doesn't count it as a worker still in the instance once the
// unit's session has stopped. The program runs it from inside the instance
// right after starting the process; niwa checks the process is the caller's
// child, inside the instance and not a session, then writes the pid record
// (niwa.pid/v1) through the ledger. niwa never signals a helper: whoever
// registers one accepts that it ends on its own when the instance goes.

const (
	// verbHelper names niwa helper in its lock holder line.
	verbHelper = "helper"

	helperPurposeFlag = "purpose"

	// maxHelperPurpose and maxHelperCommand bound the two strings the
	// record carries.
	maxHelperPurpose = 200
	maxHelperCommand = 256

	// maxHelperAncestors bounds the walk up niwa's own ancestors.
	maxHelperAncestors = 128
)

// The seams niwa helper reads, so a test can stand in for the caller.
var (
	helperGetwd     = os.Getwd
	helperSelfPID   = os.Getpid
	helperParentPID = os.Getppid
	helperNow       = time.Now
	// helperReadProcess reads the named process as the operating system
	// describes it.
	helperReadProcess = func(ctx context.Context, root string, pid int) (removal.ProcessInfo, error) {
		return removal.NewProcessEnv(os.Getenv("PATH"), root).ReadProcess(ctx, pid)
	}
	// helperReadParent reads one process's parent pid, for the walk up
	// niwa's ancestors. callerplace.ReadProc reads more than that (the
	// command line and environment too), but it doesn't fail on a field
	// another user's process hides. It fails only when the read behind the
	// parent pid and start time fails (which any user may make, unless /proc
	// hides other users' processes) or when the process was replaced while
	// it was read. Everything but the parent pid is dropped here.
	helperReadParent = func(pid int) (int, error) {
		info, err := callerplace.ReadProc(pid)
		return info.PPid, err
	}
)

func init() {
	rootCmd.AddCommand(newHelperCmd())
}

// newHelperCmd builds the niwa helper command. A function rather than a
// package variable so each test gets its own flags.
func newHelperCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "helper <pid> --purpose <text>",
		Short: "Register a background process the instance's own program started",
		Long: `Register a background process (a watch, a keep-alive helper) that a
program inside the instance started, so niwa reap doesn't count it as a
worker still in the instance once the instance's session has stopped.

Run it from inside the instance, right after starting the process. niwa
refuses unless the process is alive, is a child of the process that runs
niwa helper (its parent is niwa's own parent), has its working directory
inside the instance, isn't a session process claude agents lists, and isn't
an ancestor of niwa. It then writes <instance>/.niwa/pids/<pid>.json in the
niwa.pid/v1 format, taking the pid, the process's start time and its command
from the operating system and the purpose from --purpose, and records the
file in the instance's ledger under ~/.niwa.

A registered helper changes nothing while the session is working. Once the
session is stopped, the reap doesn't keep the instance for it. niwa never
signals a helper: it ends on its own when the instance goes. A refusal writes
nothing and exits 1.`,
		Args: usageArgs(cobra.ExactArgs(1)),
		RunE: runHelper,
	}
	cmd.Flags().String(helperPurposeFlag, "", "what the process is for, recorded with it")
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, err error) error {
		return &exitCodeError{code: 2, err: err}
	})
	return cmd
}

// helperRefusal is the line every refusal prints.
func helperRefusal(pid string, format string, args ...any) error {
	return fmt.Errorf("niwa: cannot record %s: %s", pid, fmt.Sprintf(format, args...))
}

func runHelper(cmd *cobra.Command, args []string) error {
	arg := args[0]
	pid, err := strconv.Atoi(arg)
	if err != nil || pid <= 0 || strconv.Itoa(pid) != arg {
		return &exitCodeError{code: 2, err: fmt.Errorf("niwa: %q is not a process id", removal.ScrubEvidence(arg, 40))}
	}
	purpose, _ := cmd.Flags().GetString(helperPurposeFlag)
	purpose = strings.TrimSpace(purpose)
	if purpose == "" {
		return &exitCodeError{code: 2, err: errors.New("niwa: --purpose is required: say what the process is for")}
	}
	return recordHelper(cmd.Context(), arg, pid, purpose)
}

// recordHelper checks pid and writes its record. Every refusal comes before
// the instance lock is taken and writes nothing.
func recordHelper(ctx context.Context, arg string, pid int, purpose string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	cwd, err := helperGetwd()
	if err != nil {
		return helperRefusal(arg, "the working directory can't be read: %v", err)
	}
	found, ok, err := workspace.FindInstance(cwd)
	if err != nil || !ok {
		return helperRefusal(arg, "the working directory is not inside an instance; run niwa helper from inside the instance the process works in")
	}
	instance, root := found.Instance, found.WorkspaceRoot
	name := filepath.Base(instance)

	parent := helperParentPID()
	if parent <= 1 {
		return helperRefusal(arg, "niwa has no calling process to be the process's parent")
	}
	info, err := helperReadProcess(ctx, root, pid)
	if errors.Is(err, removal.ErrNoProcess) {
		return helperRefusal(arg, "no process with that id is running")
	}
	if err != nil {
		return helperRefusal(arg, "the process could not be read: %v", err)
	}
	if reason := helperAncestry(pid); reason != "" {
		return helperRefusal(arg, "%s", reason)
	}
	if info.PPID != parent {
		return helperRefusal(arg, "it is not a child of the calling process")
	}
	if !helperCwdInside(info.Cwd, instance) {
		return helperRefusal(arg, "its working directory is not inside instance %s", removal.ScrubEvidence(name, 80))
	}
	if reason := helperSessionReason(ctx, root, pid); reason != "" {
		return helperRefusal(arg, "%s", reason)
	}

	release, err := instancelock.Take(instance, verbHelper)
	if err != nil {
		return helperRefusal(arg, "%s", instancelock.Reason(err))
	}
	defer release()

	// Read again under the lock: the record is the process as it is now,
	// and a process that ended, or another one that took its pid, since
	// the checks above is refused.
	again, err := helperReadProcess(ctx, root, pid)
	if err != nil || again.PPID != info.PPID || !again.Start.Equal(info.Start) {
		return helperRefusal(arg, "the process changed while it was being checked")
	}
	rec := removal.PidRecord{
		PID:       pid,
		Started:   again.Start,
		Command:   removal.ScrubEvidence(again.Command, maxHelperCommand),
		Purpose:   removal.ScrubEvidence(purpose, maxHelperPurpose),
		WrittenAt: helperNow(),
	}
	if err := removal.WritePidRecord(removal.NewLedgerStore(enginebase.HomeDir(), root), instance, rec); err != nil {
		return helperRefusal(arg, "the record could not be written: %v", err)
	}
	return nil
}

// helperAncestry is why pid is refused as niwa itself or one of its
// ancestors, or "" when it is neither. An ancestry that can't be read all
// the way up is refused too: pid may be in the part not read.
func helperAncestry(pid int) string {
	if pid == helperSelfPID() {
		return "it is niwa itself"
	}
	at := helperParentPID()
	for i := 0; i < maxHelperAncestors; i++ {
		if at == pid {
			return "it is an ancestor of niwa"
		}
		if at <= 1 {
			return ""
		}
		next, err := helperReadParent(at)
		if err != nil {
			return fmt.Sprintf("niwa's own ancestors could not be read (process %d: %v)", at, err)
		}
		at = next
	}
	return "niwa's own ancestors go deeper than niwa reads"
}

// helperCwdInside reports whether cwd, as the operating system reported it,
// is at or below the instance, in its form as given or its canonical one. The
// cwd itself is never resolved.
func helperCwdInside(cwd, instance string) bool {
	if cwd == "" {
		return false
	}
	cwd = filepath.Clean(cwd)
	forms := []string{filepath.Clean(instance)}
	if r := workspace.CanonicalPath(instance); r != forms[0] {
		forms = append(forms, r)
	}
	for _, f := range forms {
		if removal.PathWithin(cwd, f) {
			return true
		}
	}
	return false
}

// helperSessionReason is why pid is refused as a session process: Claude
// Code lists a session whose process it is, or the listing can't be read
// and so can't say it isn't one. "" when neither.
func helperSessionReason(ctx context.Context, root string, pid int) string {
	cc := newClaudeCalls(root)
	defer cc.Close()
	rows, err := removalpass.ListClaudeSessionsFunc(removalpass.WithClaudeCalls(ctx, cc))
	if err != nil {
		return "Claude Code's sessions could not be listed, so it can't be told apart from a session: " + err.Error()
	}
	for _, r := range rows {
		if r.PID == pid {
			return "it is a session process claude agents lists"
		}
	}
	return ""
}
