package watch

import (
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"unicode"
	"unicode/utf8"
)

// The value checks a schedule's captured environment gets. Install runs them
// before it writes anything, and a scheduled pass on the cron driver runs them
// again on the values it reads from the install record before it applies
// them, since a record edited after install would otherwise be replayed on a
// clock. A captured value sends the pass's token somewhere (an endpoint) or
// decides what code and configuration it loads (a path), so each is checked
// for what it is, not just by name.

// CapturedEnvNames is the fixed allowlist of non-secret variables install
// captures from the developer's shell, PATH first.
var CapturedEnvNames = []string{
	"PATH",
	"CLAUDE_CONFIG_DIR",
	"CLAUDE_CODE_TMPDIR",
	"XDG_CONFIG_HOME",
	"XDG_STATE_HOME",
	"NIWA_GITHUB_API_URL",
	"GH_HOST",
	"GH_CONFIG_DIR",
	"SSL_CERT_FILE",
	"SSL_CERT_DIR",
	"HTTPS_PROXY",
	"HTTP_PROXY",
	"NO_PROXY",
	"LANG",
}

// pathValuedEnv are the captured variables whose value is one path. PATH is
// path-valued too, entry by entry, and handled on its own.
var pathValuedEnv = []string{
	"CLAUDE_CONFIG_DIR",
	"CLAUDE_CODE_TMPDIR",
	"GH_CONFIG_DIR",
	"XDG_CONFIG_HOME",
	"XDG_STATE_HOME",
	"SSL_CERT_FILE",
	"SSL_CERT_DIR",
}

// secretNameParts mark a variable name as one that may hold a secret. No such
// variable is ever captured, whatever the allowlist says.
var secretNameParts = []string{"TOKEN", "KEY", "SECRET", "PASSWORD", "CREDENTIAL"}

// SecretEnvName reports whether name looks like it holds a secret.
func SecretEnvName(name string) bool {
	upper := strings.ToUpper(name)
	for _, part := range secretNameParts {
		if strings.Contains(upper, part) {
			return true
		}
	}
	return false
}

// EnvValueError is one captured variable that failed its check.
type EnvValueError struct {
	Name   string
	Reason string
}

func (e *EnvValueError) Error() string {
	return fmt.Sprintf("%s %s", e.Name, e.Reason)
}

// CheckNoControl refuses a value or path holding a newline, a NUL or any other
// control character, a format character (Unicode category Cf: the bidi
// controls, zero-width characters and the byte-order mark) or a line or
// paragraph separator (U+2028, U+2029). A control character could end a line
// of a unit file or the crontab, or put a terminal escape in front of whoever
// reads it; a format character makes a value read as something it isn't; a
// separator breaks the line in a terminal.
//
// The zero-width non-joiner and joiner (U+200C, U+200D) pass: they are part
// of ordinary Persian and Indic words and of many emoji, so a folder's name
// may hold them. A byte that isn't UTF-8 passes too, since a real directory's
// name can hold one. CheckEndpointValue refuses both where a token is sent,
// and whatever prints a path uses ShowPath.
//
// The refusal names the character and never repeats the value, which can
// hold a password; CheckPathChars shows a path.
func CheckNoControl(name, value string) error {
	if problem := charProblem(value, false); problem != "" {
		return &EnvValueError{Name: name, Reason: problem}
	}
	return nil
}

// CheckPathChars is CheckNoControl for a path: its refusal also shows the
// path, by ShowPath, and says what lifts it.
func CheckPathChars(name, path string) error {
	if problem := charProblem(path, false); problem != "" {
		return &EnvValueError{Name: name, Reason: fmt.Sprintf(
			"(%s) %s; rename the file or directory with that character in its name, then install again", ShowPath(path), problem)}
	}
	return nil
}

// checkPATHChars checks each entry of a PATH with CheckNoControl's rule. Its
// error joins one refusal per entry at fault, each naming the entry's
// position, counted from 1, and showing its text.
func checkPATHChars(value string) error {
	var errs []error
	for i, entry := range filepath.SplitList(value) {
		if problem := charProblem(entry, false); problem != "" {
			errs = append(errs, &EnvValueError{Name: "PATH", Reason: fmt.Sprintf(
				"entry %d (%s) %s; rename the directory or take the entry off PATH, then install again", i+1, ShowPath(entry), problem)})
		}
	}
	return errors.Join(errs...)
}

// charProblem is the first character value may not hold, as the end of a
// refusal, or "" when there is none. endpoint is for a URL or a host name,
// which may hold neither the zero-width non-joiner and joiner nor a byte that
// isn't UTF-8. A directory's name can hold either, so a path passes with them.
func charProblem(value string, endpoint bool) string {
	for i, r := range value {
		switch {
		case r == utf8.RuneError && endpoint && !strings.HasPrefix(value[i:], "\ufffd"):
			return fmt.Sprintf("holds a byte that isn't UTF-8 (0x%02x)", value[i])
		case unicode.IsControl(r):
			return fmt.Sprintf("holds a control character (%U)", r)
		case (r == '\u200c' || r == '\u200d') && !endpoint:
		case unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp):
			return fmt.Sprintf("holds a format or separator character (%U)", r)
		}
	}
	return ""
}

// CheckPathValue checks one path-valued value: no control character, an
// absolute path, and, after resolving symlinks, outside the workspace (whose
// contents come from cloned repositories), owned by the user (uid) or root,
// and not writable by another user (checkOwnerMode). workspaceRoot may be
// empty when there is no workspace to stay out of. A path that doesn't exist
// fails: there is nothing to check the owner of.
func CheckPathValue(name, value, workspaceRoot string, uid int) error {
	if err := CheckPathChars(name, value); err != nil {
		return err
	}
	if reason := pathProblem(value, workspaceRoot, uid); reason != "" {
		return &EnvValueError{Name: name, Reason: fmt.Sprintf("(%s) %s", ShowPath(value), reason)}
	}
	return nil
}

// pathProblem is CheckPathValue's check of a value already free of control
// characters: the reason it fails, without the value, or "" when it passes.
func pathProblem(value, workspaceRoot string, uid int) string {
	if value == "" {
		return "is empty"
	}
	if !filepath.IsAbs(value) {
		return "is not an absolute path"
	}
	real, err := filepath.EvalSymlinks(value)
	if err != nil {
		return fmt.Sprintf("can't be resolved: %v", unwrapPathError(err))
	}
	if workspaceRoot != "" && within(real, workspaceRoot) {
		return "is inside the workspace"
	}
	if err := checkOwnerMode(real, uid); err != nil {
		return err.Error()
	}
	return ""
}

// within reports whether p, symlinks resolved, is root or inside it. root has
// its own symlinks resolved first, so two spellings of one directory match.
func within(p, root string) bool {
	if r, err := filepath.EvalSymlinks(root); err == nil {
		root = r
	}
	rel, err := filepath.Rel(root, p)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

// checkOwnerMode refuses a file or directory that another user can write: one
// owned by anyone but uid or root, one that is world-writable, or one that is
// group-writable by a group someone else can belong to. A group-writable path
// passes only when uid owns it and its group is one only uid can belong to
// (userPrivateGroup), which is what Ubuntu's umask 0002 and per-user groups
// produce under the home directory. The exception needs uid as the owner: a
// group-writable path owned by root (or anyone else) wasn't made by uid's
// umask, so it's refused even when its group happens to be uid's.
func checkOwnerMode(path string, uid int) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("can't be inspected: %v", unwrapPathError(err))
	}
	owner, gid, ok := fileOwner(info)
	if !ok {
		return errors.New("has no readable owner")
	}
	if owner != uid && owner != 0 {
		return fmt.Errorf("is owned by uid %d, not you or root", owner)
	}
	perm := info.Mode().Perm()
	if perm&0o002 != 0 {
		return fmt.Errorf("is world-writable (mode %s); %s", info.Mode(), pathCommand("chmod o-w", path))
	}
	if perm&0o020 != 0 && (owner != uid || !userPrivateGroup(gid, uid)) {
		return fmt.Errorf("is group-writable (mode %s) by group %d, which a user other than you can belong to; %s", info.Mode(), gid, pathCommand("chmod g-w", path))
	}
	return nil
}

// The local account files userPrivateGroup reads. Tests point them at fakes.
var (
	groupFile  = "/etc/group"
	passwdFile = "/etc/passwd"
)

// userPrivateGroup reports whether gid is a group only uid can belong to:
// groupFile lists it with no member but uid's user, and no passwdFile entry
// but uid's has it as its primary group. It reads only the local files and
// fails closed: an unreadable file, uid or gid not listed, or an NIS compat
// line ("+" or "-"), which could pull in members from elsewhere, all report
// false. A group known only to a directory service (LDAP, sssd) is therefore
// never taken as private.
func userPrivateGroup(gid, uid int) bool {
	name := ""
	ok := scanAccountFile(passwdFile, func(f []string) bool {
		if len(f) < 4 {
			return false
		}
		u, err1 := strconv.Atoi(f[2])
		g, err2 := strconv.Atoi(f[3])
		if err1 != nil || err2 != nil {
			return false
		}
		if u == uid {
			name = f[0]
			return true
		}
		return g != gid
	})
	if !ok || name == "" {
		return false
	}
	listed := false
	ok = scanAccountFile(groupFile, func(f []string) bool {
		if len(f) < 4 {
			return false
		}
		g, err := strconv.Atoi(f[2])
		if err != nil {
			return false
		}
		if g != gid {
			return true
		}
		listed = true
		for _, m := range strings.Split(f[3], ",") {
			if m != "" && m != name {
				return false
			}
		}
		return true
	})
	return ok && listed
}

// scanAccountFile calls each with the colon-separated fields of every
// non-empty, non-comment line of path until each returns false. It reports
// false then, when path can't be read, or on an NIS compat line.
func scanAccountFile(path string, each func([]string) bool) bool {
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(data), "\n") {
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "+") || strings.HasPrefix(line, "-") {
			return false
		}
		if !each(strings.Split(line, ":")) {
			return false
		}
	}
	return true
}

// fileOwner reads the unix owner and group of info.
func fileOwner(info fs.FileInfo) (uid, gid int, ok bool) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, 0, false
	}
	return int(st.Uid), int(st.Gid), true
}

// unwrapPathError drops the path a *fs.PathError repeats, since the caller
// already names it.
func unwrapPathError(err error) error {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Err
	}
	return err
}

// CheckEndpointValue checks a value that decides where the pass's token or
// traffic goes. NIWA_GITHUB_API_URL must be an https URL with no user or
// password; GH_HOST must be a bare host name; a proxy URL must carry no user
// or password. NO_PROXY and any other name get only the character check. The
// four endpoints and NO_PROXY are host names and URLs, so for them it refuses
// the zero-width joiners and bytes that aren't UTF-8 too; LANG isn't one, and
// gets CheckNoControl's rule.
func CheckEndpointValue(name, value string) error {
	if problem := charProblem(value, name != "LANG"); problem != "" {
		return &EnvValueError{Name: name, Reason: problem}
	}
	switch name {
	case "NIWA_GITHUB_API_URL":
		u, err := url.Parse(value)
		if err != nil {
			return &EnvValueError{Name: name, Reason: "is not a URL"}
		}
		if u.Scheme != "https" {
			return &EnvValueError{Name: name, Reason: "must be an https URL"}
		}
		if u.User != nil {
			return &EnvValueError{Name: name, Reason: "must not carry a user or password"}
		}
		if u.Host == "" {
			return &EnvValueError{Name: name, Reason: "names no host"}
		}
		if hasQueryOrFragment(u, value) {
			return &EnvValueError{Name: name, Reason: "must not carry a query or fragment"}
		}
	case "GH_HOST":
		if !bareHostName(value) {
			return &EnvValueError{Name: name, Reason: "must be a bare host name"}
		}
	case "HTTPS_PROXY", "HTTP_PROXY":
		// Go's proxy handling and curl both read a value with no scheme as
		// http://<value>, so "user:pw@proxy:3128" carries a live password even
		// though url.Parse takes "user" as its scheme and reports no user. Any
		// '@' is refused outright, and a scheme-less value is parsed the way
		// those clients read it.
		if strings.Contains(value, "@") {
			return &EnvValueError{Name: name, Reason: "must not carry a user or password"}
		}
		parsed := value
		if !strings.Contains(parsed, "://") {
			parsed = "http://" + parsed
		}
		u, err := url.Parse(parsed)
		if err != nil {
			return &EnvValueError{Name: name, Reason: "is not a URL"}
		}
		if u.User != nil {
			return &EnvValueError{Name: name, Reason: "must not carry a user or password"}
		}
		if u.Host == "" {
			return &EnvValueError{Name: name, Reason: "names no host"}
		}
		if hasQueryOrFragment(u, value) {
			return &EnvValueError{Name: name, Reason: "must not carry a query or fragment"}
		}
	}
	return nil
}

// hasQueryOrFragment reports whether u, parsed from raw, carries a query (an
// empty one written as a bare "?" included) or a fragment (a bare "#"
// included, which url.URL doesn't record, so raw is read for it). A token
// placed there would be written into the unit file or crontab block, which
// hold no credentials.
func hasQueryOrFragment(u *url.URL, raw string) bool {
	return u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawFragment != "" || strings.Contains(raw, "#")
}

// bareHostName reports whether s is a DNS host name: dot-separated labels of
// letters, digits and hyphens, no label starting or ending with a hyphen. No
// scheme, port, path or user.
func bareHostName(s string) bool {
	if s == "" || len(s) > 253 {
		return false
	}
	for _, label := range strings.Split(s, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, r := range label {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-') {
				return false
			}
		}
	}
	return true
}

// CheckedEnv is CheckScheduleEnv's answer: the values that passed, and the
// PATH entries it dropped.
type CheckedEnv struct {
	Values  map[string]string
	Dropped []DroppedEntry
}

// DroppedEntry is a PATH entry CheckScheduleEnv dropped, and why: the reason
// reads after the entry, as in "dropped PATH entry <Entry>: <Reason>".
type DroppedEntry struct {
	Entry  string
	Reason string
}

// CheckScheduleEnv checks a captured environment, name by name. Every value
// gets the control-character check; a name outside the allowlist, or one that
// looks like it holds a secret, is refused. PATH is checked entry by entry:
// an entry that fails the path check is dropped (and listed in Dropped), not
// refused, since a shell's PATH routinely holds a relative or shared
// directory. Every other path-valued variable that fails is refused by name,
// since a planted CA file or gh config would be worse than a missing one.
// Endpoint values get CheckEndpointValue. The errors are joined, one per
// variable (for PATH, one per entry holding a refused character), in the
// order of CapturedEnvNames.
func CheckScheduleEnv(env map[string]string, workspaceRoot string, uid int) (CheckedEnv, error) {
	out := CheckedEnv{Values: make(map[string]string, len(env))}
	var errs []error
	names := make([]string, 0, len(env))
	for name := range env {
		names = append(names, name)
	}
	slices.SortFunc(names, func(a, b string) int {
		return envOrder(a) - envOrder(b)
	})
	for _, name := range names {
		value := env[name]
		if SecretEnvName(name) {
			errs = append(errs, &EnvValueError{Name: name, Reason: "may hold a secret and is never captured"})
			continue
		}
		if !slices.Contains(CapturedEnvNames, name) {
			errs = append(errs, &EnvValueError{Name: name, Reason: "is not a variable a schedule captures"})
			continue
		}
		switch {
		case name == "PATH":
			// A character refused in one entry refuses PATH: it isn't
			// dropped, since the person can't see what to fix.
			if err := checkPATHChars(value); err != nil {
				errs = append(errs, err)
				continue
			}
			var kept []string
			for _, entry := range filepath.SplitList(value) {
				// Every entry passed the character check above.
				if reason := pathProblem(entry, workspaceRoot, uid); reason != "" {
					out.Dropped = append(out.Dropped, DroppedEntry{Entry: entry, Reason: reason})
					continue
				}
				kept = append(kept, entry)
			}
			out.Values[name] = strings.Join(kept, string(os.PathListSeparator))
		case slices.Contains(pathValuedEnv, name):
			if err := CheckPathValue(name, value, workspaceRoot, uid); err != nil {
				errs = append(errs, err)
				continue
			}
			out.Values[name] = value
		default:
			if err := CheckEndpointValue(name, value); err != nil {
				errs = append(errs, err)
				continue
			}
			out.Values[name] = value
		}
	}
	return out, errors.Join(errs...)
}

// envOrder is name's place in CapturedEnvNames, unknown names last, so the
// errors CheckScheduleEnv joins come out in a fixed order.
func envOrder(name string) int {
	if i := slices.Index(CapturedEnvNames, name); i >= 0 {
		return i
	}
	return len(CapturedEnvNames)
}

// CheckBinary checks a binary a scheduled pass is about to run against what
// install recorded: path, as resolved now, must resolve to the recorded real
// path, neither may hold a character CheckNoControl refuses, and the real file and its directory must be owned by uid or root and
// not be writable by another user (checkOwnerMode). The content isn't pinned, since the
// binaries are supposed to change on upgrade.
func CheckBinary(b ScheduleBinary, path string, uid int) error {
	if err := CheckPathChars(b.Name, path); err != nil {
		return err
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return &EnvValueError{Name: b.Name, Reason: fmt.Sprintf("at %s can't be resolved: %v", ShowPath(path), unwrapPathError(err))}
	}
	if problem := charProblem(real, false); problem != "" {
		return &EnvValueError{Name: b.Name, Reason: fmt.Sprintf(
			"at %s resolves to %s, which %s; rename the file or directory with that character in its name, then install again",
			ShowPath(path), ShowPath(real), problem)}
	}
	if b.RealPath == "" {
		return &EnvValueError{Name: b.Name, Reason: "has no recorded real path to check against"}
	}
	if real != b.RealPath {
		return &EnvValueError{Name: b.Name, Reason: fmt.Sprintf("now resolves to %s, not %s as installed", ShowPath(real), ShowPath(b.RealPath))}
	}
	if err := checkOwnerMode(real, uid); err != nil {
		return &EnvValueError{Name: b.Name, Reason: fmt.Sprintf("at %s %v", ShowPath(real), err)}
	}
	if err := checkOwnerMode(filepath.Dir(real), uid); err != nil {
		return &EnvValueError{Name: b.Name, Reason: fmt.Sprintf("directory %s %v", ShowPath(filepath.Dir(real)), err)}
	}
	return nil
}
