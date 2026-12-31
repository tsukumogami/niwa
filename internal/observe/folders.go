package observe

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/tsukumogami/niwa/internal/hostdir"
)

// The account has one watcher and most niwa commands may be the one that starts
// it, so the folders it works in can't come from that command: a test harness
// or a program with a data folder of its own runs niwa with folders that are
// gone an hour later. They come from this record when there is one, which only
// a person's command writes (niwa observe folders set, niwa observe at-login on
// and off). Package cli decides what happens without one.

// WatcherFoldersSchema is the schema the folder record carries.
const WatcherFoldersSchema = "niwa.observe.watcher-folders/v1"

// watcherFoldersMax bounds a read of the folder record: three paths.
const watcherFoldersMax = 64 << 10

// WatcherFolderNames are the variables that name the folders a watcher works
// in, in the order they are printed.
var WatcherFolderNames = []string{"CLAUDE_CONFIG_DIR", "XDG_CONFIG_HOME", "XDG_STATE_HOME"}

// WatcherFolders holds the folder variables that are set, by name. One that
// isn't there is unset, so its folder is the default under HOME.
type WatcherFolders map[string]string

// DefaultWatcherFolder is the folder the variable name stands for when it is
// unset.
func DefaultWatcherFolder(home, name string) string {
	switch name {
	case "CLAUDE_CONFIG_DIR":
		return filepath.Join(home, ".claude")
	case "XDG_CONFIG_HOME":
		return filepath.Join(home, ".config")
	case "XDG_STATE_HOME":
		return filepath.Join(home, ".local", "state")
	}
	return ""
}

// watcherFoldersFile is the record as it is on disk.
type watcherFoldersFile struct {
	Schema  string         `json:"schema"`
	Folders WatcherFolders `json:"folders"`
}

// check refuses a set of folders no command writes.
func (f WatcherFolders) check() error {
	for name, dir := range f {
		if !slices.Contains(WatcherFolderNames, name) {
			return fmt.Errorf("it holds %q, which isn't one of the watcher's folders", oneLine(name, 64))
		}
		if !filepath.IsAbs(dir) {
			return fmt.Errorf("its %s isn't an absolute path", name)
		}
	}
	return nil
}

// WriteWatcherFolders records f as the folders the account's watcher works in.
func WriteWatcherFolders(home string, f WatcherFolders) error {
	if f == nil {
		f = WatcherFolders{}
	}
	err := f.check()
	var data []byte
	if err == nil {
		data, err = json.Marshal(watcherFoldersFile{Schema: WatcherFoldersSchema, Folders: f})
	}
	if err == nil {
		err = hostdir.EnsureObserverTree(home)
	}
	if err == nil {
		err = writePrivateFile(hostdir.ObserverDir(home), hostdir.ObserverFoldersPath(home), data)
	}
	if err != nil {
		return fmt.Errorf("recording the session watcher's folders: %w", err)
	}
	return nil
}

// ReadWatcherFolders reads the folder record. ok is false when there is none.
// A file that isn't a private regular file of the user's, is too large,
// doesn't parse, carries another schema or holds anything but the watcher's
// folders is an error: guessing from one could give the watcher the wrong
// folders.
func ReadWatcherFolders(home string) (WatcherFolders, bool, error) {
	path := hostdir.ObserverFoldersPath(home)
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	bad := func(err error) (WatcherFolders, bool, error) {
		return nil, false, fmt.Errorf("the record of the watcher's folders, %s, can't be used: %w", path, err)
	}
	data, err := readPrivateFile(path, watcherFoldersMax)
	if err != nil {
		return bad(err)
	}
	var file watcherFoldersFile
	if err := json.Unmarshal(data, &file); err != nil {
		return bad(errors.New("it doesn't parse"))
	}
	if file.Schema != WatcherFoldersSchema {
		return bad(fmt.Errorf("its schema is %q, not %s", oneLine(file.Schema, 64), WatcherFoldersSchema))
	}
	if file.Folders == nil {
		return bad(errors.New("it names no folders"))
	}
	if err := file.Folders.check(); err != nil {
		return bad(err)
	}
	return file.Folders, true, nil
}

// RemoveWatcherFolders removes the folder record, whatever it holds. removed
// is false when there was none.
func RemoveWatcherFolders(home string) (removed bool, err error) {
	err = os.Remove(hostdir.ObserverFoldersPath(home))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("removing the record of the session watcher's folders: %w", err)
	}
	return true, nil
}

// FoldersNotice is a line about the watcher's folders that most commands print
// once for the account. Each has a mark of its own: a program that runs niwa
// under temporary folders gets the refusal, and mustn't use up the line the
// person needs when their watcher is replaced.
type FoldersNotice string

const (
	// FoldersRefused is a watcher not started or replaced because the
	// command's folders aren't the defaults and none are recorded.
	FoldersRefused FoldersNotice = "refused"
	// FoldersDefaulted is a watcher replaced by one on the defaults because
	// none are recorded.
	FoldersDefaulted FoldersNotice = "defaulted"
)

// FoldersTold reports whether a command has already printed n for this
// account.
func FoldersTold(home string, n FoldersNotice) bool {
	_, err := os.Lstat(hostdir.ObserverFoldersToldPath(home, string(n)))
	return err == nil
}

// MarkFoldersTold keeps that one has.
func MarkFoldersTold(home string, n FoldersNotice) error {
	return writePrivateFile(hostdir.ObserverDir(home), hostdir.ObserverFoldersToldPath(home, string(n)), nil)
}
