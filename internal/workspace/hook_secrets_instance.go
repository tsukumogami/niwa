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
)

// GivenIn looks for the optional names niwa found no value for in the files it
// wrote in one instance, the one that holds path. A layer can lose a key after
// an instance got it, and that instance's session may have used it. The result is
// the names that have a value there. Those this machine's config leaves out stay
// missing whatever a file says.
//
// An error is a file niwa recorded writing that it can't read now, and the names
// are then all those that may have a value there. The error names the kind of
// file, not its path, since it goes into the reason of a kept path. A file that is
// gone is an error too: it held something once, and its absence doesn't say
// what. Two kinds of gone say enough. A worktree that was removed took its files
// with it, and they were copies of its clone's. And an instance whose removal
// began was judged with its files in place.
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
		return names, fmt.Errorf(LayerInstance+", its record of the others, could not be read: %w", withoutPath(err))
	}

	var given []string
	for _, mf := range state.ManagedFiles {
		if !mayGiveValue(mf.Path) {
			continue
		}
		info, err := os.Stat(mf.Path)
		if errors.Is(err, fs.ErrNotExist) && (state.EffectiveLifecycle() == LifecycleRemoving || inRemovedWorktree(inst, mf.Path)) {
			continue
		}
		if err == nil && !info.Mode().IsRegular() {
			err = errors.New("not a regular file")
		}
		var data []byte
		if err == nil {
			data, err = os.ReadFile(mf.Path)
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

// givesValue reports whether a line gives name a value, in any of the forms niwa
// writes: KEY=value, export KEY='value', "KEY": "value" and KEY = "value". A
// comment gives none, nor does the note niwa leaves for a key it had no value for.
func givesValue(text, name string) bool {
	gives := regexp.MustCompile(`(?:^|\\[nrt]|[^A-Za-z0-9_${])` + regexp.QuoteMeta(name) + `\\*["']?\s*[=:]\s*(.*)`)
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "#") || strings.Contains(line, envformat.RecordPrefix) {
			continue
		}
		for rest := line; ; {
			at := gives.FindStringSubmatchIndex(rest)
			if at == nil {
				break
			}
			if !emptyValue.MatchString(rest[at[2]:]) {
				return true
			}
			rest = rest[at[2]:]
		}
	}
	return false
}

var emptyValue = regexp.MustCompile(`^(""|'')?\s*($|[,;}\]])`)
