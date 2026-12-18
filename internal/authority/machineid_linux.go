//go:build linux

package authority

import (
	"errors"
	"fmt"
	"os"
	"strings"
)

// machineIDFile is where Linux keeps the machine identity.
const machineIDFile = "/etc/machine-id"

// MachineID is this host's identity: on Linux the contents of
// /etc/machine-id, 32 lower-case hex digits. It is the value an
// [[instance_roles]] entry's host and the root binding's host are compared
// with.
func MachineID() (string, error) {
	data, err := os.ReadFile(machineIDFile)
	if err != nil {
		return "", fmt.Errorf("reading %s: %w", machineIDFile, err)
	}
	id := strings.TrimSpace(string(data))
	if !validLinuxMachineID(id) {
		return "", errors.New(machineIDFile + " doesn't hold a machine id")
	}
	return id, nil
}

// validLinuxMachineID reports whether id is 32 lower-case hex digits and not
// all zeros.
func validLinuxMachineID(id string) bool {
	if len(id) != 32 || id == strings.Repeat("0", 32) {
		return false
	}
	for _, c := range id {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}
