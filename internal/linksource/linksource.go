// Package linksource holds the parent link source vocabulary: the value a
// lineage entry's parent_session.source and parent_dispatch.source carry to
// say how niwa came by the link's id. It imports nothing from niwa, so both
// lineage and authority (which lineage imports) read the one list.
//
// A new source is added here and listed in Known. The package's tests fail
// on a constant Known leaves out, and on a guide source table that names a
// value Known doesn't hold.
package linksource

// The link sources. Only Observed means niwa saw the link for itself; every
// other value, and any value a reader doesn't know, reads as not observed.
const (
	// Observed: niwa checked the link against its own records.
	Observed = "observed"
	// Handed: the dispatcher supplied it and niwa took it as given.
	Handed = "handed"
	// Mapped: niwa found it through a session mapping, without checking that
	// the dispatcher owns it.
	Mapped = "mapped"
	// Keyed: niwa came by the link through a caller key match. The caller
	// held the key whose hash a dispatch-written session mapping records,
	// and that mapping named the session (and, at the workspace root, its
	// dispatch). Inside an instance only a session link is keyed, and only
	// when the instance maps to another session. It is a different check
	// from Observed, which compares a claimed session id and directory with
	// niwa's records.
	Keyed = "keyed"
	// Unverified: the claimed session didn't match the mapping niwa holds
	// for the dispatcher's instance.
	Unverified = "unverified"
	// Stripped: the caller ran in an agent session niwa couldn't verify, so
	// the session it named isn't recorded. The link has no id. See
	// lineage.SourceStripped for the paths that set it.
	Stripped = "stripped"
	// None: there is no parent.
	None = "none"
)

// Known is every link source this niwa writes.
var Known = []string{Observed, Handed, Mapped, Keyed, Unverified, Stripped, None}
