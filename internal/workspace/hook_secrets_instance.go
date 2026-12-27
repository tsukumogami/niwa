package workspace

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/tsukumogami/niwa/internal/envformat"
	"github.com/tsukumogami/niwa/internal/hostdir"
)

// GivenIn looks for the optional names niwa found no value for in the files it has
// on record for one instance, the one that holds path: those it wrote, and what
// RecordProvisionedFiles recorded of setup scripts. A layer can lose a
// key after an instance got it, and that instance's session may have used it. The
// result is the names that have a value there. Those this machine's config leaves
// out aren't looked for, whatever a file says.
//
// An error is a place that may hold a value and can't be looked at: a file, the
// instance's own state, or the instance itself. The names are then all those that
// may have a value there. The error names the kind of file, not its path, since it
// goes into the reason of a kept path. A file that is gone is an error too: it
// held something once, and its absence doesn't say what. Two kinds of gone say
// enough. A worktree that was removed took its files with it, and they were copies
// of its clone's. And an instance whose removal began had its files when that
// removal was allowed.
//
// A worktree's files are recorded only by the next apply that refreshes it, so
// GivenIn also looks in each worktree for the files unrecorded lists.
func (h *HookSecrets) GivenIn(workspaceRoot, path string) ([]string, error) {
	if h == nil {
		return nil, nil
	}
	names := slices.DeleteFunc(slices.Clone(h.Absent), func(n string) bool { return h.causes[n] == CauseSecretLeftOut })
	if len(names) == 0 {
		return nil, nil
	}
	inst, err := instanceHolding(workspaceRoot, path)
	if err != nil {
		return names, err
	}
	if _, err := os.Lstat(inst); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	state, err := LoadState(inst)
	if err != nil {
		return names, fmt.Errorf(LayerInstance+", niwa's list of the others, could not be read: %w", withoutPath(err))
	}

	extra, err := unrecorded(inst, state.ManagedFiles)
	if err != nil {
		return names, fmt.Errorf(LayerInstance+" could not be looked for: %w", withoutPath(err))
	}
	// A session niwa watch staged gets its model credential from here.
	if home, err := os.UserHomeDir(); err == nil {
		extra = append(extra, hostdir.WatchSettingsPath(home, workspaceRoot, filepath.Base(inst)))
	}
	var files []string
	for _, mf := range state.ManagedFiles {
		files = append(files, mf.Path)
	}

	var given []string
	for i, file := range append(files, extra...) {
		if !mayGiveValue(file) {
			continue
		}
		info, err := os.Stat(file)
		if errors.Is(err, fs.ErrNotExist) && (i >= len(files) || state.EffectiveLifecycle() == LifecycleRemoving || inRemovedWorktree(inst, file)) {
			continue
		}
		if err == nil && !info.Mode().IsRegular() {
			err = errors.New("not a regular file")
		}
		var data []byte
		if err == nil {
			data, err = os.ReadFile(file)
		}
		if err != nil {
			return names, fmt.Errorf(LayerInstance+" could not be read: %w", withoutPath(err))
		}
		for _, n := range names {
			if givesValue(string(data), n) {
				given = append(given, n)
			}
		}
	}
	return sortedNames(given), nil
}

// unrecorded is where a file niwa wrote in a worktree of inst and hasn't recorded
// can be: in each worktree, the names niwa uses by default for the files that hold
// values, and those recorded in the clones now, which are at <group>/<repo> in the
// instance. Most of them don't exist.
func unrecorded(inst string, recorded []ManagedFile) ([]string, error) {
	trees, err := os.ReadDir(filepath.Join(inst, StateDir, "worktrees"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	names := []string{".local.env", ".claude/settings.local.json", ".codex/config.toml"}
	for _, mf := range recorded {
		rel, err := filepath.Rel(inst, mf.Path)
		parts := strings.SplitN(filepath.ToSlash(rel), "/", 3)
		if err == nil && filepath.IsLocal(rel) && len(parts) == 3 && parts[0] != StateDir && !slices.Contains(names, parts[2]) {
			names = append(names, parts[2])
		}
	}
	var files []string
	for _, tree := range trees {
		if tree.Type().IsRegular() {
			continue
		}
		for _, name := range names {
			files = append(files, filepath.Join(inst, StateDir, "worktrees", tree.Name(), name))
		}
	}
	return files, nil
}

// withoutPath is err without the path it is about.
func withoutPath(err error) error {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Err
	}
	return err
}

// instanceHolding is the directory of the instance path is in or is: the
// workspace root's child on the way to it, or the root in a workspace that is
// its own instance.
func instanceHolding(workspaceRoot, path string) (string, error) {
	rel, err := filepath.Rel(workspaceRoot, path)
	if err != nil || !filepath.IsLocal(rel) {
		root, rootErr := filepath.EvalSymlinks(workspaceRoot)
		real, pathErr := filepath.EvalSymlinks(path)
		if err := errors.Join(rootErr, pathErr); err != nil {
			return "", fmt.Errorf("the instance could not be looked for: %w", withoutPath(err))
		}
		if rel, err = filepath.Rel(root, real); err != nil || !filepath.IsLocal(rel) {
			return "", errors.New("the path is in no instance of this workspace")
		}
	}
	first, _, _ := strings.Cut(rel, string(filepath.Separator))
	if first == "." || IsSingleInstanceLayout(workspaceRoot) {
		return workspaceRoot, nil
	}
	return filepath.Join(workspaceRoot, first), nil
}

// inRemovedWorktree reports whether file was in a worktree of inst that isn't
// there any more.
func inRemovedWorktree(inst, file string) bool {
	trees := filepath.Join(inst, StateDir, "worktrees")
	rel, err := filepath.Rel(trees, file)
	if err != nil || !filepath.IsLocal(rel) {
		return false
	}
	tree, _, _ := strings.Cut(rel, string(filepath.Separator))
	_, err = os.Lstat(filepath.Join(trees, tree))
	return errors.Is(err, fs.ErrNotExist)
}

// mayGiveValue leaves out what niwa writes for reading, and hook scripts, which
// come from the config and can name a key for any reason.
func mayGiveValue(path string) bool {
	return filepath.Ext(path) != ".md" && !strings.Contains(filepath.ToSlash(path), "/.claude/hooks/")
}

// givesValue reports whether text gives name a value, in any of the forms niwa
// writes: KEY=value, export KEY='value', "KEY": "value" and KEY = "value". A
// comment gives none, nor does the note niwa leaves for a key it had no value for.
//
// An env file holds the value as it is, whatever it starts with. When it starts
// with a line break, the line after KEY= usually isn't one an env file has of its
// own, and gives it away. A blank line, a comment or another NAME= there doesn't.
func givesValue(text, name string) bool {
	gives := regexp.MustCompile(`(?:^|\\[nrt]|[^A-Za-z0-9_${])` + regexp.QuoteMeta(name) + `\\*["']?(\s*[=:])\s*(.*)`)
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), "#") || strings.Contains(line, envformat.RecordPrefix) {
			continue
		}
		for rest := line; ; {
			at := gives.FindStringSubmatchIndex(rest)
			if at == nil {
				break
			}
			inEnvFile, value := rest[at[2]:at[3]] == "=", rest[at[4]:]
			switch {
			case inEnvFile && !emptyInEnvFile.MatchString(value), !inEnvFile && !emptyMember.MatchString(value):
				return true
			case inEnvFile && value == "" && i+1 < len(lines) && !envFileLine.MatchString(lines[i+1]):
				return true
			}
			rest = value
		}
	}
	return false
}

var (
	emptyInEnvFile = regexp.MustCompile(`^(""|'')?\s*$`)
	// emptyMember is an empty value in JSON or TOML, where more can follow it.
	emptyMember = regexp.MustCompile(`^((""|'')\s*[,}\]].*|(""|'')?\s*)$`)
	envFileLine = regexp.MustCompile(`^\s*($|#|(export\s+)?[A-Za-z_][A-Za-z0-9_]*=)`)
)
