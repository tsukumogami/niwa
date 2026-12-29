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

// hookNiwaDirName is the directory under the launch store that holds, for
// each instance a program prepared, the link its hooks run niwa by.
const hookNiwaDirName = "hook-niwa"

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

// IsHookNiwaLink reports whether path is what HookNiwaLink gives for the
// instance named instanceName in some workspace.
func IsHookNiwaLink(path, instanceName string) bool {
	if _, err := hookNiwaSubs(instanceName); err != nil || !filepath.IsAbs(path) {
		return false
	}
	root := path
	for range 4 { // the link, its instance's folder, hook-niwa and the launch store
		root = filepath.Dir(root)
	}
	return path == HookNiwaLink(root, instanceName)
}

func hookNiwaDir(workspaceRoot, instanceName string) string {
	return filepath.Join(LaunchDir(workspaceRoot), hookNiwaDirName, instanceName)
}

func hookNiwaSubs(instanceName string) ([]string, error) {
	if instanceName == "" || instanceName == "." || instanceName == ".." || filepath.Base(instanceName) != instanceName {
		return nil, fmt.Errorf("%q isn't an instance name", instanceName)
	}
	return []string{hookNiwaDirName, filepath.Join(hookNiwaDirName, instanceName)}, nil
}

// writeHookNiwa makes the hook-niwa folder of the instance created at created,
// with a link to niwaPath, and returns the link's path. Each entry is replaced
// by a rename. The record goes last: until it's there, nothing says which
// instance the folder is for.
func writeHookNiwa(workspaceRoot, instanceName, niwaPath string, created time.Time) (string, error) {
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
	if err := writeStoreFile(filepath.Join(filepath.Dir(link), hookNiwaPreparedName), data); err != nil {
		return "", fmt.Errorf("recording which instance the link is for: %w", err)
	}
	return link, nil
}

// hookNiwaPlace is the workspace root and the name that the path of the link of
// the instance at instanceRoot is made from. A command may come to the workspace
// through a symlink, or to the instance in another letter case, and the hooks it
// writes must stay the same text, so there is one spelling: the one on disk. A
// symlink beside the instance, under another name, isn't followed.
func hookNiwaPlace(instanceRoot string) (root, name string) {
	path := childOnDisk(CanonicalPath(filepath.Dir(instanceRoot)), filepath.Base(instanceRoot))
	return filepath.Dir(path), filepath.Base(path)
}

// preparedHookNiwa returns the link the hooks of the instance at instanceRoot
// run niwa by, when its state says a program prepared it with a niwa of its own
// (InstanceState.HookNiwa), and "" when it doesn't or can't be read: the launch
// store isn't looked at then. An error means the instance has no folder of its
// own that niwa can use.
func preparedHookNiwa(instanceRoot string) (string, error) {
	state, err := LoadState(instanceRoot)
	if err != nil || !state.HookNiwa {
		// A state that can't be read is the caller's own error to give.
		return "", nil
	}
	root, name := hookNiwaPlace(instanceRoot)
	subs, err := hookNiwaSubs(name)
	if err != nil {
		return "", err
	}
	if err := checkLaunchStore(root, subs...); err != nil {
		return "", err
	}
	dir := hookNiwaDir(root, name)
	if noHookNiwaDir(dir) {
		return "", fmt.Errorf("the folder %s isn't there", dir)
	}
	data, err := readStoreFile(filepath.Join(dir, hookNiwaPreparedName), maxHookNiwaPrepared)
	if errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("%s has no %s, which says which instance it's for", dir, hookNiwaPreparedName)
	}
	if err != nil {
		return "", err
	}
	var rec hookNiwaPrepared
	if err := json.Unmarshal(data, &rec); err != nil {
		return "", fmt.Errorf("reading which instance %s is for: %w", dir, err)
	}
	// A create killed between its first marker and its link can leave the
	// folder of an earlier instance of the same name here.
	if !state.Created.Equal(rec.InstanceCreated) {
		return "", fmt.Errorf("%s was made for another instance of the same name", dir)
	}
	return HookNiwaLink(root, name), nil
}

// hookNiwaToKeep is preparedHookNiwa for a command that writes an instance's
// hooks again. Its error stops that before anything is written, since the hooks
// would name another niwa, and says what a person can do.
func hookNiwaToKeep(instanceRoot string) (string, error) {
	link, err := preparedHookNiwa(instanceRoot)
	if err != nil {
		return "", unplacedHookNiwa(instanceRoot, err, "Then run the command again")
	}
	return link, nil
}

// worktreeHookNiwa is hookNiwaToKeep for the worktree at worktreePath. A
// caller that made the worktree may keep it or take it back after the error, so
// the text is true either way.
func worktreeHookNiwa(instanceRoot, worktreePath string) (string, error) {
	link, err := preparedHookNiwa(instanceRoot)
	if err != nil {
		return "", unplacedHookNiwa(instanceRoot, err, fmt.Sprintf(
			"Then run niwa apply in %s if the worktree %s is still there, or make the worktree again. Until then start no session in it: it may lack niwa's hooks",
			instanceRoot, worktreePath))
	}
	return link, nil
}

// unplacedHookNiwa says what a person can do about cause, preparedHookNiwa's
// error. then is the last step of that. Moving the folder aside isn't a way on,
// since an instance whose state asks for the link stops without it too.
func unplacedHookNiwa(instanceRoot string, cause error, then string) error {
	return fmt.Errorf("a program prepared the instance %s with a niwa of its own for its hooks, and niwa can't use the link to it: %w. No hook was written. "+
		"Put that right, or set \"hook_niwa\" to false in %s: the instance's hooks then run the niwa on the PATH, or else the one that writes them. %s",
		instanceRoot, cause, statePath(instanceRoot), then)
}

// RemoveHookNiwa removes the folder writeHookNiwa made for the instance named
// instanceName, once the instance is gone or its create has failed. No folder
// there is no error.
func RemoveHookNiwa(workspaceRoot, instanceName string) error {
	subs, err := hookNiwaSubs(instanceName)
	if err != nil {
		return err
	}
	dir := hookNiwaDir(workspaceRoot, instanceName)
	if noHookNiwaDir(dir) {
		return nil
	}
	if err := checkLaunchStore(workspaceRoot, subs...); err != nil {
		return err
	}
	return os.RemoveAll(dir)
}

// noHookNiwaDir reports whether nothing is at dir.
func noHookNiwaDir(dir string) bool {
	_, err := os.Lstat(dir)
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}
