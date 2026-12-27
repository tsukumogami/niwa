package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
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

// errKotoNoAnswer is what runKoto's error wraps when koto was stopped at its
// time limit. The command may have done its work before that.
var errKotoNoAnswer = errors.New("didn't answer in time")

// errKotoKilled is a koto command that a signal niwa didn't send ended.
var errKotoKilled = errors.New("was stopped by a signal")

// lookKoto finds koto on PATH. A variable so tests can point it elsewhere.
var lookKoto = func() (string, error) { return exec.LookPath(kotoBinary) }

// runKoto runs koto with args in dir and returns its standard output and
// exit code. err is set only when koto couldn't be run or didn't exit on its
// own; a non-zero exit is reported through code. A variable so tests can
// stand in for koto.
var runKoto = func(ctx context.Context, bin, dir string, args ...string) (stdout []byte, code int, err error) {
	stdout, _, code, err = runKotoEnv(ctx, bin, dir, nil, args...)
	return stdout, code, err
}

// runKotoEnv is runKoto with env, KEY=value entries, set over niwa's own
// environment, and with what koto wrote to its standard error.
func runKotoEnv(ctx context.Context, bin, dir string, env []string, args ...string) (stdout, stderr []byte, code int, err error) {
	ctx, cancel := context.WithTimeout(ctx, kotoCommandTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = dir
	if len(env) > 0 {
		cmd.Env = append(os.Environ(), env...)
	}
	// A process koto left behind can hold the output open after koto has
	// gone; don't wait for it.
	cmd.WaitDelay = 500 * time.Millisecond
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	runErr := cmd.Run()
	var exitErr *exec.ExitError
	switch {
	case runErr == nil, errors.Is(runErr, exec.ErrWaitDelay):
		return out.Bytes(), errOut.Bytes(), 0, nil
	case ctx.Err() != nil:
		return out.Bytes(), errOut.Bytes(), -1, fmt.Errorf("%s %w", kotoCommandName(args), errKotoNoAnswer)
	case errors.As(runErr, &exitErr) && !exitErr.Exited():
		return out.Bytes(), errOut.Bytes(), -1, fmt.Errorf("%s %w", kotoCommandName(args), errKotoKilled)
	case exitErr != nil:
		return out.Bytes(), errOut.Bytes(), exitErr.ExitCode(), nil
	default:
		return out.Bytes(), errOut.Bytes(), -1, runErr
	}
}

// kotoCommandName names the koto command args run, without its flags.
func kotoCommandName(args []string) string {
	name := kotoBinary
	for _, a := range args {
		if strings.HasPrefix(a, "-") {
			break
		}
		name += " " + a
	}
	return name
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
		// Reason is why an unrecorded origin isn't dispatched.
		Reason string `json:"reason"`
	} `json:"origin"`
}

// kotoCorrectionLimit bounds the whole correction, every koto command and the
// wait for the anchor included. The instance root's SessionStart hook gets 10
// seconds, and one that runs over loses the session's whole context, the
// authority block included. A variable so tests can shorten it.
var kotoCorrectionLimit = 6 * time.Second

// kotoAnchorWait is how long the correction waits for koto to open the
// session's anchor, and kotoAnchorPoll how often it looks. koto's own start
// hook opens it, and the agent may run that hook beside niwa's. Variables so
// tests can shorten them.
var (
	kotoAnchorWait = 2 * time.Second
	kotoAnchorPoll = 100 * time.Millisecond
)

// kotoCallerError is the exit code koto refuses a command with. For `koto
// session origin` on a well-formed name it means no session has that name.
const kotoCallerError = 2

// kotoInfrastructureError is the exit code for a command whose storage
// failed.
const kotoInfrastructureError = 3

// kotoLinkNotFound is the reason `koto session origin` gives for an anchor
// whose open never wrote its link. Writing the link repairs that one. It
// doesn't repair an origin whose open recorded that writing it failed.
const kotoLinkNotFound = "link not found"

// kotoRefusal is the document koto prints when a command fails.
type kotoRefusal struct {
	Error string `json:"error"`
	// Recorded is set when `koto session anchor correct` refuses an --old
	// that isn't the dispatcher its record names. It holds that dispatcher,
	// or null when the record names none.
	Recorded json.RawMessage `json:"recorded"`
}

// recorded is the dispatcher koto's record names, "" for none. ok is false
// when the refusal doesn't say.
func (r kotoRefusal) recorded() (name string, ok bool) {
	if len(r.Recorded) == 0 || json.Unmarshal(r.Recorded, &name) != nil {
		return "", false
	}
	return name, true
}

// readKotoRefusal reads the document out holds; a koto that printed none
// gives an empty one.
func readKotoRefusal(out []byte) (r kotoRefusal) {
	if json.Unmarshal(out, &r) != nil {
		return kotoRefusal{}
	}
	return r
}

// kotoText is text koto printed, on one line and with the home directory
// shown as ~. ok is false when there is none, or it isn't safe to print.
func kotoText(s string) (text string, ok bool) {
	text = strings.Join(strings.Fields(s), " ")
	if home, err := os.UserHomeDir(); err == nil && len(home) > 1 {
		for _, h := range []string{home, resolvedPath(home)} {
			text = regexp.MustCompile(regexp.QuoteMeta(h)+`($|[^\pL\pN_-])`).ReplaceAllString(text, "~$1")
		}
	}
	text, ok = clidoc.Clean(text)
	return text, ok && text != ""
}

// kotoRunError says why koto couldn't be run. The system's error can name
// koto's own path.
func kotoRunError(err error) string {
	if text, ok := kotoText(err.Error()); ok {
		return text
	}
	return "koto couldn't be run"
}

// resolvedPath is p with its symlinks resolved, or p when that fails.
func resolvedPath(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return p
}

// kotoFailure says which koto command exited with code, and why. Only the text
// of a refusal is shown. koto's storage errors can name an endpoint or a
// credential, so for any other failure it says the text was left out.
func kotoFailure(command string, code int, r kotoRefusal) string {
	msg := fmt.Sprintf("%s exited %d", command, code)
	if strings.TrimSpace(r.Error) == "" {
		return msg + " and printed no error"
	}
	if code == kotoInfrastructureError {
		return msg + "; koto's storage error is left out here, as it can name an endpoint or a credential"
	}
	if said, ok := kotoText(r.Error); ok && code == kotoCallerError {
		return msg + ": " + said
	}
	return msg + "; koto's error is left out here, as it may not be safe to show"
}

// kotoFailedCommand is a koto command that didn't give what niwa asked for.
type kotoFailedCommand struct {
	command string
	exit    *int // nil when koto didn't exit by itself
	why     string
}

// readKotoOrigin runs `koto session origin` for anchor in dir, and while no
// such anchor exists runs it again for up to wait, stopping at the first read
// that finds one. failed, when not nil, says why there is no origin to read.
func readKotoOrigin(ctx context.Context, bin, dir, anchor string, wait time.Duration) (origin kotoOrigin, failed *kotoFailedCommand) {
	command := "koto session origin " + anchor
	out, code, err := runKoto(ctx, bin, dir, "session", "origin", anchor)
	for end := time.Now().Add(wait); err == nil && code == kotoCallerError && ctx.Err() == nil && time.Now().Before(end); {
		time.Sleep(kotoAnchorPoll)
		out, code, err = runKoto(ctx, bin, dir, "session", "origin", anchor)
	}
	if err != nil {
		return kotoOrigin{}, &kotoFailedCommand{command: command, why: kotoRunError(err)}
	}
	if code != 0 {
		return kotoOrigin{}, &kotoFailedCommand{command: command, exit: &code, why: kotoFailure(command, code, readKotoRefusal(out))}
	}
	if err := json.Unmarshal(out, &origin); err != nil {
		return kotoOrigin{}, &kotoFailedCommand{command: command, exit: &code, why: command + " printed no origin document"}
	}
	return origin, nil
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

// kotoKeepsNoPrefix reports whether koto, run in dir, uses its local backend,
// which keeps no workspace prefix. It is false when koto doesn't say. koto
// answers from the config its other commands choose their backend by, without
// opening a store or sending a request.
func kotoKeepsNoPrefix(ctx context.Context, bin, dir string) bool {
	out, code, err := runKoto(ctx, bin, dir, "config", "get", "session.backend")
	return err == nil && code == 0 && strings.TrimSpace(string(out)) == "local"
}

// kotoUnlinked is the message for an anchor whose dispatcher is the right one
// but whose origin koto doesn't read as dispatched. Without the link, the
// dispatcher's list of open questions can leave out the anchor's.
func kotoUnlinked(anchor, dispatcher, reason string) string {
	said, ok := kotoText(reason)
	if !ok {
		said = "no reason given"
	}
	notice := fmt.Sprintf("niwa: this session's koto dispatcher is %s, as its launch record names, but the link to it is missing (koto session origin %s: %s), so that dispatcher's list of open questions can leave out this session's.", dispatcher, anchor, said)
	if reason == kotoLinkNotFound {
		notice += fmt.Sprintf(" `koto session link %s --dispatched-by %s` writes the link.", anchor, dispatcher)
	}
	return notice
}

// joinNotices puts the notices that aren't empty on one line.
func joinNotices(notices ...string) string {
	var said []string
	for _, n := range notices {
		if n != "" {
			said = append(said, n)
		}
	}
	return strings.Join(said, " ")
}

// correctKotoDispatcher makes koto's dispatcher record for sessionID's anchor
// name the dispatcher sessionID's launch record holds, at session start.
//
// With no launch record for the session, or one that names no dispatcher,
// it runs nothing and returns nil. When koto reports that dispatcher already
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
// koto opens an anchor and links it to its dispatcher in two steps. While an
// open is between them, or after one was cut short there, the origin reads
// unrecorded although koto's record names the dispatcher, so the old value
// above is wrong and koto refuses it. The refusal says which dispatcher is
// recorded. The correction then reads the origin again, in case a takeover
// changed the dispatcher meanwhile, and goes on with the recorded one.
//
// koto holds one lock for both steps of an open and takes it before it judges
// a correction, so a refusal means no open is between them. If the origin
// still isn't dispatched at that second read, its link is missing, and a later
// open of the same anchor doesn't write it. Any correction koto writes makes
// the origin dispatched again. When none is written, the outcome says the
// link is missing.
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
// comes back as an outcome saying the correction wasn't written, or that niwa
// can't tell when koto ran out of time or was killed while writing it. A
// correction koto says it wrote comes back as an outcome too, unless it only set the
// prefix of a dispatcher that was already right and koto's local backend
// dropped that prefix. koto still appends an entry then, and reports
// changed_by correction from there on, but the dispatcher is the same. nil
// means there is nothing to report.
//
// An outcome is for the log (see runHookKotoCorrection), never for the agent.
func correctKotoDispatcher(ctx context.Context, workspaceRoot, sessionID, dir string) *kotoDispatcherOutcome {
	if !workspace.ValidSessionID(sessionID) {
		return nil
	}
	rec, ok := launchRecordForSession(workspaceRoot, sessionID)
	if !ok {
		return nil
	}
	want := recordedKotoDispatcher(rec.Env)
	if want == nil {
		return nil
	}
	wantAnchor := want[config.KotoDispatcherAnchorEnv]
	wantPrefix := want[config.KotoDispatcherPrefixEnv]
	anchor := "anchor-" + sessionID
	// Until koto says which dispatcher it holds, it can't be told.
	o := &kotoDispatcherOutcome{dispatcher: wantAnchor, stands: kotoStandsUnknown}

	// unlinked is the message that the link is missing, once a refusal showed
	// it is. end finishes the outcome, that message included, and gives nil
	// when there is nothing to say.
	unlinked := ""
	end := func(result, message string, left ...string) *kotoDispatcherOutcome {
		if unlinked != "" {
			left = append(left, kotoLeftLinkMissing)
			if message == "" {
				// The link is all there is to report, and koto's origin
				// showed it.
				read := 0
				o.command, o.exit = "koto session origin "+anchor, &read
			}
		}
		if o.message = joinNotices(message, unlinked); o.message == "" {
			return nil
		}
		o.result, o.left = result, left
		return o
	}
	// prefixLeft is what a correction that didn't run to its end leaves
	// unchecked: with the right dispatcher recorded, it ran for the prefix.
	prefixLeft := func() []string {
		if o.stands == kotoStandsRight && wantPrefix != "" {
			return []string{kotoLeftPrefixUnchecked}
		}
		return nil
	}
	notWritten := func(why string) *kotoDispatcherOutcome {
		return end(kotoNotWritten, fmt.Sprintf("niwa: this session's koto dispatcher correction was not written (%s); its launch record names dispatcher %s.", why, wantAnchor), prefixLeft()...)
	}
	// A correction stopped before it was done may have been written first.
	correctFailed := func(err error) *kotoDispatcherOutcome {
		if errors.Is(err, errKotoNoAnswer) || errors.Is(err, errKotoKilled) {
			left := prefixLeft()
			if o.stands == kotoStandsWrong {
				o.stands = kotoStandsUnknown
			}
			return end(kotoMaybeWritten, fmt.Sprintf("niwa: couldn't tell whether this session's koto dispatcher correction was written (%v); its launch record names dispatcher %s.", err, wantAnchor), left...)
		}
		return notWritten(kotoRunError(err))
	}

	bin, err := lookKoto()
	if err != nil {
		return notWritten("koto isn't on PATH")
	}
	ctx, cancel := context.WithTimeout(ctx, kotoCorrectionLimit)
	defer cancel()
	origin, failed := readKotoOrigin(ctx, bin, dir, anchor, kotoAnchorWait)
	if failed != nil {
		o.command, o.exit = failed.command, failed.exit
		return notWritten(failed.why)
	}
	if origin.Origin.ChangedBy != "" {
		return nil
	}
	// An unrecorded origin settles nothing yet: koto's record can name the
	// dispatcher all the same.
	current := ""
	switch origin.Origin.State {
	case "dispatched":
		current = origin.Origin.Dispatcher
		o.stands = kotoStanding(current, wantAnchor)
	case "none":
		o.stands = kotoStandsWrong
	}
	if current == wantAnchor && (wantPrefix == "" || origin.Origin.DispatcherPrefix == wantPrefix) {
		return nil
	}
	correct := func() (out []byte, code int, err error) {
		args := []string{"session", "anchor", "correct", "--anchor", anchor, "--old=" + current, "--new", wantAnchor}
		if wantPrefix != "" {
			args = append(args, "--new-prefix", wantPrefix)
		}
		out, code, err = runKoto(ctx, bin, dir, args...)
		o.command, o.exit = kotoCommandName(args), nil
		if err == nil {
			o.exit = &code
		}
		return out, code, err
	}
	out, code, err := correct()
	if err != nil {
		return correctFailed(err)
	}
	if recorded, ok := readKotoRefusal(out).recorded(); code != 0 && ok && recorded != current {
		o.stands = kotoStanding(recorded, wantAnchor)
		origin, failed = readKotoOrigin(ctx, bin, dir, anchor, 0)
		if failed != nil {
			o.command, o.exit = failed.command, failed.exit
			if recorded != wantAnchor {
				return notWritten(failed.why)
			}
			return end(kotoUnchanged, fmt.Sprintf("niwa: this session's koto dispatcher is %s, as its launch record names, but niwa couldn't check that koto links the two (%s).", wantAnchor, failed.why), append(prefixLeft(), kotoLeftLinkUnchecked)...)
		}
		if origin.Origin.ChangedBy != "" {
			return nil
		}
		current = recorded
		if current == wantAnchor && origin.Origin.State != "dispatched" {
			unlinked = kotoUnlinked(anchor, wantAnchor, origin.Origin.Reason)
		}
		if current == wantAnchor && wantPrefix == "" {
			return end(kotoUnchanged, "")
		}
		if out, code, err = correct(); err != nil {
			return correctFailed(err)
		}
	}
	corrected, said := kotoCorrected(out)
	if !said {
		if code == 0 {
			return notWritten("koto session anchor correct didn't say it wrote one")
		}
		refusal := readKotoRefusal(out)
		why := kotoFailure("koto session anchor correct", code, refusal)
		recorded, mismatch := refusal.recorded()
		if mismatch {
			o.stands = kotoStanding(recorded, wantAnchor)
		}
		if code != kotoCallerError || current != wantAnchor || mismatch {
			return notWritten(why)
		}
		// koto already names the right dispatcher, and refused only to set
		// its prefix: the dispatcher's own anchor is gone, or was never in
		// this store. The local backend keeps no prefix, so nothing is wrong
		// there. A wrong one on the cloud backend can keep the worker's
		// questions off its dispatcher's list.
		if kotoKeepsNoPrefix(ctx, bin, dir) {
			return end(kotoUnchanged, "")
		}
		return end(kotoUnchanged, fmt.Sprintf("niwa: this session's koto dispatcher is %s, as its launch record names, but koto couldn't check its workspace prefix against the recorded %s (%s).", wantAnchor, wantPrefix, why), kotoLeftPrefixUnchecked)
	}

	// koto prints corrected= once the record is settled on this host, and
	// only then pushes it to the bucket its cloud backend keeps. An exit 3
	// after that line means the push is still owed. Another code means the
	// bucket refused it, because the session was migrated, superseded or
	// rebound, and pushing again doesn't help.
	o.stands = kotoStandsRight
	unpushed := ""
	var left []string
	switch code {
	case 0:
	case kotoInfrastructureError:
		unpushed = fmt.Sprintf("It is recorded on this host, but koto still has to push it to its bucket (koto session anchor correct exited %d); `koto session flush %s` tries again.", code, anchor)
		left = []string{kotoLeftPushOwed}
	default:
		unpushed = fmt.Sprintf("It is recorded on this host, but the push to koto's bucket was refused (koto session anchor correct exited %d).", code)
		left = []string{kotoLeftPushRefused}
	}
	if !corrected {
		if unpushed != "" {
			unpushed = fmt.Sprintf("niwa: this session's koto dispatcher is %s, as its launch record names.", wantAnchor) + " " + unpushed
		}
		return end(kotoUnchanged, unpushed, left...)
	}
	// koto goes by a correction it wrote, so a missing link doesn't matter.
	unlinked = ""
	if current == wantAnchor {
		// Only the prefix was corrected. A cloud record names it from here
		// on. The local backend appends the correction without the prefix, so
		// the dispatcher is the same and there is nothing to report.
		kept, failed := readKotoOrigin(ctx, bin, dir, anchor, 0)
		switch {
		case failed != nil:
			if code == 0 {
				o.command, o.exit = failed.command, failed.exit
			}
			return end(kotoWritten, joinNotices(fmt.Sprintf("niwa: koto wrote a correction of the workspace prefix of this session's koto dispatcher %s, but niwa couldn't check that it kept %s, the one its launch record names (%s).", wantAnchor, wantPrefix, failed.why), unpushed), append(left, kotoLeftPrefixUnchecked)...)
		case kept.Origin.DispatcherPrefix != "":
			return end(kotoWritten, joinNotices(fmt.Sprintf("niwa: corrected the workspace prefix of this session's koto dispatcher %s to %s, as its launch record names.", wantAnchor, wantPrefix), unpushed), left...)
		case unpushed != "":
			return end(kotoWritten, joinNotices(fmt.Sprintf("niwa: koto recorded this session's koto dispatcher %s again, without the workspace prefix its launch record names.", wantAnchor), unpushed), left...)
		}
		return nil
	}
	from := current
	if from == "" {
		from = "none"
	}
	return end(kotoWritten, joinNotices(fmt.Sprintf("niwa: corrected this session's koto dispatcher from %s to %s, as its launch record names.", from, wantAnchor), unpushed), left...)
}

// kotoCorrectionContext is the background context the hooks run the
// correction under; a variable so a test can bound it.
var kotoCorrectionContext = func() context.Context { return context.Background() }

// runHookKotoCorrection runs the correction for a SessionStart payload and
// logs what came of it. It returns nothing, so no hook can put it in the
// session's context: the agent has no part in the record of who dispatched it,
// and a line about it only sends the agent to look into something that isn't
// its work. A person or the dispatcher finds it in the log.
//
// The process's own working directory stands in for a payload without one. A
// line that can't be written never fails the hook; stderr, which Claude Code
// discards, is all that's left to say so on.
func runHookKotoCorrection(workspaceRoot string, payload instanceHookPayload) {
	dir := payload.Cwd
	if dir == "" {
		dir, _ = os.Getwd()
	}
	o := correctKotoDispatcher(kotoCorrectionContext(), workspaceRoot, payload.SessionID, dir)
	if o == nil {
		return
	}
	if err := logKotoOutcome(time.Now(), payload, o); err != nil {
		fmt.Fprintf(os.Stderr, "niwa: warning: couldn't log the koto dispatcher correction: %v\n", err)
	}
}
