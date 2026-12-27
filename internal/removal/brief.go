package removal

import (
	"time"

	"golang.org/x/sys/unix"
)

// The handoff brief: the brief member of a unit's keep record, carrying the
// time the brief was written. niwa reads it only on the keeping side. A file
// changed after the brief was written can't be in it, so the freshness test
// names each such file as newer than the brief, and the unit keeps.
//
// The brief releases nothing here. Job scratch stays unique while a keep
// record is present, whether or not the brief reads (briefPossible), and
// loose files outside every repository stay unique, as they were before the
// brief was read. Letting a brief release older files waits until something
// outside the unit can vouch for it.

// EvidenceNewerThanBrief starts the evidence of the freshness test's keep.
const EvidenceNewerThanBrief = "newer than the brief"

// briefFreshness is the outside check's keep for the files among paths,
// instance-relative or "job:" paths the check counted as unique, that were
// changed after the unit's brief was written. A unit with no brief, or whose
// keep record doesn't count, gets none: the files are kept as unique all the
// same. The keep record itself is never named.
func briefFreshness(u Unit, s *evalState, paths []string) []Check {
	k := s.keepRead(u)
	if k.Err != nil || k.Record == nil || k.Record.Brief == nil {
		return nil
	}
	base := Base{Instance: u.InstancePath, JobDir: u.JobDir}
	at := k.Record.Brief.WrittenAt
	var newer []string
	for _, p := range paths {
		if p == KeepRecordPath {
			continue
		}
		if newerThanBrief(base, p, at) {
			newer = append(newer, p)
		}
	}
	if len(newer) == 0 {
		return nil
	}
	return []Check{{Paths: newer, Class: KeepHeld, What: EvidenceNewerThanBrief, Evidence: EvidenceNewerThanBrief + ": " + nameSome(newer)}}
}

// newerThanBrief reports whether the file at p, resolved against base with
// ResolveRecorded, was last changed after at: the later of its modification
// time and its inode change time, so a file whose modification time was set
// back still counts. A path that doesn't resolve or can't be read is not
// named here; it is kept as unique on its own.
func newerThanBrief(base Base, p string, at time.Time) bool {
	resolved, err := ResolveRecorded(base, p)
	if err != nil {
		return false
	}
	var st unix.Stat_t
	if err := unix.Lstat(resolved, &st); err != nil {
		return false
	}
	return lastChange(&st).After(at)
}

// lastChange is the later of a file's modification time and its inode
// change time.
func lastChange(st *unix.Stat_t) time.Time {
	m := time.Unix(st.Mtim.Unix())
	c := time.Unix(st.Ctim.Unix())
	if c.After(m) {
		return c
	}
	return m
}
