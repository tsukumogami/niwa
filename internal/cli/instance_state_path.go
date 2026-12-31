package cli

import (
	"fmt"
	"io"
	"os"

	"github.com/spf13/cobra"

	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/workspace"
)

const (
	// statePathCommand names niwa instance state-path in its refusals.
	statePathCommand = "instance state-path"

	statePathJSONFlag = "json"
)

// statePathDoc is the niwa.instance.statepath/v1 document. SessionID is the calling
// session's own id; ResumedFrom is set when Path is that session's file
// instead; Exists is whether a file was at Path when niwa looked.
type statePathDoc struct {
	Schema      string `json:"schema"`
	SessionID   string `json:"session_id"`
	Path        string `json:"path"`
	ResumedFrom string `json:"resumed_from,omitempty"`
	Exists      bool   `json:"exists"`
}

func init() {
	instanceCmd.AddCommand(newInstanceStatePathCmd())
}

func newInstanceStatePathCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "state-path [--json]",
		Short: "Print the session-state file the calling session should read",
		Long: `Print the path of the session-state file the calling session should read.

The calling session is the one CLAUDE_CODE_SESSION_ID names, and the workspace
is the one the working directory is in. Its own id's file is the answer when
that file exists. When it doesn't and NIWA_RESUMED_FROM names another session,
that session's file is the answer only if NIWA_CALLER_KEY hashes to the
caller_key_sha256 that session's mapping records, and the file exists;
otherwise the variable is ignored and the caller's own file is the answer, as
it is for a session that carries no caller key. A missing own file means the
session runs in the mode it was dispatched with and has an empty ledger.

The command itself only reads. No niwa command that writes session state finds
its target through NIWA_RESUMED_FROM or this command.
` + watcherCheckHelp + `

--json prints one niwa.instance.statepath/v1 document, or a niwa.refusal/v1 document
on a refusal.`,
		// Arguments are refused in RunE, so --json can print the usage
		// refusal document.
		Args: cobra.ArbitraryArgs,
		RunE: runInstanceStatePath,
	}
	cmd.Flags().Bool(statePathJSONFlag, false, "print a niwa.instance.statepath/v1 document, or a niwa.refusal/v1 document on a refusal")
	cmd.SetFlagErrorFunc(usageFlagError(statePathCommand, statePathJSONFlag))
	return cmd
}

func runInstanceStatePath(cmd *cobra.Command, args []string) error {
	jsonOut, _ := cmd.Flags().GetBool(statePathJSONFlag)
	out := cmd.OutOrStdout()
	var err error
	if len(args) > 0 {
		err = &usageRefusal{err: usageError("niwa: error: %s takes no arguments, got %d", statePathCommand, len(args))}
	} else {
		err = instanceStatePath(out, cmd.ErrOrStderr(), jsonOut)
	}
	return emitRefusalIfJSON(jsonOut, out, statePathCommand, map[string]string{}, err)
}

func instanceStatePath(out, errOut io.Writer, jsonOut bool) error {
	cwd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("niwa: error: getting working directory: %w", err)
	}
	class, err := workspace.ClassifyCwd(cwd)
	if err != nil {
		return fmt.Errorf("niwa: error: classifying working directory: %w", err)
	}
	if class.WorkspaceRoot == "" {
		return enginebase.Refuse(clidoc.ReasonNotInWorkspace, "not inside a niwa workspace; run %s from within the session's workspace", statePathCommand)
	}
	name := waitSessionEnv()
	own := os.Getenv(name)
	if own == "" {
		return waitRefuse(statePathCommand, clidoc.ReasonUnboundSession, "%s is unset, so niwa can't tell which session this is; run it inside a session", name)
	}
	if !workspace.ValidSessionID(own) {
		return waitRefuse(statePathCommand, clidoc.ReasonUnboundSession, "%s doesn't hold a session id niwa can use", name)
	}
	res, note := resolveStatePath(class.WorkspaceRoot, own, os.Getenv(config.ResumedFromEnv), os.Getenv(config.CallerKeyEnv))
	if note != "" {
		fmt.Fprintf(errOut, "niwa: %s is ignored: %s\n", config.ResumedFromEnv, note)
	}
	if jsonOut {
		return clidoc.Encode(out, statePathDoc{
			Schema:      clidoc.KindStatePath,
			SessionID:   own,
			Path:        res.path,
			ResumedFrom: res.resumedFrom,
			Exists:      res.exists,
		})
	}
	_, err = fmt.Fprintln(out, res.path)
	return err
}

// statePathResult is the file resolveStatePath picked.
type statePathResult struct {
	path        string
	resumedFrom string
	exists      bool
}

// resolveStatePath is the session-state file the session own should read
// under the workspace at root, in the guide's reader order: own's file when
// it exists; otherwise the file of the session resumedFrom names, when the
// caller key proves the caller is that session and the file exists;
// otherwise own's file, looked at again, since niwa resume may have moved
// the file there between the two looks. note says why a set resumedFrom was
// ignored, and is "" when it was followed, unset or not needed.
//
// It only reads. No writer may call it or read NIWA_RESUMED_FROM: a write
// resolves its target through mappings and the resume tie only
// (TestNoWriterResolvesThroughTheResumeVariable).
func resolveStatePath(root, own, resumedFrom, callerKey string) (statePathResult, string) {
	ownPath, _ := workspace.SessionStatePath(root, own)
	if statePathPresent(ownPath) {
		return statePathResult{path: ownPath, exists: true}, ""
	}
	note := ""
	switch {
	case resumedFrom == "" || resumedFrom == own:
	case !workspace.ValidSessionID(resumedFrom):
		note = "it doesn't hold a session id"
	default:
		// The key check: the caller holds the key whose hash the named
		// session's dispatch mapping records, and no other mapping's.
		// KeySession compares each mapping in constant time.
		id, reason := callerplace.KeySession(root, callerKey)
		if id != resumedFrom {
			if id != "" {
				reason = "the caller key belongs to another session"
			}
			note = reason
			break
		}
		from, _ := workspace.SessionStatePath(root, resumedFrom)
		if statePathPresent(from) {
			return statePathResult{path: from, resumedFrom: resumedFrom, exists: true}, ""
		}
	}
	return statePathResult{path: ownPath, exists: statePathPresent(ownPath)}, note
}

// statePathPresent reports whether niwa found an entry at path. Any entry
// counts, even one the reader can't use: that is still the file it reads, and
// it reads as unreadable. A path niwa couldn't check, a permission error
// included, counts as absent.
func statePathPresent(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}
