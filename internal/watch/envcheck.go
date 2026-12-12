package watch

import (
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"unicode"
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
// control character. Such a value could end a line of a unit file or the
// crontab, or put a terminal escape in front of whoever reads it.
func CheckNoControl(name, value string) error {
	for _, r := range value {
		if unicode.IsControl(r) {
			return &EnvValueError{Name: name, Reason: fmt.Sprintf("holds a control character (%U)", r)}
		}
	}
	return nil
}

// CheckPathValue checks one path-valued value: no control character, an
// absolute path, and, after resolving symlinks, outside the workspace (whose
// contents come from cloned repositories), owned by the user (uid) or root,
// and not group- or world-writable. workspaceRoot may be empty when there is
// no workspace to stay out of. A path that doesn't exist fails: there is
// nothing to check the owner of.
func CheckPathValue(name, value, workspaceRoot string, uid int) error {
	if err := CheckNoControl(name, value); err != nil {
		return err
	}
	if value == "" {
		return &EnvValueError{Name: name, Reason: "is empty"}
	}
	if !filepath.IsAbs(value) {
		return &EnvValueError{Name: name, Reason: fmt.Sprintf("is not an absolute path (%s)", value)}
	}
	real, err := filepath.EvalSymlinks(value)
	if err != nil {
		return &EnvValueError{Name: name, Reason: fmt.Sprintf("can't be resolved (%s): %v", value, unwrapPathError(err))}
	}
	if workspaceRoot != "" && within(real, workspaceRoot) {
		return &EnvValueError{Name: name, Reason: fmt.Sprintf("is inside the workspace (%s)", value)}
	}
	if err := checkOwnerMode(real, uid); err != nil {
		return &EnvValueError{Name: name, Reason: fmt.Sprintf("(%s) %v", value, err)}
	}
	return nil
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

// checkOwnerMode refuses a file or directory that is group- or
// world-writable, or owned by anyone but uid or root.
func checkOwnerMode(path string, uid int) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("can't be inspected: %v", unwrapPathError(err))
	}
	owner, ok := fileOwner(info)
	if !ok {
		return errors.New("has no readable owner")
	}
	if owner != uid && owner != 0 {
		return fmt.Errorf("is owned by uid %d, not you or root", owner)
	}
	if info.Mode().Perm()&0o022 != 0 {
		return fmt.Errorf("is group- or world-writable (mode %s)", info.Mode().Perm())
	}
	return nil
}

// fileOwner reads the unix owner of info.
func fileOwner(info fs.FileInfo) (int, bool) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return int(st.Uid), true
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
// or password. NO_PROXY and any other name get only the control-character
// check.
func CheckEndpointValue(name, value string) error {
	if err := CheckNoControl(name, value); err != nil {
		return err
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
		if hasQueryOrFragment(u) {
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
		if hasQueryOrFragment(u) {
			return &EnvValueError{Name: name, Reason: "must not carry a query or fragment"}
		}
	}
	return nil
}

// hasQueryOrFragment reports whether u carries a query (an empty one written
// as a bare "?" included) or a fragment. A token placed there would be written
// into the unit file or crontab block, which hold no credentials.
func hasQueryOrFragment(u *url.URL) bool {
	return u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawFragment != ""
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
	Dropped []string
}

// CheckScheduleEnv checks a captured environment, name by name. Every value
// gets the control-character check; a name outside the allowlist, or one that
// looks like it holds a secret, is refused. PATH is checked entry by entry:
// an entry that fails the path check is dropped (and listed in Dropped), not
// refused, since a shell's PATH routinely holds a relative or shared
// directory. Every other path-valued variable that fails is refused by name,
// since a planted CA file or gh config would be worse than a missing one.
// Endpoint values get CheckEndpointValue. The errors are joined, one per
// variable, in the order of CapturedEnvNames.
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
		if err := CheckNoControl(name, value); err != nil {
			errs = append(errs, err)
			continue
		}
		switch {
		case name == "PATH":
			var kept []string
			for _, entry := range filepath.SplitList(value) {
				if CheckPathValue("PATH entry", entry, workspaceRoot, uid) != nil {
					out.Dropped = append(out.Dropped, entry)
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
// path, and the real file and its directory must be owned by uid or root and
// not be group- or world-writable. The content isn't pinned, since the
// binaries are supposed to change on upgrade.
func CheckBinary(b ScheduleBinary, path string, uid int) error {
	if err := CheckNoControl(b.Name, path); err != nil {
		return err
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return &EnvValueError{Name: b.Name, Reason: fmt.Sprintf("at %s can't be resolved: %v", path, unwrapPathError(err))}
	}
	if b.RealPath == "" {
		return &EnvValueError{Name: b.Name, Reason: "has no recorded real path to check against"}
	}
	if real != b.RealPath {
		return &EnvValueError{Name: b.Name, Reason: fmt.Sprintf("now resolves to %s, not %s as installed", real, b.RealPath)}
	}
	if err := checkOwnerMode(real, uid); err != nil {
		return &EnvValueError{Name: b.Name, Reason: fmt.Sprintf("at %s %v", real, err)}
	}
	if err := checkOwnerMode(filepath.Dir(real), uid); err != nil {
		return &EnvValueError{Name: b.Name, Reason: fmt.Sprintf("directory %s %v", filepath.Dir(real), err)}
	}
	return nil
}
