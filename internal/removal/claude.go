package removal

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"

	"github.com/tsukumogami/niwa/internal/childproc"
	"github.com/tsukumogami/niwa/internal/enginebase"
	"github.com/tsukumogami/niwa/internal/privategroup"
	"github.com/tsukumogami/niwa/internal/watch"
)

// claudeOverrideFlags are the claude rm flags that make Claude Code delete
// what it would otherwise refuse to. niwa never passes either.
var claudeOverrideFlags = []string{"--discard-unpushed", "--force-remove-worktree"}

// NewClaudeEnv resolves what a claude call on the removal path needs and
// nothing else: the PATH filtered against root, claude as findClaude finds
// it, and a fresh scratch directory under home. It is NewEnv for a command
// that runs no git, so it reads no credential helpers. A scratch directory
// that can't be made is recorded, and every claude call then refuses.
func NewClaudeEnv(root, home, pathEnv string) *Env {
	canonRoot := canonical(root)
	dirs := filterPATH(pathEnv, canonRoot)
	e := &Env{
		Root:     canonRoot,
		Home:     home,
		PATH:     strings.Join(dirs, string(os.PathListSeparator)),
		Claude:   findClaude(dirs, home, canonRoot),
		lsRemote: map[string]lsRemoteResult{},
	}
	e.Scratch, e.ScratchErr = NewScratch(home, canonRoot)
	return e
}

// claudeHomeDir is the directory under home that Claude Code's own installer
// puts claude in.
func claudeHomeDir(home string) string { return filepath.Join(home, ".local", "bin") }

// findClaude finds claude on dirs or, when it isn't there, in home's
// ~/.local/bin, so a niwa started with a short PATH, as from a timer, still
// finds it. home is the one the caller's Env is built with, never the process's
// own. The fixed place is held to the PATH's rules, and doesn't join the PATH
// the pass's programs run with.
func findClaude(dirs []string, home, root string) string {
	if p := lookIn(dirs, "claude", root); p != "" {
		return p
	}
	if home == "" {
		return ""
	}
	return lookIn(filterPATH(claudeHomeDir(home), root), "claude", root)
}

// errNoClaude is the refusal of a claude call when claude is in neither place
// findClaude looks.
func (e *Env) errNoClaude() error {
	if e == nil || e.Home == "" {
		return errors.New("no claude on the filtered PATH")
	}
	return fmt.Errorf("no claude on the filtered PATH or in %s", claudeHomeDir(e.Home))
}

// ClaudeCommand builds a claude call made on the removal path: by the
// absolute path findClaude found, with the filtered PATH in its
// environment, run from the empty claude directory under the pass's scratch
// directory, checked for owner and mode first, so no instance's project
// settings or hooks apply to the call. The rest of the environment is the
// person's, since claude needs their authentication. It refuses either of
// claude rm's override flags. The process runs in its own group, which the
// context's end kills.
func (e *Env) ClaudeCommand(ctx context.Context, args ...string) (*exec.Cmd, error) {
	if e == nil || e.Claude == "" {
		return nil, e.errNoClaude()
	}
	for _, a := range args {
		for _, flag := range claudeOverrideFlags {
			if a == flag || strings.HasPrefix(a, flag+"=") {
				return nil, fmt.Errorf("refusing to pass %s to claude", flag)
			}
		}
	}
	dir, err := e.scratchDir(scratchClaude)
	if err != nil {
		return nil, err
	}
	cmd := childproc.Command(ctx, e.Claude, args...)
	cmd.Dir = dir
	cmd.Env = replaceEnv(enginebase.ChildEnviron(), "PATH", e.PATH)
	groupKill(cmd)
	return cmd, nil
}

// replaceEnv returns env with name set to value, every earlier entry for
// name dropped.
func replaceEnv(env []string, name, value string) []string {
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if k, _, ok := strings.Cut(kv, "="); ok && k == name {
			continue
		}
		out = append(out, kv)
	}
	return append(out, name+"="+value)
}

// JobDirFor is the job directory of a session under jobsRoot: the directory
// named by the id, or else the first, by name, whose name is a leading slice
// of the id at least 8 characters long, the layout Claude Code writes. Empty
// when the session has none, and for an id that is empty, "." or "..", or
// holds a path separator or a NUL.
func JobDirFor(jobsRoot, id string) string {
	if jobsRoot == "" || !validJobID(id) {
		return ""
	}
	full := filepath.Join(jobsRoot, id)
	if _, err := os.Lstat(full); err == nil {
		return full
	}
	entries, err := os.ReadDir(jobsRoot)
	if err != nil {
		return ""
	}
	for _, e := range entries {
		name := e.Name()
		if len(name) >= 8 && len(name) <= len(id) && id[:len(name)] == name {
			return filepath.Join(jobsRoot, name)
		}
	}
	return ""
}

// FindJobDir is JobDirFor, with whether an empty result means the session's
// job directory is gone: the jobs root was listed and nothing in it matches
// the id. gone is false whenever niwa can't say that, as for an id JobDirFor
// takes no directory for, an empty one included, a jobs root that can't be
// listed, or a match that turned up between the two reads.
func FindJobDir(jobsRoot, id string) (dir string, gone bool) {
	if dir = JobDirFor(jobsRoot, id); dir != "" || jobsRoot == "" || !validJobID(id) {
		return dir, false
	}
	found, err := vetJobDirFor(jobsRoot, id)
	return "", err == nil && found == ""
}

// vetJobDirFor is JobDirFor for the vet, and for FindJobDir to tell a missing
// directory from an unreadable root: the one directory that is named by the
// id or whose name is a leading slice of the id at least 8 characters long. The exact name and every leading slice are counted
// together. Claude Code writes the job directory under the short id and
// claude rm removes that one, so a second directory, the full id's
// included, means the vet can't tell that the directory it checks is the
// one Claude Code will remove; it fails naming the jobs root. With a single
// directory the result is the one JobDirFor gives. Empty, with no error,
// when there is none.
func vetJobDirFor(jobsRoot, id string) (string, error) {
	entries, err := os.ReadDir(jobsRoot)
	if err != nil {
		return "", vetUnreadable(jobsRoot, "the jobs root can't be listed at %s: %s", jobsRoot, errText(err))
	}
	var found []string
	for _, e := range entries {
		name := e.Name()
		if name == id || (len(name) >= 8 && len(name) <= len(id) && id[:len(name)] == name) {
			found = append(found, name)
		}
	}
	switch len(found) {
	case 0:
		return "", nil
	case 1:
		return filepath.Join(jobsRoot, found[0]), nil
	}
	return "", vetFail(jobsRoot, "more than one job directory in %s matches session %s (%s)", jobsRoot, id, strings.Join(found, ", "))
}

func validJobID(id string) bool {
	return id != "" && id != "." && id != ".." && !strings.ContainsAny(id, "/\\\x00")
}

// VetError is a job-directory vet that failed: the path it names, the same
// on every run over the same tree, and why.
type VetError struct {
	Path   string
	Reason string
	// Remedy is the way out the refusal names, or empty when it names none.
	// With several entries refused it lists each one with its own. It isn't
	// part of Error(), so a caller that bounds the reason's length shows it
	// after the bound, where a long path can't cut it off (VetRemedy).
	Remedy string

	// byHand is Remedy without niwa cleanup in it, for a command whose
	// session cleanup refuses (VetRemedyByHand).
	byHand string
	// blockers is what a vet of the job directory's entries refused, in the
	// order the walk met them; empty when it stopped before them.
	blockers []*VetError
	// kind is what a refused entry inside the job directory is, which picks
	// its way out.
	kind blockerKind
	// clear is set on an entry niwa cleanup can remove itself.
	clear *clearEntry
	// link is where a refused link sat, which picks its Remedy.
	link linkPlace
	// writable is set when the refusal is for group or other write on
	// Path, the jobs root or the job directory.
	writable bool
	// unreadable is set when the vet couldn't finish: a timeout, an entry
	// or a file it couldn't read. Nothing was found, so the refusal is a
	// check that couldn't run (VetClass), and the way out is to run the
	// command again, unless group says what lasts.
	unreadable bool
	// inUse is set when a process uses the job directory, or whether one does
	// couldn't be told (VetInUse).
	inUse bool
	// group is set when the refusal is for a group niwa can't tell the
	// members of, which picks its Remedy.
	group *privategroup.UnknownError
}

func (e *VetError) Error() string { return e.Reason }

// VetRemedy returns the way out a failed job-directory vet names, or "" when
// err isn't a *VetError or names none.
func VetRemedy(err error) string {
	var ve *VetError
	if errors.As(err, &ve) {
		return ve.Remedy
	}
	return ""
}

// VetInUseError is the vet's refusal of the job directory at dir because of
// the running processes, for reason, with remedy as its way out. unread is
// set when whether one uses it couldn't be told, which is a check that
// couldn't run: they couldn't be listed, or the job directory couldn't be
// found again, and dir is then the jobs root.
func VetInUseError(dir, reason, remedy string, unread bool) error {
	return &VetError{Path: dir, Reason: vetReason(dir, "%s: %s", dir, reason), Remedy: remedy, unreadable: unread, inUse: true}
}

// VetInUse reports whether err is a VetInUseError.
func VetInUse(err error) bool {
	var ve *VetError
	return errors.As(err, &ve) && ve.inUse
}

// VetClass says what kind of keep a failed job-directory vet is: a check that
// couldn't run (KeepCouldNotCheck) when the vet couldn't finish, a timeout or
// a file it couldn't read among them, and held (KeepHeld) when it found
// something: a symbolic link, a directory another account owns or can write
// to, an entry that isn't a file or directory. An err that isn't a *VetError
// is held.
func VetClass(err error) KeepClass {
	var ve *VetError
	if errors.As(err, &ve) && ve.unreadable {
		return KeepCouldNotCheck
	}
	return KeepHeld
}

// VetWritablePath returns the directory a failed job-directory vet refused
// because group or others can write to it, the jobs root or the job
// directory, or "" when err isn't such a refusal or something else was refused
// with it.
func VetWritablePath(err error) string {
	var ve *VetError
	if errors.As(err, &ve) && ve.writable {
		return ve.Path
	}
	return ""
}

// writableRemedy is the way out for a jobs root or job directory refused
// for group or other write. niwa changes no mode itself: the rule is that it
// never removes a directory someone else could have written into, and
// clearing the bits first would hide that the directory was open until then.
// The person, who knows whether anyone else could have, clears them on that
// one directory. A Claude Code daemon running under umask 0002 creates every
// job directory this way.
//
// A path that doesn't show as it is in a terminal gets no chmod to paste.
func writableRemedy(p string) string {
	if !watch.ShowsAsIs(p) {
		return WritableWhy + " If nobody else has written to it, remove that write from it and run this again; " + watch.PathCommand("chmod go-w", p) + "."
	}
	return WritableWhy + " " + WritableWayOut(ShellWord(p))
}

// WritableWhy says why a job directory writable by group or others is
// refused. Every command that refuses such a directory prints this sentence.
const WritableWhy = "niwa removes a Claude Code job directory only when no other account can write into it, " +
	"and a Claude Code daemon running under umask 0002 creates them writable by its group."

// WritableWayOut is the way out for one or more refused directories, given
// as the shell words naming them: the person, who knows whether anyone else
// could have written to them, clears the bits.
func WritableWayOut(words string) string {
	return "If nobody else has written to it, remove that write with chmod go-w " + words + " (not recursive) and run this again."
}

// unreadableRemedy is the way out for a vet that couldn't finish: nothing was
// found, so there is nothing to change.
const unreadableRemedy = "niwa couldn't finish checking the job directory, so nothing was removed. Run this again."

// ShellWord is p as one word a POSIX shell reads back as p: unchanged when
// it holds only characters no shell treats specially, single-quoted
// otherwise, so a printed chmod line pasted into a shell names exactly the
// refused directory.
func ShellWord(p string) string {
	if p != "" && strings.IndexFunc(p, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("/._-+:@,", r))
	}) < 0 {
		return p
	}
	return "'" + strings.ReplaceAll(p, "'", `'\''`) + "'"
}

// linkPlace is where a symbolic link the vet refused sat.
type linkPlace int

const (
	// noLink: the refusal isn't about a link.
	noLink linkPlace = iota
	// linkInJobDir: an entry inside the job directory.
	linkInJobDir
	// linkOnTheWay: the job directory itself, the jobs root, or a directory
	// on the way to it.
	linkOnTheWay
)

// onTheWayRemedy is the way out for a link refused on the way to the job
// directory, naming the session by the id Claude Code's removal is given when
// it is a valid one. It doesn't send anyone to remove the session before a
// person has checked where the link points: Claude Code deletes the job
// directory by its own means, which niwa can't see. Only a person can make
// that check, so the text says so rather than naming a command a dispatched
// session would run.
func onTheWayRemedy(rmID string) string {
	session := "session " + rmID
	if !validJobID(rmID) {
		session = "the session"
	}
	return "niwa won't hand a job directory reached through a symbolic link to Claude Code's removal. " +
		"Only a person can go on: run niwa destroy --keep-session, check where the link points, then remove " + session + " in Claude Code."
}

// VetJobDir is the vet that runs before every claude rm. Claude Code deletes
// a session's job directory by its own means, which niwa can't see, so the
// directory is checked first and a failure means no call is made.
//
// jobsRoot is the jobs root removal.ResolveJobsRoot gives, home the person's
// home directory, id the session's full id as claude agents --json --all
// lists it (sessionId), the id the rule's walk finds the job directory by,
// and rmID the id claude rm is given (the listing's short id). The vet:
//
//   - finds the one directory whose name is the id or a leading slice of it
//     (vetJobDirFor); with none, and nothing where claude rm acts, it
//     passes, since there's nothing on disk to protect, and it fails naming
//     the jobs root when there is more than one;
//   - checks the chain to the jobs root: below the home directory, which may
//     itself be a link, no component may be a link, and a jobs root outside
//     the home is checked the same way from its config directory down;
//   - Lstats the jobs root and the job directory: each must be a real
//     directory, not a link, owned by the person's uid, with no group or
//     other write permission, and the job directory must sit on the jobs
//     root's device;
//   - walks the job directory with Lstat, reads each directory's entries
//     sorted by name, and fails on every entry that is neither a regular
//     file, a directory nor a symbolic link, on an entry on another device
//     ("another filesystem at <path>", which it doesn't walk), and on any
//     Lstat or directory read that fails. It goes on past each one, so one
//     failure lists them all, and names the first as its path;
//   - passes a symbolic link inside the job directory only when its target,
//     resolved on disk through an os.Root opened on the job directory (and
//     checked to be the directory the vet Lstat'd), is a regular file on the
//     jobs root's device. The os.Root fails a chain that leaves the job
//     directory at any step and an absolute target, so those are refused
//     with links to directories, dangling links and links to anything else.
//     The one link that leaves the job directory and passes is a PATH shim
//     to a system binary: its target, resolved on disk, is a regular file
//     directly inside /bin, /sbin, /usr/bin or /usr/sbin, owned by root
//     with no group or other write permission, as is that directory
//     (systemBinary). The walk never descends through a link: a passed
//     link's target is either an entry of the job directory, which the walk
//     checks on its own, or such a binary, which claude rm never reaches;
//   - last, Lstats jobsRoot/<rmID>, the path claude rm acts on, and fails
//     naming it unless it is the job directory the vet checked (same device
//     and inode). The file system resolves that name, folding case where the
//     volume does, so a directory whose name differs from the id's only in
//     case, which the vet's own name match doesn't count, fails here. A
//     path that is missing or can't be read fails too, as a missing job
//     directory does.
//
// A context that ends before the vet does fails it too. Every failure is a
// *VetError, and every entry refused inside the job directory, and every
// symbolic link refused at any level, carries a Remedy naming the way out.
// The vet changes nothing: ClearJobDir removes the entries niwa cleanup may.
//
// Removing a path that is a link to a file removes only the link, and a
// recursive delete never descends through one, so a link that ends at a
// regular file inside the job directory can't lead claude rm out of it.
func VetJobDir(ctx context.Context, jobsRoot, home, id, rmID string) error {
	return defaultJobDirVet().run(ctx, jobsRoot, home, id, rmID)
}

// jobDirVet is the vet with its file-system reads as seams, so a test can
// make the other-uid and other-device cases a test host can't make without
// root.
type jobDirVet struct {
	// lstat reads one path without following a link.
	lstat func(string) (os.FileInfo, error)
	// ids reads the owner and the device from what lstat returned.
	ids func(os.FileInfo) (uid uint32, dev uint64, ok bool)
	// uid is the person's uid.
	uid uint32
	// readNames lists a directory's entries, opened without following a
	// link and checked to be the directory lstat read.
	readNames func(dir string, want os.FileInfo) ([]string, error)
	// openRoot opens the os.Root a link's target is resolved through.
	openRoot func(dir string) (*os.Root, error)
	// binDirs are the system binary directories a link may end in when it
	// leaves the job directory (systemBinaryDirs), matched exactly against
	// the directory of the link's resolved target.
	binDirs []string
	// binOwner is the uid a system binary and its directory must be owned
	// by: root.
	binOwner uint32
	// gid reads the group id from what lstat returned.
	gid func(os.FileInfo) (uint32, bool)
	// groupIsPrivate reports whether no account but the person's own can use
	// the group gid. An error is a group it can't tell that of.
	groupIsPrivate func(gid uint32) (bool, error)
}

// systemBinaryDirs is the fixed set of read-only system binary directories
// a link inside a job directory may end in, for a PATH shim such as
// tmp/bash32/bash -> /bin/bash. On Linux with a merged /usr, /bin and /sbin
// are links to /usr/bin and /usr/sbin, and a target resolves into those.
// Package-manager directories (/usr/local/bin, /opt/homebrew/bin) are left
// out on purpose: the person can write to them.
var systemBinaryDirs = []string{"/bin", "/sbin", "/usr/bin", "/usr/sbin"}

func defaultJobDirVet() jobDirVet {
	return jobDirVet{
		lstat:          os.Lstat,
		ids:            statIDs,
		uid:            uint32(os.Getuid()),
		readNames:      vetDirNames,
		openRoot:       os.OpenRoot,
		binDirs:        systemBinaryDirs,
		binOwner:       0,
		gid:            statGID,
		groupIsPrivate: GroupIsPrivate,
	}
}

// statGID reads the group id from a stat result.
func statGID(info os.FileInfo) (uint32, bool) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return st.Gid, true
}

// statIDs reads the owner's uid and the device from a stat result.
func statIDs(info os.FileInfo) (uint32, uint64, bool) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, 0, false
	}
	return st.Uid, uint64(st.Dev), true
}

// vetDirNames opens dir with O_NOFOLLOW|O_DIRECTORY, checks it is the
// directory want describes (same device and inode), and returns its entry
// names sorted.
func vetDirNames(dir string, want os.FileInfo) ([]string, error) {
	fd, err := unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), dir)
	defer f.Close()
	opened, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !sameInode(opened, want) {
		return nil, errors.New("it changed while it was read")
	}
	names, err := f.Readdirnames(-1)
	if err != nil {
		return nil, err
	}
	sort.Strings(names)
	return names, nil
}

// sameInode reports whether a and b describe the same file, by device and
// inode.
func sameInode(a, b os.FileInfo) bool {
	sa, okA := a.Sys().(*syscall.Stat_t)
	sb, okB := b.Sys().(*syscall.Stat_t)
	return okA && okB && sa.Dev == sb.Dev && sa.Ino == sb.Ino
}

// vetReason formats a failure's reason, with path in it shown by
// watch.ShowPath, so no character in it that a terminal hides or acts on
// reaches one.
func vetReason(path, format string, args ...any) string {
	reason := fmt.Sprintf(format, args...)
	if shown := watch.ShowPath(path); path != "" && shown != path {
		reason = strings.ReplaceAll(reason, path, shown)
	}
	return reason
}

func vetFail(path, format string, args ...any) error {
	return &VetError{Path: path, Reason: vetReason(path, format, args...)}
}

// vetWritable is the refusal of the directory at path, whose mode lets group
// or others write to it.
func vetWritable(path string, mode fs.FileMode) error {
	return &VetError{Path: path, Reason: vetReason(path, "%s is writable by group or others (mode %o)", path, mode.Perm()), writable: true}
}

// vetUnreadable is vetFail for a vet that couldn't finish: nothing was
// found, a read failed or time ran out.
func vetUnreadable(path, format string, args ...any) error {
	return &VetError{Path: path, Reason: vetReason(path, format, args...), unreadable: true}
}

// vetGroupUnknown is vetUnreadable for the directory at path, when err keeps
// it from being told whether another account can act on it through its group.
func vetGroupUnknown(path, act string, err error) error {
	through := ""
	var unknown *privategroup.UnknownError
	if errors.As(err, &unknown) {
		through = " through group " + watch.ShowChars(unknown.GroupLabel())
	}
	ve := vetUnreadable(path, "can't tell whether another account can %s %s%s: %s", act, path, through, watch.ShowChars(errText(err))).(*VetError)
	ve.group = unknown
	return ve
}

// groupWayOut is the way out of a refusal for a group niwa can't tell the
// members of. Closing the folder the jobs root sits in settles it whatever the
// group holds, so that is named where the person can do it: the folder is
// theirs and on the way niwa reads. A cause that may pass by itself is left to
// oneWayOut's "run this again".
func (v jobDirVet) groupWayOut(jobsRoot, home string, unknown *privategroup.UnknownError) string {
	if unknown.Transient {
		return ""
	}
	dir, name := filepath.Dir(jobsRoot), watch.ShowChars(unknown.GroupName())
	if info, err := v.lstat(dir); err == nil && info.IsDir() && slices.Contains(vetChain(jobsRoot, home), dir) {
		if uid, _, ok := v.ids(info); ok && uid == v.uid {
			way := "run chmod 700 " + ShellWord(dir) + " and then run this again."
			if !watch.ShowsAsIs(dir) {
				way = "close the folder Claude Code's jobs directory is in to other accounts (mode 700) and then run this again; " + watch.PathCommand("chmod 700", dir) + "."
			}
			return "Running this again gives the same answer. If no other account is in group " + name + ", " + way +
				" That closes the folder to other accounts, for later sessions too."
		}
	}
	return "Running this again gives the same answer until niwa can tell who is in group " + name + ": " + watch.ShowChars(unknown.Error()) + "."
}

// vetLinkFail is vetFail for a symbolic link refused at place; vet fills in
// its Remedy.
func vetLinkFail(place linkPlace, path, format string, args ...any) error {
	ve := &VetError{Path: path, Reason: vetReason(path, format, args...), link: place}
	if place == linkInJobDir {
		ve.kind = blockerEntry
	}
	return ve
}

// run is the vet, with the way out filled in on what it refuses.
func (v jobDirVet) run(ctx context.Context, jobsRoot, home, id, rmID string) error {
	_, err := v.vet(ctx, jobsRoot, home, id, rmID)
	return err
}

// vettedJobDir is the job directory a vet passed: its path and the file info
// the vet's Lstat gave, which every check it passed was made against.
type vettedJobDir struct {
	path string
	info os.FileInfo
}

// vet is run, also giving back the job directory it passed, so a caller that
// opens the directory afterwards can check it holds the inode the vet
// checked rather than whatever the path names by then. It gives the directory
// back with a failure too when only entries inside it were refused.
func (v jobDirVet) vet(ctx context.Context, jobsRoot, home, id, rmID string) (vettedJobDir, error) {
	var got vettedJobDir
	err := v.check(ctx, jobsRoot, home, id, rmID, &got)
	var ve *VetError
	if errors.As(err, &ve) {
		if ve.group != nil {
			ve.Remedy = v.groupWayOut(jobsRoot, home, ve.group)
		}
		ve.Remedy, ve.byHand = wayOut(ve, rmID, false), wayOut(ve, rmID, true)
	}
	return got, err
}

// check is the vet's checks; once every one but the entries' passes it sets
// *got to the job directory they were made against.
func (v jobDirVet) check(ctx context.Context, jobsRoot, home, id, rmID string, got *vettedJobDir) error {
	if jobsRoot == "" || !filepath.IsAbs(jobsRoot) || filepath.Clean(jobsRoot) != jobsRoot {
		ve := vetUnreadable(jobsRoot, "the jobs root %q isn't a clean absolute path", jobsRoot).(*VetError)
		ve.Remedy = fmt.Sprintf("The jobs root niwa was given, %q, isn't a clean absolute path, so running this again gives the same answer: fix where that value comes from (Claude Code's configuration directory or the home directory) and run it again.", jobsRoot)
		return ve
	}
	if err := v.expired(ctx, jobsRoot); err != nil {
		return err
	}
	// guards are the directories whose mode, owner or group the vet relied
	// on to accept a write bit; removedIsVetted reads each one again.
	var guards []guard
	closedOnTheWay := false
	// unknownClosed is the first directory on the way whose group niwa can't
	// tell the members of. With none closed above it, a write bit below can't
	// be called held: the directory might have been the closed one.
	var unknownClosed error
	for _, p := range vetChain(jobsRoot, home) {
		info, err := v.lstat(p)
		if err != nil {
			return vetUnreadable(p, "the jobs root's chain can't be read at %s: %s", p, errText(err))
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			return vetLinkFail(linkOnTheWay, p, "a symbolic link at %s, on the way to the jobs root", p)
		}
		if !info.IsDir() {
			return vetFail(p, "%s, on the way to the jobs root, isn't a directory", p)
		}
		// The first closed directory is enough: no other account can reach
		// anything below it, so the write bits further down are moot.
		if !closedOnTheWay {
			closed, cerr := v.closed(info)
			if cerr != nil && unknownClosed == nil {
				unknownClosed = vetGroupUnknown(p, "reach", cerr)
			}
			if closed {
				closedOnTheWay = true
				guards = append(guards, guard{path: p, vetted: info, closed: true})
			}
		}
	}
	if closedOnTheWay {
		unknownClosed = nil
	}
	// held turns a write-bit refusal into could-not-check while a directory
	// on the way might have closed it.
	held := func(err error) error {
		if unknownClosed != nil && VetWritablePath(err) != "" {
			return unknownClosed
		}
		return err
	}
	rootInfo, err := v.lstat(jobsRoot)
	if err != nil {
		return vetUnreadable(jobsRoot, "the jobs root can't be read at %s: %s", jobsRoot, errText(err))
	}
	rootDev, rootRelaxed, err := v.checkDir(jobsRoot, rootInfo, closedOnTheWay)
	if err != nil {
		return held(err)
	}
	if rootRelaxed {
		guards = append(guards, guard{path: jobsRoot, vetted: rootInfo})
	}

	for _, s := range []string{id, rmID} {
		if !validJobID(s) {
			ve := vetUnreadable(filepath.Join(jobsRoot, s), "the session id %q can't name a job directory", s).(*VetError)
			ve.Remedy = fmt.Sprintf("The session record names session id %q, which can't name a job directory, so running this again gives the same answer: correct or remove that session record and run it again.", s)
			return ve
		}
	}
	jobDir, err := vetJobDirFor(jobsRoot, id)
	if err != nil {
		return err
	}
	if jobDir == "" {
		// No job directory: there is nothing on disk for claude rm to
		// remove, so the vet passes, provided the path claude rm acts on is
		// missing too. Every other check still judges the instance.
		missing := filepath.Join(jobsRoot, rmID)
		if _, err := v.lstat(missing); errors.Is(err, fs.ErrNotExist) {
			return nil
		} else if err != nil {
			return vetUnreadable(missing, "the job directory can't be read at %s, where Claude Code's removal of %s acts: %s", missing, rmID, errText(err))
		}
		return vetFail(missing, "no job directory for session %s, yet %s, where Claude Code's removal of %s acts, is there", id, missing, rmID)
	}
	info, err := v.lstat(jobDir)
	if err != nil {
		return vetUnreadable(jobDir, "the job directory can't be read at %s: %s", jobDir, errText(err))
	}
	dev, relaxed, err := v.checkDir(jobDir, info, closedOnTheWay)
	if err != nil {
		return held(err)
	}
	if relaxed {
		guards = append(guards, guard{path: jobDir, vetted: info})
	}
	if dev != rootDev {
		return vetFail(jobDir, "another filesystem at %s", jobDir)
	}
	root, err := v.openJobRoot(jobDir, info)
	if err != nil {
		return err
	}
	defer root.Close()
	w := jobWalk{v: v, ctx: ctx, root: root, jobDir: jobDir, rootDev: rootDev, groupChecked: relaxed}
	w.walk(jobDir, info)
	for i, ve := range w.found {
		_ = errors.As(held(ve), &w.found[i])
	}
	if err := v.removedIsVetted(jobsRoot, rmID, jobDir, info, guards); err != nil {
		w.refuse(err)
	} else {
		*got = vettedJobDir{path: jobDir, info: info}
	}
	return joinBlockers(w.found)
}

// openJobRoot opens the os.Root links inside jobDir are resolved through,
// and fails unless it is the job directory the vet Lstat'd (same device and
// inode), so a directory swapped in after the Lstat can't be the one a
// link is resolved against.
func (v jobDirVet) openJobRoot(jobDir string, vetted os.FileInfo) (*os.Root, error) {
	root, err := v.openRoot(jobDir)
	if err != nil {
		return nil, vetUnreadable(jobDir, "the job directory can't be opened at %s: %s", jobDir, errText(err))
	}
	opened, err := root.Stat(".")
	if err != nil {
		root.Close()
		return nil, vetUnreadable(jobDir, "the job directory can't be read at %s: %s", jobDir, errText(err))
	}
	if !sameInode(opened, vetted) {
		root.Close()
		return nil, vetFail(jobDir, "the job directory at %s changed while it was checked", jobDir)
	}
	return root, nil
}

// removedIsVetted fails unless jobsRoot/<rmID>, the path claude rm acts on,
// is the job directory the vet checked, by device and inode. The file
// system resolves the name, folding case where the volume does, so this
// catches a directory the vet's case-sensitive name match didn't count. A
// path that is missing or can't be read fails, as a missing job directory
// does.
func (v jobDirVet) removedIsVetted(jobsRoot, rmID, jobDir string, vetted os.FileInfo, guards []guard) error {
	p := filepath.Join(jobsRoot, rmID)
	info, err := v.lstat(p)
	if errors.Is(err, fs.ErrNotExist) {
		return vetFail(p, "no job directory for session %s: %s, where Claude Code's removal of %s acts, is missing", rmID, p, rmID)
	}
	if err != nil {
		return vetUnreadable(p, "the job directory can't be read at %s, where Claude Code's removal of %s acts: %s", p, rmID, errText(err))
	}
	if !sameInode(info, vetted) {
		return vetFail(p, "%s, where Claude Code's removal of %s acts, isn't the job directory the vet checked, %s", p, rmID, jobDir)
	}
	// A directory the vet relied on to accept a write bit is read again, so
	// a mode opened between the vet and the removal refuses.
	for _, g := range guards {
		now, err := v.lstat(g.path)
		if err != nil {
			return vetUnreadable(g.path, "%s can't be read again before Claude Code's removal: %s", g.path, errText(err))
		}
		if now.Mode()&fs.ModeSymlink != 0 || !sameInode(now, g.vetted) {
			return vetFail(g.path, "%s changed after the vet checked it", g.path)
		}
		if g.closed {
			still, cerr := v.closed(now)
			if cerr != nil {
				return vetGroupUnknown(g.path, "reach", cerr)
			}
			if !still {
				return vetFail(g.path, "%s changed after the vet checked it: other accounts can reach it now", g.path)
			}
			continue
		}
		if uid, _, ok := v.ids(now); !ok || uid != v.uid {
			return vetFail(g.path, "%s changed after the vet checked it: its owner changed", g.path)
		}
		ok, err := v.writeOK(g.path, now)
		if err != nil {
			return err
		}
		if !ok {
			return &VetError{Path: g.path, Reason: fmt.Sprintf("%s is writable by group or others (mode %o)", g.path, now.Mode().Perm()), writable: true}
		}
	}
	return nil
}

// guard is a directory the vet relied on to accept a write bit: a closed
// directory on the way (closed), or a jobs root or job directory whose group
// write was accepted because its group is the person's own.
type guard struct {
	path   string
	vetted os.FileInfo
	closed bool
}

// ClosedOnTheWay is the vet's closed-directory rule for the presence read
// (jobstate.CheckPresence): whether a directory on the way from home to the
// jobs root, the root included, is closed to other accounts as closed reads
// it, so no other account can reach the root and its write bits are moot.
// The way is vetChain's, the one the vet walks. A symbolic link or a file on
// the way counts nothing as closed, since the root then lies wherever the
// link leads; the presence read judges the root's own write bits as before.
// An error is a directory on the way that couldn't be read, as the vet
// refuses one, or one whose group couldn't be read with no closed directory
// above it. groupPrivate decides
// whether a directory its group can search is closed, as in the vet; nil
// reads this host's account files.
func ClosedOnTheWay(home string, groupPrivate func(gid uint32) (bool, error)) func(jobsDir string) (bool, error) {
	v := defaultJobDirVet()
	if groupPrivate != nil {
		v.groupIsPrivate = groupPrivate
	}
	return func(jobsDir string) (bool, error) { return v.closedOnTheWay(jobsDir, home) }
}

func (v jobDirVet) closedOnTheWay(jobsRoot, home string) (bool, error) {
	closed := false
	var unknown error
	for _, p := range vetChain(jobsRoot, home) {
		info, err := v.lstat(p)
		if err != nil {
			return false, fmt.Errorf("%s can't be read: %s", p, errText(err))
		}
		if info.Mode()&fs.ModeSymlink != 0 || !info.IsDir() {
			return false, nil
		}
		if closed {
			continue
		}
		c, cerr := v.closed(info)
		if cerr != nil && unknown == nil {
			unknown = fmt.Errorf("whether %s is closed to other accounts can't be read: %s", p, errText(cerr))
		}
		closed = c
	}
	if closed {
		return true, nil
	}
	return false, unknown
}

// closed reports whether no account but the person's own can reach anything
// below info: a directory the person owns that grants search to neither
// others nor, unless the group is the person's own private group, its group.
// An error is a group whose id couldn't be read or whose members can't be
// told, so whether the directory is closed is unknown; it is never read as
// open.
func (v jobDirVet) closed(info os.FileInfo) (bool, error) {
	if !info.IsDir() || info.Mode()&fs.ModeSymlink != 0 {
		return false, nil
	}
	uid, _, ok := v.ids(info)
	if !ok || uid != v.uid {
		return false, nil
	}
	perm := info.Mode().Perm()
	if perm&0o001 != 0 {
		return false, nil
	}
	if perm&0o010 == 0 {
		return true, nil
	}
	gid, ok := v.gid(info)
	if !ok {
		return false, errors.New("its group can't be read")
	}
	private, err := v.groupIsPrivate(gid)
	if err != nil {
		return false, err
	}
	return private, nil
}

// writeOK reports whether the write bits of the directory at p, owned by the
// person, let in no other account: none set, or only the group's, and the
// group is the person's own with no other member. An error is a group it
// can't tell that of, or whose id it couldn't read.
func (v jobDirVet) writeOK(p string, info os.FileInfo) (bool, error) {
	perm := info.Mode().Perm()
	if perm&0o002 != 0 {
		return false, nil
	}
	if perm&0o020 == 0 {
		return true, nil
	}
	gid, ok := v.gid(info)
	if !ok {
		return false, vetUnreadable(p, "the group of %s can't be read", p)
	}
	private, err := v.groupIsPrivate(gid)
	if err != nil {
		return false, vetGroupUnknown(p, "write to", err)
	}
	return private, nil
}

// expired fails the vet, naming where it stopped, once ctx has ended.
func (v jobDirVet) expired(ctx context.Context, at string) error {
	if err := ctx.Err(); err != nil {
		return vetUnreadable(at, "the vet ran out of time at %s", at)
	}
	return nil
}

// checkDir is the check the jobs root and the job directory each pass: a
// real directory, not a link, owned by the person's uid, with no group or
// other write permission. A write bit passes in two cases, either of which
// means no other account could have written into it: a directory on the way
// that no other account can reach (closed), or a group write bit on a
// directory of the person's own private group. It returns the directory's
// device, and whether it passed on the group case, which the caller guards.
func (v jobDirVet) checkDir(p string, info os.FileInfo, closed bool) (dev uint64, relaxed bool, err error) {
	if info.Mode()&fs.ModeSymlink != 0 {
		return 0, false, vetLinkFail(linkOnTheWay, p, "a symbolic link at %s", p)
	}
	if !info.IsDir() {
		return 0, false, vetFail(p, "%s isn't a directory", p)
	}
	uid, dev, ok := v.ids(info)
	if !ok {
		return 0, false, vetUnreadable(p, "the owner and device of %s can't be read", p)
	}
	if uid != v.uid {
		return 0, false, vetFail(p, "%s is owned by uid %d, not the person's", p, uid)
	}
	if info.Mode().Perm()&0o022 != 0 && !closed {
		ok, err := v.writeOK(p, info)
		if err != nil {
			return 0, false, err
		}
		if !ok {
			return 0, false, vetWritable(p, info.Mode())
		}
		relaxed = true
	}
	return dev, relaxed, nil
}

// jobWalk is one vet's walk of a job directory.
type jobWalk struct {
	v   jobDirVet
	ctx context.Context
	// root is the os.Root opened on jobDir, which links are resolved
	// through.
	root    *os.Root
	jobDir  string
	rootDev uint64
	// groupChecked is set when the job directory passed on its group's write
	// bit: each directory under it with a write bit must then pass the same
	// group test, so a subdirectory changed to a shared group still refuses.
	groupChecked bool
	// found is everything refused so far.
	found []*VetError
}

// refuse adds err, a *VetError, to what the walk found.
func (w *jobWalk) refuse(err error) {
	var ve *VetError
	if errors.As(err, &ve) {
		w.found = append(w.found, ve)
	}
}

// walk checks every entry under dir, depth first, in name order, and goes on
// past one it refuses. It reports whether it finished: it stops only once the
// context has ended.
func (w *jobWalk) walk(dir string, dirInfo os.FileInfo) bool {
	v := w.v
	names, err := v.readNames(dir, dirInfo)
	if err != nil {
		w.refuse(vetUnreadable(dir, "the directory %s can't be read: %s", dir, errText(err)))
		return true
	}
	for _, name := range names {
		p := filepath.Join(dir, name)
		if err := v.expired(w.ctx, p); err != nil {
			w.refuse(err)
			return false
		}
		info, err := v.lstat(p)
		if err != nil {
			w.refuse(vetUnreadable(p, "%s can't be read: %s", p, errText(err)))
			continue
		}
		mode := info.Mode()
		if mode&fs.ModeSymlink != 0 {
			// Claude Code deletes the job directory by its own means, and
			// niwa can't tell whether that follows a link, so only a link
			// that ends at a regular file inside the job directory passes.
			// It is never descended: its target is checked as its own entry.
			if err := v.vetLink(w.root, w.jobDir, p, w.rootDev); err != nil {
				w.refuseEntry(err, p, info)
			}
			continue
		}
		if !mode.IsRegular() && !mode.IsDir() {
			w.refuseEntry(vetFail(p, "%s at %s", entryKind(mode), p), p, info)
			continue
		}
		_, dev, ok := v.ids(info)
		if !ok {
			w.refuse(vetUnreadable(p, "the device of %s can't be read", p))
			continue
		}
		if dev != w.rootDev {
			ve := &VetError{Path: p, Reason: vetReason(p, "another filesystem at %s", p), kind: blockerMount}
			w.refuse(ve)
			continue
		}
		if mode.IsDir() {
			if w.groupChecked && mode.Perm()&0o022 != 0 {
				ok, err := v.writeOK(p, info)
				if err != nil {
					w.refuse(err)
				} else if !ok {
					w.refuse(vetWritable(p, mode))
				}
			}
			if !w.walk(p, info) {
				return false
			}
		}
	}
	return true
}

// vetLink passes the link at p, inside jobDir, only when its target,
// resolved on disk through root, is a regular file on the jobs root's
// device. root.Stat follows the link and every link after it on disk, and
// fails on a chain that leaves jobDir at any step and on an absolute
// target, so a lexical join never stands in for where the link ends.
//
// A link root.Stat can't resolve passes in one more case: it ends at a
// system binary (systemBinary). Everything else it can't resolve fails as
// before.
func (v jobDirVet) vetLink(root *os.Root, jobDir, p string, rootDev uint64) error {
	rel, err := filepath.Rel(jobDir, p)
	if err != nil {
		return vetLinkFail(linkInJobDir, p, "a symbolic link at %s, which can't be resolved inside the job directory: %s", p, errText(err))
	}
	target, err := root.Stat(rel)
	if err != nil {
		if v.systemBinary(p) {
			return nil
		}
		return vetLinkFail(linkInJobDir, p, "a symbolic link at %s, which doesn't end at a file inside the job directory: %s", p, errText(err))
	}
	tmode := target.Mode()
	if !tmode.IsRegular() {
		kind := "a directory"
		if !tmode.IsDir() {
			kind = entryKind(tmode)
		}
		return vetLinkFail(linkInJobDir, p, "a symbolic link at %s to %s", p, kind)
	}
	_, dev, ok := v.ids(target)
	if !ok {
		return vetLinkFail(linkInJobDir, p, "a symbolic link at %s to a file whose device can't be read", p)
	}
	if dev != rootDev {
		return vetLinkFail(linkInJobDir, p, "a symbolic link at %s to a file on another filesystem", p)
	}
	return nil
}

// systemBinary reports whether the link at p ends, resolved on disk, at a
// regular file directly inside one of v.binDirs, with that file and that
// directory each owned by v.binOwner and not writable by group or others.
// This is a PATH shim such as tmp/bash32/bash -> /bin/bash.
//
// The match is made on the fully resolved path, never on the link's text or
// on a hop in between: filepath.EvalSymlinks follows every link in the chain
// and cleans the result, so /bin/../etc/x is judged where it ends, and the
// directory must equal a member of the set exactly, so /binx/x and a file
// in a subdirectory of /bin don't match. The owner and mode are read with
// Lstat on that final file and directory, and a directory that is itself a
// link at that point fails. A dangling link, a link to a directory, and a
// link to anything but a regular file all fail. Every failure falls back to
// the refusal vetLink gives today.
//
// Accepting such a link is safe for the same reason a link to a file inside
// is: removing a link removes only the link, and a recursive delete never
// descends through one, so claude rm never reaches the binary.
func (v jobDirVet) systemBinary(p string) bool {
	if len(v.binDirs) == 0 {
		return false
	}
	resolved, err := filepath.EvalSymlinks(p)
	if err != nil || !filepath.IsAbs(resolved) {
		return false
	}
	dir := filepath.Dir(resolved)
	if !slices.Contains(v.binDirs, dir) {
		return false
	}
	dirInfo, err := v.lstat(dir)
	if err != nil || !dirInfo.IsDir() || !v.systemOwned(dirInfo) {
		return false
	}
	info, err := v.lstat(resolved)
	if err != nil || !info.Mode().IsRegular() || !v.systemOwned(info) {
		return false
	}
	return true
}

// systemOwned reports whether info is owned by v.binOwner and not writable
// by group or others.
func (v jobDirVet) systemOwned(info os.FileInfo) bool {
	uid, _, ok := v.ids(info)
	return ok && uid == v.binOwner && info.Mode().Perm()&0o022 == 0
}

// entryKind names what a non-regular, non-directory entry is.
func entryKind(mode fs.FileMode) string {
	switch {
	case mode&fs.ModeSymlink != 0:
		return "a symbolic link"
	case mode&fs.ModeNamedPipe != 0:
		return "a named pipe"
	case mode&fs.ModeSocket != 0:
		return "a socket"
	case mode&fs.ModeDevice != 0:
		return "a device"
	default:
		return "an irregular file"
	}
}

// vetChain is every directory on the way to jobsRoot that must not be a
// link, jobsRoot included: each component below home when jobsRoot lies
// under it, and otherwise the config directory jobsRoot sits in and
// jobsRoot itself.
func vetChain(jobsRoot, home string) []string {
	if home != "" && filepath.IsAbs(home) {
		h := filepath.Clean(home)
		if rel, err := filepath.Rel(h, jobsRoot); err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			var chain []string
			p := h
			for _, part := range strings.Split(rel, string(filepath.Separator)) {
				p = filepath.Join(p, part)
				chain = append(chain, p)
			}
			return chain
		}
	}
	return []string{filepath.Dir(jobsRoot), jobsRoot}
}
