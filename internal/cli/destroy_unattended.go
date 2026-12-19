package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/config"
)

// unattendedAccountHome is the account's home from the user database, which
// no environment variable moves. A variable so a test can set it.
var unattendedAccountHome = callerplace.AccountHome

// unattendedLogName is the file under ~/.niwa that records each run the
// machine key let through as a person.
const unattendedLogName = "unattended.log"

// unattendedRoute is what a refusal of a caller with no controlling terminal
// adds, so the owner of a scheduled job learns the one way it can run.
const unattendedRoute = "a scheduled job with no terminal runs it once the machine config's " +
	config.UnattendedPersonKey + " lists destroy"

// unattendedUse is one line of the use log.
type unattendedUse struct {
	Schema   string `json:"schema"`
	Time     string `json:"time"`
	Command  string `json:"command"`
	Instance string `json:"instance"`
	Evidence string `json:"evidence"`
}

// unattendedPerson returns place as a person when the machine config's
// [global] unattended_person_commands names command and place is a caller
// with no controlling terminal and nothing else: no caller key, no agent
// variable, every ancestor read and none an agent. Place records exactly
// that as Unknown with EvidenceNoTerminal; an unread ancestor and every
// agent carry other evidence, so they come back as they were. Only the
// machine config is read, never a workspace's or an overlay's. The use is
// logged to ~/.niwa/unattended.log with the command and target (the instance,
// or the workspace root) before the caller goes on; a use that can't be
// logged, or a key that can't be read, lets nothing through, and stderr says
// why.
func unattendedPerson(stderr io.Writer, command, target string, place attribution.Attribution) attribution.Attribution {
	if place.Kind != attribution.Unknown || place.Evidence != callerplace.EvidenceNoTerminal {
		return place
	}
	g, err := config.LoadGlobalConfig()
	if err != nil {
		fmt.Fprintf(stderr, "niwa: warning: %s not read: %v\n", config.UnattendedPersonKey, err)
		return place
	}
	named, err := g.UnattendedPersonCommand(command)
	if err != nil {
		fmt.Fprintf(stderr, "niwa: warning: %v; it lets nothing run unattended\n", err)
		return place
	}
	if !named {
		return place
	}
	if err := logUnattendedUse(command, target, place.Evidence); err != nil {
		fmt.Fprintf(stderr, "niwa: warning: %s lists %s, but the use couldn't be recorded in ~/.niwa/%s (%v), so it doesn't apply\n",
			config.UnattendedPersonKey, command, unattendedLogName, err)
		return place
	}
	fmt.Fprintf(stderr, "niwa: running %s for %s with no terminal, as %s lists it\n", command, target, config.UnattendedPersonKey)
	return attribution.Attribution{Kind: attribution.Person, Evidence: place.Evidence + ", " + config.UnattendedPersonKey + " lists " + command}
}

// logUnattendedUse appends one use to ~/.niwa/unattended.log.
func logUnattendedUse(command, target, evidence string) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	if home == "" {
		return errors.New("the home directory is empty")
	}
	dir := filepath.Join(home, ".niwa")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	line, err := json.Marshal(unattendedUse{
		Schema:   "niwa.unattended/v1",
		Time:     time.Now().UTC().Format(time.RFC3339),
		Command:  command,
		Instance: target,
		Evidence: evidence,
	})
	if err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(dir, unattendedLogName), os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(append(line, '\n')); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}
