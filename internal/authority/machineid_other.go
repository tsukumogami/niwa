//go:build !darwin && !linux

package authority

import "errors"

// MachineID gives no identity on a platform niwa reads none from, so no
// [[instance_roles]] entry matches and no session gets a machine role.
func MachineID() (string, error) {
	return "", errors.New("niwa reads no machine identity on this platform")
}
