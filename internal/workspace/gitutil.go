package workspace

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os/exec"
	"strings"

	"github.com/tsukumogami/niwa/internal/childoutput"
	"github.com/tsukumogami/niwa/internal/secret"
)

// stripEscapes is childoutput.StripEscapes. A reporter's line is stripped before
// it is printed, for the reasons given there.
func stripEscapes(s string) string { return childoutput.StripEscapes(s) }

// isGitErrorLine reports whether line is a git diagnostic that warrants a
// warning. It trims leading whitespace before checking the prefix so
// indented diagnostic lines are also matched.
func isGitErrorLine(line string) bool {
	trimmed := strings.TrimLeft(line, " \t")
	return strings.HasPrefix(trimmed, "fatal:") ||
		strings.HasPrefix(trimmed, "error:") ||
		strings.HasPrefix(trimmed, "warning:")
}

// runGitWithReporter runs cmd and routes its combined stdout+stderr through r.
// Lines that begin with a git diagnostic prefix ("fatal:", "error:",
// "warning:") are routed through r.Warn; all other lines are discarded.
// Discarding non-diagnostic lines keeps output clean: niwa emits its own
// curated completion messages ("cloned X", "synced X") so git's internal
// progress lines ("Cloning into '...'", "Already up to date.") are noise.
// ANSI and OSC escape sequences are stripped unconditionally before routing, and
// credentials are taken out as childoutput.Scrub says.
//
// When cmd.Run() fails and at least one error-classified line was captured,
// the returned error embeds those lines instead of the generic "exit status N"
// message. Code that decides something by git's words reads the error with
// childoutput.Text, which has the same lines as git printed them.
//
// Goroutine lifecycle:
//   - defer pw.Close() is placed immediately after io.Pipe() so the write
//     end is closed even on panic or early return.
//   - pr.Close() is called inside the goroutine after the scanner loop exits
//     to prevent the git process from blocking on a write if the scanner
//     exits early (e.g., due to a token-too-long condition).
func runGitWithReporter(ctx context.Context, r *Reporter, cmd *exec.Cmd) error {
	pr, pw := io.Pipe()
	defer pw.Close()

	out := childoutput.NewWriter(ctx, pw)
	var said gitErrorLines
	both := io.MultiWriter(&said, out)
	cmd.Stdout = both
	cmd.Stderr = both

	var errorLines []string
	done := make(chan struct{})
	go func() {
		defer close(done)
		scanner := bufio.NewScanner(pr)
		for scanner.Scan() {
			line := childoutput.DropLogins(stripEscapes(scanner.Text()))
			if isGitErrorLine(line) {
				r.Warn("%s", line)
				errorLines = append(errorLines, line)
			}
			// non-diagnostic git lines (e.g. "Cloning into '...'") are discarded;
			// niwa emits its own completion messages.
		}
		pr.Close()
	}()

	runErr := cmd.Run()
	out.Close()
	pw.Close()
	<-done

	if runErr != nil && len(errorLines) > 0 {
		runErr = fmt.Errorf("%w\n%s", runErr, strings.Join(errorLines, "\n"))
	}
	return childoutput.Said(runErr, said.String())
}

// gitErrorLines is a writer that keeps the lines isGitErrorLine picks.
type gitErrorLines struct {
	lines []string
	part  string // the line that has no end yet
}

// Write implements io.Writer. It never fails.
func (g *gitErrorLines) Write(p []byte) (int, error) {
	lines := strings.Split(g.part+string(p), "\n")
	g.part = lines[len(lines)-1]
	for _, line := range lines[:len(lines)-1] {
		g.keep(line)
	}
	return len(p), nil
}

func (g *gitErrorLines) keep(line string) {
	if line = stripEscapes(line); isGitErrorLine(line) {
		g.lines = append(g.lines, line)
	}
}

// String returns the lines, once all is written.
func (g *gitErrorLines) String() string {
	g.keep(g.part)
	g.part = ""
	return strings.Join(g.lines, "\n")
}

// runGit is runGitWithReporter, unless ctx asks for a child's output apart
// from its message (childoutput.Apart): then nothing git prints reaches r, and
// the error is a *childoutput.Failure.
func runGit(ctx context.Context, step string, r *Reporter, cmd *exec.Cmd) error {
	if !childoutput.IsApart(ctx) {
		return runGitWithReporter(ctx, r, cmd)
	}
	var out childoutput.Tail
	err := runApart(cmd, &out)
	if err == nil {
		return nil
	}
	return childoutput.Error(ctx, childoutput.Child{Step: step, Program: "git", Err: err, Output: out.String()}, err)
}

// runApart runs cmd with everything it prints going to out.
func runApart(cmd *exec.Cmd, out *childoutput.Tail) error {
	cmd.Stdout, cmd.Stderr = out, out
	return cmd.Run()
}

// maxCmdLineLen is the largest single line runCmdWithReporter will read, 1 MB.
// bufio.Scanner's 64 KB default is far too small here: exceeding it ends the
// scan, which closes the pipe, SIGPIPEs the subprocess, and loses every line
// from that point on — so one long blob would turn into a broken pipe with no
// output at all, the exact failure this helper exists to prevent.
const maxCmdLineLen = 1 << 20

// runCmdWithReporter runs cmd and routes its combined stdout+stderr through
// r.Log, one permanent line per line of output, each carrying prefix. Escape
// sequences and control bytes are stripped, and credentials are taken out as
// childoutput.Scrub says, red being the redactor it asks. red may be nil.
//
// Unlike runGitWithReporter there is no line classifier: a setup script's
// output format is not predictable, so every line is passed through. Because
// the routing is Log rather than Status, output is durable in both run modes —
// visible under a spinner on a TTY and equally present in a piped or CI log.
// On a TTY the spinner is torn down once per command rather than once per
// line, since Log stops it and the next Status call restarts it.
func runCmdWithReporter(r *Reporter, cmd *exec.Cmd, prefix string, red *secret.Redactor) error {
	pr, pw := io.Pipe()
	defer pw.Close()

	out := childoutput.NewWriter(secret.WithRedactor(context.Background(), red), pw)
	cmd.Stdout = out
	cmd.Stderr = out

	done := make(chan struct{})
	go func() {
		defer close(done)
		scanner := bufio.NewScanner(pr)
		scanner.Buffer(make([]byte, 0, bufio.MaxScanTokenSize), maxCmdLineLen)
		for scanner.Scan() {
			// The credentials are out already: out sees through an escape
			// sequence or a line break inside one, which a search of
			// single stripped lines can't. A URL's login goes after the
			// strip, which can put the URL together. The prefix is
			// niwa's own text and comes last, since a carriage return in
			// the script's output would otherwise erase it.
			r.Log("%s%s", prefix, childoutput.DropLogins(stripEscapes(scanner.Text())))
		}
		if err := scanner.Err(); err != nil {
			// Surfaced rather than dropped: silently ending the scan is
			// how output goes missing without anyone noticing.
			r.Warn("%sreading output failed: %v", prefix, err)
		}
		pr.Close()
	}()

	runErr := cmd.Run()
	out.Close()
	pw.Close()
	<-done

	return runErr
}
