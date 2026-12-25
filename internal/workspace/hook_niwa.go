package workspace

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// HookNiwaDirName is the directory under the launch store that holds, for
// each instance a program prepared, the link its hooks run niwa by.
const HookNiwaDirName = "hook-niwa"

const (
	hookNiwaLinkName     = "niwa"
	hookNiwaPreparedName = "prepared.json"
	maxHookNiwaPrepared  = 4 << 10
)

// hookNiwaPrepared says which instance a hook-niwa folder was made for. A
// later instance can have the same name, so the folder counts only while the
// time is that instance's creation time.
type hookNiwaPrepared struct {
	InstanceCreated time.Time `json:"instance_created"`
}

// HookNiwaLink is the path of the link that leads to the niwa the hooks of the
// instance named instanceName run. It depends on nothing else, so it never
// changes while the instance is there.
func HookNiwaLink(workspaceRoot, instanceName string) string {
	return filepath.Join(hookNiwaDir(workspaceRoot, instanceName), hookNiwaLinkName)
}

func hookNiwaDir(workspaceRoot, instanceName string) string {
	return filepath.Join(LaunchDir(workspaceRoot), HookNiwaDirName, instanceName)
}

func hookNiwaSubs(instanceName string) ([]string, error) {
	if instanceName == "" || instanceName == "." || instanceName == ".." || filepath.Base(instanceName) != instanceName {
		return nil, fmt.Errorf("%q isn't an instance name", instanceName)
	}
	return []string{HookNiwaDirName, filepath.Join(HookNiwaDirName, instanceName)}, nil
}

// WriteHookNiwa makes the hook-niwa folder of the instance created at created,
// with a link to niwaPath, and returns the link's path. Each entry is replaced
// by a rename. The record goes last: until it's there, nothing says which instance
// the folder is for.
func WriteHookNiwa(workspaceRoot, instanceName, niwaPath string, created time.Time) (string, error) {
	subs, err := hookNiwaSubs(instanceName)
	if err != nil {
		return "", err
	}
	if err := prepareLaunchStore(workspaceRoot, subs...); err != nil {
		return "", err
	}
	link := HookNiwaLink(workspaceRoot, instanceName)
	if err := swapSymlink(link, niwaPath); err != nil {
		return "", fmt.Errorf("linking the niwa an instance's hooks run: %w", err)
	}
	data, err := json.Marshal(hookNiwaPrepared{InstanceCreated: created})
	if err != nil {
		return "", err
	}
	if err := WriteStoreFile(filepath.Join(filepath.Dir(link), hookNiwaPreparedName), data); err != nil {
		return "", fmt.Errorf("recording which instance the link is for: %w", err)
	}
	return link, nil
}

// hookNiwaPlace is the workspace root and the name that the path of the link of
// the instance at instanceRoot is made from. A command may come to the workspace
// through a symlink, or to the instance in another letter case, while a start
// compares the path in the hooks by its text, so there is one spelling: the one
// on disk. A symlink beside the instance, under another name, isn't followed.
func hookNiwaPlace(instanceRoot string) (root, name string) {
	path := childOnDisk(CanonicalPath(filepath.Dir(instanceRoot)), filepath.Base(instanceRoot))
	return filepath.Dir(path), filepath.Base(path)
}

// preparedRoot is instanceRoot as a prepared instance's state spells it, and
// unchanged when link, what hookNiwaToKeep gave, says no program prepared it.
// An apply removes a file the last one recorded and this one didn't write, by
// the text of its path, so an apply that came through a symlink would remove
// the settings it has just written. That's niwa#1936, which every other instance
// still has: whoever fixes it should put the fix in place of this narrow guard,
// not keep both.
func preparedRoot(instanceRoot, link string) string {
	if link == "" {
		return instanceRoot
	}
	return filepath.Join(hookNiwaPlace(instanceRoot))
}

// PreparedHookNiwa returns the link the hooks of the instance at instanceRoot
// run niwa by, when a program prepared the instance, and "" when none did or
// the folder is an earlier instance's of the same name. An error means a folder
// is there and niwa can't tell whose it is.
func PreparedHookNiwa(instanceRoot string) (string, error) {
	root, name := hookNiwaPlace(instanceRoot)
	// Nearly every instance has no folder, and nothing else about the store may
	// matter to it.
	if _, err := os.Lstat(hookNiwaDir(root, name)); errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		return "", nil
	}
	subs, err := hookNiwaSubs(name)
	if err != nil {
		return "", err
	}
	if err := checkLaunchStore(root, subs...); err != nil {
		return "", err
	}
	link := HookNiwaLink(root, name)
	data, err := ReadStoreFile(filepath.Join(filepath.Dir(link), hookNiwaPreparedName), maxHookNiwaPrepared)
	if errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("%s has no %s, which says which instance it's for", filepath.Dir(link), hookNiwaPreparedName)
	}
	if err != nil {
		return "", err
	}
	var rec hookNiwaPrepared
	if err := json.Unmarshal(data, &rec); err != nil {
		return "", fmt.Errorf("reading which instance %s is for: %w", filepath.Dir(link), err)
	}
	state, err := LoadState(instanceRoot)
	if err != nil {
		return "", err
	}
	if !state.Created.Equal(rec.InstanceCreated) {
		return "", nil
	}
	return link, nil
}

// hookNiwaToKeep is PreparedHookNiwa for a command that writes an instance's
// hooks again. Its error stops that before anything is written, since the hooks
// would name another niwa, and says what a person can do.
func hookNiwaToKeep(instanceRoot string) (string, error) {
	link, err := PreparedHookNiwa(instanceRoot)
	if err != nil {
		return "", unplacedHookNiwa(instanceRoot, err, "run the command again")
	}
	return link, nil
}

// unplacedHookNiwa says what a person can do about cause, PreparedHookNiwa's
// error. then is the last step of that: what to do once the folder is settled.
func unplacedHookNiwa(instanceRoot string, cause error, then string) error {
	root, name := hookNiwaPlace(instanceRoot)
	// The start with NiwaPath refuses such a folder too.
	first := ""
	if errors.Is(cause, ErrLaunchStoreRefused) {
		first = "put right what's wrong with the folder first (remove it when it's a link), then "
	}
	return fmt.Errorf("niwa can't tell whether %s, which leads the hooks of an instance a program prepared to their niwa, is this instance's: %w. No hook was written. "+
		"If a file in %s names this instance, a program holds a session here whose hooks need that folder: don't move it, %shave the program start the session again with NiwaPath set, which writes it again. "+
		"If none does, move the folder aside. Then %s",
		hookNiwaDir(root, name), cause, filepath.Join(LaunchDir(root), "holders"), first, then)
}

// worktreeHookNiwa is hookNiwaToKeep for the worktree at worktreePath. By then
// the worktree is there, so its error, a *WorktreeHooksError, also says how it
// stands: a session can be started in it, and niwa's gate is one of the hooks
// it may lack.
func worktreeHookNiwa(instanceRoot, worktreePath string) (string, error) {
	link, err := PreparedHookNiwa(instanceRoot)
	if err == nil {
		return link, nil
	}
	stands := "has none of niwa's hooks, its gate included, so nothing of niwa's guards a session started there. Start none until this is settled"
	if hasContextHook(worktreePath, HookNiwaLink(hookNiwaPlace(instanceRoot))) {
		stands = "keeps the hooks it had"
	}
	settle := unplacedHookNiwa(instanceRoot, err, "run niwa apply in "+instanceRoot+", which gives the worktree its hooks")
	return "", &WorktreeHooksError{
		Gone:   unplacedHookNiwa(instanceRoot, err, "make the worktree again"),
		stands: fmt.Errorf("the worktree %s %s: %w", worktreePath, stands, settle),
	}
}

// WorktreeHooksError is why niwa wrote no hooks in a worktree. Its text says how
// the worktree stands, so whoever removes the worktree gives Gone instead.
type WorktreeHooksError struct {
	Gone   error
	stands error
}

func (e *WorktreeHooksError) Error() string { return e.stands.Error() }
func (e *WorktreeHooksError) Unwrap() error { return e.stands }

// hasContextHook reports whether the settings of the folder dir have the start
// hook that runs niwa by link. Any other settings file, one the repository
// commits among them, says nothing about niwa's hooks.
func hasContextHook(dir, link string) bool {
	data, err := os.ReadFile(filepath.Join(dir, ".claude", "settings.local.json"))
	if err != nil {
		return false
	}
	var doc struct {
		Hooks map[string][]struct {
			Hooks []struct {
				Command string `json:"command"`
			} `json:"hooks"`
		} `json:"hooks"`
	}
	if json.Unmarshal(data, &doc) != nil {
		return false
	}
	want := guardedNiwaContextCommand(link)
	for _, entry := range doc.Hooks["SessionStart"] {
		for _, h := range entry.Hooks {
			if h.Command == want {
				return true
			}
		}
	}
	return false
}

// RemoveHookNiwa removes the folder WriteHookNiwa made for an instance whose
// create failed.
func RemoveHookNiwa(workspaceRoot, instanceName string) error {
	subs, err := hookNiwaSubs(instanceName)
	if err != nil {
		return err
	}
	if err := checkLaunchStore(workspaceRoot, subs...); err != nil {
		return err
	}
	return os.RemoveAll(hookNiwaDir(workspaceRoot, instanceName))
}
