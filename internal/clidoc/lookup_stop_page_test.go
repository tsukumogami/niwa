package clidoc

import "testing"

// The page and the package list the same lookup stop reasons.
func TestPageAgreesWithTheLookupStopReasons(t *testing.T) {
	compareSets(t, "lookup stop reason", LookupStopReasons(), tableWords(pageSection(t, readPage(t), "## Lookup stop reasons")))
}
