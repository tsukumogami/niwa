// Command niwa-consumer is a program outside niwa's module that uses the
// niwa library. With no flag it prints the sessions of the registered
// workspaces as the JSON document niwa sessions --json prints. With -verdict
// it prints an instance's removal verdict as niwa reap --verdict-only --json
// does, and with -lock it takes an instance's lock first. With -authority it
// prints what a session holds as niwa authority check --json does, with
// -launches a workspace's launch records, with -gate-record a session's guarded
// steps as niwa gate record --json does, and with -standing who is running it.
// With -prepare it creates an instance for a session, with -program and -copy it
// registers -session there too, with -start it also composes the session's launch,
// starts it and confirms that niwa's hooks ran in it, and with -end it ends that hold.
//
// niwa's compatibility check builds the copy of it the last release holds
// against the code that is about to be released. A change here never makes
// up for a name the library drops.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/tsukumogami/niwa"
)

// exitHeld is the exit status when another holder has the lock. Any other
// failure exits 1.
const exitHeld = 3

func main() {
	var o options
	flag.StringVar(&o.workspace, "workspace", "", "list only the workspace registered with this root")
	flag.StringVar(&o.verdict, "verdict", "", "print the removal verdict of the instance with this root")
	flag.StringVar(&o.lock, "lock", "", "hold the lock of the instance with this root meanwhile")
	flag.StringVar(&o.holder, "holder", "consumer", "the name to hold the lock under")
	flag.BoolVar(&o.hold, "hold", false, "with -lock, keep the lock until standard input ends")
	flag.StringVar(&o.authority, "authority", "", "print what -session holds in the instance with this root")
	flag.StringVar(&o.session, "session", "", "with -authority, -program or -end, the session's id")
	flag.Func("point", "with -authority, a decision point to answer (repeatable)", func(p string) error {
		o.points = append(o.points, p)
		return nil
	})
	flag.StringVar(&o.launches, "launches", "", "print the launch records of the workspace with this root")
	flag.StringVar(&o.record, "gate-record", "", "print what niwa's gate decided and the authority check answered about the session with this id")
	flag.StringVar(&o.claim, "standing", "", "print who is running this program, narrowed by a claim of `none`, person, agent or unknown; -workspace names the workspace")
	flag.StringVar(&o.prepare, "prepare", "", "create the instance this JSON file describes and print it")
	flag.StringVar(&o.program, "program", "", "with -prepare or -end, the name of the program that holds -session")
	flag.StringVar(&o.copyID, "copy", "", "with -program, which copy of the program it is")
	flag.BoolVar(&o.start, "start", false, "with -program, start the session and print what was started")
	flag.StringVar(&o.ready, "ready", "", "with -start, a line the session's process prints once its start hooks are over")
	flag.StringVar(&o.end, "end", "", "end the hold on the instance with this root")
	flag.StringVar(&o.fields, "fields", "", "write the fields of the verdict, the authority or the gate record to this file, one per line")
	flag.StringVar(&o.warnings, "warnings", "", "write the answer's warnings to this file, one per line")
	flag.Parse()
	err := o.run()
	var held *niwa.LockHeldError
	var failed *niwa.Error
	switch {
	case err == nil:
	case errors.Is(err, niwa.ErrLockHeld) && errors.As(err, &held):
		fmt.Fprintln(os.Stderr, held.Holder)
		os.Exit(exitHeld)
	case errors.Is(err, niwa.ErrLockUnsupported):
		fmt.Fprintf(os.Stderr, "unsupported: %v\n", err)
		os.Exit(1)
	case errors.As(err, &failed):
		fmt.Fprintf(os.Stderr, "%s: %v\n", failed.Reason, err)
		os.Exit(1)
	default:
		fmt.Fprintf(os.Stderr, "failed: %v\n", err)
		os.Exit(1)
	}
}

type options struct {
	workspace, verdict, lock, holder, fields, warnings string
	authority, session, launches, record, claim        string
	prepare, program, copyID, end, ready               string
	points                                             []string
	hold, start                                        bool
}

func (o options) run() error {
	var lock *niwa.InstanceLock
	if o.lock != "" {
		var err error
		if lock, err = niwa.LockInstance(o.lock, o.holder); err != nil {
			return err
		}
		defer lock.Release()
	}
	switch {
	case o.verdict != "":
		if err := o.judge(lock); err != nil {
			return err
		}
	case o.authority != "":
		return o.held()
	case o.launches != "":
		return o.launched()
	case o.record != "":
		return o.steps()
	case o.claim != "":
		return o.who()
	case o.prepare != "":
		return o.prepared()
	case o.end != "":
		return niwa.EndHold(context.Background(), niwa.EndHoldOptions{InstancePath: o.end, SessionID: o.session, Holder: o.holds()})
	case o.lock == "":
		return o.list()
	}
	if o.hold {
		fmt.Println("locked")
		if _, err := io.Copy(io.Discard, os.Stdin); err != nil {
			return err
		}
	}
	return nil
}

func (o options) judge(lock *niwa.InstanceLock) error {
	v, err := niwa.RemovalVerdict(context.Background(), o.verdict, niwa.VerdictOptions{Lock: lock})
	if err != nil {
		return err
	}
	lines := []string{
		"instance " + v.Instance,
		"verdict " + v.Verdict,
		fmt.Sprintf("reached %t", v.Reached),
		"answer " + answer(v.RemovalAnswer),
		fmt.Sprintf("gone %t", v.Gone),
		"out of time " + v.OutOfTime,
	}
	for _, r := range v.Reasons {
		lines = append(lines, fmt.Sprintf("reason %s %s: %s", r.Check, answer(r.Answer), r.Evidence))
	}
	if err := writeLines(o.fields, lines); err != nil {
		return err
	}
	if err := writeLines(o.warnings, v.Warnings); err != nil {
		return err
	}
	return v.WriteJSON(os.Stdout)
}

// answer is a as this program understands it.
func answer(a string) string {
	switch a {
	case niwa.AnswerRemoved, niwa.AnswerHeld, niwa.AnswerCouldNotCheck:
		return a
	}
	return "unknown to this program: " + a
}

func (o options) list() error {
	l, err := niwa.ListSessions(context.Background(), niwa.SessionsOptions{Workspace: o.workspace})
	if err != nil {
		return err
	}
	if err := writeLines(o.warnings, l.Warnings); err != nil {
		return err
	}
	return l.WriteJSON(os.Stdout)
}

// writeLines writes lines to file, when one is named.
func writeLines(file string, lines []string) error {
	if file == "" {
		return nil
	}
	var text strings.Builder
	for _, line := range lines {
		fmt.Fprintln(&text, line)
	}
	return os.WriteFile(file, []byte(text.String()), 0o600)
}
