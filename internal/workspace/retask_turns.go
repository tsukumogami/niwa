package workspace

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/tsukumogami/niwa/internal/attribution"
)

// The turns niwa retask sent to a session, with who asked for each and the
// digest of its text. The session state's ledger says when a prompt went out;
// this file lets a removal pass tell the turn it became from a person's, and
// tells any other program who sent it. It sits beside the state file and isn't
// part of it, so the state's schema stays as it is and a niwa that doesn't know
// the file reads what it always did. It is a published format, defined in
// formats/retask-turns: a new member, or a new meaning for one, takes a new
// version.
//
// Losing it costs nothing but time: a turn with no record holds its session as
// a person's may.

// RetaskTurn is one turn niwa retask sent.
type RetaskTurn struct {
	// At is the time of the ledger entry the retask wrote, to the nanosecond.
	At time.Time               `json:"at"`
	By attribution.Attribution `json:"by"`
	// TextSHA256 is the SHA-256, in hex, of the text exactly as Claude Code was
	// handed it. The text itself is never kept.
	TextSHA256 string `json:"text_sha256"`
}

// RetaskTurnsSchema is the version the file states. A niwa from before it was
// published wrote no schema member, and such a file reads as this version.
const RetaskTurnsSchema = "niwa.retask-turns/v1"

// RetaskTurns is the file.
type RetaskTurns struct {
	Schema    string       `json:"schema"`
	SessionID string       `json:"session_id"`
	Turns     []RetaskTurn `json:"turns"`
}

// olderPersonEvidence is the evidence of a turn that was a person's in a file
// with no version.
const olderPersonEvidence = "recorded as a person's in a file with no version"

// MaxRetaskTurns is how many turns the file keeps, the newest ones: as many as
// the ledger keeps entries, since a turn with no entry counts for nothing.
const MaxRetaskTurns = MaxLedgerEntries

// MaxRetaskTurnsBytes bounds a read of the file.
const MaxRetaskTurnsBytes = 64 << 10

const retaskTurnsSuffix = ".retask-turns"

// RetaskTurnsHolder names the writer in the session-state lock file.
const RetaskTurnsHolder = "niwa retask turn"

// RetaskTurnsPath is the path of sessionID's file under root. The session id is
// validated before any path is built from it.
func RetaskTurnsPath(root, sessionID string) (string, error) {
	if !ValidSessionID(sessionID) {
		return "", errors.New("not a session id")
	}
	return filepath.Join(SessionStateDir(root), sessionID+retaskTurnsSuffix), nil
}

// RecordRetaskTurn adds turn to sessionID's file, under the session's state
// lock and by temp file and rename. A file that can't be read is replaced by
// one holding turn alone. In a file with no version, a person's turn follows an
// older niwa's rules, so it is kept as unknown: in a file that states its
// version, person means what the definition says.
func RecordRetaskTurn(ctx context.Context, root, sessionID string, turn RetaskTurn) error {
	path, err := RetaskTurnsPath(root, sessionID)
	if err != nil {
		return err
	}
	turn.At = turn.At.UTC()
	if err := turn.check(); err != nil {
		return err
	}
	release, err := lockSessionState(ctx, root, sessionID, RetaskTurnsHolder)
	if err != nil {
		return err
	}
	defer release()
	file, err := readRetaskTurns(root, sessionID)
	if err != nil {
		file = RetaskTurns{}
	}
	turns := file.Turns
	if file.Schema == "" {
		for i := range turns {
			if turns[i].By.IsPerson() {
				turns[i].By = attribution.Attribution{Kind: attribution.Unknown, Evidence: olderPersonEvidence}
			}
		}
	}
	turns = append(turns, turn)
	if drop := len(turns) - MaxRetaskTurns; drop > 0 {
		turns = turns[drop:]
	}
	data, err := json.MarshalIndent(RetaskTurns{Schema: RetaskTurnsSchema, SessionID: sessionID, Turns: turns}, "", "  ")
	if err != nil {
		return fmt.Errorf("encoding the retask turns: %w", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), sessionID+".*.tmp")
	if err != nil {
		return fmt.Errorf("writing the retask turns: %w", err)
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	if err := errors.Join(err, tmp.Chmod(0o600), tmp.Close()); err != nil {
		return fmt.Errorf("writing the retask turns: %w", err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("finalizing the retask turns: %w", err)
	}
	return nil
}

// ReadRetaskTurns reads sessionID's file, held to what ReadSessionState holds
// the state file to. It takes no lock. A session with no file gets an error
// that wraps fs.ErrNotExist; any other error means a file is there and can't
// be trusted.
func ReadRetaskTurns(root, sessionID string) ([]RetaskTurn, error) {
	file, err := readRetaskTurns(root, sessionID)
	return file.Turns, err
}

// readRetaskTurns is ReadRetaskTurns with the version the file states.
func readRetaskTurns(root, sessionID string) (RetaskTurns, error) {
	path, err := RetaskTurnsPath(root, sessionID)
	if err != nil {
		return RetaskTurns{}, err
	}
	if err := checkLaunchStore(root, SessionStateDirName); err != nil {
		return RetaskTurns{}, err
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return RetaskTurns{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return RetaskTurns{}, err
	}
	if !info.Mode().IsRegular() {
		return RetaskTurns{}, errors.New("the retask turns are not a regular file")
	}
	if err := checkOwnerMode(info, 0o600); err != nil {
		return RetaskTurns{}, fmt.Errorf("the retask turns: %w", err)
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxRetaskTurnsBytes+1))
	if err != nil {
		return RetaskTurns{}, err
	}
	if len(data) > MaxRetaskTurnsBytes {
		return RetaskTurns{}, fmt.Errorf("the retask turns are larger than %d bytes", MaxRetaskTurnsBytes)
	}
	var file RetaskTurns
	if err := json.Unmarshal(data, &file); err != nil {
		return RetaskTurns{}, errors.New("the retask turns do not parse")
	}
	if file.Schema != "" && file.Schema != RetaskTurnsSchema {
		return RetaskTurns{}, errors.New("the retask turns are of a version this niwa doesn't know")
	}
	if file.SessionID != sessionID {
		return RetaskTurns{}, errors.New("the retask turns name another session")
	}
	for _, turn := range file.Turns {
		if err := turn.check(); err != nil {
			return RetaskTurns{}, err
		}
	}
	return file, nil
}

// check reports why r can't stand in the file, or nil. It holds a turn to the
// same when it is written and when it is read.
func (r RetaskTurn) check() error {
	if r.At.IsZero() {
		return errors.New("the retask turn has no time")
	}
	if err := r.By.Check(ValidSessionID); err != nil {
		return err
	}
	if sum, err := hex.DecodeString(r.TextSHA256); err != nil || len(sum) != 32 || strings.ToLower(r.TextSHA256) != r.TextSHA256 {
		return errors.New("the retask turn's digest is not a SHA-256 in hex")
	}
	return nil
}
