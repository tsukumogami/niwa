package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/spf13/cobra"
	"github.com/tsukumogami/niwa/internal/authcheck"
	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/gaterecord"
	"github.com/tsukumogami/niwa/internal/workspace"
)

func init() {
	authorityCmd.AddCommand(newAuthorityCheckCmd())
}

// newAuthorityCheckCmd builds `niwa authority check`. Each call returns a
// command with its own flag state, so a test can run it more than once.
func newAuthorityCheckCmd() *cobra.Command {
	var sessionID, dir string
	var points []string
	var jsonOut bool
	cmd := &cobra.Command{
		Use:   "check",
		Short: "Say whether a session is its instance's dispatched session, and what it holds",
		Long: `Say whether a session is the session its instance's dispatch launched, and
what that session holds: its grant, its level and, for each --point, who
settles that decision point. This is the one lookup a gate, a coordinator
and the session itself all make, so they read the same answer.

-C names a directory in the instance: its root, a repo inside it, or a niwa
worktree of it. The session is bound when the instance's authority record
names the dispatch that one of these ties the session to, checked in this
order ("binding" in the answer says which):

  mapping   the session mapping dispatch wrote for it, naming this instance
  lineage   before the mapping exists, the dispatch's lineage entry naming
            this instance and session
  records   before dispatch has recorded the session id, and only while its
            capture is under way, the agent's own session records, with this
            session the only one claiming the instance
  resumed   a session the agent resumed under a new id: the one session
            record under the user's home naming this id as its resume id
            was started in the instance, and its own id has a session
            mapping dispatch wrote naming this instance

A worker's binding moves from records to lineage to mapping as dispatch
goes on, and to resumed if the agent resumes it under a new id,
so a gate decides on the state and the grant, never on which
binding it reads. The answer's state is one of:

  bound            the dispatch's own session; the grant and points apply
  record-unusable  the dispatch's own session, but its record is missing,
                   malformed or names another dispatch
  not-dispatched   any other session, including one started by hand in the
                   instance

A bound session's grant is resolved when this runs, not read from the list
dispatch recorded: each role the record names grants what the workspace
declares for it now, each --grant authority stays, and all of them are kept
only inside the current grant ceiling and what the session's dispatcher holds
now, resolved the same way up the lineage.

A bound session's level is the stricter of its record's level and the
current effective level ceiling (the machine's, the overlay's and the
workspace's level, machine then overlay winning a tie), read again on every
call, so lowering the configured level reaches a running session and raising
it changes nothing. When the ceiling narrows the record, the narrowing layer
(machine, overlay or workspace) is the source of the level and of every
point the level answers.

--point is answered in every state, never wider than the state allows: a
bound session's points come from that level; a not-dispatched session's
from the level "niwa authority decide" uses with no record, narrowed by the
instance's own record (strict when it can't be read), with dispatcher read
as person; a record-unusable session's are person with author exclusion on.
Each point says its source. Points outside bound are
routing facts: they grant nothing.

One bound point doesn't come from the level: a point named after a grant
(merge-pr, close-issue, cut-release, or the short names merge, close and
release) whose authority the session's grant, resolved now, lacks. It
answers decider person, author exclusion on, with source "holds <held>;
needs <authority>", the words the gate refuses that command with, and keeps
that source when the level is narrowed too.

A bound answer's parent describes the dispatcher seat above the session as
the session's lineage entry links the original occupant: its dispatch id
when a dispatch is linked, its session id when one is, each with the source
its link recorded (observed, handed, mapped, keyed or unverified), and the name it
answers to only when its own dispatch-written session mapping matches both
ids. With no readable lineage entry the ids are the record's, with no
source. Only observed means niwa saw the link: read an absent or unknown
source as not observed. These are delivery facts: they say where a step can
go, never who may settle or review it, and they are local to this host.

The answer names the roles the session holds and where it holds each from:
"launch record" for a dispatched session's, "machine setting" for the
session a person bound at the instance root with niwa authority bind-root.
Each role lists the commands it lets past an ask rule now, or none, marked
withheld, once niwa authority change has withheld an authority. For a
session niwa didn't dispatch, in an instance with no dispatch marker, the
answer also gives this host's machine identity and the instance's created
time, the two values a machine config's [[instance_roles]] entry names,
and, for a session niwa didn't dispatch whose project directory is the
instance root, the session's own id from its Claude Code session record
and whether the root binding names it.

The JSON answer's "untold_changes" is how many changes made with "niwa
authority change" the session hasn't been told about, 0 included. It is there
only when "untold_changes_state" is "counted". When that is "unknown", niwa
doesn't know the number: never read it as 0. The plain answer has an "untold
changes" line only for a dispatched session, when there are any or niwa
doesn't know.

--json prints one ` + authority.CheckSchemaV1 + ` document. Treat an authority as
held only when this exits 0 and prints a document with that schema, "state":
"bound" and the authority in its grant.

Each answer also leaves an entry in the session's record, which niwa gate
record shows beside what the gate decided. A record that can't be written
changes no answer.

Exit codes: 0 printed an answer (any state), 1 a -C that is empty, relative,
missing or in no instance, a session id that isn't a lowercase UUID, a
session mapping that can't be read, an authority policy that can't be loaded
for a bound session or for a not-dispatched one asked a --point, or the
watchdog, each with nothing on stdout, 2 usage or
a point name not matching ` + authority.NamePatternText + `.`,
		Args: usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, args []string) error {
			if !cmd.Flags().Changed("session") {
				return usageError("--session is required")
			}
			if !cmd.Flags().Changed("dir") {
				return usageError("-C is required")
			}
			for _, p := range points {
				if !authority.ValidPoint(p) {
					return usageError("invalid --point %s; a point name matches %s", strconv.Quote(p), authority.NamePatternText)
				}
			}
			// pending is set once there is a session and an instance to
			// record an answer for. Work the watchdog gave up on may still
			// set it.
			var pending atomic.Pointer[gaterecord.Entry]
			err := runUnderWatchdog(cmd, func(stdout, _ io.Writer) error {
				found, err := checkedInstance(sessionID, dir)
				if err != nil {
					return err
				}
				entry := gaterecord.Entry{Time: time.Now(), Session: sessionID, Instance: filepath.Base(found.Instance)}
				pending.Store(&entry)
				// The watchdog is the limit. A deadline here could end the
				// check first, with another message.
				doc, err := authcheck.Check(context.Background(), sessionID, found, points, config.Discover)
				if err != nil {
					return readError("%v", err)
				}
				pending.Store(recordCheck(entry, doc))
				if !jsonOut {
					fmt.Fprint(stdout, doc.Text())
					return nil
				}
				b, err := doc.MarshalJSON()
				if err != nil {
					return readError("encoding the answer: %v", err)
				}
				fmt.Fprintf(stdout, "%s\n", b)
				return nil
			})
			if e := pending.Load(); e != nil {
				if err != nil {
					// Nothing was printed, whatever the work has read since.
					e = &gaterecord.Entry{Time: e.Time, Session: e.Session, Instance: e.Instance,
						Kind: gaterecord.KindAnswer, State: gaterecord.StateUnknown}
				}
				appendGateRecord(*e)
			}
			return err
		},
	}
	cmd.Flags().StringVar(&sessionID, "session", "", "the session id to check (a lowercase UUID)")
	cmd.Flags().StringVarP(&dir, "dir", "C", "", "an absolute directory in the instance to check the session against")
	cmd.Flags().StringArrayVar(&points, "point", nil, "a decision point to answer, in any state (repeatable)")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "print the answer as one "+authority.CheckSchemaV1+" JSON document")
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, err error) error {
		return &exitCodeError{code: 2, err: err}
	})
	return cmd
}

// checkSession is the answer of `niwa authority check` for sessionID in the
// instance holding dir, without what the command adds about roles
// (authcheck.Answer). The session id is checked before any path is built
// from it.
func checkSession(sessionID, dir string, points []string) (authority.CheckDoc, error) {
	found, err := checkedInstance(sessionID, dir)
	if err != nil {
		return authority.CheckDoc{}, err
	}
	doc, err := authcheck.Answer(context.Background(), sessionID, found, points)
	if err != nil {
		return authority.CheckDoc{}, readError("%v", err)
	}
	return doc, nil
}

// checkedInstance checks the session id and dir, and returns the instance
// holding dir.
func checkedInstance(sessionID, dir string) (workspace.FoundInstance, error) {
	if !workspace.ValidSessionID(sessionID) {
		return workspace.FoundInstance{}, readError("invalid --session %s: a session id is a lowercase UUID", strconv.Quote(sessionID))
	}
	if err := checkAnchorDir(dir); err != nil {
		return workspace.FoundInstance{}, err
	}
	found, ok, err := workspace.FindInstance(dir)
	if err != nil {
		return workspace.FoundInstance{}, readError("finding the instance containing %s: %v", strconv.Quote(dir), err)
	}
	if !ok {
		return workspace.FoundInstance{}, readError("-C %s is in no instance of a niwa workspace", strconv.Quote(dir))
	}
	return found, nil
}

// unwrapExit drops the exit code from a loader's error, keeping its text.
func unwrapExit(err error) error {
	var ec *exitCodeError
	if errors.As(err, &ec) {
		return ec.err
	}
	return err
}
