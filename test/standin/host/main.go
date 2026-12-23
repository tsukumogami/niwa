// Command host is a stand-in for a program that holds a Claude Code session as
// its own child process. It starts one child, passes it messages over the
// stream protocol, ends it, and reports how it ended. The child's command is
// an argument, so the scripted child beside this program and a real
// `claude -p` run through the same code.
//
// It is a test program: it registers nothing with niwa and writes no file.
// See ../README.md.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"
)

// report is the host's last line on standard output.
type report struct {
	Type      string        `json:"type"` // always "standin_report"
	Pid       int           `json:"pid"`  // the child's process id and process group
	Replies   int           `json:"replies"`
	Interrupt *interruption `json:"interrupt,omitempty"`
	EndedBy   string        `json:"ended_by"` // see Child.End
	Exit      string        `json:"exit"`     // see Child.Exit
	Error     string        `json:"error,omitempty"`
}

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

func run(args []string, stdout, stderr io.Writer) int {
	var messages []string
	flags := flag.NewFlagSet("host", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() {
		fmt.Fprintln(stderr, "usage: host [flags] -- command [arg...]")
		flags.PrintDefaults()
	}
	flags.Func("message", "text of one user message; repeat it for more turns", func(s string) error {
		messages = append(messages, s)
		return nil
	})
	interrupt := flags.Int("interrupt", 0, "interrupt the turn of this message, counting from 1; 0 interrupts none")
	interruptAfter := flags.Duration("interrupt-after", time.Second, "how long that turn runs before it is interrupted")
	timeout := flags.Duration("timeout", 2*time.Minute, "longest wait for each turn to end")
	wait := flags.Duration("wait", 2*time.Second, "wait after closing the child's input, and again after SIGTERM")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if flags.NArg() == 0 {
		flags.Usage()
		return 2
	}
	if *interrupt < 0 || *interrupt > len(messages) {
		fmt.Fprintf(stderr, "host: --interrupt %d: not one of the %d messages\n", *interrupt, len(messages))
		return 2
	}

	// The child is in its own process group, so a Ctrl-C reaches only the
	// host. Each of these ends the turn, and the child is then ended as usual.
	ctx, stop := signal.NotifyContext(context.Background(),
		os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	// Without this, a write to a closed standard output kills the host before
	// it has ended the child. Being notified turns that into a write error;
	// ignoring the signal would too, but the child would inherit that.
	signal.Notify(make(chan os.Signal, 1), syscall.SIGPIPE)

	child, err := Start(flags.Args(), stdout)
	if err != nil {
		fmt.Fprintln(stderr, "host: start the child:", err)
		return 1
	}
	rep := report{Type: "standin_report", Pid: child.Pid()}
	var failure error
	for i, text := range messages {
		uuid := "" // sent only by a run that interrupts, which has two results to tell apart
		if *interrupt > 0 {
			uuid = newUUID()
		}
		turnCtx, cancel := context.WithTimeout(ctx, *timeout)
		t, err := child.Send(turnCtx, uuid, text)
		switch {
		case err != nil:
		case i+1 == *interrupt:
			var in interruption
			in, err = child.Interrupt(turnCtx, t, *interruptAfter)
			in.Message = *interrupt
			rep.Interrupt = &in
		default:
			var res event
			if res, err = child.Wait(turnCtx, t); err == nil {
				err = res.err()
			}
			if err == nil {
				rep.Replies++
			}
		}
		cancel()
		if err != nil {
			failure = err
			break
		}
	}

	endedBy, err := child.End(*wait)
	if err != nil {
		failure = err // a process left behind matters more than a lost turn
	}
	rep.EndedBy, rep.Exit = endedBy, child.Exit()
	if failure != nil {
		rep.Error = failure.Error()
	}
	if err := json.NewEncoder(stdout).Encode(rep); err != nil || failure != nil {
		return 1
	}
	return 0
}
