package lineage

import (
	"regexp"

	"github.com/tsukumogami/niwa/internal/authority"
)

// Inputs is what dispatch reads at step (2e) for the links and the
// principal. Resolve applies the source rules to it and does no I/O, so
// every row of the rules is a table test.
type Inputs struct {
	SessionVar          string // the calling session: the one its caller key identifies, else the launch spec's variable, else the id its session record names
	CallerStripped      bool   // the caller ran in an agent session niwa couldn't verify: no calling session resolved, or (at the root) no caller key identifies it; see SourceStripped
	ParentFromSet       bool
	CwdInInstance       bool
	NewestMappedSession string // "" when the instance has no mapping, or the instance came from --parent-from
	ParentDispatchID    string
	ParentDispatchFrom  string // authority.ParentSourceCwd | Anchor | None
	RootMappedDispatch  string // cwd in no instance: the dispatch id of the mapping keyed by SessionVar (a lowercase UUID), or ""; with --parent-from it is read only to compare with the anchored dispatch
	ParentEntry         *Entry // nil when absent, unreadable or a later version
	DeclaredPrincipal   string // already validated; "" when not declared
	// CallerKeyMatched is set by dispatch, and only when the caller's key
	// matched exactly one dispatch-written session mapping, the session
	// SessionVar then names, at the workspace root and inside an instance.
	// Inside one it decides the session link only (see keyBound).
	// Resolve never infers it from SessionVar or anything else here: a
	// session variable is the caller's to set, a key match is not.
	CallerKeyMatched bool
}

// lowercaseUUID is the key shape the session mapping store accepts, the one
// workspace.ValidSessionID checks before the caller looks a mapping up. A
// session variable of any other shape never names a mapping, so the root
// fallback skips it. It is repeated here, rather than imported, to keep this
// package free of the store; change the two together.
var lowercaseUUID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// Resolve applies the parent-session, parent-dispatch and principal source
// rules, each in row order, first match wins. No outcome is a refusal: a
// handed, mapped, keyed, unverified or absent link is recorded as such, and
// so is a principal niwa couldn't vouch for.
func Resolve(in Inputs) (parentSession, parentDispatch Link, p Principal) {
	parentSession, parentDispatch = resolveParentSession(in), resolveParentDispatch(in)
	return parentSession, parentDispatch, resolvePrincipal(in, parentSession, parentDispatch)
}

// resolvePrincipal applies the principal rows. A parent dispatch whose entry
// is readable passes its principal down, an empty one included; its trust
// stays observed only when niwa observed every hop that carried it: the
// parent dispatch link, the parent session link not contradicted by the
// instance's mapping, and the parent's own principal. A keyed parent
// dispatch is not observed, so it passes the principal down as handed.
// Otherwise the declared principal, or none. When a parent link has an id but its entry couldn't
// be used, or the caller was stripped of its session, the person should
// have come from a parent, so the trust is handed. A principal with no name
// has trust none, whichever row produced it: niwa observed nobody.
func resolvePrincipal(in Inputs, parentSession, parentDispatch Link) Principal {
	hasParent := parentDispatch.ID != ""
	if hasParent && in.ParentEntry != nil && in.ParentEntry.DispatchID == parentDispatch.ID {
		name := in.ParentEntry.Principal.Name
		trust := TrustHanded
		switch {
		case name == "":
			trust = TrustNone
		case parentDispatch.Source == SourceObserved && !parentSession.ContradictsInstance() &&
			in.ParentEntry.Principal.Trust == TrustObserved:
			trust = TrustObserved
		}
		return Principal{Name: name, Source: PrincipalInherited, Trust: trust}
	}
	if in.DeclaredPrincipal == "" {
		return Principal{Source: SourceNone, Trust: TrustNone}
	}
	trust := TrustObserved
	if hasParent || in.CallerStripped {
		trust = TrustHanded
	}
	return Principal{Name: in.DeclaredPrincipal, Source: PrincipalDeclared, Trust: trust}
}

// ValidPurpose reports whether value is one of the purposes a dispatch may
// request: delivery or evaluation.
func ValidPurpose(value string) bool {
	return value == PurposeDelivery || value == PurposeEvaluation
}

// ResolvePurpose applies the purpose rules. requested is the --purpose value,
// "" when it wasn't given, and already checked by ValidPurpose. parent is the
// parent dispatch's entry, used only when it is the one parentDispatch names,
// the same condition the principal's inheritance has.
//
//   - With no flag, the dispatch inherits its parent's purpose, when the
//     parent carries one this niwa knows, and has none otherwise.
//   - Evaluation is sticky: under an evaluation parent, a request for
//     delivery is recorded as an inherited evaluation, and overridden is true
//     so the caller can say so.
//   - Otherwise the requested purpose is recorded with source flag.
func ResolvePurpose(requested string, parent *Entry, parentDispatch Link) (p *Purpose, overridden bool) {
	inherited := ""
	if parentDispatch.ID != "" && parent != nil && parent.DispatchID == parentDispatch.ID &&
		parent.Purpose != nil && ValidPurpose(parent.Purpose.Value) {
		inherited = parent.Purpose.Value
	}
	switch {
	case requested == "" && inherited == "":
		return nil, false
	case requested == "":
		return &Purpose{Value: inherited, Source: PurposeInherited}, false
	case requested == PurposeDelivery && inherited == PurposeEvaluation:
		return &Purpose{Value: PurposeEvaluation, Source: PurposeInherited}, true
	default:
		return &Purpose{Value: requested, Source: PurposeFlag}, false
	}
}

func resolveParentSession(in Inputs) Link {
	id := in.SessionVar
	switch {
	case in.CallerStripped:
		return Link{Source: SourceStripped}
	case !authority.ValidSessionID(id):
		return Link{Source: SourceNone}
	// Ahead of the --parent-from row on purpose: --parent-from chooses the
	// parent dispatch, never the calling session, and at the root the key,
	// not the variable, picked that session (callerCap caps by it with or
	// without --parent-from). So the session link stays keyed, while the
	// anchored dispatch link is keyed only when the anchor names that
	// session's own dispatch (resolveParentDispatch).
	case keyBound(in):
		return Link{ID: id, Source: SourceKeyed}
	case in.ParentFromSet, !in.CwdInInstance, in.NewestMappedSession == "":
		return Link{ID: id, Source: SourceHanded}
	case in.NewestMappedSession == id:
		return Link{ID: id, Source: SourceObserved}
	// Inside another session's instance the key still says who is calling.
	// The instance's own session is kept beside it, since the parent
	// dispatch link is that instance's.
	case in.CallerKeyMatched:
		return Link{ID: id, Source: SourceKeyed, MappedSessionID: in.NewestMappedSession}
	default:
		return Link{ID: id, Source: SourceUnverified, MappedSessionID: in.NewestMappedSession}
	}
}

func resolveParentDispatch(in Inputs) Link {
	switch {
	case in.ParentDispatchID != "" && in.ParentDispatchFrom == authority.ParentSourceCwd:
		return Link{ID: in.ParentDispatchID, Source: SourceObserved}
	case in.ParentDispatchID != "" && in.ParentDispatchFrom == authority.ParentSourceAnchor:
		// An anchor is the caller's word for its parent, so it is handed,
		// unless a caller key bound the caller and that session's own
		// mapping names the very dispatch the anchor does: then the key has
		// already verified the link and the anchor only repeats it. An
		// anchor naming any other dispatch stays handed. callerplace
		// applies the same rule to entries written before this one
		// (handedByKeyedSession); change the two together.
		if keyBound(in) && authority.ValidDispatchID(in.RootMappedDispatch) && in.RootMappedDispatch == in.ParentDispatchID {
			return Link{ID: in.ParentDispatchID, Source: SourceKeyed}
		}
		return Link{ID: in.ParentDispatchID, Source: SourceHanded}
	case !in.CwdInInstance && !in.ParentFromSet && lowercaseUUID.MatchString(in.SessionVar) &&
		authority.ValidDispatchID(in.RootMappedDispatch):
		// The mapping keyed by the session the caller key matched is the
		// one whose recorded hash the key matched, so its dispatch is
		// keyed too; any other session's mapping is only mapped.
		if keyBound(in) {
			return Link{ID: in.RootMappedDispatch, Source: SourceKeyed}
		}
		return Link{ID: in.RootMappedDispatch, Source: SourceMapped}
	default:
		return Link{Source: SourceNone}
	}
}

// keyBound reports whether a caller key match bound the calling session at
// the workspace root: dispatch said so, the caller wasn't stripped, and the
// working directory is in no instance. Only there does the key decide the
// parent dispatch link too. Inside an instance the instance's record decides
// that one, and resolveParentSession compares the key's session with the
// instance's mapping.
func keyBound(in Inputs) bool {
	return in.CallerKeyMatched && !in.CallerStripped && !in.CwdInInstance
}
