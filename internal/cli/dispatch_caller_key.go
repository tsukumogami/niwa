package cli

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"regexp"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The caller key binds a dispatched session to its dispatch.
//
// Every value dispatch used to read to identify a calling agent session was
// one the caller sets: the agent's session id variable, and the session
// record its job directory variable points at. A caller could aim both at
// another session's real job directory, or write a record of its own under
// the job root, and pass as that session. The key is the one thing a
// session holds that it didn't choose: dispatch mints it for the worker it
// launches, the worker's environment carries it, and the session's mapping
// records only its sha256. At the workspace root a calling agent session is
// the session whose mapping its key matches, and nothing else.

// callerKeyBytes is the key's length before hex encoding: 256 bits, so a
// caller can't guess another session's key.
const callerKeyBytes = 32

// callerKeyPattern is the only shape a caller key has: lowercase hex of
// callerKeyBytes bytes. A value of any other shape is never set and never
// matched.
var callerKeyPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// validCallerKey reports whether key has a caller key's shape.
func validCallerKey(key string) bool {
	return callerKeyPattern.MatchString(key)
}

// newCallerKey mints a caller key for one worker. Tests replace it.
var newCallerKey = func() (string, error) {
	b := make([]byte, callerKeyBytes)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("minting the session's caller key: %w", err)
	}
	return hex.EncodeToString(b), nil
}

// mintCallerKey mints the key for the worker dispatch is about to launch. A
// key that can't be minted leaves the worker without one, which only holds
// it to none when it dispatches from the workspace root, so the dispatch
// goes on with a warning.
func mintCallerKey(warn io.Writer) string {
	key, err := newCallerKey()
	if err != nil {
		fmt.Fprintf(warn, "niwa dispatch: warning: %v; the session can't be verified when it dispatches from the workspace root, so a dispatch from there holds no named authority\n", err)
		return ""
	}
	return key
}

// callerKeyHash is what a session mapping records for key: its sha256, hex.
// "" for a value that isn't a caller key.
func callerKeyHash(key string) string {
	if !validCallerKey(key) {
		return ""
	}
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

// callerKeySession is the session whose dispatch-written mapping records
// key's hash, or "" with a reason. Every mapping is compared, each in
// constant time, and more than one match (a mapping copied under another
// id) identifies nobody.
func callerKeySession(root, key string) (id, reason string) {
	if key == "" {
		return "", "no caller key is set (a session niwa dispatch started carries one), so niwa can't verify which session is calling"
	}
	want := callerKeyHash(key)
	if want == "" {
		return "", "the caller key isn't one niwa dispatch mints, so niwa can't verify which session is calling"
	}
	mappings, err := workspace.ListSessionMappings(root)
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

// recordedCallerKeyHash is the hash of the caller key a launch record's
// settings document carries, "" when it carries none (a session dispatched
// before niwa minted keys, or an agent with no settings document). A resume
// passes that document again, so its worker holds the same key.
func recordedCallerKeyHash(settings string) string {
	if settings == "" {
		return ""
	}
	var doc struct {
		Env map[string]string `json:"env"`
	}
	if err := json.Unmarshal([]byte(settings), &doc); err != nil {
		return ""
	}
	return callerKeyHash(doc.Env[config.CallerKeyEnv])
}
