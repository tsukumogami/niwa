package claudetrust

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

// maxConfigRead caps how much of the Claude config file the checks here read.
// The file holds per-project history and can grow large, but a file past this
// size is not one a read-only check should load into memory.
const maxConfigRead = 64 << 20

// IsTrusted reports whether dir or any directory above it has
// hasTrustDialogAccepted set in the config file Claude Code reads for env.
// known is false when the answer can't be determined -- no home to find the
// config under, a file that can't be read, isn't valid JSON, or is too large --
// and callers then say nothing rather than guess.
//
// A trusted parent is enough for Claude Code outside a git repository: it
// starts a background session at an instance root whose workspace root alone is
// trusted. It isn't enough in a git worktree under that same parent, where
// Claude Code 2.1.353 answers "Workspace not trusted". For a directory in a
// repository ask IsTrustedItself.
//
// It only reads: the config file is opened read-only and never locked or
// written, and only the projects entries' trust flags are decoded.
func IsTrusted(env Env, dir string) (trusted, known bool) {
	key, err := Key(dir)
	if err != nil {
		return false, false
	}
	doc, known := readTrustConfig(env)
	if !known {
		return false, false
	}
	for k := key; ; k = filepath.Dir(k) {
		if trusted, known := entryTrusted(doc, k); trusted || !known {
			return trusted, known
		}
		if parent := filepath.Dir(k); parent == k {
			return false, true
		}
	}
}

// IsTrustedItself reports whether one of dirs has hasTrustDialogAccepted set in
// an entry of its own, whatever the directories above it have. known is false
// where IsTrusted's is, and when one of dirs can't be resolved and none of the
// others is trusted. It reads the config file once and, as IsTrusted does,
// writes nothing.
func IsTrustedItself(env Env, dirs ...string) (trusted, known bool) {
	doc, known := readTrustConfig(env)
	if !known {
		return false, false
	}
	for _, dir := range dirs {
		key, err := Key(dir)
		if err != nil {
			known = false
			continue
		}
		trusted, entryKnown := entryTrusted(doc, key)
		if trusted {
			return true, true
		}
		known = known && entryKnown
	}
	return false, known
}

// UntrustedThemselves returns the ones of dirs that have no trust of their own
// in an entry, in the order given. It leaves out a directory whose answer can't
// be told, and returns none when there is no config file or it can't be read. It
// reads the config file once and writes nothing.
func UntrustedThemselves(env Env, dirs ...string) []string {
	doc, _ := readTrustConfig(env)
	if doc == nil {
		return nil
	}
	var untrusted []string
	for _, dir := range dirs {
		key, err := Key(dir)
		if err != nil {
			continue
		}
		if trusted, known := entryTrusted(doc, key); known && !trusted {
			untrusted = append(untrusted, dir)
		}
	}
	return untrusted
}

// ConfigMissing reports whether the config file Claude Code reads for env isn't
// there, which IsTrusted answers as untrusted. A caller about to refuse
// something on that answer asks this too: a file that was never written says
// less than one that leaves a directory out.
func ConfigMissing(env Env) bool {
	file, err := fileRead(env)
	if err != nil {
		return false
	}
	_, err = os.Stat(file)
	return errors.Is(err, fs.ErrNotExist)
}

// fileRead is the config file Claude Code reads for env: the legacy file
// whenever it exists, ConfigFile's otherwise.
func fileRead(env Env) (string, error) {
	file, err := ConfigFile(env)
	if err != nil {
		return "", err
	}
	if legacy, err := legacyConfigFile(env); err == nil {
		if _, err := os.Stat(legacy); err == nil {
			file = legacy
		}
	}
	return file, nil
}

// readTrustConfig reads the config file Claude Code reads for env. A file that
// isn't there is known to trust nothing, and gives a nil document. known is
// false when what it holds can't be told.
func readTrustConfig(env Env) (doc *configDoc, known bool) {
	file, err := fileRead(env)
	if err != nil {
		return nil, false
	}
	f, err := os.Open(file)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, true
	}
	if err != nil {
		return nil, false
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxConfigRead+1))
	if err != nil || len(data) > maxConfigRead {
		return nil, false
	}
	top, err := decodeObject(data)
	if err != nil {
		return nil, false
	}
	return &configDoc{top: top}, true
}

// entryTrusted reports whether doc's entry at key has the trust flag set.
// known is false when the entry can't be read.
func entryTrusted(doc *configDoc, key string) (trusted, known bool) {
	if doc == nil {
		return false, true
	}
	_, entry, err := doc.entry(key)
	if err != nil {
		return false, false
	}
	if entry == nil {
		return false, true
	}
	flag, err := flagValue(entry)
	return err == nil && flag, true
}
