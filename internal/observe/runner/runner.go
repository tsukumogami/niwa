// Package runner is the session watcher's only way to reach the runner
// (Claude Code): a read-only interface with two methods, and the exec wrapper
// behind it.
//
// The wrapper runs claude with exactly two argument vectors, the session
// listing and the version query, and refuses every other one before any
// process is created. Nothing else in the watcher may start a program, which
// internal/observe's import test holds it to, so this file is the one place a
// reviewer reads to see what the watcher can make the runner do.
package runner

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode"
)

// Reader is everything the watcher may ask of the runner.
type Reader interface {
	// List reads every session the runner knows about, finished ones
	// included.
	List(ctx context.Context) (Listing, error)
	// Version reads the runner's own version line.
	Version(ctx context.Context) (string, error)
}

// The two argument vectors the wrapper runs. They are the whole list: a third
// one is a change a reviewer has to see here.
var (
	listArgs    = []string{"agents", "--json", "--all"}
	versionArgs = []string{"--version"}
)

const (
	// callTimeout bounds each runner call, so a hung runner can't stall a
	// pass. The listing takes well under a second on a busy host.
	callTimeout = 30 * time.Second

	// maxOutput bounds what a call's standard output may hold. A listing of a
	// few hundred rows is tens of kilobytes; anything past this is not a
	// listing the watcher will decode.
	maxOutput = 8 << 20

	// maxVersion bounds the version line kept for the record.
	maxVersion = 128

	// waitDelay bounds how long a call waits, once the runner has exited or
	// been stopped, for anything it left holding its output.
	waitDelay = 2 * time.Second
)

// currentUID is the uid the runner binary may belong to besides root. A
// package variable so a test can check the ownership refusal without a
// second account.
var currentUID = os.Getuid

// Exec is the exec-backed Reader. Its zero value is unusable; New makes one.
type Exec struct {
	path string
	dir  string
}

// New resolves claude from pathEnv (see Resolve) and returns a Reader that
// runs it from dir, the watcher's own directory, so no project's settings
// apply to the call and the call's working directory is never inside an
// instance.
func New(pathEnv, dir string) (*Exec, error) {
	if !filepath.IsAbs(dir) {
		return nil, fmt.Errorf("the runner's working directory %q is not absolute", dir)
	}
	path, err := Resolve(pathEnv)
	if err != nil {
		return nil, err
	}
	return &Exec{path: path, dir: dir}, nil
}

// Path is the resolved runner binary every call runs, for the pass line.
func (e *Exec) Path() string { return e.path }

// List runs `claude agents --json --all` and decodes it strictly.
func (e *Exec) List(ctx context.Context) (Listing, error) {
	out, err := e.run(ctx, listArgs...)
	if err != nil {
		return Listing{}, err
	}
	return DecodeListing(out)
}

// Version runs `claude --version` and returns its first line, trimmed, with
// control characters dropped and its length capped.
func (e *Exec) Version(ctx context.Context) (string, error) {
	out, err := e.run(ctx, versionArgs...)
	if err != nil {
		return "", err
	}
	return versionLine(out)
}

// allowed reports whether args is one of the two argument vectors the wrapper
// runs.
func allowed(args []string) bool {
	return slices.Equal(args, listArgs) || slices.Equal(args, versionArgs)
}

// run is the wrapper's single exec. It refuses every argument vector but the
// two allowed ones before anything is started. The call runs from the
// watcher's directory with stdin and stderr on the null device, the
// watcher's own environment (already the allowlist its spawner gave it), and
// a timeout; its output is capped, and a call whose output passes the cap is
// stopped and fails.
func (e *Exec) run(ctx context.Context, args ...string) ([]byte, error) {
	if !allowed(args) {
		return nil, fmt.Errorf("the session watcher runs the runner only as %q or %q, not %q",
			strings.Join(listArgs, " "), strings.Join(versionArgs, " "), strings.Join(args, " "))
	}
	if e == nil || e.path == "" {
		return nil, errors.New("no runner binary was resolved")
	}
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, e.path, args...)
	cmd.Dir = e.dir
	cmd.Env = os.Environ()
	cmd.WaitDelay = waitDelay
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("claude %s: %w", strings.Join(args, " "), err)
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("claude %s: %w", strings.Join(args, " "), err)
	}
	out, readErr := io.ReadAll(io.LimitReader(stdout, maxOutput+1))
	tooLong := len(out) > maxOutput
	if tooLong {
		// Ending the context stops the call; the rest of its output is
		// discarded rather than read.
		cancel()
		_, _ = io.Copy(io.Discard, stdout)
	}
	waitErr := cmd.Wait()
	switch {
	case tooLong:
		return nil, fmt.Errorf("claude %s printed more than %d bytes", strings.Join(args, " "), maxOutput)
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return nil, fmt.Errorf("claude %s timed out after %s", strings.Join(args, " "), callTimeout)
	case ctx.Err() != nil:
		return nil, fmt.Errorf("claude %s was stopped: %w", strings.Join(args, " "), ctx.Err())
	case readErr != nil:
		return nil, fmt.Errorf("claude %s: reading its output: %w", strings.Join(args, " "), readErr)
	case waitErr != nil:
		return nil, fmt.Errorf("claude %s: %w", strings.Join(args, " "), waitErr)
	}
	return out, nil
}

// versionLine is the first line of a version query's output, trimmed, with
// control and format characters dropped and capped at maxVersion bytes.
func versionLine(out []byte) (string, error) {
	line, _, _ := strings.Cut(string(out), "\n")
	line = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, strings.ToValidUTF8(line, ""))
	line = strings.TrimSpace(line)
	if len(line) > maxVersion {
		line = strings.ToValidUTF8(line[:maxVersion], "")
	}
	if line == "" {
		return "", errors.New("claude --version printed no version")
	}
	return line, nil
}

// Resolve finds the runner binary on pathEnv the way the watcher may trust
// it: only absolute PATH entries are searched, so a relative entry can't make
// the answer depend on whichever directory a command started in; the first
// executable regular file named claude wins, with its symlinks resolved; and
// that file must be owned by the current user or root and writable by no one
// else. A first match that fails those checks is refused rather than passed
// over, so the watcher never runs a different claude than the person's shell
// would.
func Resolve(pathEnv string) (string, error) {
	for _, dir := range filepath.SplitList(pathEnv) {
		if dir == "" || !filepath.IsAbs(dir) {
			continue
		}
		candidate := filepath.Join(dir, "claude")
		if _, err := os.Lstat(candidate); err != nil {
			continue
		}
		resolved, err := filepath.EvalSymlinks(candidate)
		if err != nil {
			continue
		}
		info, err := os.Stat(resolved)
		if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 {
			// Not a program, as exec.LookPath would also pass it over.
			continue
		}
		if err := trusted(resolved, info); err != nil {
			return "", err
		}
		return resolved, nil
	}
	return "", fmt.Errorf("no claude on the PATH the session watcher was given (%w)", exec.ErrNotFound)
}

// trusted refuses a runner binary someone other than the user or root could
// have written.
func trusted(path string, info os.FileInfo) error {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("can't read the owner of %s", path)
	}
	if uid := int(st.Uid); uid != currentUID() && uid != 0 {
		return fmt.Errorf("%s is owned by another user", path)
	}
	if info.Mode().Perm()&0o022 != 0 {
		return fmt.Errorf("%s is writable by its group or by others (mode %04o)", path, info.Mode().Perm())
	}
	return nil
}

// Unavailable is a Reader whose every call fails with err. The watcher runs
// with it when no runner binary could be resolved, so each pass still
// records the listing as unreadable rather than recording nothing.
func Unavailable(err error) Reader { return unavailable{err: err} }

type unavailable struct{ err error }

func (u unavailable) List(context.Context) (Listing, error)   { return Listing{}, u.err }
func (u unavailable) Version(context.Context) (string, error) { return "", u.err }

// The kinds of fault a failed listing is logged under, the session listing
// and the process listing alike: the watcher logs each kind once per
// lifetime rather than once per pass.
const (
	// FaultMissing: the program that lists, or a file it reads (such as
	// /proc/stat), can't be found.
	FaultMissing = "missing"
	// FaultDenied: the listing was refused permission.
	FaultDenied = "denied"
	// FaultFailed: any other failure.
	FaultFailed = "failed"
)

// FaultKind is the kind of fault err is, or "" for no error. It reads the
// error's chain only, never its text.
func FaultKind(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, exec.ErrNotFound), errors.Is(err, fs.ErrNotExist):
		return FaultMissing
	case errors.Is(err, fs.ErrPermission):
		return FaultDenied
	default:
		return FaultFailed
	}
}
