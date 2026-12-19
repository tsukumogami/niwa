package cli

import (
	"io"

	"github.com/tsukumogami/niwa/internal/attribution"
)

// unattendedLogName is the file under ~/.niwa that records each run the
// machine key let through as a person.
const unattendedLogName = "unattended.log"

// unattendedPerson returns place as a person when the machine config's
// [global] unattended_person_commands names command and place is a caller
// with no controlling terminal and nothing else, and place otherwise.
func unattendedPerson(stderr io.Writer, command, target string, place attribution.Attribution) attribution.Attribution {
	return place
}
