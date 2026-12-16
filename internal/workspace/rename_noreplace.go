package workspace

import "errors"

// ErrNoReplaceRename is the error RenameNoReplaceAt gives where the platform
// or the filesystem has no rename that refuses, in one step, to replace what
// is at its target. A caller that needs that guarantee moves nothing.
var ErrNoReplaceRename = errors.New("this platform has no rename that refuses to replace its target")
