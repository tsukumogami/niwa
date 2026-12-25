package workspace

import (
	"fmt"
	"maps"
	"slices"

	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/secret"
)

// An optional secret may be missing only when niwa found that this machine
// gives it no value: every file that could give one was read and the name stands
// in none, other than where it is described or asked for, or the machine's own
// config leaves the name out. That is found from the configuration as written,
// never concluded from a failure, so a failure of any kind, a new one included,
// leaves the name in Missing.

// splitOptional sorts req's optional names into the ones to resolve and the
// ones this machine's config leaves out. A name that is required too is
// required.
func splitOptional(req HookSecretsRequest, required []string) (resolve, leftOut []string) {
	for _, n := range sortedNames(req.Optional) {
		switch {
		case slices.Contains(required, n):
		case req.MachineErr == nil && req.MachineEnv != nil && req.MachineEnv.Env.Clears(n):
			leftOut = append(leftOut, n)
		default:
			resolve = append(resolve, n)
		}
	}
	return resolve, leftOut
}

func sortedNames(names []string) []string {
	out := slices.Clone(names)
	slices.Sort(out)
	return slices.Compact(out)
}

// withOwnVault is cfg with a copy of its [vault] providers. Resolving puts
// machine tokens into them, and the two lists resolve at the same time.
func withOwnVault(cfg *config.WorkspaceConfig) *config.WorkspaceConfig {
	if cfg == nil || cfg.Vault == nil {
		return cfg
	}
	v := *cfg.Vault
	if v.Provider != nil {
		p := *v.Provider
		p.Config = maps.Clone(p.Config)
		v.Provider = &p
	}
	v.Providers = maps.Clone(v.Providers)
	for name, p := range v.Providers {
		p.Config = maps.Clone(p.Config)
		v.Providers[name] = p
	}
	out := *cfg
	out.Vault = &v
	return &out
}

// addOptional adds what resolving the optional names found.
func (h *HookSecrets) addOptional(opt *HookSecrets) {
	maps.Copy(h.values, opt.values)
	maps.Copy(h.causes, opt.causes)
	h.arrived = append(h.arrived, opt.arrived...)
	h.Missing = sortedNames(append(h.Missing, opt.Missing...))
	h.Absent = sortedNames(append(h.Absent, opt.Absent...))
	for _, line := range opt.Stale {
		if !slices.Contains(h.Stale, line) {
			h.Stale = append(h.Stale, line)
		}
	}
	switch {
	case h.Problem == "":
		h.Problem = opt.Problem
	case opt.Problem != "" && opt.Problem != h.Problem:
		h.Problem += "; " + opt.Problem
	}
	// Each half was redacted with its own values only.
	h.Problem = h.Redact(h.Problem)
	for i, line := range h.Stale {
		h.Stale[i] = h.Redact(line)
	}
}

// absence tells, for names no layer resolved a value for, which this machine
// gives no value.
type absence struct {
	// tables are the secrets tables resolution read, as written.
	tables []hookSecretLayer
	// unread is set when a layer couldn't be read or looked for.
	unread bool
	// named says where the last look found each name.
	named map[string]string
}

// newAbsence looks again, now that the layers are resolved, for the names the
// first look looked for. The error is what niwa couldn't read, or be sure of;
// the names' values may be there, so none of them is judged missing.
func newAbsence(req HookSecretsRequest, names []string, tables []hookSecretLayer, first *look, firstErr error) (*absence, error) {
	last, err := lookForNames(req, names)
	if err == nil {
		err = firstErr
	}
	if err == nil && !first.same(last) {
		err = errChangedWhileLooking
	}
	// Asked last, and told first: a layer niwa looks for in the wrong place is
	// often why one is missing.
	if req.Unseen != nil {
		if unseen := req.Unseen(); unseen != nil {
			err = unseen
		}
	}
	if err != nil {
		return &absence{unread: true}, err
	}
	return &absence{tables: tables, named: last.named}, nil
}

// judge returns whether name may be missing, and why it has no value. cause is
// what resolving it found.
func (a *absence) judge(name string, cause MissingSecretCause) (bool, MissingSecretCause) {
	switch {
	case cause != CauseSecretNoValue:
		return false, cause
	case a.unread:
		return false, CauseSecretUnreadable
	case a.written(name):
		return false, CauseSecretEmptied
	case a.named[name] != "":
		return false, CauseSecretElsewhere + MissingSecretCause(": "+a.named[name])
	}
	return true, CauseSecretNoValue
}

// written reports whether any secrets table gives name something other than an
// empty value.
func (a *absence) written(name string) bool {
	for _, l := range a.tables {
		for _, t := range l.tables {
			if ms, ok := t.Values[name]; ok && (ms.Plain != "" || !ms.Secret.IsEmpty()) {
				return true
			}
		}
	}
	return false
}

// machineUnreadable is the outcome for optional names when this machine's own
// config can't be read: it may leave any of them out, so none gets a value.
func machineUnreadable(req HookSecretsRequest, names []string) *HookSecrets {
	out := &HookSecrets{values: map[string]secret.Value{}, causes: map[string]MissingSecretCause{}, Missing: names}
	for _, n := range names {
		out.causes[n] = CauseSecretUnreadable
	}
	out.Problem = fmt.Sprintf("niwa's own configuration could not be read: %v", config.PathLast(config.ParseProblem("config.toml", req.MachineErr)))
	return out
}
