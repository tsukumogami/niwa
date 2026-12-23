package cli

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"

	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/config"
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

// validCallerKey reports whether key has a caller key's shape.
func validCallerKey(key string) bool { return callerplace.ValidKey(key) }

// newCallerKey mints a caller key for one worker. Tests replace it.
var newCallerKey = func() (string, error) {
	b := make([]byte, callerplace.KeyBytes)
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
func callerKeyHash(key string) string { return callerplace.KeyHash(key) }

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
