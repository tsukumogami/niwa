package authcheck

import (
	"context"
	"os"
	"path/filepath"
	"time"

	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/gate"
	"github.com/tsukumogami/niwa/internal/shellops"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// Check is the one entry point of `niwa authority check` and the library's
// SessionAuthority: Answer, with what the command shows about roles
// (addRoleFacts) and the changes the session hasn't been told about
// (CheckDoc.SetUntoldChanges, which reads nothing more). find finds the
// workspace's config for every policy the answer is built from. A variable so a
// test can show that both go through it.
var Check = check

func check(ctx context.Context, sessionID string, found workspace.FoundInstance, points []string, find Finder) (authority.CheckDoc, error) {
	doc, err := answer(ctx, sessionID, found, points, find)
	if err != nil {
		return authority.CheckDoc{}, err
	}
	addRoleFacts(&doc, sessionID, found, find)
	doc.SetUntoldChanges()
	if err := ctx.Err(); err != nil {
		return authority.CheckDoc{}, err
	}
	return doc, nil
}

// Answer binds sessionID to the instance found through authority.Bind, which
// holds the binding rules; BindReader does its reads. It reads the session's
// own mapping and the instance's record; with no mapping, the lineage
// entries, the capture-pending file and the agent's session records; and,
// for a bound session with a parent, the parent's lineage entry and the one
// session mapping keyed by the parent session id; for a bound session, the
// authority policy and the lineage and records its grant is resolved
// through. It writes nothing, but for a config dir config.Discover puts back
// after an interrupted refresh. The caller has checked that sessionID is a
// session id and that each point is one authority.ValidPoint takes.
//
// Between its steps it looks at ctx, and once ctx has ended it returns
// ctx's error and no answer. It sets no time limit of its own.
func Answer(ctx context.Context, sessionID string, found workspace.FoundInstance, points []string) (authority.CheckDoc, error) {
	return answer(ctx, sessionID, found, points, config.Discover)
}

func answer(ctx context.Context, sessionID string, found workspace.FoundInstance, points []string, find Finder) (authority.CheckDoc, error) {
	if err := ctx.Err(); err != nil {
		return authority.CheckDoc{}, err
	}
	r := NewBindReader()
	r.Find = find
	doc, err := Bind(sessionID, found, points, r)
	if ctx.Err() != nil {
		return authority.CheckDoc{}, ctx.Err()
	}
	if err != nil {
		return authority.CheckDoc{}, err
	}
	addPassOn(&doc, found.WorkspaceRoot, r)
	addGateOperations(&doc, found.Instance, find)
	if err := ctx.Err(); err != nil {
		return authority.CheckDoc{}, err
	}
	return doc, nil
}

// addRoleFacts adds what the command shows about roles to its answer, read
// the way the gate reads them; the gate, the observer and the reviewer read
// the answer without these.
//
// A bound session gets its record's roles, each with the commands the
// policy gives it now (none once niwa authority change has withheld an
// authority). A session niwa didn't dispatch gets the roles the machine
// config gives sessionID as the session bound at the instance root, decided
// as the gate decides them for a payload naming sessionID with this
// process's CLAUDE_PROJECT_DIR and dispatch marker. A not-dispatched answer
// gets this host's identity and the instance's created time, when they can
// be read, unless the instance carries the gate's dispatch marker
// (checkDispatchMarker): an answer there, whatever session it names, is
// read from a worker's context, and the facts are left out to keep that
// context small. The identity isn't a secret on the host.
// A session niwa didn't dispatch whose project directory is the instance
// root, and whose nearest claude process's session record names it, gets
// its own id and whether the root binding names it (rootSessionFact).
//
// Nothing here fails the answer: a read that fails leaves its fact out.
func addRoleFacts(doc *authority.CheckDoc, sessionID string, found workspace.FoundInstance, find Finder) {
	r := NewBindReader()
	r.Find = find
	policy, _, policyErr := r.loadPolicy(found.WorkspaceRoot)
	switch doc.State {
	case authority.StateBound:
		if policyErr != nil {
			policy = authority.Policy{}
		}
		doc.SetRoleCommands(policy)
	case authority.StateNotDispatched:
		if policyErr == nil {
			doc.SetMachineRoles(policy, authority.MachineRoles(authority.MachineRoleQuery{
				SessionID:    sessionID,
				ProjectDir:   os.Getenv("CLAUDE_PROJECT_DIR"),
				InstanceRoot: found.Instance,
				Marker:       checkDispatchMarker(found.Instance),
				Entries:      policy.InstanceRoles,
				Reads:        MachineRoleReads(),
			}))
		}
		if id, bound, ok := rootSessionFact(found.Instance); ok {
			doc.SetRootSession(id, bound)
		}
	}
	if checkDispatchMarker(found.Instance) {
		return
	}
	identity, err := MachineIdentity()
	if err != nil {
		identity = ""
	}
	created, err := authority.ReadInstanceCreated(found.Instance)
	if err != nil {
		created = time.Time{}
	}
	doc.SetMachine(identity, created)
}

// checkDispatchMarker is the gate's dispatch marker for a session in
// instance: NIWA_DISPATCH_MODE set, or an authority record in the instance.
func checkDispatchMarker(instance string) bool {
	if os.Getenv(config.DispatchModeEnv) != "" {
		return true
	}
	_, err := os.Lstat(workspace.AuthorityRecordPath(instance))
	return err == nil
}

// rootSessionFact is the calling session at the instance root: its own id,
// from the Claude Code session record of the nearest claude process above
// niwa (callerplace.NearestSessionRecordID, as dispatch places the bound
// session), and whether the root binding passes the reader's checks, was
// written on this host and names that id. ok is false, and there is no fact,
// unless CLAUDE_PROJECT_DIR resolves to the instance root and a record names
// the caller.
func rootSessionFact(instance string) (id string, bound, ok bool) {
	project := os.Getenv("CLAUDE_PROJECT_DIR")
	if project == "" || !filepath.IsAbs(project) {
		return "", false, false
	}
	root, err := filepath.EvalSymlinks(instance)
	if err != nil {
		return "", false, false
	}
	if p, err := filepath.EvalSymlinks(project); err != nil || p != root {
		return "", false, false
	}
	id, ok = callerplace.NearestSessionRecordID()
	if !ok || !workspace.ValidSessionID(id) {
		return "", false, false
	}
	reads := MachineRoleReads()
	binding, err := reads.Binding(root)
	if err != nil || binding.SessionID != id {
		return id, false, true
	}
	host, err := reads.Identity()
	return id, err == nil && host != "" && binding.Host == host, true
}

// addPassOn records a bound answer's live passable set (CheckDoc.SetPassOn):
// what GrantResolver.Passable reads for its dispatch from the workspace-root
// copy, bounded by the ceiling and the dispatchers, under the policy the
// grant was resolved with. The record's stored pass_on member is never the
// answer, so a right written into the instance copy alone reads as none.
func addPassOn(doc *authority.CheckDoc, root string, r BindReader) {
	if doc.State != authority.StateBound {
		return
	}
	policy, _, err := r.loadPolicy(root)
	if err != nil {
		// The grant was resolved under this load, so a bound answer has a
		// policy; this only keeps a failed load from widening anything.
		doc.SetPassOn(nil)
		return
	}
	doc.SetPassOn(GrantResolver{Root: root, Policy: policy}.Passable(doc.DispatchID, map[string]bool{}))
}

// checkGatePolicy loads the workspace's gate policy the way the gate does
// (newGateContext in internal/cli): the three config layers found from the
// instance, built by config.GatePolicy.
func checkGatePolicy(instance string, find Finder) (gate.Policy, error) {
	layers, err := layersFoundBy(find, instance)
	if err != nil {
		return gate.Policy{}, err
	}
	p, _, err := config.GatePolicy(layers.Config, layers.Overlay, layers.Global)
	return p, err
}

// addGateOperations lists, under each point of a bound answer that names an
// authority, the gate operations that point covers: those the effective
// [gate] table maps to the authority, and those the built-in floor maps to
// it that the table maps to deny. A denied one is refused with the table
// entry as its source and the gate's own reason (gate.FixedReason); the
// point reads as refused only when every one is (CheckDoc.SetOperations).
// The gate itself is only read here: its decisions don't change.
//
// A workspace with no [gate] table has the floor, which denies none of
// them. A table that can't be read leaves the answer as it was and says so
// in GateTable. Only a bound answer is read: outside it the gate decides by
// the session's state, not by the point.
func addGateOperations(doc *authority.CheckDoc, instance string, find Finder) {
	if doc.State != authority.StateBound || len(doc.Points) == 0 {
		return
	}
	policy, err := checkGatePolicy(instance, find)
	if err != nil {
		doc.GateTable = authority.GateTableUnreadable
		return
	}
	floor := gate.Floor()
	for i, p := range doc.Points {
		a, ok := authority.PointAuthority(p.Point)
		if !ok {
			continue
		}
		want := gate.Decision(a)
		ops := []authority.CheckOperation{}
		for _, k := range shellops.Catalog {
			d, ok := policy.OperationDecision(k)
			if !ok {
				continue
			}
			fl, _ := floor.OperationDecision(k)
			switch {
			case d == want:
				ops = append(ops, authority.CheckOperation{Operation: string(k)})
			case d == gate.Deny && fl == want:
				ops = append(ops, authority.CheckOperation{
					Operation: string(k),
					Refused:   true,
					Source:    "[gate.operations] " + string(k),
					Reason:    gate.FixedReason(k, gate.Deny),
				})
			}
		}
		doc.SetOperations(i, ops)
	}
}

// MachineIdentity is this host's identity, as the binding and the machine
// config's [[instance_roles]] record it. A variable so a test can stub it.
var MachineIdentity = authority.MachineID

// MachineRoleReads are the reads a machine-role match makes. The identity
// goes through MachineIdentity at call time, so a test's stub reaches the
// gate and dispatch alike.
var MachineRoleReads = func() authority.MachineReads {
	return authority.MachineReads{
		Binding:  authority.ReadRootSession,
		Created:  authority.ReadInstanceCreated,
		Identity: func() (string, error) { return MachineIdentity() },
	}
}
