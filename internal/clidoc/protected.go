package clidoc

import "github.com/tsukumogami/niwa/internal/attribution"

// Protected is a workspace's list of protected instances. State is one of none,
// empty, readable, unreadable and moved. In the last two niwa removes nothing in
// the workspace, and Detail says why.
type Protected struct {
	Schema     string           `json:"schema"`
	File       string           `json:"file"`
	State      string           `json:"state"`
	Detail     string           `json:"detail,omitempty"`
	OlderFiles []string         `json:"older_files"`
	Entries    []ProtectedEntry `json:"entries"`
}

// ProtectedEntry is one entry of the list. Instance is the folder of the
// instance it matches, null when it matches none.
type ProtectedEntry struct {
	Entry       string                  `json:"entry"`
	Instance    *string                 `json:"instance"`
	Reason      string                  `json:"reason"`
	At          string                  `json:"at"`
	Attribution attribution.Attribution `json:"attribution"`
}
