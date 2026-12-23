package cli

import (
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The dispatch role: whether a dispatched session was started as a director
// that drives managers, a manager that drives a roadmap or a discipline, or a
// worker that does one unit. It is not an authority role: --role names
// [authority.roles] entries and decides the grant, while --dispatch-role
// decides nothing and is only recorded.
//
// --dispatch-role is checked before the workspace is resolved, like
// --purpose, and written as given in two places: the session mapping's
// dispatch_role field, which niwa sessions --json reports on the session's
// row, and the launch record's, which niwa resume writes back into the
// mapping it rebuilds. Nothing else writes either, so a session can't change
// its role after launch, and a /rename changes only the agent's own job entry.

const dispatchRoleUsage = "the role the session is dispatched in: director, manager or worker. It is recorded in the session mapping and the launch record, and niwa sessions --json reports it on the session's row as dispatch_role. It grants nothing (that is --role) and can't be changed after launch. Without it the row reports none"

// sessionDispatchRole is the dispatch_role word for the session m records:
// the role dispatch recorded, or none when it recorded none, when the
// mapping predates the field or wasn't written by dispatch, or when the
// stored value isn't one of the three roles. It reads the mapping only.
func sessionDispatchRole(m workspace.SessionMapping) string {
	if m.Origin == workspace.MappingOriginDispatch && clidoc.ValidDispatchRole(m.DispatchRole) {
		return m.DispatchRole
	}
	return clidoc.DispatchRoleNone
}
