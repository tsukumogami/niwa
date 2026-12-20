package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// A dispatched worker's koto dispatcher.
//
// koto records, on each agent session's anchor, the session that dispatched
// it, and leaves a pointer under that dispatcher so a read at the dispatcher
// finds the questions its workers raise. koto's start hook takes the
// dispatcher from KOTO_DISPATCHER_ANCHOR and KOTO_DISPATCHER_PREFIX in the
// session's environment. niwa sets both on every dispatch, keeps them in the
// launch record, restores them on resume and retask, and, when a session
// starts and koto recorded another dispatcher than its launch record's as it
// opened the anchor, writes koto's correction. A dispatcher koto changed
// after that, as when the session takes over another's run, is left alone.

// requiredKotoVersion is the first koto release that keeps a session's
// dispatcher through launch, restart and the start hook. A dispatch onto a
// machine with an older koto on PATH is refused before anything is created.
const requiredKotoVersion = "0.48.0"

// kotoBinary is the name niwa looks koto up by on PATH.
const kotoBinary = "koto"

// kotoCommandTimeout bounds every koto command niwa runs.
const kotoCommandTimeout = 10 * time.Second

// lookKoto finds koto on PATH. A variable so tests can point it elsewhere.
var lookKoto = func() (string, error) { return exec.LookPath(kotoBinary) }

// runKoto runs koto with args in dir and returns its standard output and
// exit code. err is set only when koto couldn't be run or didn't exit on its
// own; a non-zero exit is reported through code. A variable so tests can
// stand in for koto.
var runKoto = func(ctx context.Context, bin, dir string, args ...string) (stdout []byte, code int, err error) {
	ctx, cancel := context.WithTimeout(ctx, kotoCommandTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = dir
	var out bytes.Buffer
	cmd.Stdout = &out
	runErr := cmd.Run()
	var exitErr *exec.ExitError
	switch {
	case runErr == nil:
		return out.Bytes(), 0, nil
	case ctx.Err() != nil:
		return out.Bytes(), -1, fmt.Errorf("koto didn't answer within %s", kotoCommandTimeout)
	case errors.As(runErr, &exitErr):
		return out.Bytes(), exitErr.ExitCode(), nil
	default:
		return out.Bytes(), -1, runErr
	}
}

// callerKotoDispatcher is the dispatcher a dispatch hands its worker: the
// calling session's koto anchor and that anchor's workspace prefix.
//
// The anchor is the caller's KOTO_DISPATCHER_ANCHOR, which koto's start hook
// sets in a session's shells to the session's own anchor, else
// anchor-<calling session id> when the calling session is known. The prefix
// is the caller's KOTO_DISPATCHER_PREFIX and nothing else: niwa doesn't read
// koto's files to work it out. notice, when not empty, says what the worker
// goes without.
func callerKotoDispatcher(getenv func(string) string, parentSessionID string) (anchor, prefix, notice string) {
	anchor = getenv(config.KotoDispatcherAnchorEnv)
	if !config.ValidKotoSessionName(anchor) {
		anchor = ""
		if workspace.ValidSessionID(parentSessionID) {
			anchor = "anchor-" + parentSessionID
		}
	}
	if anchor == "" {
		return "", "", ""
	}
	prefix = getenv(config.KotoDispatcherPrefixEnv)
	if !config.ValidKotoWorkspacePrefix(prefix) {
		return anchor, "", fmt.Sprintf("%s isn't set to a koto workspace prefix here, so the worker records dispatcher %s without one and koto places its pointer under the worker's own workspace", config.KotoDispatcherPrefixEnv, anchor)
	}
	return anchor, prefix, ""
}

// recordedKotoDispatcher is the koto dispatcher a launch record's Env holds:
// the anchor when it has koto's shape, and the prefix beside it when that
// has koto's shape too. A record written before dispatch set the prefix
// gives the anchor alone, and one that holds neither gives nothing.
func recordedKotoDispatcher(env map[string]string) map[string]string {
	anchor := env[config.KotoDispatcherAnchorEnv]
	if !config.ValidKotoSessionName(anchor) {
		return nil
	}
	out := map[string]string{config.KotoDispatcherAnchorEnv: anchor}
	if p := env[config.KotoDispatcherPrefixEnv]; config.ValidKotoWorkspacePrefix(p) {
		out[config.KotoDispatcherPrefixEnv] = p
	}
	return out
}

// kotoVersion is a parsed "X.Y.Z" or "X.Y.Z-<pre>" version.
type kotoVersion struct {
	major, minor, patch int
	pre                 string
}

// parseKotoVersion parses a koto version string.
func parseKotoVersion(s string) (kotoVersion, bool) {
	core, pre, _ := strings.Cut(strings.TrimPrefix(strings.TrimSpace(s), "v"), "-")
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return kotoVersion{}, false
	}
	var n [3]int
	for i, p := range parts {
		v, err := strconv.Atoi(p)
		if err != nil || v < 0 {
			return kotoVersion{}, false
		}
		n[i] = v
	}
	return kotoVersion{major: n[0], minor: n[1], patch: n[2], pre: pre}, true
}

// less reports whether v comes before w. A pre-release comes before the
// release it leads up to, so 0.48.0-dev is older than 0.48.0.
func (v kotoVersion) less(w kotoVersion) bool {
	if v.major != w.major {
		return v.major < w.major
	}
	if v.minor != w.minor {
		return v.minor < w.minor
	}
	if v.patch != w.patch {
		return v.patch < w.patch
	}
	return v.pre != "" && w.pre == ""
}

// checkKotoVersion refuses a dispatch onto a machine whose koto is older than
// requiredKotoVersion: an older koto drops the dispatcher's prefix and has no
// correction for a restarted worker, so the worker's questions would never
// reach its dispatcher. A machine without koto on PATH isn't refused, since
// nothing there reads the dispatcher. A koto whose version can't be read is
// let through with a warning on stderr rather than refused on a guess.
func checkKotoVersion(ctx context.Context, warn func(string)) error {
	if ctx == nil {
		ctx = context.Background()
	}
	bin, err := lookKoto()
	if err != nil {
		return nil
	}
	out, code, err := runKoto(ctx, bin, "", "version", "--json")
	if err != nil || code != 0 {
		warn(fmt.Sprintf("couldn't read koto's version (koto version --json didn't succeed), so the dispatch goes ahead without checking it against %s", requiredKotoVersion))
		return nil
	}
	var doc struct {
		Version string `json:"version"`
	}
	installed, ok := kotoVersion{}, false
	if json.Unmarshal(out, &doc) == nil {
		installed, ok = parseKotoVersion(doc.Version)
	}
	if !ok {
		warn(fmt.Sprintf("couldn't read koto's version from koto version --json, so the dispatch goes ahead without checking it against %s", requiredKotoVersion))
		return nil
	}
	required, _ := parseKotoVersion(requiredKotoVersion)
	if installed.less(required) {
		return fmt.Errorf("niwa: error: koto %s is installed at %s, and niwa dispatch needs koto %s or later to keep the worker's dispatcher; upgrade koto and dispatch again", doc.Version, bin, requiredKotoVersion)
	}
	return nil
}

// launchRecordForSession finds the launch record of sessionID under
// workspaceRoot: the one its dispatch mapping names, else the latest one in
// the store that holds the session id. ok is false when there is none.
func launchRecordForSession(workspaceRoot, sessionID string) (workspace.LaunchRecord, bool) {
	if m, err := workspace.ReadSessionMapping(workspaceRoot, sessionID); err == nil && m.DispatchID != "" {
		if rec, err := workspace.ReadLaunchRecordChecked(workspaceRoot, m.DispatchID); err == nil && rec.SessionID == sessionID {
			return rec, true
		}
	}
	entries, err := workspace.ListLaunchRecords(workspaceRoot)
	if err != nil {
		return workspace.LaunchRecord{}, false
	}
	var found workspace.LaunchRecord
	ok := false
	for _, e := range entries {
		if e.Err != nil || e.Record.SessionID != sessionID {
			continue
		}
		if !ok || e.Record.WrittenAt.After(found.WrittenAt) {
			found, ok = e.Record, true
		}
	}
	return found, ok
}

// kotoOrigin is the part of `koto session origin`'s document the correction
// reads.
type kotoOrigin struct {
	Origin struct {
		State      string `json:"state"`
		Dispatcher string `json:"dispatcher"`
		// DispatcherPrefix is the dispatcher's workspace prefix. koto names
		// it only for a dispatcher that changed after the anchor was opened:
		// for any other record it is empty whatever prefix the record holds,
		// and the local backend keeps none at all.
		DispatcherPrefix string `json:"dispatcher_prefix"`
		// ChangedBy is what last changed the dispatcher after the anchor
		// was opened: "continues", "adopted" or "correction". It is empty
		// when the one recorded at the opening stands.
		ChangedBy string `json:"changed_by"`
	} `json:"origin"`
}

// readKotoOrigin runs `koto session origin` for anchor in dir. why, when not
// empty, says why there is no origin to read.
func readKotoOrigin(ctx context.Context, bin, dir, anchor string) (origin kotoOrigin, why string) {
	out, code, err := runKoto(ctx, bin, dir, "session", "origin", anchor)
	if err != nil {
		return kotoOrigin{}, err.Error()
	}
	if code != 0 {
		return kotoOrigin{}, fmt.Sprintf("koto session origin %s exited %d", anchor, code)
	}
	if err := json.Unmarshal(out, &origin); err != nil {
		return kotoOrigin{}, fmt.Sprintf("koto session origin %s printed no origin document", anchor)
	}
	return origin, ""
}

// kotoCorrected reads the corrected=yes|no line `koto session anchor correct`
// prints: whether it wrote a correction, or found the record already right.
// ok is false when out has neither.
func kotoCorrected(out []byte) (corrected, ok bool) {
	for _, line := range strings.Split(string(out), "\n") {
		switch strings.TrimSpace(line) {
		case "corrected=yes":
			return true, true
		case "corrected=no":
			return false, true
		}
	}
	return false, false
}

// correctKotoDispatcher makes koto's dispatcher record for sessionID's anchor
// name the dispatcher sessionID's launch record holds, at session start.
//
// With no launch record for the session, or one that names no dispatcher,
// it runs nothing and returns "". When koto reports that dispatcher already
// (with the recorded prefix, when the launch record has one) it writes
// nothing. Otherwise it runs koto's correction with the dispatcher koto has
// now as the old value, so a second run finds nothing to change. dir is the
// session's working directory, where koto resolves the anchor's workspace.
//
// koto's origin document leaves out the prefix of a dispatcher that hasn't
// changed since the anchor was opened, so it can't tell a right prefix from a
// wrong one there. The correction runs for both, koto compares the prefix it
// holds, and its answer says whether it wrote anything.
//
// The launch record only says who dispatched the session, so it settles only
// what koto recorded when it opened the anchor. A dispatcher koto reports as
// changed since is newer than the launch record and is left alone, whatever
// changed it: the session took over a run whose dispatcher it now has
// (continues), another session adopted it (adopted), or someone corrected it
// (correction). niwa's own correction always names the launch record's
// dispatcher, so a correction to any other one is not niwa's to undo.
//
// It never fails the hook: every way it can't finish, koto missing included,
// comes back as a notice saying the correction wasn't written. A correction
// koto says it wrote comes back as a notice too, unless it only added a
// prefix that koto's local backend then dropped, which changed nothing.
func correctKotoDispatcher(ctx context.Context, workspaceRoot, sessionID, dir string) string {
	if !workspace.ValidSessionID(sessionID) {
		return ""
	}
	rec, ok := launchRecordForSession(workspaceRoot, sessionID)
	if !ok {
		return ""
	}
	want := recordedKotoDispatcher(rec.Env)
	if want == nil {
		return ""
	}
	wantAnchor := want[config.KotoDispatcherAnchorEnv]
	wantPrefix := want[config.KotoDispatcherPrefixEnv]
	anchor := "anchor-" + sessionID
	notWritten := func(why string) string {
		return fmt.Sprintf("niwa: this session's koto dispatcher correction was not written (%s); its launch record names dispatcher %s.", why, wantAnchor)
	}

	bin, err := lookKoto()
	if err != nil {
		return notWritten("koto isn't on PATH")
	}
	origin, why := readKotoOrigin(ctx, bin, dir, anchor)
	if why != "" {
		return notWritten(why)
	}
	if origin.Origin.ChangedBy != "" {
		return ""
	}
	current := ""
	if origin.Origin.State == "dispatched" {
		current = origin.Origin.Dispatcher
	}
	if current == wantAnchor && (wantPrefix == "" || origin.Origin.DispatcherPrefix == wantPrefix) {
		return ""
	}
	args := []string{"session", "anchor", "correct", "--anchor", anchor, "--old=" + current, "--new", wantAnchor}
	if wantPrefix != "" {
		args = append(args, "--new-prefix", wantPrefix)
	}
	out, code, err := runKoto(ctx, bin, dir, args...)
	if err != nil {
		return notWritten(err.Error())
	}
	if code != 0 {
		return notWritten(fmt.Sprintf("koto session anchor correct exited %d", code))
	}
	corrected, ok := kotoCorrected(out)
	if !ok {
		return notWritten("koto session anchor correct didn't say it wrote one")
	}
	if !corrected {
		return ""
	}
	if current == wantAnchor {
		// Only the prefix was corrected. A cloud record names it from here
		// on. The local backend keeps no prefix, so its record still says
		// what it said before and there is nothing to report.
		if after, why := readKotoOrigin(ctx, bin, dir, anchor); why == "" && after.Origin.DispatcherPrefix == "" {
			return ""
		}
		return fmt.Sprintf("niwa: corrected the workspace prefix of this session's koto dispatcher %s to %s, as its launch record names.", wantAnchor, wantPrefix)
	}
	from := current
	if from == "" {
		from = "none"
	}
	return fmt.Sprintf("niwa: corrected this session's koto dispatcher from %s to %s, as its launch record names.", from, wantAnchor)
}

// kotoCorrectionContext is the background context the hooks run the
// correction under; a variable so a test can bound it.
var kotoCorrectionContext = func() context.Context { return context.Background() }

// hookKotoNotice runs the correction for a SessionStart payload and returns
// its notice, "" for none. The process's own working directory stands in for
// a payload without one.
func hookKotoNotice(workspaceRoot string, payload instanceHookPayload) string {
	dir := payload.Cwd
	if dir == "" {
		dir, _ = os.Getwd()
	}
	return correctKotoDispatcher(kotoCorrectionContext(), workspaceRoot, payload.SessionID, dir)
}
