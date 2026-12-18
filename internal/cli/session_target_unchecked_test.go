package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/workspace"
)

// tgtChmodLaunch sets the mode of s's launch record under root.
func tgtChmodLaunch(t *testing.T, root string, s tgtSession, mode os.FileMode) {
	t.Helper()
	p := filepath.Join(workspace.LaunchDir(root), s.dispatchID+".json")
	if err := os.Chmod(p, mode); err != nil {
		t.Fatal(err)
	}
}

// tgtWantUnchecked fails the test unless err is an invalid-record refusal by
// verb naming the launch record dispatchID and the check it failed, whose
// --json detail names the record and says the listing refused it.
func tgtWantUnchecked(t *testing.T, err error, verb, dispatchID, check string) {
	t.Helper()
	wr := tgtRefusal(t, err)
	if wr.State != retaskInvalidRecord {
		t.Fatalf("state = %q, want %q (%v)", wr.State, retaskInvalidRecord, err)
	}
	if wr.Verb != verb {
		t.Errorf("verb = %q, want %q", wr.Verb, verb)
	}
	if !strings.Contains(wr.Detail, "launch record "+dispatchID) || !strings.Contains(wr.Detail, check) {
		t.Errorf("detail = %q, want it to name launch record %s and %q", wr.Detail, dispatchID, check)
	}
	if !strings.Contains(wr.DocDetail, dispatchID) {
		t.Errorf("document detail = %q, want it to name %s", wr.DocDetail, dispatchID)
	}
	if strings.Contains(wr.DocDetail, "again") {
		t.Errorf("document detail = %q: the listing refused the record, not a second read", wr.DocDetail)
	}
}

// A target with only a launch record, that record failing its file checks,
// refuses naming the record rather than answering unknown-target, which
// would hide it. The listing reads none of it, so it can't match the record
// by its contents; the refusal names it whichever identifier the argument is.
func TestResolveSessionTargetRefusesAnUncheckedLaunchRecordAlone(t *testing.T) {
	root := canonicalTempDir(t)
	tgtSeed(t, root, tgtAlpha, tgtGamma)
	tgtChmodLaunch(t, root, tgtGamma, 0o644)

	for _, arg := range []string{tgtGamma.dispatchID, tgtGamma.instanceName, tgtGamma.sessionID, tgtGamma.sessionName} {
		t.Run(arg, func(t *testing.T) {
			_, err := resolveSessionTarget(root, "stop", arg)
			tgtWantUnchecked(t, err, "stop", tgtGamma.dispatchID, "mode is 0644")
		})
	}
}

// A target with a session record and a launch record, the launch record
// failing its file checks, refuses naming the record. No verb goes on from
// the session record alone while its launch record is unsafe to read.
func TestResolveSessionTargetRefusesAMappingWhoseLaunchRecordIsUnchecked(t *testing.T) {
	root := canonicalTempDir(t)
	tgtSeed(t, root, tgtAlpha, tgtBeta)
	tgtChmodLaunch(t, root, tgtAlpha, 0o644)

	for _, verb := range []string{"stop", "cleanup", "retire", "release", "wait", "sessions"} {
		for _, arg := range []string{tgtAlpha.dispatchID, tgtAlpha.instanceName, tgtAlpha.sessionID, tgtAlpha.sessionName, tgtAlpha.handle} {
			t.Run(verb+"/"+arg, func(t *testing.T) {
				c, err := resolveSessionTarget(root, verb, arg)
				if err == nil {
					t.Fatalf("resolved %+v, want a refusal", c)
				}
				tgtWantUnchecked(t, err, verb, tgtAlpha.dispatchID, "mode is 0644")
			})
		}
	}
}

// A session record with no dispatch id joins its launch record by session id
// alone, which the listing can't read from a record that fails its checks.
// Such a target refuses naming the failing records rather than going on as
// though it had no launch record.
func TestResolveSessionTargetRefusesAMappingWithNoDispatchIDBesideAnUncheckedRecord(t *testing.T) {
	root := canonicalTempDir(t)
	tgtSeed(t, root, tgtDelta, tgtGamma)
	tgtChmodLaunch(t, root, tgtGamma, 0o644)

	_, err := resolveSessionTarget(root, "stop", tgtDelta.instanceName)
	tgtWantUnchecked(t, err, "stop", tgtGamma.dispatchID, "mode is 0644")
}

// A session record joins its launch record by session id before dispatch id,
// so a failing record may be a session's own even when its file name isn't
// the dispatch id the session record holds. A session with a session record
// and no launch record that passes its checks refuses naming the failing
// records, as main refused it on the second read of the record it joined.
func TestResolveSessionTargetRefusesAMappingThatMayJoinAnUncheckedRecordBySessionID(t *testing.T) {
	root := canonicalTempDir(t)
	mapped := tgtAlpha
	mapped.withLaunch = false
	joined := tgtGamma
	joined.sessionID = tgtAlpha.sessionID
	tgtSeed(t, root, mapped, joined)
	tgtChmodLaunch(t, root, joined, 0o644)

	_, err := resolveSessionTarget(root, "cleanup", tgtAlpha.instanceName)
	tgtWantUnchecked(t, err, "cleanup", joined.dispatchID, "mode is 0644")
}

// An argument that is a failing record's dispatch id refuses naming that
// record even when another session's identifier is the same word, as it did
// when the listing read the record and found the two ambiguous.
func TestResolveSessionTargetRefusesAnUncheckedDispatchIDThatAlsoNamesAnother(t *testing.T) {
	root := canonicalTempDir(t)
	other := tgtBeta
	other.sessionName = tgtGamma.dispatchID
	tgtSeed(t, root, other, tgtGamma)
	tgtChmodLaunch(t, root, tgtGamma, 0o644)

	_, err := resolveSessionTarget(root, "stop", tgtGamma.dispatchID)
	tgtWantUnchecked(t, err, "stop", tgtGamma.dispatchID, "mode is 0644")
}

// A record that fails its checks refuses only the targets that may be its
// own: a session whose records both pass still resolves.
func TestResolveSessionTargetStillResolvesBesideAnUncheckedRecord(t *testing.T) {
	root := canonicalTempDir(t)
	tgtSeed(t, root, tgtAlpha, tgtBeta, tgtGamma)
	tgtChmodLaunch(t, root, tgtGamma, 0o644)

	c, err := resolveSessionTarget(root, "stop", tgtAlpha.sessionName)
	if err != nil {
		t.Fatal(err)
	}
	if c.Launch == nil || c.Launch.DispatchID != tgtAlpha.dispatchID {
		t.Errorf("launch record = %+v, want %s's", c.Launch, tgtAlpha.dispatchID)
	}
}

// A launch record niwa may not open at all (mode 0000 here; another user's
// 0600 file behaves the same) is refused by name, not hidden behind
// unknown-target.
func TestResolveSessionTargetRefusesALaunchRecordItCannotOpen(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root opens a mode 0000 file")
	}
	root := canonicalTempDir(t)
	tgtSeed(t, root, tgtGamma)
	tgtChmodLaunch(t, root, tgtGamma, 0)
	t.Cleanup(func() { tgtChmodLaunch(t, root, tgtGamma, 0o600) })

	_, err := resolveSessionTarget(root, "stop", tgtGamma.instanceName)
	tgtWantUnchecked(t, err, "stop", tgtGamma.dispatchID, "permission denied")
	_, err = resolveLaunchRecord(root, verbResume, tgtGamma.instanceName)
	tgtWantUnchecked(t, err, verbResume, tgtGamma.dispatchID, "permission denied")
}

// With one record failing its checks and no checked record naming the
// argument, resume's refusal says the listing refused the record; it doesn't
// say a second read did.
func TestResolveLaunchRecordNamesOneUncheckedRecordAsTheListingsRefusal(t *testing.T) {
	root := canonicalTempDir(t)
	tgtSeed(t, root, tgtGamma)
	tgtChmodLaunch(t, root, tgtGamma, 0o644)

	_, err := resolveLaunchRecord(root, verbResume, tgtGamma.instanceName)
	tgtWantUnchecked(t, err, verbResume, tgtGamma.dispatchID, "mode is 0644")
}
