package removal

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/tsukumogami/niwa/internal/remoteurl"
)

// Why a remote-tracking ref no proof remote holds still keeps, as the
// evidence words it.
const (
	whyPushed       = "this clone pushed it"
	whyMadeHere     = "it holds a commit this clone made or checked out"
	whyNotAFetch    = "its log shows an update that isn't a fetch from its remote"
	whyLogEmpty     = "its log is empty"
	whyLogTrimmed   = "old lines are missing from its log"
	whyLogBad       = "its log can't be read"
	whyReflogsOff   = "reflogs are off in this clone"
	whyNoHeadLog    = "this clone has no log of HEAD"
	whyLogsTrimmed  = "old lines are missing from this clone's logs"
	whyLogsOld      = "this clone is over 30 days old, so git may have dropped lines from its logs"
	whyExpirySet    = "git is set to expire this clone's logs on its own schedule"
	whyLogsBad      = "the clone's logs can't be read"
	whyNotFiles     = "its refs aren't stored as files"
	whyConfigBad    = "the clone's configuration can't be read"
	whyLogsDates    = "this clone's logs hold a line with a date that can't be right"
	whyLogDates     = "its log holds a line with a date that can't be right"
	whyElsewhere    = "this clone was made from another URL than its remote's"
	whyRedirected   = "git is set to rewrite remote URLs"
	whyRemotes      = "this clone has more than one remote or remote URL"
	whyOtherRemote  = "its remote isn't one niwa checks"
	whyTooMany      = "it has too many commits to check"
	whyNotListed    = "its commits can't be listed"
	trackingRefRoot = "refs/remotes/"
)

// The bounds on what trackingKeeps reads. Past one, the refs keep. Variables
// so a test can lower them.
var (
	maxTrackingLogBytes int64 = 64 << 20
	maxTrackingLogFiles       = 20000
	maxTrackingCommits        = 100000
)

// logsSafeFor is how long git keeps every line of every reflog by default:
// gc.reflogExpireUnreachable is 30 days and gc.reflogExpire is 90.
const logsSafeFor = 30 * 24 * time.Hour

// trackingKeeps judges the remote-tracking refs among pending, refs no proof
// remote holds: which of them may be the last copy of something this clone
// made. It returns why each such ref keeps, by ref name; a remote-tracking
// ref with no entry is a leftover of somebody else's branch, a copy the clone
// only ever fetched, and the caller lets it go.
//
// It is called only when every proof remote answered and every step before it
// ran. A ref is let go when all of this holds, and anything that can't be
// read or told keeps:
//
//   - It is under a remote whose every URL is a proof remote's.
//   - The clone keeps reflogs, as git resolves core.logAllRefUpdates for the
//     person in the clone and in each of its worktrees, its refs are files,
//     and the logs of HEAD and of the local branches are whole.
//   - The clone's log of HEAD starts with git clone's own line, less than 30
//     days old, and nothing sets another expiry for reflogs. No line read is
//     dated before that one or in the future.
//   - That line names the URL of the ref's remote (sameRepository). A clone of
//     a local repository has that one's unpushed branches as its
//     remote-tracking refs, whatever its remote is set to afterwards.
//   - The configuration has that one remote with one URL, and no insteadOf or
//     pushInsteadOf. A log line names the remote or nothing, not where it was.
//   - The ref has no log, which is how git clone leaves one, or its log is
//     whole, ends at the ref's commit, and every line is a fetch or a pull
//     from its own remote.
//   - No commit it has beyond the remote's default branch is in the log of
//     any worktree's HEAD or of any local branch. A commit pushed by URL
//     may leave no push line (git 2.54 writes none, 2.56 does), and then
//     comes back looking like anyone's.
//
// A log is whole when it starts from no commit and each line starts where the
// one before it ended. That alone doesn't show nothing was dropped: git gc
// drops lines one by one, and with a commit's line and the checkout away from
// it both gone, the lines around them still join up. So the age counts too: by
// default no line dated under 30 days ago is dropped. That holds only as far
// as the dates are honest: git goes by the date in the line, which the clock
// or GIT_COMMITTER_DATE sets. A wrong one that is still there is caught, one
// already dropped isn't. A ref that came with the clone and was fetched again
// since keeps, since its log starts at the cloned commit, just as after a push
// made with reflogs off.
//
// What gets past it. In the first two the commit was on the remote; in the
// rest it may never have been:
//
//   - a commit made in a worktree that is gone, pushed by URL with a git that
//     writes no push line for that, then fetched back
//   - one pushed from such a worktree with reflogs off, not fetched since
//   - one pushed from such a worktree, or fetched, while the remote was
//     somewhere else: a redirect for one command (git -c, the environment), or
//     a URL, insteadOf or second remote configured and then taken out
//   - log lines written with an old date that git gc has already dropped
//   - a ref written with reflogs off by something other than a push
//   - a line made to look like a fetch (update-ref -m, GIT_REFLOG_ACTION, a
//     directory named like the remote and a branch), and logs edited or
//     expired by hand
//
// refs are all the refs the repository lists.
func (e *Env) trackingKeeps(ctx context.Context, t repoTarget, o callOpts, answers []proofAnswer, ps proofSet, refs, pending []ref) map[string]string {
	keeps := map[string]string{}
	var ask []ref
	for _, rf := range pending {
		if strings.HasPrefix(rf.Name, trackingRefRoot) {
			ask = append(ask, rf)
		}
	}
	if len(ask) == 0 {
		return keeps
	}
	if t.shared == nil {
		return e.judgeTracking(ctx, t, o, answers, ps, refs, ask)
	}
	// A clone's linked worktrees list the same remote-tracking refs, and the
	// answer depends on nothing that differs between them: the common
	// directory, all of its worktrees, the remotes and the refs.
	key := trackingKey(answers, ps, refs, ask)
	t.shared.mu.Lock()
	defer t.shared.mu.Unlock()
	if known, ok := t.shared.byTracking[key]; ok {
		return known
	}
	keeps = e.judgeTracking(ctx, t, o, answers, ps, refs, ask)
	if ctx.Err() == nil {
		if t.shared.byTracking == nil {
			t.shared.byTracking = map[string]map[string]string{}
		}
		t.shared.byTracking[key] = keeps
	}
	return keeps
}

// trackingKey names everything judgeTracking's answer depends on besides the
// common directory itself.
func trackingKey(answers []proofAnswer, ps proofSet, refs, ask []ref) string {
	var b strings.Builder
	b.WriteString(answersKey(answers))
	names := make([]string, 0, len(ps.names))
	for n, url := range ps.names {
		names = append(names, n+"\x00"+url)
	}
	sort.Strings(names)
	b.WriteString("\x01" + strings.Join(names, "\x01"))
	for _, list := range [][]ref{refs, ask} {
		b.WriteString("\x02")
		for _, rf := range list {
			// A worktree's HEAD plays no part in the answer.
			if strings.HasPrefix(rf.Name, trackingRefRoot) {
				b.WriteString(rf.OID + " " + rf.Name + "\n")
			}
		}
	}
	return b.String()
}

func (e *Env) judgeTracking(ctx context.Context, t repoTarget, o callOpts, answers []proofAnswer, ps proofSet, refs, ask []ref) map[string]string {
	keeps := map[string]string{}
	keepAll := func(rest []ref, why string) map[string]string {
		for _, rf := range rest {
			keeps[rf.Name] = why
		}
		return keeps
	}

	var rest []ref
	for _, rf := range ask {
		if trackingRemote(ps, rf.Name) == "" {
			keeps[rf.Name] = whyOtherRemote
			continue
		}
		rest = append(rest, rf)
	}
	if len(rest) == 0 {
		return keeps
	}

	common := t.repo.Common
	if common == "" || !filepath.IsAbs(common) {
		return keepAll(rest, whyLogsBad)
	}
	admins, err := worktreeAdmins(common)
	if err != nil {
		return keepAll(rest, whyLogsBad)
	}
	if hasRemoteFiles(common) {
		return keepAll(rest, whyRemotes)
	}
	for _, dir := range append([]string{common}, admins...) {
		if why := e.logsKept(ctx, dir); why != "" {
			return keepAll(rest, why)
		}
	}
	logs := &logReader{common: common}
	made, why := logs.madeHere(admins)
	if why != "" {
		return keepAll(rest, why)
	}

	var walk []ref
	for _, rf := range rest {
		remote := trackingRemote(ps, rf.Name)
		why := whyElsewhere
		if sameRepository(logs.clonedFrom, ps.names[remote], e.allowFile) {
			why = logs.onlyFetched(rf, remote)
		}
		if why != "" {
			keeps[rf.Name] = why
			continue
		}
		walk = append(walk, rf)
	}
	if len(walk) == 0 {
		return keeps
	}
	reach, why := e.reachesMade(ctx, t, o, commitsOf(walk), defaultTips(answers, ps, refs, ask), made)
	if why != "" {
		return keepAll(walk, why)
	}
	for _, rf := range walk {
		has, listed := reach[rf.OID]
		switch {
		case !listed:
			keeps[rf.Name] = whyNotListed
		case has:
			keeps[rf.Name] = whyMadeHere
		}
	}
	return keeps
}

// trackingRemote is the remote a remote-tracking ref is under, when that
// remote is a proof remote and no other remote's name could claim the ref; ""
// otherwise.
func trackingRemote(ps proofSet, refName string) string {
	rest := strings.TrimPrefix(refName, trackingRefRoot)
	found, n := "", 0
	for name := range ps.names {
		if strings.HasPrefix(rest, name+"/") {
			found = name
			n++
		}
	}
	if n != 1 || ps.names[found] == "" {
		return ""
	}
	return found
}

// defaultTips are the clone's own copies of the proof remotes' default
// branches, for the ones a proof remote holds: what is in them isn't at risk,
// and most of a clone's own log is commits they reach. The default branch is
// any branch the remote lists at its HEAD.
func defaultTips(answers []proofAnswer, ps proofSet, refs, ask []ref) []string {
	unheld := map[string]bool{}
	for _, rf := range ask {
		unheld[rf.Name] = true
	}
	at := map[string]string{}
	for _, rf := range refs {
		at[rf.Name] = rf.OID
	}
	var out []string
	for _, a := range answers {
		head := ""
		for _, r := range a.refs {
			if r.Name == "HEAD" {
				head = r.OID
			}
		}
		if head == "" {
			continue
		}
		for _, r := range a.refs {
			b, ok := strings.CutPrefix(r.Name, "refs/heads/")
			if !ok || r.OID != head {
				continue
			}
			for name, url := range ps.names {
				local := trackingRefRoot + name + "/" + b
				if oid := at[local]; url == a.pr.url && oid != "" && !unheld[local] {
					out = append(out, oid)
				}
			}
		}
	}
	sort.Strings(out)
	return out
}

// worktreeAdmins are the admin directories of a clone's linked worktrees.
func worktreeAdmins(common string) ([]string, error) {
	dir := filepath.Join(common, "worktrees")
	info, err := os.Lstat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, errors.New("worktrees isn't a directory")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, en := range entries {
		if !en.IsDir() {
			return nil, errors.New("worktrees holds something other than a directory")
		}
		out = append(out, filepath.Join(dir, en.Name()))
	}
	return out, nil
}

// hasRemoteFiles reports whether the clone may have remotes written the old
// way, as files under remotes/ or branches/ in the git directory. Older gits
// make branches/ empty.
func hasRemoteFiles(common string) bool {
	for _, d := range []string{"remotes", "branches"} {
		entries, err := os.ReadDir(filepath.Join(common, d))
		if len(entries) > 0 || err != nil && !errors.Is(err, fs.ErrNotExist) {
			return true
		}
	}
	return false
}

// sameRepository reports whether logged, the URL git clone wrote in its log
// line, is the proof remote's at url, compared as selectProofs compares URLs.
// git leaves the user out of the URL it logs (git@host:a/b.git is logged as
// host:a/b.git), so the user is left out of both.
func sameRepository(logged, url string, allowFile bool) bool {
	a, err := remoteurl.Parse(logged, allowFile)
	if err != nil {
		return false
	}
	b, err := remoteurl.Parse(url, allowFile)
	if err != nil {
		return false
	}
	a.User, b.User = "", ""
	return a.Key() == b.Key()
}

// logsKept says why the logs in the git directory dir can't be relied on, ""
// when git writes them there as files and there is one remote, with one URL,
// a line can mean. The settings are read as the person's own git resolves
// them in that directory: the system, global, repository and worktree levels,
// includes followed. git doesn't start where core.worktree names a folder that is
// gone, as in a submodule's store whose checkout was deleted, so the call names the
// git directory as the work tree; that changes no setting it reads.
func (e *Env) logsKept(ctx context.Context, dir string) string {
	user := UserGitEnvFrom(os.Getenv)
	for _, p := range []string{user.XDGConfigHome, user.ConfigSystem, user.ConfigGlobal} {
		if p != "" && !filepath.IsAbs(p) {
			// git would read it from wherever it runs.
			return whyConfigBad
		}
	}
	ctx, cancel := context.WithTimeout(ctx, configReadTimeout)
	defer cancel()
	cmd, err := e.gitCommand(ctx, repoDirs{GitDir: dir, NoTree: true}, callOpts{}, "config", "--includes", "-z", "--get-regexp",
		`^(core\.(logallrefupdates|bare)|extensions\.refstorage|gc\.(.*\.)?reflogexpire(unreachable)?|remote\..*\..*|url\..*\.(push)?insteadof)$`)
	if err != nil {
		return whyConfigBad
	}
	cmd.Env = userConfigEnv(cmd.Env, user)
	out, err := run(cmd)
	if err != nil && (cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 1) {
		return whyConfigBad
	}
	remotes, urls, redirected := map[string]bool{}, 0, false
	logs, bare, storage, expiry := "", false, "files", false
	for _, rec := range strings.Split(string(out), "\x00") {
		if rec == "" {
			continue
		}
		key, value, valued := strings.Cut(rec, "\n")
		if rest, ok := strings.CutPrefix(key, "remote."); ok {
			// Any setting of a remote's makes it one, with a URL or without.
			// Its name is printed as written and may hold dots.
			i := strings.LastIndex(rest, ".")
			remotes[rest[:i]] = true
			switch rest[i+1:] {
			case "url", "pushurl":
				urls++
			case "vcs":
				// A remote helper decides where the remote is.
				redirected = true
			}
			continue
		}
		if strings.HasPrefix(key, "url.") {
			redirected = true
			continue
		}
		if !valued {
			// A key with no value is true.
			value = "true"
		}
		switch key = strings.ToLower(key); key {
		default:
			// gc.reflogExpire, gc.reflogExpireUnreachable, or either with a
			// pattern of refs.
			if value != "never" && value != "false" {
				expiry = true
			}
		case "core.logallrefupdates":
			logs = value
			if value == "" {
				// git reads an empty value as false.
				logs = "false"
			}
		case "core.bare":
			bare = gitTrue(value)
		case "extensions.refstorage":
			storage = value
		}
	}
	switch {
	case storage != "files":
		return whyNotFiles
	case logs == "" && bare, gitFalse(logs):
		return whyReflogsOff
	case expiry:
		return whyExpirySet
	case redirected:
		return whyRedirected
	case len(remotes) != 1 || urls != 1:
		return whyRemotes
	case logs == "", strings.EqualFold(logs, "always"), gitTrue(logs):
		return ""
	}
	return whyConfigBad
}

// logLine is one line of a reflog.
type logLine struct {
	old, new, message string
	when              time.Time
}

// logReader reads the reflogs under one common git directory, within
// maxTrackingLogBytes and maxTrackingLogFiles in all.
type logReader struct {
	common string
	bytes  int64
	files  int
	// cloned and clonedFrom are the date and the URL of git clone's line,
	// once madeHere has read it.
	cloned     time.Time
	clonedFrom string
}

// badDate reports whether a line is dated before git clone's own or in the
// future.
func (l *logReader) badDate(lines []logLine) bool {
	now := time.Now()
	for _, line := range lines {
		if line.when.Before(l.cloned) || line.when.After(now) {
			return true
		}
	}
	return false
}

// errLogBound is a read stopped at one of the bounds.
var errLogBound = errors.New("the logs are too large to read")

// read returns the lines of the log at p, a path below the common directory,
// with an error that is fs.ErrNotExist only when nothing is there. No link is
// followed, in the path or at its end, and only a regular file is read.
func (l *logReader) read(p string) ([]logLine, error) {
	rel, err := filepath.Rel(l.common, p)
	if err != nil || !filepath.IsLocal(rel) {
		return nil, errors.New("not below the git directory")
	}
	cur := l.common
	parts := strings.Split(rel, string(filepath.Separator))
	for i, part := range parts {
		cur = filepath.Join(cur, part)
		info, err := os.Lstat(cur)
		switch {
		case err != nil:
			return nil, err
		case i < len(parts)-1 && !info.IsDir(), i == len(parts)-1 && !info.Mode().IsRegular():
			return nil, errors.New("a component isn't a plain directory or file")
		}
	}
	fd, err := unix.Open(p, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		// Not ErrNotExist: it was there a moment ago.
		return nil, errors.New("opening the log: " + err.Error())
	}
	f := os.NewFile(uintptr(fd), p)
	defer f.Close()
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() {
		return nil, errors.New("the log isn't a regular file")
	}
	l.files++
	left := maxTrackingLogBytes - l.bytes
	if l.files > maxTrackingLogFiles || left < 0 {
		return nil, errLogBound
	}
	body, err := io.ReadAll(io.LimitReader(f, left+1))
	if err != nil {
		return nil, errors.New("reading the log: " + err.Error())
	}
	l.bytes += int64(len(body))
	if l.bytes > maxTrackingLogBytes {
		return nil, errLogBound
	}
	return parseLog(string(body))
}

// parseLog reads a reflog: "<old> <new> <name> <<email>> <time> <zone>", then
// a tab and the message when there is one, each line ended by a newline. A
// line in any other form, or one cut short, is an error.
func parseLog(body string) ([]logLine, error) {
	if body == "" {
		return nil, nil
	}
	body, whole := strings.CutSuffix(body, "\n")
	if !whole {
		return nil, errors.New("the last line is cut short")
	}
	var out []logLine
	for _, line := range strings.Split(body, "\n") {
		bad := errors.New("a line doesn't parse")
		head, message, _ := strings.Cut(line, "\t")
		old, rest, ok1 := strings.Cut(head, " ")
		id, who, ok2 := strings.Cut(rest, " ")
		if !ok1 || !ok2 || !isObjectID(old) || !isObjectID(id) || len(old) != len(id) {
			return nil, bad
		}
		end := strings.LastIndex(who, "> ")
		if end < 0 || !strings.Contains(who[:end], "<") {
			return nil, bad
		}
		when, zone, ok := strings.Cut(who[end+2:], " ")
		secs, err := strconv.ParseInt(when, 10, 64)
		if !ok || err != nil || secs < 0 || len(zone) != 5 || (zone[0] != '+' && zone[0] != '-') || strings.Trim(zone[1:], "0123456789") != "" {
			return nil, bad
		}
		out = append(out, logLine{old: old, new: id, message: message, when: time.Unix(secs, 0)})
	}
	return out, nil
}

// zeroID reports whether id is all zeros, git's "no commit".
func zeroID(id string) bool { return strings.Trim(id, "0") == "" }

// wholeLog reports whether lines, at least one, are a ref's log from its
// creation on: the first starts from no commit, and each starts where the one
// before it ended.
func wholeLog(lines []logLine) bool {
	if !zeroID(lines[0].old) {
		return false
	}
	for i := 1; i < len(lines); i++ {
		if lines[i].old != lines[i-1].new {
			return false
		}
	}
	return true
}

// madeHere is every commit the logs of the clone's HEADs and local branches
// name, which is every commit made or checked out in a worktree that is still
// there or on a branch that is. why is set when the logs don't say: one is
// missing, can't be read, has lost lines or is old enough to have. It also
// sets cloned and clonedFrom.
func (l *logReader) madeHere(admins []string) (made map[string]bool, why string) {
	made = map[string]bool{}
	head := filepath.Join(l.common, "logs", "HEAD")
	add := func(p string) (bool, string) {
		lines, err := l.read(p)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return false, ""
			}
			return false, whyLogsBad
		}
		if len(lines) == 0 {
			return false, ""
		}
		if !wholeLog(lines) {
			return false, whyLogsTrimmed
		}
		// The clone's own HEAD is logged from git clone on, so that first
		// line is as old as any line there was. A log that starts any other
		// way (an orphan branch's first commit starts from nothing too) has
		// lost it.
		if p == head {
			from, ok := strings.CutPrefix(lines[0].message, "clone: from ")
			if !ok {
				return false, whyLogsTrimmed
			}
			if time.Since(lines[0].when) >= logsSafeFor {
				return false, whyLogsOld
			}
			// This log is read first, so every other one is held to its date.
			l.cloned, l.clonedFrom = lines[0].when, from
		}
		if l.badDate(lines) {
			return false, whyLogsDates
		}
		for _, line := range lines {
			made[line.old], made[line.new] = true, true
		}
		return true, ""
	}
	for _, dir := range append([]string{l.common}, admins...) {
		found, why := add(filepath.Join(dir, "logs", "HEAD"))
		if why != "" {
			return nil, why
		}
		if !found {
			return nil, whyNoHeadLog
		}
	}
	heads := filepath.Join(l.common, "logs", "refs", "heads")
	err := filepath.WalkDir(heads, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p == heads && errors.Is(err, fs.ErrNotExist) {
				return fs.SkipAll
			}
			return err
		}
		if d.IsDir() {
			return nil
		}
		found, w := add(p)
		if w == "" && !found {
			w = whyLogsTrimmed
		}
		if w != "" {
			why = w
			return fs.SkipAll
		}
		return nil
	})
	if err != nil {
		return nil, whyLogsBad
	}
	if why != "" {
		return nil, why
	}
	return made, ""
}

// onlyFetched says why the log of the remote-tracking ref rf isn't that of a
// copy only ever fetched from remote, "" when it is: no log at all, or a whole
// one that ends at the ref's commit and whose every line is a fetch or a pull
// from remote.
func (l *logReader) onlyFetched(rf ref, remote string) string {
	lines, err := l.read(filepath.Join(l.common, "logs", filepath.FromSlash(rf.Name)))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return ""
	case err != nil:
		return whyLogBad
	case len(lines) == 0:
		return whyLogEmpty
	}
	other := false
	for _, line := range lines {
		if strings.HasPrefix(line.message, "update by push") {
			return whyPushed
		}
		isClone := rf.Name == trackingRefRoot+remote+"/HEAD" && strings.HasPrefix(line.message, "clone: from ")
		other = other || !isClone && !isFetchFrom(line.message, remote)
	}
	switch {
	case other:
		return whyNotAFetch
	case !wholeLog(lines) || lines[len(lines)-1].new != rf.OID:
		return whyLogTrimmed
	case l.badDate(lines):
		return whyLogDates
	}
	return ""
}

// fetchFlags are the only options a fetch or pull line may hold. None takes a
// value or lets the line name more than one repository. The log joins the words of the command line with
// spaces, so a value, attached or not, can hold the remote's name and hide the
// repository after it.
var fetchFlags = map[string]bool{
	"-q": true, "--quiet": true, "-v": true, "--verbose": true, "--progress": true,
	"--all": true, "-a": true, "--append": true, "--atomic": true,
	"-f": true, "--force": true, "-k": true, "--keep": true, "-u": true, "--update-head-ok": true,
	"-p": true, "--prune": true, "--no-prune": true, "-P": true, "--prune-tags": true,
	"-t": true, "--tags": true, "-n": true, "--no-tags": true, "--unshallow": true,
	"--no-recurse-submodules": true, "--no-write-fetch-head": true, "--no-auto-gc": true, "--no-auto-maintenance": true,
	"-r": true, "--rebase": true, "--no-rebase": true, "--ff": true, "--ff-only": true, "--no-ff": true,
	"--autostash": true, "--no-autostash": true,
}

// isFetchFrom reports whether a reflog message is the one git fetch or git
// pull writes for an update from remote: the command line, a colon and what
// happened to the ref. A command line that names no repository fetched the
// default one, the clone's only remote (logsKept), and one that names a path
// or a URL isn't from remote.
func isFetchFrom(message, remote string) bool {
	i := strings.LastIndex(message, ": ")
	if i < 0 {
		return false
	}
	switch message[i+2:] {
	case "storing head", "fast-forward", "forced-update":
	default:
		return false
	}
	words := strings.Fields(message[:i])
	if len(words) == 0 || words[0] != "fetch" && words[0] != "pull" {
		return false
	}
	from := remote
	named := false
	for _, w := range words[1:] {
		switch {
		case strings.HasPrefix(w, "-"):
			if !fetchFlags[w] {
				return false
			}
		case !named:
			from, named = w, true
		}
	}
	return from == remote
}

// reachesMade answers, for each of tips, whether it or a commit in its
// history that isn't in exclude's is in made. One walk serves every tip, so
// the cost grows with the commits they have between them and not with tips
// times commits. A tip with no answer wasn't listed. why is set when the walk
// failed or passed maxTrackingCommits.
func (e *Env) reachesMade(ctx context.Context, t repoTarget, o callOpts, tips, exclude []string, made map[string]bool) (reach map[string]bool, why string) {
	cmd, err := e.gitCommand(ctx, t.Dirs, o, "rev-list", "--topo-order", "--reverse", "--parents", "--stdin")
	if err != nil {
		return nil, whyNotListed
	}
	var in strings.Builder
	for _, id := range tips {
		in.WriteString(id + "\n")
	}
	for _, id := range exclude {
		in.WriteString("^" + id + "\n")
	}
	cmd.Stdin = strings.NewReader(in.String())
	// The cap leaves git killed rather than its output read to the end.
	out := &cappedLines{max: maxTrackingCommits}
	cmd.Stdout = out
	if err := cmd.Run(); err != nil {
		if out.over {
			return nil, whyTooMany
		}
		return nil, whyNotListed
	}
	if out.over {
		return nil, whyTooMany
	}
	reach = map[string]bool{}
	for _, line := range strings.Split(strings.TrimSuffix(out.b.String(), "\n"), "\n") {
		if line == "" {
			continue
		}
		// Parents are listed before their children.
		ids := strings.Fields(line)
		has := made[ids[0]]
		for _, id := range ids {
			if !isObjectID(id) {
				return nil, whyNotListed
			}
			has = has || reach[id]
		}
		reach[ids[0]] = has
	}
	return reach, ""
}

// cappedLines keeps what is written to it until it holds more than max
// lines, then fails the write, which ends the program writing.
type cappedLines struct {
	b     strings.Builder
	lines int
	max   int
	over  bool
}

func (c *cappedLines) Write(p []byte) (int, error) {
	c.lines += strings.Count(string(p), "\n")
	if c.lines > c.max {
		c.over = true
		return 0, errors.New("too many lines")
	}
	return c.b.Write(p)
}
