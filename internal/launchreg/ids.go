package launchreg

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"

	"github.com/tsukumogami/niwa/internal/callerplace"
)

// NewDispatchID returns a version-4 UUID read from r, the dispatch's identity.
// It is independent of the instance token: the token only has to be unique in
// one workspace's directory, and this has to be unique everywhere the
// dispatch's telemetry ends up.
func NewDispatchID(r io.Reader) (string, error) {
	var b [16]byte
	if _, err := io.ReadFull(r, b[:]); err != nil {
		return "", fmt.Errorf("reading randomness for the dispatch id: %w", err)
	}
	b[6] = (b[6] & 0x0f) | 0x40 // version 4
	b[8] = (b[8] & 0x3f) | 0x80 // RFC 4122 variant
	h := hex.EncodeToString(b[:])
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32], nil
}

// NewCallerKey mints a caller key for one worker.
func NewCallerKey() (string, error) {
	b := make([]byte, callerplace.KeyBytes)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("minting the session's caller key: %w", err)
	}
	return hex.EncodeToString(b), nil
}
