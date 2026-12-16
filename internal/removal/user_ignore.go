package removal

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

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
// The per-user ignore file is the core.excludesFile the person's global
// configuration names ($XDG_CONFIG_HOME/git/config, else
// ~/.config/git/config, then ~/.gitconfig, the later one winning, each read
// on its own with no include followed), else git's default,
// $XDG_CONFIG_HOME/git/ignore, else ~/.config/git/ignore. xdgConfigHome is
// the person's XDG_CONFIG_HOME, empty when unset. A repository whose own
// configuration names an excludes file has its status read with that file,
// so nothing counted there is hidden, and none is asked about. No ignore
// file, or none named that exists, hides nothing.
//
// It runs git through the removal path's builder, with the configuration
// check before the call, and reads only: git config on one file at a time
// and check-ignore. An error means the answer couldn't be read; the caller
// marks nothing.
func (e *Env) HiddenByUserIgnore(ctx context.Context, tree string, files []string, xdgConfigHome string) ([]string, error) {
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
	ignore, err := e.userExcludesFile(ctx, r, xdgConfigHome)
	if err != nil || ignore == "" {
		return nil, err
	}
	if st, err := os.Stat(ignore); err != nil || !st.Mode().IsRegular() {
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
		return nil, fmt.Errorf("asking git which files the person's ignore file hides: %v", err)
	}
	var hidden []string
	for _, p := range strings.Split(string(out), "\x00") {
		if p != "" {
			hidden = append(hidden, p)
		}
	}
	return hidden, nil
}

// userExcludesFile is the per-user ignore file the person's own git reads,
// as HiddenByUserIgnore describes it; "" when it can't be named.
func (e *Env) userExcludesFile(ctx context.Context, r repoDirs, xdgConfigHome string) (string, error) {
	xdg := xdgConfigHome
	if xdg == "" {
		if e.Home == "" {
			return "", nil
		}
		xdg = filepath.Join(e.Home, ".config")
	}
	configs := []string{filepath.Join(xdg, "git", "config")}
	if e.Home != "" {
		configs = append(configs, filepath.Join(e.Home, ".gitconfig"))
	}
	named := ""
	for _, f := range configs {
		if _, err := os.Stat(f); err != nil {
			continue
		}
		v, set, err := e.configFileValue(ctx, r, f, "core.excludesFile")
		if err != nil {
			return "", err
		}
		if set {
			named = v
		}
	}
	if named == "" {
		return filepath.Join(xdg, "git", "ignore"), nil
	}
	if !filepath.IsAbs(named) {
		// git reads a relative excludes file from wherever it runs, which
		// isn't one file this can name.
		return "", fmt.Errorf("the person's core.excludesFile %q isn't an absolute path", named)
	}
	return named, nil
}

// configFileValue reads key from the one configuration file f, as a path,
// with no include followed. set is false when f doesn't set it.
func (e *Env) configFileValue(ctx context.Context, r repoDirs, f, key string) (value string, set bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, configReadTimeout)
	defer cancel()
	cmd, err := e.gitCommand(ctx, r, callOpts{}, "config", "--file", f, "--no-includes", "--type=path", "--get", key)
	if err != nil {
		return "", false, err
	}
	out, err := run(cmd)
	if err != nil {
		if cmd.ProcessState != nil && cmd.ProcessState.ExitCode() == 1 {
			return "", false, nil
		}
		return "", false, fmt.Errorf("reading %s from %s: %v", key, f, err)
	}
	return strings.TrimSpace(string(out)), true, nil
}
