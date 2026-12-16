// Package sandboxbin settles which bubblewrap binary niwa's sandbox runs, and
// which binaries the AppArmor profile `niwa setup-sandbox` installs covers.
//
// Every caller that runs bwrap, probes it or writes a profile for it resolves
// it here, the same way: the first bwrap on PATH, with every symlink followed
// to the file the kernel executes. AppArmor attaches a profile by that
// resolved path, so a profile written for a symlink (tsuku's
// ~/.tsuku/tools/current/bwrap, say) never matches, and a process whose PATH
// finds a different bwrap first (a distro /usr/bin/bwrap) runs a binary the
// profile doesn't cover.
package sandboxbin

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// ProfilePath is where `niwa setup-sandbox` installs its AppArmor profile.
const ProfilePath = "/etc/apparmor.d/niwa-bwrap"

// ProfileName is the profile's name inside that file.
const ProfileName = "niwa-bwrap"

// FixCommand is the command that installs or updates the profile.
const FixCommand = "niwa setup-sandbox"

// LookPath finds a program on PATH, as exec.LookPath does.
type LookPath func(string) (string, error)

// Resolve finds name with lookPath and returns its absolute path with every
// symlink followed: the binary that actually runs, and the path AppArmor
// matches a profile's attachment against.
func Resolve(name string, lookPath LookPath) (string, error) {
	p, err := lookPath(name)
	if err != nil {
		return "", err
	}
	if p, err = filepath.Abs(p); err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(p)
	if err != nil {
		return "", fmt.Errorf("resolving %s: %w", p, err)
	}
	return resolved, nil
}

// tsukuVersionedDir matches the directory tsuku installs one bubblewrap
// version into, bubblewrap-<version>.
var tsukuVersionedDir = regexp.MustCompile(`^bubblewrap-[A-Za-z0-9._+-]+$`)

// plainPath holds the characters an attachment may carry unquoted without
// AppArmor reading any of them as a glob or a separator.
var plainPath = regexp.MustCompile(`^/[A-Za-z0-9._/+-]*$`)

// FileOwner reports the uid that owns the file fi describes, and false where
// the platform doesn't say.
type FileOwner func(fi os.FileInfo) (uint32, bool)

// Attachment returns the attachment the profile gets for the resolved bwrap.
//
// For a tsuku install, <tools>/bubblewrap-<version>/bin/bwrap, it is a glob
// over the version, <tools>/bubblewrap-*/bin/bwrap, so a tsuku upgrade that
// moves the binary to a new version directory stays covered without a second
// privileged step. AppArmor's `*` doesn't cross a `/`, so the glob matches only
// a bin/bwrap one version directory below <tools>.
//
// The glob grants the userns capability to no one who couldn't already get it
// with the exact path: whoever can write <tools>/bubblewrap-<version>/bin can
// already put any binary at the exact path the profile names. Attachment
// checks that this holds before it widens: <tools>, every bubblewrap-* entry
// under it, its bin directory and the binary must all belong to one user and
// be writable by no group or other user. When anything fails that check, or
// the path isn't a tsuku layout, or it holds a character AppArmor would read
// specially, the attachment is the exact resolved path, as before.
//
// The check holds at the moment it runs. AppArmor can't make an attachment
// depend on ownership, so a version directory added later with looser
// permissions would match the glob too; CheckPrivate repeats the check
// against an installed glob, and the watch preflight refuses when it fails.
func Attachment(resolved string, lstat func(string) (os.FileInfo, error), owner FileOwner) string {
	glob, ok := tsukuGlob(resolved)
	if !ok || !plainPath.MatchString(resolved) {
		return resolved
	}
	tools := filepath.Dir(filepath.Dir(filepath.Dir(resolved)))
	uid, ok := privateTo(tools, lstat, owner, true)
	if !ok {
		return resolved
	}
	matches, err := filepath.Glob(filepath.Join(tools, "bubblewrap-*"))
	if err != nil || len(matches) == 0 {
		return resolved
	}
	for _, m := range matches {
		// Each existing version directory, its bin and its bwrap must be the
		// same user's. A bin or bwrap not there yet can be created only by
		// whoever may write the directory above it, which the step before
		// checked.
		steps := []struct {
			path string
			dir  bool
		}{{m, true}, {filepath.Join(m, "bin"), true}, {filepath.Join(m, "bin", "bwrap"), false}}
		for i, s := range steps {
			if i > 0 {
				if _, err := lstat(s.path); errors.Is(err, os.ErrNotExist) {
					break
				}
			}
			u, ok := privateTo(s.path, lstat, owner, s.dir)
			if !ok || u != uid {
				return resolved
			}
		}
	}
	return glob
}

// privateTo reports the owner of p when p is a real directory (wantDir) or a
// regular file (otherwise), not a symlink, writable by its owner alone.
func privateTo(p string, lstat func(string) (os.FileInfo, error), owner FileOwner, wantDir bool) (uint32, bool) {
	fi, err := lstat(p)
	if err != nil || fi.Mode()&os.ModeSymlink != 0 {
		return 0, false
	}
	if wantDir != fi.IsDir() || (!wantDir && !fi.Mode().IsRegular()) {
		return 0, false
	}
	if fi.Mode().Perm()&0o022 != 0 {
		return 0, false
	}
	return owner(fi)
}

// tsukuGlob returns the version glob for a path in tsuku's layout,
// <tools>/bubblewrap-<version>/bin/bwrap.
func tsukuGlob(resolved string) (string, bool) {
	if filepath.Base(resolved) != "bwrap" {
		return "", false
	}
	bin := filepath.Dir(resolved)
	if filepath.Base(bin) != "bin" {
		return "", false
	}
	version := filepath.Dir(bin)
	if !tsukuVersionedDir.MatchString(filepath.Base(version)) {
		return "", false
	}
	tools := filepath.Dir(version)
	if filepath.Base(tools) != "tools" {
		return "", false
	}
	return filepath.Join(tools, "bubblewrap-*", "bin", "bwrap"), true
}

// Covers reports whether a profile attached at attachment applies to the
// binary at resolved. A `*` in attachment matches within one path component,
// as it does in AppArmor; any other attachment must equal resolved.
func Covers(attachment, resolved string) bool {
	if attachment == "" || resolved == "" {
		return false
	}
	if !strings.Contains(attachment, "*") {
		return attachment == resolved
	}
	ok, err := filepath.Match(attachment, resolved)
	return err == nil && ok
}

// ParseAttachment returns the attachment of the niwa-bwrap profile in a
// profile file's content, and false when the content declares none.
func ParseAttachment(content string) (string, bool) {
	for _, line := range strings.Split(content, "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) >= 3 && fields[0] == "profile" && fields[1] == ProfileName {
			return strings.Trim(fields[2], `"`), true
		}
	}
	return "", false
}

// Installed reads the attachment of the profile installed at path. ok is
// false when the file doesn't exist, can't be read or names no attachment.
func Installed(path string) (attachment string, ok bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	return ParseAttachment(string(data))
}

// Uncovered describes a bwrap the installed profile doesn't apply to.
type Uncovered struct {
	// Profile is the profile file's path.
	Profile string
	// Attachment is the binary, or the glob of binaries, the profile covers.
	Attachment string
	// Resolved is the bwrap niwa resolved and would run.
	Resolved string
}

// SameInstall reports whether the resolved bwrap belongs to the install the
// profile was written for: a newer bubblewrap version in the same tsuku tools
// directory as an exact-path profile, whose version glob would still cover
// the path the profile covers now. Only then does rerunning FixCommand keep
// everything the profile covers today. Anything else (a bwrap from another
// tsuku home, a distro bwrap earlier on PATH) is another install: the profile
// holds one attachment, so a rerun would move it there and the bwrap it
// covers now would lose the sandbox.
func (u Uncovered) SameInstall() bool {
	glob, ok := tsukuGlob(u.Resolved)
	if !ok || strings.Contains(u.Attachment, "*") {
		return false
	}
	return Covers(glob, u.Attachment)
}

// Error says which profile covers what and which binary niwa would run. For
// a bwrap in the same install it names the command that updates the profile;
// for another install it says the profile covers only the bwrap it was
// installed for and that rerunning that command would move it.
func (u Uncovered) Error() string {
	if u.SameInstall() {
		return fmt.Sprintf("the AppArmor profile %s covers %s, but niwa resolved bwrap to %s, which it doesn't cover; run '%s' to update the profile for this binary",
			u.Profile, u.Attachment, u.Resolved, FixCommand)
	}
	return fmt.Sprintf("the AppArmor profile %s covers only the bwrap it was installed for, %s, and niwa resolved bwrap to %s, which it doesn't cover; the profile holds one attachment, so '%s' run from here would move the profile to this bwrap and %s would lose the sandbox",
		u.Profile, u.Attachment, u.Resolved, FixCommand, u.Attachment)
}

// Choices lists what the person can do about a bwrap from another install,
// one line each, for a refusal to print after Error. It names the tsuku home
// the profile covers when the attachment is in tsuku's layout. Turning the
// sandbox off isn't among them: a refusal prints OffNote after the choices.
func (u Uncovered) Choices() []string {
	useCovered := "run a niwa whose PATH finds a bwrap matching " + u.Attachment + " first"
	if home, ok := tsukuHome(u.Attachment); ok {
		useCovered = "run the niwa installed under " + home + ", or any niwa whose PATH finds a bwrap matching " + u.Attachment + " first"
	}
	return []string{
		useCovered,
		fmt.Sprintf("run '%s' from here to move the profile to %s: a privileged change that trusts that path instead, after which %s is no longer covered", FixCommand, u.Resolved, u.Attachment),
	}
}

// OffNote is what every sandbox refusal says about watch_sandbox=off, after
// its choices and apart from them. Agent sessions read these refusals too,
// and a peer bullet reads as a fix to take; the note keeps the setting
// visible to the person while saying it isn't a fix, it drops the no-egress
// protection, and a session must not set it to get past the refusal. Each
// line carries the refusal's two-space indent, and the note never starts a
// refusal: scheduled passes and the failure notice keep only the first line.
const OffNote = "  not a fix: watch_sandbox=off dispatches with no sandbox and removes the no-egress protection.\n" +
	"  Turning the sandbox off is the person's decision; a session must not set it to get past this error, and asks a person instead."

// tsukuHome returns the tsuku home an attachment in tsuku's layout belongs
// to: the parent of its tools directory, for an exact path or a version glob.
func tsukuHome(attachment string) (string, bool) {
	if filepath.Base(attachment) != "bwrap" {
		return "", false
	}
	bin := filepath.Dir(attachment)
	version := filepath.Dir(bin)
	tools := filepath.Dir(version)
	if filepath.Base(bin) != "bin" || filepath.Base(tools) != "tools" {
		return "", false
	}
	if v := filepath.Base(version); v != "bubblewrap-*" && !tsukuVersionedDir.MatchString(v) {
		return "", false
	}
	return filepath.Dir(tools), true
}

// Loosened describes an installed glob profile whose directories no longer
// pass the check Attachment made before it widened: a bubblewrap version
// added later with looser permissions, or a directory opened up after setup.
// AppArmor attaches by path alone, so the profile now lets whoever can write
// there run a binary with the userns capability.
type Loosened struct {
	// Profile is the profile file's path.
	Profile string
	// Attachment is the glob the profile covers.
	Attachment string
	// Resolved is the bwrap niwa resolved, and the exact path a rerun of
	// FixCommand narrows the profile to.
	Resolved string
}

// Error says what the profile covers, that its directories are no longer
// private, and the command that narrows it.
func (l Loosened) Error() string {
	return fmt.Sprintf("the AppArmor profile %s covers every bwrap matching %s, but those directories are no longer owned by one user and closed to writes by everyone else; run '%s' to narrow the profile to %s",
		l.Profile, l.Attachment, FixCommand, l.Resolved)
}

// CheckPrivate returns a Loosened error when the profile installed at path is
// a glob covering resolved that Attachment, run now, would no longer write:
// the ownership and permission check that justified the glob has stopped
// holding since setup. It returns nil when there is no profile, the profile
// is an exact path, or the glob still holds.
func CheckPrivate(path, resolved string, lstat func(string) (os.FileInfo, error), owner FileOwner) error {
	attachment, ok := Installed(path)
	if !ok || !strings.Contains(attachment, "*") || !Covers(attachment, resolved) {
		return nil
	}
	if Attachment(resolved, lstat, owner) == attachment {
		return nil
	}
	return Loosened{Profile: path, Attachment: attachment, Resolved: resolved}
}

// CheckCovered returns an Uncovered error when the profile installed at path
// exists and doesn't cover resolved, and nil otherwise, including when there
// is no profile at all (a host that needs none).
func CheckCovered(path, resolved string) error {
	attachment, ok := Installed(path)
	if !ok || Covers(attachment, resolved) {
		return nil
	}
	return Uncovered{Profile: path, Attachment: attachment, Resolved: resolved}
}
