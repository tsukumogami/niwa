package callerplace

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"regexp"

	"github.com/tsukumogami/niwa/internal/workspace"
)

// The caller key binds a dispatched session to its dispatch.
//
// Every value niwa used to read to identify a calling agent session was one
// the caller sets: the agent's session id variable, and the session record
// its job directory variable points at. A caller could aim both at another
// session's real job directory, or write a record of its own under the job
// root, and pass as that session. The key is the one thing a session holds
// that it didn't choose: dispatch mints it for the worker it launches, the
// worker's environment carries it, and the session's mapping records only
// its sha256. A calling agent session is the session whose mapping its key
// matches, and nothing else.

// KeyBytes is the key's length before hex encoding: 256 bits, so a caller
// can't guess another session's key.
const KeyBytes = 32

// keyPattern is the only shape a caller key has: lowercase hex of KeyBytes
// bytes. A value of any other shape is never set and never matched.
var keyPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// ValidKey reports whether key has a caller key's shape.
func ValidKey(key string) bool {
	return keyPattern.MatchString(key)
}

// KeyHash is what a session mapping records for key: its sha256, hex. ""
// for a value that isn't a caller key.
func KeyHash(key string) string {
	if !ValidKey(key) {
		return ""
	}
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

// KeySession is the session whose dispatch-written mapping records key's
// hash, or "" with the reason dispatch prints. Every mapping is compared,
// each in constant time, and more than one match (a mapping copied under
// another id) identifies nobody.
func KeySession(root, key string) (id, reason string) {
	return KeySessionIn(func() ([]workspace.SessionMapping, error) { return workspace.ListSessionMappingsOrNone(root) }, key)
}

// KeySessionIn is KeySession on the mappings list gives, for a caller that has
// read them already. list is called only for a key of the right shape.
func KeySessionIn(list func() ([]workspace.SessionMapping, error), key string) (id, reason string) {
	if key == "" {
		return "", "no caller key is set (a session niwa dispatch started carries one), so niwa can't verify which session is calling"
	}
	want := KeyHash(key)
	if want == "" {
		return "", "the caller key isn't one niwa dispatch mints, so niwa can't verify which session is calling"
	}
	mappings, err := list()
	if err != nil {
		return "", fmt.Sprintf("the session mappings couldn't be read (%v), so niwa can't verify which session is calling", err)
	}
	for _, m := range mappings {
		if m.Origin != workspace.MappingOriginDispatch || m.CallerKeySHA256 == "" {
			continue
		}
		if subtle.ConstantTimeCompare([]byte(m.CallerKeySHA256), []byte(want)) != 1 {
			continue
		}
		if id != "" {
			return "", "the caller key matches more than one session mapping, so niwa can't tell which session is calling"
		}
		id = m.SessionID
	}
	if id == "" {
		return "", "the caller key matches no session niwa dispatch started in this workspace (a session dispatched before niwa minted caller keys carries none), so niwa can't verify which session is calling"
	}
	return id, ""
}
