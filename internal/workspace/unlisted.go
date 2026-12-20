package workspace

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// A whole-workspace removal reads every directory under the root that niwa
// doesn't list as an instance before it removes the root. Such a directory has
// no instance lock to take, so the command first renames it to a holding name
// in the same directory: a writer that had the old path open keeps writing
// into the same directory, and nothing new can reach it by its own name. The
// directory is judged under its holding name, and is renamed back when the
// destroy refuses.
//
// A holding name is <root>/.niwa-holding-<name>-<8 hex>. It starts with
// ".niwa-", which EnumerateInstances skips, so a holding directory that holds
// .niwa/instance.json is never listed as an instance.

// HoldingPrefix starts every holding name.
const HoldingPrefix = ".niwa-holding-"

// holdSuffixLen is the length of a holding name's random suffix in hex.
const holdSuffixLen = 8

// holdAttempts is how many names a hold tries before it refuses.
const holdAttempts = 4

// holdSuffix returns a holding name's random suffix. A variable so a test can
// make two picks collide.
var holdSuffix = func() (string, error) {
	b := make([]byte, holdSuffixLen/2)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// holdRename is the rename a hold and a restore make: it never replaces what
// is at its target. A variable so a test can make a rename fail.
var holdRename = renameNoReplace

// HoldingName returns the holding name for the directory name with suffix.
func HoldingName(name, suffix string) string {
	return HoldingPrefix + name + "-" + suffix
}

// ParseHoldingName returns the directory a holding name's base was made from.
// ok is false for any name that isn't exactly
// .niwa-holding-<name>-<8 lowercase hex> with a non-empty name that is a single
// path element.
func ParseHoldingName(base string) (name string, ok bool) {
	rest, found := strings.CutPrefix(base, HoldingPrefix)
	if !found || len(rest) < holdSuffixLen+2 {
		return "", false
	}
	cut := len(rest) - holdSuffixLen - 1
	if rest[cut] != '-' || !isLowerHex(rest[cut+1:]) {
		return "", false
	}
	name = rest[:cut]
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`) {
		return "", false
	}
	return name, true
}

// UnlistedDirs returns the path of every directory directly under root that
// EnumerateInstances doesn't list, sorted: each real directory (a symbolic
// link is never one, and is never followed) that isn't niwa's or the root's
// own state, whatever its name and whether or not it holds clones. That
// includes a directory whose .niwa/instance.json can't be read, or whose name
// EnumerateInstances refuses, and a holding directory a crashed destroy left
// behind, which keeps its holding name.
//
// A name starting with "." is judged like any other, so a person's .scratch or
// .notes at the root is listed. Only what niwa or the root keeps there is left
// out: .niwa, .claude (the root's own Claude Code configuration), and every
// ".niwa-" name other than a holding one (tombstones, the launch and lineage
// stores and the like are niwa's own).
func UnlistedDirs(root string) ([]string, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, fmt.Errorf("reading workspace root: %w", err)
	}
	listed, err := EnumerateInstances(root)
	if err != nil {
		return nil, err
	}
	isListed := make(map[string]bool, len(listed))
	for _, p := range listed {
		isListed[filepath.Base(p)] = true
	}
	var out []string
	for _, e := range entries {
		name := e.Name()
		if !e.IsDir() || isListed[name] {
			continue
		}
		if isRootOwnName(name) {
			continue
		}
		out = append(out, filepath.Join(root, name))
	}
	sort.Strings(out)
	return out, nil
}

// isRootOwnName reports whether name, directly under a workspace root, is
// niwa's or the root's own state: .niwa, .claude, or a ".niwa-" name other than
// a holding name (which stays judged).
func isRootOwnName(name string) bool {
	if name == StateDir || name == rootClaudeDir {
		return true
	}
	return strings.HasPrefix(name, StateDir+"-") && !strings.HasPrefix(name, HoldingPrefix)
}

// HoldUnlisted renames the directory name, a real directory directly under root, to
// a fresh holding name in the same directory and returns the holding path. The
// rename never replaces what is already at the holding name: an entry there
// makes the hold pick another name, and when every name it tries is taken it
// refuses naming the entry it found, with the directory where it was.
func HoldUnlisted(root, name string) (string, error) {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`) || isRootOwnName(name) {
		return "", fmt.Errorf("%q is not a directory niwa holds", name)
	}
	dir := filepath.Join(root, name)
	if err := realDirIn(root, dir); err != nil {
		return "", fmt.Errorf("refusing to hold the directory: %w", err)
	}
	var taken string
	for attempt := 0; attempt < holdAttempts; attempt++ {
		suffix, err := holdSuffix()
		if err != nil {
			return "", fmt.Errorf("picking a holding name for %s: %w", name, err)
		}
		target := filepath.Join(root, HoldingName(name, suffix))
		err = holdRename(dir, target)
		if err == nil {
			return target, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return "", fmt.Errorf("renaming %s to its holding name: %w", name, err)
		}
		taken = filepath.Base(target)
	}
	return "", fmt.Errorf("renaming %s to its holding name: %s already exists, and niwa never replaces it", name, taken)
}

// RestoreHeld renames the holding directory at held back to the name it was
// made from, which must be free, and returns that path. It never replaces what
// is at the name. A failure names both the holding name and the original, so a
// person can put the directory back by hand.
func RestoreHeld(root, held string) (string, error) {
	name, ok := ParseHoldingName(filepath.Base(held))
	if !ok {
		return "", fmt.Errorf("%s is not a holding name", filepath.Base(held))
	}
	if err := realDirIn(root, held); err != nil {
		return "", fmt.Errorf("renaming %s back to %s: %w", filepath.Base(held), name, err)
	}
	target := filepath.Join(root, name)
	if err := holdRename(held, target); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return "", fmt.Errorf("renaming %s back to %s: an entry named %s is there now, and niwa never replaces it", filepath.Base(held), name, name)
		}
		return "", fmt.Errorf("renaming %s back to %s: %w", filepath.Base(held), name, err)
	}
	return target, nil
}
