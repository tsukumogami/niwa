package cli

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/tsukumogami/niwa/internal/workspace"
	"github.com/tsukumogami/niwa/internal/worktree"
)

// A numbered instance name is claimed with an exclusive mkdir
// (claimInstanceName), and the directory stays empty until Applier.CreateWith
// builds into it. A create killed in between leaves the empty directory
// behind (issue #1094). An empty directory looks the same whether its create
// was killed or has just claimed it, so emptiness never justifies removing
// one: that would let a later create take a running create's directory and
// the two would build one instance together, which the claim exists to
// prevent (issue #1030).
//
// So the claim records who made it. Right after the mkdir, the claimer writes
// workspace.InstanceClaimMarker into the directory with its PID, that PID's
// start time and the host name. A later numbered claim first looks for
// directories of the same workspace whose only entry is such a marker, and
// removes one only when the marker proves its claimer dead: written on this
// host, and the PID either names no process or names one that started at a
// different time (a recycled PID). Anything short of that proof leaves the
// directory alone: no marker (an older niwa's claim, or a create killed
// between the mkdir and the marker write), anything beside the marker, a
// marker that doesn't parse, another host's marker, or a PID that may still
// be the claimer.
//
// A live claimer's directory never passes: until its marker is written it has
// no marker, and once written the marker names a live process. CreateWith
// writes the .gitignore before it removes the marker, so the directory never
// sits marker-less and empty while its claimer runs.
//
// The check and the removal run under the directory's instance lock, the one
// destroy and reap take, and the check is made again once the lock is held.
// That keeps two creates reclaiming at once from acting on a stale read: the
// first removes the dead directory, a third create claims the name afresh,
// and the second, still holding its earlier verdict, would otherwise remove
// the new claim. While a dead directory exists no create's mkdir can take its
// name, so serializing the reclaimers is enough. A lock that can't be taken
// (held, unsupported, no home directory) leaves the directory for a later
// create.

// claimMarkerMax bounds how much of a marker file is read.
const claimMarkerMax = 4096

// claimMarker is the content of workspace.InstanceClaimMarker.
type claimMarker struct {
	PID       int    `json:"pid"`
	StartTime int64  `json:"start_time"`
	Host      string `json:"host"`
}

// claimHostname is the host name a marker records and is checked against. A
// seam so a test can write another host's marker.
var claimHostname = os.Hostname

// claimPIDStartTime reads a PID's start time for a marker and for the check.
// A seam so a test can make the start time unreadable.
var claimPIDStartTime = worktree.PIDStartTime

// writeClaimMarker records this process as the claimer of dir. A marker that
// can't be written is not an error: the claim stands, and without a marker
// the directory is never reclaimed, as before markers existed.
func writeClaimMarker(dir string) {
	pid := os.Getpid()
	start, err := claimPIDStartTime(pid)
	if err != nil {
		start = 0
	}
	host, err := claimHostname()
	if err != nil {
		host = ""
	}
	data, err := json.Marshal(claimMarker{PID: pid, StartTime: start, Host: host})
	if err != nil {
		return
	}
	_ = os.WriteFile(filepath.Join(dir, workspace.InstanceClaimMarker), data, 0o644)
}

// isNumberedInstanceName reports whether name is one claimInstanceName could
// have claimed for configName: the config name itself, or config-<n>.
func isNumberedInstanceName(configName, name string) bool {
	if name == configName {
		return true
	}
	n, ok := strings.CutPrefix(name, configName+"-")
	if !ok || n == "" {
		return false
	}
	for _, r := range n {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// reclaimDeadClaims removes the numbered instance directories of configName
// under workspaceRoot that a killed create left: each holds nothing but a
// claim marker that proves its claimer dead. It never removes anything else,
// and every failure leaves the directory as it is.
func reclaimDeadClaims(configName, workspaceRoot string) {
	entries, err := os.ReadDir(workspaceRoot)
	if err != nil {
		return
	}
	for _, e := range entries {
		if !e.IsDir() || !isNumberedInstanceName(configName, e.Name()) {
			continue
		}
		reclaimIfDeadClaim(filepath.Join(workspaceRoot, e.Name()))
	}
}

// reclaimIfDeadClaim removes dir when it is a dead claim, checking once
// without the lock (so a live claim costs no lock) and again under it.
func reclaimIfDeadClaim(dir string) bool {
	if !isDeadClaim(dir) {
		return false
	}
	release, err := tryInstanceLockFunc(dir, instanceLockHolder("create"))
	if err != nil {
		return false
	}
	if release != nil {
		defer release()
	}
	if !isDeadClaim(dir) {
		return false
	}
	if err := os.Remove(filepath.Join(dir, workspace.InstanceClaimMarker)); err != nil {
		return false
	}
	// os.Remove, never RemoveAll: a directory that gained an entry since the
	// check stays.
	return os.Remove(dir) == nil
}

// isDeadClaim reports whether dir holds exactly one entry, a regular claim
// marker file, whose claimer is proven dead.
func isDeadClaim(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		return false
	}
	if entries[0].Name() != workspace.InstanceClaimMarker || !entries[0].Type().IsRegular() {
		return false
	}
	m, ok := readClaimMarker(filepath.Join(dir, workspace.InstanceClaimMarker))
	if !ok {
		return false
	}
	host, err := claimHostname()
	if err != nil || host == "" || m.Host != host {
		return false
	}
	return claimerProvenDead(m.PID, m.StartTime)
}

// readClaimMarker reads and parses a marker file, refusing a symlink or
// anything but a regular file.
func readClaimMarker(path string) (claimMarker, bool) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return claimMarker{}, false
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() {
		return claimMarker{}, false
	}
	data, err := io.ReadAll(io.LimitReader(f, claimMarkerMax))
	if err != nil {
		return claimMarker{}, false
	}
	var m claimMarker
	if err := json.Unmarshal(data, &m); err != nil {
		return claimMarker{}, false
	}
	return m, true
}

// claimerProvenDead reports whether the process a marker names is known to be
// gone. Only two readings prove it: no process has the PID, or the process
// that has it started at a different time than the one recorded, so the PID
// was reused. A permission refusal, an unknown error, or a start time that
// can't be read proves nothing, and neither does a marker that recorded no
// start time.
func claimerProvenDead(pid int, startTime int64) bool {
	if pid <= 0 || startTime == 0 {
		return false
	}
	err := claimProcessSignal(pid)
	if errors.Is(err, os.ErrProcessDone) || errors.Is(err, syscall.ESRCH) {
		return true
	}
	current, serr := claimPIDStartTime(pid)
	if serr != nil {
		return false
	}
	return current != startTime
}

// claimProcessSignal sends signal 0 to pid, which tests for the process
// without touching it. A seam so a test can report a permission refusal.
var claimProcessSignal = func(pid int) error {
	proc, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	return proc.Signal(syscall.Signal(0))
}
