package sources

import (
	"bytes"
	"errors"
	"io/fs"
	"path/filepath"
	"regexp"
	"time"
)

// DaemonEvent is what the runner's daemon log last says about one job.
type DaemonEvent string

const (
	// DaemonNone is the zero value: the log names the job in no line the
	// reader keeps, or the log doesn't exist.
	DaemonNone DaemonEvent = ""
	// DaemonRunning: the log's last word on the job is a claim or a spawn,
	// with no settle after it, so the daemon still counts the job as
	// running.
	DaemonRunning DaemonEvent = "running"
	// DaemonDone: the job settled done, with no retire before it.
	DaemonDone DaemonEvent = "done"
	// DaemonKilled: the job settled killed. The daemon settles a job killed
	// whenever it kills the job's process, which it does to a job that
	// ended its task as well as to one stopped mid-task.
	DaemonKilled DaemonEvent = "killed"
	// DaemonCrashed: the job settled crashed.
	DaemonCrashed DaemonEvent = "crashed"
	// DaemonRetiring: the daemon retired the job and hasn't settled it
	// since.
	DaemonRetiring DaemonEvent = "retiring"
	// DaemonRetired: the daemon retired the job, then settled it done.
	DaemonRetired DaemonEvent = "retired"
	// DaemonUnknownSettle: the job settled with a reason the reader doesn't
	// know.
	DaemonUnknownSettle DaemonEvent = "unknown-settle"
	// DaemonUnreadable: the log exists but couldn't be read.
	DaemonUnreadable DaemonEvent = "unreadable"
)

const (
	// DaemonLogBytes is how much of the daemon log's end a pass reads. The
	// log grows by a line or two per job event: one developer host's whole
	// log was 1.26 MB after four and a half months, so this much holds well
	// over a year, and a stopped job's settle is among the newest lines.
	DaemonLogBytes = 4 << 20

	// daemonLineMax bounds one log line. A real line is under two hundred
	// bytes; a longer one is passed over, never half-read.
	daemonLineMax = 4 << 10
)

// DaemonJob is what the daemon log says about one job: the last thing it says,
// and when it last gave the job a process.
type DaemonJob struct {
	Event DaemonEvent
	// Claimed is the time on the job's last claim or spawn line. It is zero
	// when the part of the log read holds none, or its time doesn't parse.
	Claimed time.Time
	// SettledAt is the time on the job's last settle line, whatever that
	// settle said. It is zero when the part of the log read holds none, or
	// its time doesn't parse.
	SettledAt time.Time
	// OpenEnd is an end of the job since its last claim or spawn line, or
	// since the start of the part of the log read when that holds none, that
	// could be somebody's stop: DaemonKilled when it settled killed at any
	// point, else the last of DaemonUnknownSettle and DaemonDone, else empty.
	// A later settle or retire changes Event and leaves this set, so such an
	// end isn't lost behind a retirement or a crash.
	OpenEnd DaemonEvent
}

// end records that the job ended with event.
func (j *DaemonJob) end(event DaemonEvent) {
	j.Event = event
	switch event {
	case DaemonKilled:
		j.OpenEnd = event
	case DaemonUnknownSettle, DaemonDone:
		if j.OpenEnd != DaemonKilled {
			j.OpenEnd = event
		}
	}
}

// daemonLine matches the lines the reader keeps: a job's claim, spawn,
// retire or settle, with the line's time, the job's id and the rest of the
// line.
var daemonLine = regexp.MustCompile(`^\[([^\]]*)\] \[bg\] bg (claimed-spare|spawned|retire|settled) ([0-9a-f]{8})(.*)$`)

// settleReason and retireReason read the rest of a settle or retire line.
var (
	settleReason = regexp.MustCompile(`^ \(([a-z-]+)\)`)
	retireReason = regexp.MustCompile(`^: ([a-z-]+)`)
)

// retireAfterSettle is the retire reason the daemon gives when it retires a
// job that has already settled: housekeeping after the job's end, which
// leaves what the settle said standing.
const retireAfterSettle = "settled"

// ReadDaemonJobs reads the last DaemonLogBytes of the runner's daemon log
// at path and returns, for each job in jobs that the log names, the last
// thing it says about that job, when it last claimed or spawned it, when it
// last settled it and which end since then could be somebody's stop. Lines
// naming any other job are passed over and nothing of them is kept.
//
// A log that doesn't exist names no job, so the result is empty and the
// error nil. A log that exists but isn't a regular file the user owns,
// opened without following a symlink or blocking, is an error, and the
// caller reads every job's event as DaemonUnreadable.
//
// A job's lines fold in order: a claim or spawn makes it running; a settle
// makes it done, killed, crashed or an unknown settle, except that a done
// settle after a retire makes it retired; a retire makes it retiring, unless
// the retire's reason says the job had already settled, which leaves the
// settle standing.
func ReadDaemonJobs(path string, jobs map[string]bool) (map[string]DaemonJob, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, errors.New("the daemon log path is not absolute and clean")
	}
	tail, err := readTail(path, DaemonLogBytes, "the daemon log")
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]DaemonJob{}, nil
	}
	if err != nil {
		return nil, err
	}
	return daemonJobs(tail, jobs), nil
}

// daemonJobs folds a tail's lines: see ReadDaemonJobs.
func daemonJobs(tail []byte, jobs map[string]bool) map[string]DaemonJob {
	out := map[string]DaemonJob{}
	for _, line := range bytes.Split(tail, []byte("\n")) {
		if len(line) > daemonLineMax {
			continue
		}
		m := daemonLine.FindSubmatch(line)
		if m == nil || !jobs[string(m[3])] {
			continue
		}
		id, rest := string(m[3]), m[4]
		job := out[id]
		switch string(m[2]) {
		case "claimed-spare", "spawned":
			// A time that doesn't parse leaves the zero time, not an earlier
			// claim's.
			claimed, _ := time.Parse(time.RFC3339Nano, string(m[1]))
			job.Event, job.Claimed = DaemonRunning, claimed
			job.OpenEnd = DaemonNone
		case "retire":
			r := retireReason.FindSubmatch(rest)
			if r != nil && string(r[1]) == retireAfterSettle {
				continue
			}
			job.Event = DaemonRetiring
		case "settled":
			job.end(settled(job.Event, settleReason.FindSubmatch(rest)))
			job.SettledAt, _ = time.Parse(time.RFC3339Nano, string(m[1]))
		}
		out[id] = job
	}
	return out
}

// settled is a job's event after a settle line, given its event before.
func settled(prev DaemonEvent, reason [][]byte) DaemonEvent {
	if reason == nil {
		return DaemonUnknownSettle
	}
	switch string(reason[1]) {
	case "done":
		if prev == DaemonRetiring {
			return DaemonRetired
		}
		return DaemonDone
	case "killed":
		return DaemonKilled
	case "crashed":
		return DaemonCrashed
	default:
		return DaemonUnknownSettle
	}
}
