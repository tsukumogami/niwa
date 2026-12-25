package workspace

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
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
// by a rename. The record goes last: until it's there, the folder counts for no
// instance.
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

// PreparedHookNiwa returns the link the hooks of the instance at instanceRoot
// run niwa by, when a program prepared the instance, and "" when none did. An
// error means a folder is there and niwa can't tell whose it is. ComposeResume
// asks it. Apply doesn't yet, so it doesn't keep the link in a prepared
// instance's hooks.
func PreparedHookNiwa(instanceRoot string) (string, error) {
	root, name := filepath.Dir(instanceRoot), filepath.Base(instanceRoot)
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
		return "", nil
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
