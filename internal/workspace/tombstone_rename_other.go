//go:build !linux && !darwin

package workspace

import "io/fs"

// renameNoReplace has no one-step rename that refuses to replace on this
// platform, so it checks and renames in two steps.
func renameNoReplace(from, to string) error {
	return renameChecked(from, to)
}

// RenameNoReplaceAt has no one-step rename that refuses to replace on this
// platform, so it renames nothing and fails with ErrNoReplaceRename.
func RenameNoReplaceAt(fromDir int, from string, toDir int, to string) error {
	return &fs.PathError{Op: "rename", Path: from, Err: ErrNoReplaceRename}
}
