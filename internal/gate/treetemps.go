package gate

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
)

// tempFolders returns the system's temporary folders, with no link on the way:
// /tmp and /var/tmp, and on macOS /private/tmp and the user's own
// /private/var/folders/<xx>/<name>/T. TMPDIR isn't asked, since a session can
// set it to a folder with real work in it. A test puts its own here.
var tempFolders = func() []string {
	if runtime.GOOS != "darwin" {
		return []string{"/tmp", "/var/tmp"}
	}
	out := []string{"/private/tmp"}
	own, _ := filepath.Glob("/private/var/folders/*/*/T")
	for _, d := range own {
		if info, err := os.Lstat(d); err == nil && ownedByUser(info) {
			out = append(out, d)
		}
	}
	return out
}

// ownedByUser reports whether the file info describes belongs to the user this
// process runs as, reading its owner by name as linkCount reads its links.
func ownedByUser(info os.FileInfo) bool {
	v := reflect.Indirect(reflect.ValueOf(info.Sys()))
	if v.Kind() != reflect.Struct {
		return false
	}
	uid := v.FieldByName("Uid")
	return uid.IsValid() && uid.CanUint() && uid.Uint() == uint64(os.Getuid())
}

// treeReasons are the texts of TreeWrites' reasons.
var treeReasons = map[string]string{
	ReasonTree:         reasonTree,
	ReasonTreeRepo:     reasonTreeRepo,
	ReasonTreeTied:     reasonTreeTied,
	ReasonTreeInstance: reasonTreeInstance,
	ReasonTreeMount:    reasonTreeMount,
	ReasonTreeUnread:   reasonTreeUnread,
	ReasonTreeMany:     reasonTreeMany,
	ReasonTreeTime:     reasonTreeTime,
}
