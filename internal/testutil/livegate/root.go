package livegate

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// RootPrefix starts the name of every temp root a run creates.
const RootPrefix = "niwa-live-egress-"

// ownerFile is the owner marker's name inside a root.
const ownerFile = "owner.json"

// maxSocketPath is the longest supervisor socket path the run accepts. Unix
// socket paths stop near 104 bytes on macOS and 108 on Linux.
const maxSocketPath = 100

// socketReserve is how many bytes Claude Code's supervisor appends under
// CLAUDE_CODE_TMPDIR for its socket, with room to spare.
const socketReserve = 48

// Root is a run's temp root and the directories laid out under it.
type Root struct {
	Path string
}

// Owner is the owner marker a root holds: the creating process and its start
// time, so a later sweep can tell a dead owner from a reused pid.
type Owner struct {
	PID   int    `json:"pid"`
	Start string `json:"start"`
}

// The directories under a root.
func (r Root) Home() string      { return filepath.Join(r.Path, "home") }
func (r Root) Config() string    { return filepath.Join(r.Path, "config") }
func (r Root) ClaudeTmp() string { return filepath.Join(r.Path, "t") }
func (r Root) Tmp() string       { return filepath.Join(r.Path, "tmp") }
func (r Root) XDG() string       { return filepath.Join(r.Path, "xdg") }
func (r Root) Bin() string       { return filepath.Join(r.Path, "bin") }
func (r Root) Build() string     { return filepath.Join(r.Path, "build") }
func (r Root) Inst() string      { return filepath.Join(r.Path, "inst") }
func (r Root) Logs() string      { return filepath.Join(r.Path, "logs") }

// Contains reports whether p lies inside the root (or is the root).
func (r Root) Contains(p string) bool {
	if p == "" || !filepath.IsAbs(p) {
		return false
	}
	rel, err := filepath.Rel(r.Path, filepath.Clean(p))
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// NewRoot creates dir/niwa-live-egress-<8 hex> with mode 0700, writes its owner
// marker and lays out the run's directories. dir is a parameter so offline
// tests create roots in a private directory, never the real os.TempDir().
func NewRoot(dir string) (Root, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return Root{}, fmt.Errorf("resolving the temp dir: %w", err)
	}
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return Root{}, fmt.Errorf("naming the temp root: %w", err)
	}
	r := Root{Path: filepath.Join(abs, RootPrefix+hex.EncodeToString(b[:]))}
	if n := len(r.ClaudeTmp()) + socketReserve; n > maxSocketPath {
		return Root{}, fmt.Errorf("inconclusive: the supervisor socket path under %s could reach %d bytes, over the %d-byte limit; set TMPDIR to a shorter directory", r.ClaudeTmp(), n, maxSocketPath)
	}
	if err := os.Mkdir(r.Path, 0o700); err != nil {
		return Root{}, fmt.Errorf("creating the temp root: %w", err)
	}
	owner := Owner{PID: os.Getpid(), Start: processStart(os.Getpid())}
	data, err := json.Marshal(owner)
	if err == nil {
		err = os.WriteFile(filepath.Join(r.Path, ownerFile), data, 0o600)
	}
	if err != nil {
		_ = os.RemoveAll(r.Path)
		return Root{}, fmt.Errorf("writing the owner marker: %w", err)
	}
	for _, d := range []string{r.Home(), r.Config(), r.ClaudeTmp(), r.Tmp(), r.XDG(), r.Bin(), r.Build(), r.Inst(), r.Logs()} {
		if err := os.Mkdir(d, 0o700); err != nil {
			_ = os.RemoveAll(r.Path)
			return Root{}, fmt.Errorf("laying out the temp root: %w", err)
		}
	}
	return r, nil
}

// processStart returns pid's start time as ps reports it, in startText's form,
// or "" when it can't be read. A pid reused by a later process has a different
// start time.
func processStart(pid int) string {
	out, err := psCommand("-o", "lstart=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return ""
	}
	return startText(string(out))
}

// startText is a start time with one space between its fields. ps pads a
// one-digit day with a second one.
func startText(s string) string { return strings.Join(strings.Fields(s), " ") }

// Sweep removes the temp roots a killed run left in dir, after stopping
// every process still under each. A root is stale only when its name has
// RootPrefix, it is a directory (not a symlink) the current user owns, and
// its readable owner marker names a process that is gone: no process with
// that pid, or one with a different start time. Anything else, a live
// root, a directory without a readable marker or any other name, is left
// alone. dir is a parameter so offline tests sweep a private directory,
// never the real os.TempDir(). It returns the roots it removed and one
// message per root it couldn't remove.
func Sweep(dir string) (removed []string, problems []string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, []string{fmt.Sprintf("reading %s to sweep stale roots: %v", dir, err)}
	}
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), RootPrefix) {
			continue
		}
		path := filepath.Join(dir, e.Name())
		fi, err := os.Lstat(path)
		if err != nil || !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 || !ownedByMe(fi) {
			continue
		}
		b, err := os.ReadFile(filepath.Join(path, ownerFile))
		if err != nil {
			continue
		}
		var o Owner
		if json.Unmarshal(b, &o) != nil || o.PID <= 0 {
			continue
		}
		if now := processStart(o.PID); now != "" && (o.Start == "" || now == startText(o.Start)) {
			continue // the owner is still running, or can't be told from a reused pid
		}
		procs, err := Under(path)
		if err != nil {
			problems = append(problems, fmt.Sprintf("stale root %s left in place: %v", path, err))
			continue
		}
		Stop(procs)
		if err := os.RemoveAll(path); err != nil {
			problems = append(problems, fmt.Sprintf("removing stale root %s: %v", path, err))
			continue
		}
		removed = append(removed, path)
	}
	return removed, problems
}
