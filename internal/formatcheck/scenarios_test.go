package formatcheck

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/agent"
	"github.com/tsukumogami/niwa/internal/attribution"
	"github.com/tsukumogami/niwa/internal/authority"
	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/lineage"
	"github.com/tsukumogami/niwa/internal/testutil/fixturews"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// The published formats.
const (
	sessionState   = "session-state"
	sessionMapping = "session-mapping"
	lineageEntry   = "lineage-entry"
	retaskTurns    = "retask-turns"
)

// scenario has niwa's writer leave one file in w, whose path it returns. No
// file is at that path before it runs.
type scenario struct {
	format, name string
	write        func(t *testing.T, w *fixturews.Workspace) string
}

// produce has niwa write each scenario's file.
func produce(t *testing.T, w *fixturews.Workspace, table []scenario) []file {
	t.Helper()
	var files []file
	for _, s := range table {
		for _, path := range []string{fixturews.MappingPath(w.Stopped), fixturews.LineagePath(w.Stopped), fixturews.SessionStatePath(w.Stopped), turnsPath(t, w.Stopped)} {
			if err := os.RemoveAll(path); err != nil {
				t.Fatal(err)
			}
		}
		data, err := os.ReadFile(s.write(t, w))
		must(t, err)
		files = append(files, file{s.format, s.format + ", " + s.name, data})
	}
	return files
}

// scenarios together hold every member and every closed value the
// definitions list. The code has a list of its agents and of its dispatch
// roles, which are ranged over, so one added there fails here until the
// definition's next version has it. It has no list of its other closed sets:
// a value added to one of those needs a scenario of its own.
func scenarios() []scenario {
	return slices.Concat(mappings(), entries(), states(), turns())
}

func mappings() []scenario {
	mapping := func(name string, set func(w *fixturews.Workspace, m *workspace.SessionMapping)) scenario {
		return scenario{sessionMapping, name, func(t *testing.T, w *fixturews.Workspace) string {
			s := w.Stopped
			m := workspace.SessionMapping{SessionID: s.ID, InstanceName: s.Instance, InstancePath: s.Dir, Created: fixturews.Created}
			set(w, &m)
			must(t, workspace.WriteSessionMapping(s.Root, m))
			return fixturews.MappingPath(s)
		}}
	}
	all := []scenario{
		mapping("made by a start hook", func(w *fixturews.Workspace, m *workspace.SessionMapping) {
			m.TranscriptPath, m.Ephemeral = w.TranscriptPath(w.Stopped), true
		}),
		mapping("of a review", func(w *fixturews.Workspace, m *workspace.SessionMapping) {
			m.Origin, m.Handle, m.ReapKey = workspace.MappingOriginWatch, w.Stopped.ID[:8], w.Stopped.DispatchID
		}),
		mapping("of a dispatch with every option", func(w *fixturews.Workspace, m *workspace.SessionMapping) {
			m.Ephemeral, m.Agent, m.Origin = true, string(agent.AgentClaude), workspace.MappingOriginDispatch
			m.Handle, m.Label, m.SessionName = w.Stopped.ID[:8], "a label", "a-name"
			m.KeepAlive, m.AcceptsSessionMessages = true, true
			m.DispatchID, m.ParentSessionID = w.Stopped.DispatchID, w.Running.ID
			m.DispatchProfile = "a-profile"
			m.CallerKeySHA256 = callerplace.KeyHash(w.Stopped.CallerKey)
		}),
		mapping("after the on-reap command failed", func(_ *fixturews.Workspace, m *workspace.SessionMapping) {
			m.Ephemeral, m.OnReapFailures = true, 1
		}),
	}
	for _, a := range agent.All() {
		all = append(all, mapping("agent "+string(a), func(_ *fixturews.Workspace, m *workspace.SessionMapping) { m.Agent = string(a) }))
	}
	for _, mode := range []string{config.DispatchModeInteractive, config.DispatchModeAuto} {
		all = append(all, mapping("mode "+mode, func(_ *fixturews.Workspace, m *workspace.SessionMapping) { m.DispatchMode = mode }))
	}
	for _, purpose := range []string{lineage.PurposeDelivery, lineage.PurposeEvaluation} {
		all = append(all, mapping("purpose "+purpose, func(_ *fixturews.Workspace, m *workspace.SessionMapping) { m.Purpose = purpose }))
	}
	for _, role := range clidoc.DispatchRoles() {
		if clidoc.ValidDispatchRole(role) {
			all = append(all, mapping("role "+role, func(_ *fixturews.Workspace, m *workspace.SessionMapping) { m.DispatchRole = role }))
		}
	}
	return all
}

// entries takes each link, principal and purpose from the rules dispatch
// applies, so an entry holds only what a dispatch can write.
func entries() []scenario {
	entry := func(name, purpose string, a agent.Agent, inputs func(w *fixturews.Workspace) lineage.Inputs) scenario {
		return scenario{lineageEntry, name, func(t *testing.T, w *fixturews.Workspace) string {
			s, in := w.Stopped, inputs(w)
			e := lineage.Entry{DispatchID: s.DispatchID, Instance: s.Instance, Agent: string(a), Origin: lineage.OriginDispatch,
				WrittenAt: fixturews.Created.Format(time.RFC3339)}
			e.ParentSession, e.ParentDispatch, e.Principal = lineage.Resolve(in)
			e.Purpose, _ = lineage.ResolvePurpose(purpose, in.ParentEntry, e.ParentDispatch)
			must(t, workspace.CreateLineageEntry(s.Root, e))
			must(t, workspace.CompleteLineageEntry(s.Root, s.DispatchID, s.ID))
			return fixturews.LineagePath(s)
		}}
	}
	// parent is the entry of the running session's dispatch.
	parent := func(w *fixturews.Workspace) *lineage.Entry {
		return &lineage.Entry{
			DispatchID: w.Running.DispatchID,
			Principal:  lineage.Principal{Name: "dana@example.com", Source: lineage.PrincipalDeclared, Trust: lineage.TrustObserved},
			Purpose:    &lineage.Purpose{Value: lineage.PurposeEvaluation, Source: lineage.PurposeFlag},
		}
	}
	return []scenario{
		entry("from a terminal", lineage.PurposeDelivery, agent.AgentClaude, func(*fixturews.Workspace) lineage.Inputs {
			return lineage.Inputs{DeclaredPrincipal: "dana@example.com"}
		}),
		entry("from a terminal, for nobody", "", agent.AgentCodex, func(*fixturews.Workspace) lineage.Inputs {
			return lineage.Inputs{}
		}),
		entry("from a session niwa couldn't identify", "", agent.AgentClaude, func(*fixturews.Workspace) lineage.Inputs {
			return lineage.Inputs{CallerStripped: true, DeclaredPrincipal: "dana@example.com"}
		}),
		entry("from a session's instance", "", agent.AgentClaude, func(w *fixturews.Workspace) lineage.Inputs {
			return lineage.Inputs{SessionVar: w.Running.ID, CwdInInstance: true, NewestMappedSession: w.Running.ID,
				ParentDispatchID: w.Running.DispatchID, ParentDispatchFrom: authority.ParentSourceCwd, ParentEntry: parent(w)}
		}),
		entry("from an instance another session is mapped to", "", agent.AgentClaude, func(w *fixturews.Workspace) lineage.Inputs {
			return lineage.Inputs{SessionVar: w.OtherSession.ID, CwdInInstance: true, NewestMappedSession: w.Running.ID,
				ParentDispatchID: w.Running.DispatchID, ParentDispatchFrom: authority.ParentSourceCwd, ParentEntry: parent(w)}
		}),
		entry("with a parent the caller named", "", agent.AgentClaude, func(w *fixturews.Workspace) lineage.Inputs {
			return lineage.Inputs{SessionVar: w.Running.ID, ParentFromSet: true,
				ParentDispatchID: w.Running.DispatchID, ParentDispatchFrom: authority.ParentSourceAnchor, ParentEntry: parent(w)}
		}),
		entry("from the root, naming a session", "", agent.AgentClaude, func(w *fixturews.Workspace) lineage.Inputs {
			return lineage.Inputs{SessionVar: w.Running.ID, RootMappedDispatch: w.Running.DispatchID, ParentEntry: parent(w)}
		}),
		entry("from the root, with a session's key", "", agent.AgentClaude, func(w *fixturews.Workspace) lineage.Inputs {
			return lineage.Inputs{SessionVar: w.Running.ID, CallerKeyMatched: true, RootMappedDispatch: w.Running.DispatchID, ParentEntry: parent(w)}
		}),
	}
}

func states() []scenario {
	const by = "formatcheck"
	at := fixturews.Created.Add(time.Hour)
	setMode := func(t *testing.T, s fixturews.Session, m workspace.ModeFact) {
		t.Helper()
		_, err := workspace.UpdateSessionState(t.Context(), s.Root, s.ID, by, func(st *workspace.SessionState) error {
			m.SetAt = fixturews.Created
			st.Mode = &m
			return nil
		})
		must(t, err)
	}
	// addPrompts leaves a ledger entry of each kind a program's prompt has.
	addPrompts := func(t *testing.T, s fixturews.Session) {
		t.Helper()
		actor := &workspace.LedgerActor{Watcher: "a watcher", ArmedByUser: "dana", ArmedByPrincipal: "dana@example.com"}
		for i, kind := range []string{workspace.LedgerKindRetask, workspace.LedgerKindWatchContinue, workspace.LedgerKindResume, workspace.LedgerKindObserve} {
			must(t, workspace.AppendSessionLedgerBy(t.Context(), s.Root, s.ID, by, kind, fixturews.Created.Add(time.Duration(i)*time.Minute), actor))
		}
	}
	saveCheckpoint := func(t *testing.T, s fixturews.Session, unattributed *time.Time) {
		t.Helper()
		must(t, workspace.RefreshCheckpoint(t.Context(), s.Root, s.ID, by, func(workspace.SessionState) (workspace.Checkpoint, bool) {
			return workspace.Checkpoint{LastPersonAt: &at, LastUnattributedAt: unattributed, ScannedSize: 1024, At: at}, true
		}))
	}
	state := func(name string, write func(t *testing.T, s fixturews.Session)) scenario {
		return scenario{sessionState, name, func(t *testing.T, w *fixturews.Workspace) string {
			write(t, w.Stopped)
			return fixturews.SessionStatePath(w.Stopped)
		}}
	}
	return []scenario{
		state("a person's change from outside", func(t *testing.T, s fixturews.Session) {
			setMode(t, s, workspace.ModeFact{Value: config.DispatchModeInteractive, SetBy: workspace.ModeSetByPerson, Via: workspace.ModeViaOutside})
		}),
		state("a person's change in a turn", func(t *testing.T, s fixturews.Session) {
			setMode(t, s, workspace.ModeFact{Value: config.DispatchModeAuto, SetBy: workspace.ModeSetByPerson, Via: workspace.ModeViaInSessionTurn})
		}),
		state("an agent's change, programs' prompts and a checkpoint", func(t *testing.T, s fixturews.Session) {
			setMode(t, s, workspace.ModeFact{Value: config.DispatchModeAuto, SetBy: workspace.ModeSetByAgent})
			addPrompts(t, s)
			saveCheckpoint(t, s, nil)
		}),
		// The rest are of version 2.
		state("a person's change with who made it, and more resumes from outside than the ledger keeps", func(t *testing.T, s fixturews.Session) {
			setMode(t, s, workspace.ModeFact{Value: config.DispatchModeInteractive, SetBy: workspace.ModeSetByPerson, Via: workspace.ModeViaOutside,
				Attribution: &attribution.Attribution{Kind: attribution.Person, Evidence: "a controlling terminal"}})
			addPrompts(t, s)
			for i := range workspace.MaxOutsideResumeEntries + 1 {
				must(t, workspace.AppendOutsideResume(t.Context(), s.Root, s.ID, by, at.Add(time.Duration(i)*time.Minute), nil))
			}
			saveCheckpoint(t, s, &at)
		}),
		state("an agent's change in a turn, with who made it", func(t *testing.T, s fixturews.Session) {
			setMode(t, s, workspace.ModeFact{Value: config.DispatchModeAuto, SetBy: workspace.ModeSetByAgent, Via: workspace.ModeViaInSessionTurn,
				Attribution: &attribution.Attribution{Kind: attribution.Agent, Session: s.ID, Evidence: "a caller key"}})
		}),
	}
}

// turns are the files niwa retask leaves, with each kind of caller.
func turns() []scenario {
	sentBy := func(name string, by ...attribution.Attribution) scenario {
		return scenario{retaskTurns, name, func(t *testing.T, w *fixturews.Workspace) string {
			s := w.Stopped
			for i, by := range by {
				turn := workspace.RetaskTurn{At: fixturews.Created.Add(time.Duration(i) * time.Minute), By: by, TextSHA256: strings.Repeat("ab", 32)}
				must(t, workspace.RecordRetaskTurn(t.Context(), s.Root, s.ID, turn))
			}
			return turnsPath(t, s)
		}}
	}
	return []scenario{
		sentBy("from a person", attribution.Attribution{Kind: attribution.Person, Evidence: "a controlling terminal"}),
		sentBy("from an agent session, then one niwa couldn't name",
			attribution.Attribution{Kind: attribution.Agent, Session: "0a0a0a0a-1111-4111-8111-0a0a0a0a0a0a", Evidence: "a caller key"},
			attribution.Attribution{Kind: attribution.Agent, Evidence: "an agent variable"}),
		sentBy("from a caller niwa couldn't read", attribution.Attribution{Kind: attribution.Unknown, Evidence: "a process it couldn't read"}),
	}
}

func turnsPath(t *testing.T, s fixturews.Session) string {
	t.Helper()
	path, err := workspace.RetaskTurnsPath(s.Root, s.ID)
	must(t, err)
	return path
}

// readers are the readers niwa's commands use. Each finds a file by the id in
// it, so the file is put where that id says before it is read.
func readers(w *fixturews.Workspace) map[string]reader {
	root := w.Root
	in := func(dir, id, suffix string, read func(id string) (any, error)) reader {
		return func(t *testing.T, data []byte) (any, error) {
			t.Helper()
			named, _ := decode(t, data).(map[string]any)[id].(string)
			path := filepath.Join(dir, named+suffix)
			must(t, os.RemoveAll(path))
			must(t, os.WriteFile(path, data, 0o600))
			return read(named)
		}
	}
	return map[string]reader{
		sessionMapping: in(workspace.SessionsDir(root), "session_id", ".json", func(id string) (any, error) {
			return workspace.ReadSessionMapping(root, id)
		}),
		lineageEntry: in(workspace.LineageDir(root), "dispatch_id", ".json", func(id string) (any, error) {
			e, _, err := workspace.ReadLineageEntry(root, id)
			return e.Parsed.Entry, err
		}),
		sessionState: in(workspace.SessionStateDir(root), "session_id", ".json", func(id string) (any, error) {
			return workspace.ReadSessionState(root, id)
		}),
		// The reader gives the turns alone, of a file it took for this version.
		retaskTurns: in(workspace.SessionStateDir(root), "session_id", ".retask-turns", func(id string) (any, error) {
			turns, err := workspace.ReadRetaskTurns(root, id)
			return workspace.RetaskTurns{Schema: workspace.RetaskTurnsSchema, SessionID: id, Turns: turns}, err
		}),
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
