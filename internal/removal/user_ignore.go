package removal

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// UserGitEnv is the part of the person's environment that decides which
// configuration and ignore files their own git reads: XDG_CONFIG_HOME, and
// git's GIT_CONFIG_SYSTEM, GIT_CONFIG_GLOBAL and GIT_CONFIG_NOSYSTEM. An
// empty field is unset.
type UserGitEnv struct {
	XDGConfigHome  string
	ConfigSystem   string
	ConfigGlobal   string
	ConfigNoSystem string
}

// UserGitEnvFrom reads UserGitEnv through getenv (os.Getenv for the running
// process).
func UserGitEnvFrom(getenv func(string) string) UserGitEnv {
	return UserGitEnv{
		XDGConfigHome:  getenv("XDG_CONFIG_HOME"),
		ConfigSystem:   getenv("GIT_CONFIG_SYSTEM"),
		ConfigGlobal:   getenv("GIT_CONFIG_GLOBAL"),
		ConfigNoSystem: getenv("GIT_CONFIG_NOSYSTEM"),
	}
}

// HiddenByUserIgnore answers which of files, untracked paths relative to the
// root of the working tree at tree, the person's own `git status` doesn't
// show because their per-user ignore file ignores them.
//
// Every status on the removal path reads a repository whose own
// configuration names no excludes file with core.excludesFile set empty, so
// the per-user ignore file never hides work there: a file only it ignores is
// counted, and a forced removal deletes it. The person checks with their own
// git status, which reads that file, so such a file is one they can't see.
// This names them.
//
// The per-user ignore file is the core.excludesFile the person's own git
// reads at the system and global levels, includes followed (see
// userExcludesFile), else git's default, $XDG_CONFIG_HOME/git/ignore, else
// ~/.config/git/ignore. A repository whose own configuration names an
// excludes file has its status read with that file, so nothing counted
// there is hidden, and none is asked about. No ignore file, or none named
// that exists, hides nothing.
//
// It runs git through the removal path's builder, with the configuration
// check before the call, and reads only: git config at the system and
// global levels, and check-ignore. An error means the answer couldn't be
// read, and says why; the caller marks nothing and reports it.
func (e *Env) HiddenByUserIgnore(ctx context.Context, tree string, files []string, user UserGitEnv) ([]string, error) {
	if len(files) == 0 {
		return nil, nil
	}
	if !filepath.IsAbs(tree) {
		return nil, fmt.Errorf("the working tree must be an absolute path, not %q", tree)
	}
	if e == nil {
		return nil, errors.New("no git on the filtered PATH")
	}
	r := scanDirs(tree)
	rc, err := e.recheckConfig(ctx, r)
	if err != nil {
		return nil, err
	}
	if !rc.excludesUnset {
		return nil, nil
	}
	ignore, err := e.userExcludesFile(ctx, r, user)
	if err != nil || ignore == "" {
		return nil, err
	}
	st, err := os.Stat(ignore)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return nil, nil
	case err != nil:
		return nil, fmt.Errorf("your ignore file %s can't be read: %v", ignore, err)
	case !st.Mode().IsRegular():
		// git reads no patterns from anything but a file.
		return nil, nil
	}
	cmd, err := e.gitCommand(ctx, r, callOpts{config: []string{"core.excludesFile=" + ignore}}, "check-ignore", "-z", "--stdin")
	if err != nil {
		return nil, err
	}
	cmd.Stdin = strings.NewReader(strings.Join(files, "\x00") + "\x00")
	out, err := run(cmd)
	if err != nil {
		if cmd.ProcessState != nil && cmd.ProcessState.ExitCode() == 1 {
			// check-ignore exits 1 when it ignores none of them.
			return nil, nil
		}
		return nil, fmt.Errorf("asking git which files your ignore file hides: %v", err)
	}
	var hidden []string
	for _, p := range strings.Split(string(out), "\x00") {
		if p != "" {
			hidden = append(hidden, p)
		}
	}
	return hidden, nil
}

// userExcludesFile is the per-user ignore file the person's own git reads in
// the repository r, as HiddenByUserIgnore describes it; "" when the person's
// configuration names an empty one, which hides nothing.
//
// It reads core.excludesFile with `git config --system` and then
// `git config --global` (the global value winning), each with --includes,
// so an [include] or a matching [includeIf] is followed as the person's git
// follows it. The scope flags keep the repository's own configuration from
// supplying the value; the read runs in r so a gitdir condition matches as
// it would for the person. Neither read sets aside the system or global file
// the way every other git call on the removal path does, and each takes the
// person's own XDG_CONFIG_HOME, GIT_CONFIG_SYSTEM, GIT_CONFIG_GLOBAL and
// GIT_CONFIG_NOSYSTEM.
func (e *Env) userExcludesFile(ctx context.Context, r repoDirs, user UserGitEnv) (string, error) {
	for _, kv := range [][2]string{
		{"XDG_CONFIG_HOME", user.XDGConfigHome},
		{"GIT_CONFIG_SYSTEM", user.ConfigSystem},
		{"GIT_CONFIG_GLOBAL", user.ConfigGlobal},
	} {
		if kv[1] != "" && !filepath.IsAbs(kv[1]) {
			// git would read it from wherever it runs, which isn't one
			// place this can name.
			return "", fmt.Errorf("your %s %q isn't an absolute path", kv[0], kv[1])
		}
	}
	xdg := user.XDGConfigHome
	if xdg == "" {
		if e.Home == "" {
			return "", errors.New("no home directory to find your git configuration in")
		}
		xdg = filepath.Join(e.Home, ".config")
	}
	scopes := []string{"--system", "--global"}
	noSystem, err := gitEnvBool(user.ConfigNoSystem)
	if err != nil {
		return "", fmt.Errorf("your GIT_CONFIG_NOSYSTEM %q: %v", user.ConfigNoSystem, err)
	}
	if noSystem {
		// git config --system reads the system file even under
		// GIT_CONFIG_NOSYSTEM, which only keeps it out of the levels git
		// reads by itself, as the person's status does.
		scopes = scopes[1:]
	}
	named, set := "", false
	for _, scope := range scopes {
		v, ok, err := e.userConfigValue(ctx, r, user, scope, "core.excludesFile")
		if err != nil {
			return "", err
		}
		if ok {
			named, set = v, true
		}
	}
	switch {
	case !set:
		return filepath.Join(xdg, "git", "ignore"), nil
	case named == "":
		return "", nil
	case !filepath.IsAbs(named):
		// git reads a relative excludes file from wherever it runs, which
		// isn't one file this can name.
		return "", fmt.Errorf("your core.excludesFile %q isn't an absolute path", named)
	}
	return named, nil
}

// userConfigValue reads key, as a path, at one level of the person's own
// configuration (scope is --system or --global), includes followed. set is
// false when that level doesn't set it.
func (e *Env) userConfigValue(ctx context.Context, r repoDirs, user UserGitEnv, scope, key string) (value string, set bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, configReadTimeout)
	defer cancel()
	cmd, err := e.gitCommand(ctx, r, callOpts{}, "config", scope, "--includes", "--type=path", "--get", key)
	if err != nil {
		return "", false, err
	}
	cmd.Env = userConfigEnv(cmd.Env, user)
	out, err := run(cmd)
	if err != nil {
		if cmd.ProcessState != nil && cmd.ProcessState.ExitCode() == 1 {
			return "", false, nil
		}
		return "", false, fmt.Errorf("reading %s from your git configuration: %v", key, err)
	}
	return strings.TrimSuffix(string(out), "\n"), true, nil
}

// gitEnvBool reads a boolean environment value as git does: empty is false,
// and otherwise one of git's boolean words or an integer.
func gitEnvBool(v string) (bool, error) {
	switch strings.ToLower(v) {
	case "", "false", "no", "off":
		return false, nil
	case "true", "yes", "on":
		return true, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return false, errors.New("isn't a boolean value git reads")
	}
	return n != 0, nil
}

// userConfigEnv is env, the fixed environment of a removal-path git call,
// with the settings that set aside the system and global files dropped and
// the person's own in their place.
func userConfigEnv(env []string, user UserGitEnv) []string {
	var out []string
	for _, kv := range env {
		if strings.HasPrefix(kv, "GIT_CONFIG_NOSYSTEM=") || strings.HasPrefix(kv, "GIT_CONFIG_GLOBAL=") || strings.HasPrefix(kv, "GIT_CONFIG_SYSTEM=") || strings.HasPrefix(kv, "XDG_CONFIG_HOME=") {
			continue
		}
		out = append(out, kv)
	}
	for _, kv := range [][2]string{
		{"XDG_CONFIG_HOME", user.XDGConfigHome},
		{"GIT_CONFIG_SYSTEM", user.ConfigSystem},
		{"GIT_CONFIG_GLOBAL", user.ConfigGlobal},
		{"GIT_CONFIG_NOSYSTEM", user.ConfigNoSystem},
	} {
		if kv[1] != "" {
			out = append(out, kv[0]+"="+kv[1])
		}
	}
	return out
}
