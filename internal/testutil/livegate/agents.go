package livegate

import (
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// errAgentsUnreadable says `claude agents --json` ran but its output couldn't
// be read. It never carries the output.
var errAgentsUnreadable = errors.New("the private supervisor's `claude agents --json` output wasn't a session list")

// errSessionNotListed says the private supervisor listed no session in the
// instance.
var errSessionNotListed = errors.New("the private supervisor lists no session in the instance")

// AwaitingApproval asks the run's private supervisor, through
// `claude agents --json` run with the root's environment, whether the session
// working in dir is waiting on a permission prompt. It never reads the
// developer's supervisor, and neither its result nor its error carries the
// command's output.
func (r *Run) AwaitingApproval(ctx context.Context, dir string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, filepath.Join(r.Root.Bin(), "claude"), "agents", "--json")
	cmd.Dir = r.Root.Path
	cmd.Env = r.Env.List()
	out, err := cmd.Output()
	if err != nil {
		return false, errors.New("the private supervisor's `claude agents --json` failed: " + err.Error())
	}
	waiting, found, ok := sessionWaitingOnPermission(out, dir)
	switch {
	case !ok:
		return false, errAgentsUnreadable
	case !found:
		return false, errSessionNotListed
	}
	return waiting, nil
}

// sessionWaitingOnPermission reads `claude agents --json` output for the
// session working in dir and reports whether it is waiting on a permission
// prompt. found is false when no listed session works in dir, and ok is false
// when the output isn't a session list at all.
func sessionWaitingOnPermission(raw []byte, dir string) (waiting, found, ok bool) {
	var agents []map[string]any
	if err := json.Unmarshal(raw, &agents); err != nil {
		// Some versions wrap the list in an object.
		var wrapper map[string]any
		if json.Unmarshal(raw, &wrapper) != nil {
			return false, false, false
		}
		list, isList := wrapper["agents"].([]any)
		if !isList {
			return false, false, false
		}
		for _, a := range list {
			if m, isMap := a.(map[string]any); isMap {
				agents = append(agents, m)
			}
		}
	}
	for _, a := range agents {
		if !agentWorksIn(a, dir) {
			continue
		}
		status, _ := a["status"].(string)
		waitingFor, _ := a["waitingFor"].(string)
		state, _ := a["state"].(string)
		w := strings.EqualFold(status, "waiting") ||
			strings.EqualFold(state, "blocked") ||
			strings.Contains(strings.ToLower(waitingFor), "permission")
		return w, true, true
	}
	return false, false, true
}

// agentWorksIn reports whether an agents-view entry's working directory is dir
// or lies under it.
func agentWorksIn(a map[string]any, dir string) bool {
	if dir == "" {
		return false
	}
	for _, k := range []string{"cwd", "workdir", "directory", "path"} {
		if v, _ := a[k].(string); v != "" && (v == dir || strings.HasPrefix(v, dir+"/")) {
			return true
		}
	}
	return false
}
