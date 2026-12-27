package watch

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
)

// launchOptionsDigestPrefix marks a launch options digest's algorithm.
const launchOptionsDigestPrefix = "sha256:"

// LaunchOptionsDigest is the digest a staged record keeps of the options
// Claude Code saved for the review's session (its job state's respawnFlags):
// "sha256:" and the hex SHA-256 of their canonical form. A follow-up through
// niwa retask compares it with the options saved at the time, so an option
// added, dropped or changed after staging refuses the turn.
//
// The canonical form reads each option as a name and a value, "--x v" and
// "--x=v" alike, with the value-taking rules CheckReviewSavedOptions uses:
// --settings, --permission-mode, --setting-sources, --name and --model take one, --strict-mcp-config takes none,
// and any other name takes the value it was joined to with "=", if any. A
// --settings value that is an absolute path is taken as it is, since
// CheckReviewSavedOptions holds the file itself to the hash in the staged
// record. Any other is re-encoded as canonical JSON (decoded, then encoded
// with sorted keys), so a document written back with its keys in another
// order reads the same. Each option becomes one record, its name alone or
// "name=value", and the records are joined with NUL in the saved order.
//
// --model and --name are left out, as savedOptionsDrift leaves them out of
// a dispatched worker's comparison: Claude Code writes the model a session
// resolved at startup into its own saved options on a wake, and a rename
// changes the name, and neither widens what a review may do. Every other
// option counts.
//
// An element that isn't a well-formed option name, a value-taking option
// with no value, a value holding a NUL byte, or a --settings value that is
// neither an absolute path nor JSON is an error, which never quotes a value:
// a --settings document carries environment values.
func LaunchOptionsDigest(opts []string) (string, error) {
	var records []string
	for i := 0; i < len(opts); i++ {
		name, value, joined := strings.Cut(opts[i], "=")
		if !savedOptionNamePattern.MatchString(name) {
			return "", fmt.Errorf("saved option %d isn't a well-formed option name", i+1)
		}
		takesValue := name == "--settings" || sessionOptions[name] != "" || harmlessSavedOptions[name]
		if name == "--strict-mcp-config" {
			takesValue = false
		}
		if takesValue && !joined {
			if i+1 >= len(opts) {
				return "", fmt.Errorf("saved option %s has no value", name)
			}
			i++
			value, joined = opts[i], true
		}
		if strings.ContainsRune(value, 0) {
			return "", fmt.Errorf("saved option %s holds a NUL byte", name)
		}
		if harmlessSavedOptions[name] {
			continue
		}
		if name == "--settings" && !filepath.IsAbs(value) {
			canon, err := canonicalJSON(value)
			if err != nil {
				return "", fmt.Errorf("saved option %s: %w", name, err)
			}
			value = canon
		}
		rec := name
		if joined {
			rec += "=" + value
		}
		records = append(records, rec)
	}
	sum := sha256.Sum256([]byte(strings.Join(records, "\x00")))
	return launchOptionsDigestPrefix + hex.EncodeToString(sum[:]), nil
}

// canonicalJSON re-encodes a JSON document with sorted object keys and no
// insignificant space. Numbers keep their text, so a large integer isn't
// rounded through a float.
func canonicalJSON(doc string) (string, error) {
	dec := json.NewDecoder(strings.NewReader(doc))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return "", errors.New("its value isn't JSON")
	}
	if dec.More() {
		return "", errors.New("its value holds more than one JSON document")
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return "", errors.New("its value can't be re-encoded")
	}
	return strings.TrimSuffix(b.String(), "\n"), nil
}

// ValidLaunchOptionsDigest reports whether d has the shape LaunchOptionsDigest
// gives: the prefix and 64 lowercase hex digits.
func ValidLaunchOptionsDigest(d string) bool {
	hexPart, ok := strings.CutPrefix(d, launchOptionsDigestPrefix)
	if !ok || len(hexPart) != sha256.Size*2 {
		return false
	}
	for _, c := range hexPart {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}
