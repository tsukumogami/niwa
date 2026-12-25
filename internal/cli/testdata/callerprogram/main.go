// Command callerprogram stands in for the programs that call niwa without a
// terminal, such as a scheduled job or a desktop app. The caller tests build
// it and have it start their helper.
//
//	callerprogram run <command> [args...]
//	callerprogram background <status file> <command> [args...]
//
// run starts the command in a session of its own, so it has no controlling
// terminal, waits, and exits with its status. background starts a copy of
// itself that does the same once the program that started it has ended, and
// writes the command's output and status to the file.
package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"time"
)

func main() {
	if len(os.Args) < 3 {
		fail("usage: callerprogram run|background ...")
	}
	switch os.Args[1] {
	case "run":
		os.Exit(run(os.Stdout, os.Args[2:]))
	case "background":
		cmd := exec.Command(os.Args[0], append([]string{"after", strconv.Itoa(os.Getpid())}, os.Args[2:]...)...)
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if err := cmd.Start(); err != nil {
			fail(err.Error())
		}
	case "after":
		starter, err := strconv.Atoi(os.Args[2])
		if err != nil {
			fail(err.Error())
		}
		for os.Getppid() == starter {
			time.Sleep(5 * time.Millisecond)
		}
		var out bytes.Buffer
		status := run(&out, os.Args[4:])
		fmt.Fprintf(&out, "\nstatus %d\n", status)
		// Renamed into place, so a reader never sees part of it.
		tmp := os.Args[3] + ".tmp"
		if err := os.WriteFile(tmp, out.Bytes(), 0o600); err != nil {
			fail(err.Error())
		}
		if err := os.Rename(tmp, os.Args[3]); err != nil {
			fail(err.Error())
		}
	default:
		fail("unknown mode " + os.Args[1])
	}
}

func run(out io.Writer, args []string) int {
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Stdout, cmd.Stderr = out, out
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	err := cmd.Run()
	var exit *exec.ExitError
	switch {
	case errors.As(err, &exit):
		return exit.ExitCode()
	case err != nil:
		fmt.Fprintln(out, err)
		return 1
	}
	return 0
}

func fail(msg string) {
	fmt.Fprintln(os.Stderr, "callerprogram:", msg)
	os.Exit(2)
}
