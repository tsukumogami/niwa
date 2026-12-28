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
// machine key let through as a person, and each niwa stop and niwa cleanup
// asked for with no terminal and no sign of an agent, which need no key.
const unattendedLogName = "unattended.log"

// unattendedRoute is what a refusal of a caller with no controlling terminal
// adds, so the owner of a scheduled job learns the one way it can run.
func unattendedRoute(command string) string {
	return "a scheduled job with no terminal runs it once the account's ~/.config/niwa/config.toml lists " +
		command + " in " + config.UnattendedPersonKey
}

// unattendedUse is one line of the use log. Target is the instance, or the
// workspace root for a destroy that removes it.
type unattendedUse struct {
	Schema   string `json:"schema"`
	Time     string `json:"time"`
	Command  string `json:"command"`
	Target   string `json:"target"`
	Evidence string `json:"evidence"`
}

// unattendedPerson returns place as a person when the account's machine
// config names command in [global] unattended_person_commands and place is
// a caller with no controlling terminal and nothing else: no caller key, no
// agent variable, every ancestor read and none an agent. Place records
// exactly that as Unknown with EvidenceNoTerminal; an unread ancestor and
// every agent carry other evidence, so they come back as they were. The
// config read is <account home>/.config/niwa/config.toml, the home taken
// from the user database, and nothing is read when HOME or XDG_CONFIG_HOME
// names anywhere else (unattendedHome); a workspace's or an overlay's config
// is never read. The use is logged to <account home>/.niwa/unattended.log
// with the command and target before the caller goes on; a use that can't be
// logged, or a key that can't be read, lets nothing through, and stderr says
// why.
func unattendedPerson(stderr io.Writer, command, target string, place attribution.Attribution) attribution.Attribution {
	if place.Kind != attribution.Unknown || place.Evidence != callerplace.EvidenceNoTerminal {
		return place
	}
	home, err := unattendedHome()
	if err != nil {
		fmt.Fprintf(stderr, "niwa: warning: %s not read, so it lets nothing run unattended: %v\n", config.UnattendedPersonKey, err)
		return place
	}
	g, err := config.LoadGlobalConfigFrom(filepath.Join(home, ".config", "niwa", "config.toml"))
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
	if err := logUnattendedUse(home, command, target, place.Evidence); err != nil {
		fmt.Fprintf(stderr, "niwa: warning: %s lists %s, but the use couldn't be recorded in %s under the account home's .niwa (%v), so it doesn't apply\n",
			config.UnattendedPersonKey, command, unattendedLogName, err)
		return place
	}
	fmt.Fprintf(stderr, "niwa: running %s for %s with no terminal, as %s lists it\n", command, target, config.UnattendedPersonKey)
	return attribution.Attribution{Kind: attribution.Person, Evidence: place.Evidence + ", " + config.UnattendedPersonKey + " lists " + command}
}

// unattendedHome is the account's home from the user database, as
// accountInstanceRoles reads it. The caller sets HOME and XDG_CONFIG_HOME for
// its own command and the gate guards the machine config only where it finds
// it, so a config either variable names elsewhere is one the caller could
// have written: when either names anything but the account's home and its
// .config, the key isn't read.
func unattendedHome() (string, error) {
	home, err := unattendedAccountHome()
	if err != nil {
		return "", fmt.Errorf("the account's home can't be read from the user database: %w", err)
	}
	if !filepath.IsAbs(home) {
		return "", errors.New("the user database gives the account no absolute home")
	}
	home = filepath.Clean(home)
	if v := os.Getenv("HOME"); v != "" && filepath.Clean(v) != home {
		return "", errors.New("HOME names a directory other than the account's home")
	}
	if v := os.Getenv("XDG_CONFIG_HOME"); v != "" && filepath.Clean(v) != filepath.Join(home, ".config") {
		return "", errors.New("XDG_CONFIG_HOME names a directory other than the account's .config")
	}
	return home, nil
}

// logUnattendedUse appends one use to <home>/.niwa/unattended.log. For the
// machine key home is the account's; for a use without it (unplacedAsPerson)
// it is niwa's own.
func logUnattendedUse(home, command, target, evidence string) error {
	if home == "" {
		return errors.New("the home directory can't be resolved")
	}
	dir := filepath.Join(home, ".niwa")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	line, err := json.Marshal(unattendedUse{
		Schema:   "niwa.unattended/v1",
		Time:     time.Now().UTC().Format(time.RFC3339),
		Command:  command,
		Target:   target,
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
