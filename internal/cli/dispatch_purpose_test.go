package cli

import (
	"bytes"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/config"
	"github.com/tsukumogami/niwa/internal/launchplan"
	"github.com/tsukumogami/niwa/internal/lineage"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// withPurpose is a prep that passes --purpose value.
func withPurpose(value string) func(t *testing.T) {
	return func(t *testing.T) { dispatchPurpose = value }
}

// TestDispatchPurposeContract pins what readers match on: the flag and its
// two values in the help, the variable's name, its place among the names
// niwa owns in a launch's settings env, and the attribute's name and place.
func TestDispatchPurposeContract(t *testing.T) {
	f := dispatchCmd.Flags().Lookup("purpose")
	if f == nil || f.Value.Type() != "string" || f.DefValue != "" {
		t.Fatalf("--purpose flag = %#v, want a string defaulting to empty", f)
	}
	for _, v := range []string{"delivery", "evaluation"} {
		if !strings.Contains(f.Usage, v) {
			t.Errorf("--purpose usage doesn't name %q: %s", v, f.Usage)
		}
		if !lineage.ValidPurpose(v) {
			t.Errorf("ValidPurpose(%q) = false", v)
		}
	}
	for _, v := range []string{"", "deploy", "Delivery", "evaluation "} {
		if lineage.ValidPurpose(v) {
			t.Errorf("ValidPurpose(%q) = true", v)
		}
	}
	if config.DispatchPurposeEnv != "NIWA_DISPATCH_PURPOSE" {
		t.Errorf("DispatchPurposeEnv = %q", config.DispatchPurposeEnv)
	}
	if !slices.Contains(config.LaunchSettingsEnvNames, config.DispatchPurposeEnv) {
		t.Errorf("LaunchSettingsEnvNames lacks %s: %q", config.DispatchPurposeEnv, config.LaunchSettingsEnvNames)
	}
	if err := config.ValidateSessionEnvName(config.DispatchPurposeEnv); err == nil {
		t.Errorf("[session.dispatch_env] may declare %s", config.DispatchPurposeEnv)
	}
	if launchplan.AttrDispatchPurpose != "niwa.dispatch.purpose" || launchplan.AttributeNames[len(launchplan.AttributeNames)-1] != launchplan.AttrDispatchPurpose {
		t.Errorf("purpose attribute = %q, last of %q", launchplan.AttrDispatchPurpose, launchplan.AttributeNames)
	}
}

// TestDispatchPurpose_UnknownValueIsAUsageError: --purpose deploy refuses as
// usage before anything is provisioned or launched. An empty --purpose needs
// the flag parsed, so the dispatch_flagless golden case empty_purpose covers it.
func TestDispatchPurpose_UnknownValueIsAUsageError(t *testing.T) {
	for _, v := range []string{"deploy", "Delivery"} {
		t.Run(v, func(t *testing.T) {
			root, f := authorityWorkspace(t, "", "")
			dispatchPurpose = v
			_, _, err := runDispatchCmd(t, "do a thing")
			var refusal *dispatchRefusal
			if err == nil || !errors.As(err, &refusal) || refusal.reason != clidoc.ReasonUsage ||
				!strings.Contains(err.Error(), "--purpose") || !strings.Contains(err.Error(), "delivery") {
				t.Fatalf("err = %v (%T), want a usage error naming --purpose and its values", err, err)
			}
			if f.provisionCalled != 0 || f.launchCalled != 0 {
				t.Errorf("provisioned %d, launched %d times", f.provisionCalled, f.launchCalled)
			}
			if files := storeFiles(t, root); files != nil {
				t.Errorf("lineage store holds %v", files)
			}
		})
	}
}

// checkDispatchPurpose asserts that the dispatch recorded want in all four
// places, or in none of them when want is nil: the lineage entry, the
// resource attribute (once), the variable in the settings env, the process
// environment and the launch record, and the session mapping.
func checkDispatchPurpose(t *testing.T, got profileFixtureLaunch, want *lineage.Purpose) {
	t.Helper()
	stored, found, err := workspace.ReadLineageEntry(got.root, profileFixtureDispatchID)
	if err != nil || !found {
		t.Fatalf("lineage entry: found %v, err %v", found, err)
	}
	e := stored.Parsed.Entry
	switch {
	case want == nil && e.Purpose != nil:
		t.Errorf("entry purpose = %+v, want none", *e.Purpose)
	case want != nil && (e.Purpose == nil || *e.Purpose != *want):
		t.Errorf("entry purpose = %+v, want %+v", e.Purpose, *want)
	}
	if want == nil && bytes.Contains(stored.Raw, []byte(`"purpose"`)) {
		t.Errorf("entry has a purpose member: %s", stored.Raw)
	}
	value := ""
	if want != nil {
		value = want.Value
	}

	rec, err := workspace.ReadLaunchRecord(got.root, profileFixtureDispatchID)
	if err != nil {
		t.Fatalf("reading the launch record: %v", err)
	}
	attrs := []string{rec.Env["OTEL_RESOURCE_ATTRIBUTES"]}
	if v, ok := envLookup(got.req.Env, "OTEL_RESOURCE_ATTRIBUTES"); ok {
		attrs = append(attrs, v)
	}
	if v, ok := settingsEnvValue(t, got.argv, "OTEL_RESOURCE_ATTRIBUTES"); ok {
		attrs = append(attrs, v)
	}
	for _, list := range attrs {
		n := strings.Count(","+list+",", ","+launchplan.AttrDispatchPurpose+"=")
		switch {
		case want == nil && n != 0:
			t.Errorf("resource attributes carry %s: %s", launchplan.AttrDispatchPurpose, list)
		case want != nil && (n != 1 || !strings.Contains(","+list+",", ","+launchplan.AttrDispatchPurpose+"="+value+",")):
			t.Errorf("resource attributes hold %s %d times, want once as %s: %s", launchplan.AttrDispatchPurpose, n, value, list)
		}
	}

	envs := map[string]func() (string, bool){
		"launch record": func() (string, bool) { v, ok := rec.Env[config.DispatchPurposeEnv]; return v, ok },
		"process":       func() (string, bool) { return envLookup(got.req.Env, config.DispatchPurposeEnv) },
		"settings":      func() (string, bool) { return settingsEnvValue(t, got.argv, config.DispatchPurposeEnv) },
	}
	for where, read := range envs {
		v, ok := read()
		if want == nil && ok {
			t.Errorf("%s env carries %s=%s", where, config.DispatchPurposeEnv, v)
		}
		if want != nil && v != value {
			t.Errorf("%s env %s = %q (%v), want %q", where, config.DispatchPurposeEnv, v, ok, value)
		}
	}
	n := 0
	for _, kv := range got.req.Env {
		if strings.HasPrefix(kv, config.DispatchPurposeEnv+"=") {
			n++
		}
	}
	if want != nil && n != 1 {
		t.Errorf("process environment holds %s %d times, want once", config.DispatchPurposeEnv, n)
	}

	m, err := workspace.ReadSessionMapping(got.root, dispatchTestSessionID)
	if err != nil {
		t.Fatalf("reading the session mapping: %v", err)
	}
	if m.Purpose != value {
		t.Errorf("mapping purpose = %q, want %q", m.Purpose, value)
	}
}

// TestDispatchPurpose_FlagIsWrittenInFourPlaces: --purpose delivery and
// --purpose evaluation reach the entry, the attribute, the variable and the
// mapping. The dispatching shell's own niwa.dispatch.purpose attribute and
// variable are replaced, never doubled.
func TestDispatchPurpose_FlagIsWrittenInFourPlaces(t *testing.T) {
	for _, v := range []string{lineage.PurposeDelivery, lineage.PurposeEvaluation} {
		t.Run(v, func(t *testing.T) {
			got := runProfileFixtureDispatch(t, profileFixtureCase{name: "plain"}, withPurpose(v))
			checkDispatchPurpose(t, got, &lineage.Purpose{Value: v, Source: lineage.PurposeFlag})
		})
	}
	t.Run("the shell carries another purpose", func(t *testing.T) {
		got := runProfileFixtureDispatch(t, profileFixtureCase{name: "plain"}, bothPreps(withPurpose("delivery"), func(t *testing.T) {
			t.Setenv("OTEL_RESOURCE_ATTRIBUTES", "team=core,niwa.dispatch.purpose=evaluation")
			t.Setenv(config.DispatchPurposeEnv, "evaluation")
		}))
		checkDispatchPurpose(t, got, &lineage.Purpose{Value: "delivery", Source: lineage.PurposeFlag})
		rec, err := workspace.ReadLaunchRecord(got.root, profileFixtureDispatchID)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(rec.Env["OTEL_RESOURCE_ATTRIBUTES"], "team=core,") {
			t.Errorf("the shell's own attribute wasn't kept: %s", rec.Env["OTEL_RESOURCE_ATTRIBUTES"])
		}
	})
}

// TestDispatchPurpose_NoFlagFromAPlainShellRecordsNone: no member, no
// variable, no attribute, no mapping field, and an inherited variable from
// the shell is removed rather than passed on.
func TestDispatchPurpose_NoFlagFromAPlainShellRecordsNone(t *testing.T) {
	got := runProfileFixtureDispatch(t, profileFixtureCase{name: "plain"}, func(t *testing.T) {
		t.Setenv(config.DispatchPurposeEnv, "delivery")
	})
	checkDispatchPurpose(t, got, nil)
}

// TestDispatchPurpose_CodexWorkerCarriesTheVariable: an agent with no
// settings document still gets the variable in its process environment, the
// entry and the mapping, though no resource attributes are composed for it.
func TestDispatchPurpose_CodexWorkerCarriesTheVariable(t *testing.T) {
	got := runProfileFixtureDispatch(t, profileFixtureCase{name: "codex", codex: true}, withPurpose("evaluation"))
	if v, _ := envLookup(got.req.Env, config.DispatchPurposeEnv); v != "evaluation" {
		t.Errorf("process %s = %q, want evaluation", config.DispatchPurposeEnv, v)
	}
	stored, _, err := workspace.ReadLineageEntry(got.root, profileFixtureDispatchID)
	if err != nil || stored.Parsed.Entry.Purpose == nil || stored.Parsed.Entry.Purpose.Value != "evaluation" {
		t.Errorf("entry purpose = %+v (%v), want evaluation", stored.Parsed.Entry.Purpose, err)
	}
}

// TestDispatchPurpose_InheritsAndKeepsEvaluation dispatches from inside a
// parent instance whose entry carries a purpose, with and without a flag.
func TestDispatchPurpose_InheritsAndKeepsEvaluation(t *testing.T) {
	const sess = "c0c0c0c0-1111-4111-8111-c0c0c0c0c0c0"
	const warning = "niwa dispatch: warning: the parent dispatch's purpose is evaluation"
	cases := []struct {
		name      string
		parent    *lineage.Purpose
		requested string
		want      *lineage.Purpose
		warns     bool
	}{
		{name: "no flag under delivery", parent: &lineage.Purpose{Value: "delivery", Source: "flag"},
			want: &lineage.Purpose{Value: "delivery", Source: "inherited"}},
		{name: "no flag under evaluation", parent: &lineage.Purpose{Value: "evaluation", Source: "flag"},
			want: &lineage.Purpose{Value: "evaluation", Source: "inherited"}},
		{name: "delivery under evaluation", parent: &lineage.Purpose{Value: "evaluation", Source: "inherited"}, requested: "delivery",
			want: &lineage.Purpose{Value: "evaluation", Source: "inherited"}, warns: true},
		{name: "evaluation under delivery", parent: &lineage.Purpose{Value: "delivery", Source: "flag"}, requested: "evaluation",
			want: &lineage.Purpose{Value: "evaluation", Source: "flag"}},
		{name: "no flag under a parent with none"},
		{name: "no flag under a value this niwa doesn't know", parent: &lineage.Purpose{Value: "rehearsal", Source: "flag"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root, f := authorityWorkspace(t, "", "")
			parent := installedInstance(t, root, "test-ws-parent", parentRecord(t))
			if err := workspace.CreateLineageEntry(root, lineage.Entry{
				DispatchID: parentDispatchID, Instance: "test-ws-parent", Agent: "claude", Origin: "dispatch",
				WrittenAt:      time.Now().UTC().Format(time.RFC3339),
				ParentSession:  lineage.Link{Source: "none"},
				ParentDispatch: lineage.Link{Source: "none"},
				Principal:      lineage.Principal{Source: "none", Trust: "none"},
				Purpose:        tc.parent,
			}); err != nil {
				t.Fatal(err)
			}
			if err := workspace.WriteSessionMapping(root, workspace.SessionMapping{
				SessionID: sess, InstanceName: "test-ws-parent", InstancePath: parent,
				DispatchID: parentDispatchID, Created: time.Now().UTC(), Origin: "dispatch",
			}); err != nil {
				t.Fatal(err)
			}
			t.Setenv("CLAUDE_CODE_SESSION_ID", sess)
			chdir(t, parent)
			dispatchPurpose = tc.requested
			_, stderr, err := runDispatchCmd(t, "do a thing")
			if err != nil {
				t.Fatalf("dispatch: %v\n%s", err, stderr)
			}
			got := dispatchedEntry(t, root, f).Parsed.Entry.Purpose
			if (got == nil) != (tc.want == nil) || (got != nil && *got != *tc.want) {
				t.Errorf("purpose = %+v, want %+v", got, tc.want)
			}
			if strings.Contains(stderr, warning) != tc.warns {
				t.Errorf("warning printed = %v, want %v:\n%s", !tc.warns, tc.warns, stderr)
			}
		})
	}
}

// TestDispatchPurpose_ListShowsTheMappingsPurpose: `niwa list --json` reads
// the purpose from the instance's newest mapping, and only a known value.
func TestDispatchPurpose_ListShowsTheMappingsPurpose(t *testing.T) {
	for _, tc := range []struct{ stored, want string }{
		{"delivery", "delivery"},
		{"evaluation", "evaluation"},
		{"rehearsal", ""},
		{"", ""},
	} {
		root := t.TempDir()
		path := root + "/test-ws+probe-0a1b2c3d"
		if err := workspace.WriteSessionMapping(root, workspace.SessionMapping{
			SessionID: dispatchTestSessionID, InstanceName: "test-ws+probe-0a1b2c3d", InstancePath: path,
			Ephemeral: true, Origin: workspace.MappingOriginDispatch, Purpose: tc.stored, Created: time.Now().UTC(),
		}); err != nil {
			t.Fatal(err)
		}
		records := []workspace.InstanceRecord{{Name: "test-ws+probe-0a1b2c3d", Path: path}}
		annotateFromSessionMappings(records, root, t.TempDir(), time.Now())
		if records[0].Purpose != tc.want {
			t.Errorf("stored %q: record purpose = %q, want %q", tc.stored, records[0].Purpose, tc.want)
		}
	}
}

// TestLineageText_PrintsThePurpose: show prints a purpose line and list a
// purpose column, "none" when the entry has none.
func TestLineageText_PrintsThePurpose(t *testing.T) {
	e := lineage.Entry{
		DispatchID: parentDispatchID, Instance: "test-ws+probe-0a1b2c3d", Agent: "claude", Origin: "dispatch",
		WrittenAt:      "2026-12-02T10:00:00Z",
		ParentSession:  lineage.Link{Source: "none"},
		ParentDispatch: lineage.Link{Source: "none"},
		Principal:      lineage.Principal{Source: "none", Trust: "none"},
	}
	var buf bytes.Buffer
	writeLineageEntryText(&buf, e)
	if !strings.Contains(buf.String(), "  purpose:         none\n") {
		t.Errorf("show without a purpose:\n%s", buf.String())
	}
	e.Purpose = &lineage.Purpose{Value: "delivery", Source: "flag"}
	buf.Reset()
	writeLineageEntryText(&buf, e)
	if !strings.Contains(buf.String(), "  purpose:         delivery, source flag\n") {
		t.Errorf("show with a purpose:\n%s", buf.String())
	}
}

// purposedDispatchRecord is the launch record a plain dispatch with
// --purpose value writes, renamed to the resume fixture's identity.
func purposedDispatchRecord(t *testing.T, value string) workspace.LaunchRecord {
	t.Helper()
	var rec workspace.LaunchRecord
	t.Run("dispatch", func(t *testing.T) {
		got := runProfileFixtureDispatch(t, profileFixtureCase{name: "plain"}, withPurpose(value))
		r, err := workspace.ReadLaunchRecord(got.root, profileFixtureDispatchID)
		if err != nil {
			t.Fatalf("reading the dispatch's launch record: %v", err)
		}
		rec = r
	})
	if rec.Env[config.DispatchPurposeEnv] != value || !strings.Contains(rec.Settings, `"`+config.DispatchPurposeEnv+`":"`+value+`"`) {
		t.Fatalf("the dispatch recorded env %q, settings %q", rec.Env, rec.Settings)
	}
	rec.DispatchID = resumeTestDispatchID
	rec.SessionID = resumeTestSessionID
	rec.InstanceName = resumeTestInstance
	rec.WrittenAt = time.Now().UTC().Add(-time.Hour)
	return rec
}

// TestResumeDispatchPurpose: resume relaunches with the recorded purpose,
// whatever the resuming shell exports, and the rewritten mapping carries it.
// A record with no purpose resumes with none, even from a shell that exports
// one.
func TestResumeDispatchPurpose(t *testing.T) {
	t.Run("recorded", func(t *testing.T) {
		rec := purposedDispatchRecord(t, "evaluation")
		f := newResumeFixture(t, "")
		f.writeRecord(t, rec)
		f.writeTranscript(t, resumeTestSessionID)
		t.Setenv(config.DispatchPurposeEnv, "delivery")
		env, settings := launchedResumeEnv(t, f)
		if v, _ := envLookup(env, config.DispatchPurposeEnv); v != "evaluation" {
			t.Errorf("relaunch process %s = %q, want evaluation", config.DispatchPurposeEnv, v)
		}
		if settings != rec.Settings {
			t.Errorf("relaunch --settings = %s, want the recorded document", settings)
		}
		m, err := workspace.ReadSessionMapping(f.root, resumeTestSessionID)
		if err != nil {
			t.Fatalf("no session mapping after the resume: %v", err)
		}
		if m.Purpose != "evaluation" {
			t.Errorf("rewritten mapping purpose = %q, want evaluation", m.Purpose)
		}
	})
	t.Run("none recorded", func(t *testing.T) {
		f := newResumeFixture(t, "")
		f.writeRecord(t, f.record())
		f.writeTranscript(t, resumeTestSessionID)
		t.Setenv(config.DispatchPurposeEnv, "delivery")
		env, settings := launchedResumeEnv(t, f)
		if v, ok := envLookup(env, config.DispatchPurposeEnv); ok {
			t.Errorf("a record with no purpose resumed with %s=%s from the shell", config.DispatchPurposeEnv, v)
		}
		if strings.Contains(settings, config.DispatchPurposeEnv) {
			t.Errorf("relaunch settings hold the variable: %s", settings)
		}
		m, err := workspace.ReadSessionMapping(f.root, resumeTestSessionID)
		if err != nil {
			t.Fatalf("no session mapping after the resume: %v", err)
		}
		if m.Purpose != "" {
			t.Errorf("rewritten mapping purpose = %q, want none", m.Purpose)
		}
	})
}

// TestResumeDispatchPurposeRefusesAnUnknownValue: a recorded purpose that is
// neither value, in the record's env or its settings document, refuses
// before anything is restored or launched.
func TestResumeDispatchPurposeRefusesAnUnknownValue(t *testing.T) {
	for _, where := range []string{"env", "settings"} {
		t.Run(where, func(t *testing.T) {
			rec := purposedDispatchRecord(t, "delivery")
			if where == "env" {
				env := map[string]string{}
				for k, v := range rec.Env {
					env[k] = v
				}
				env[config.DispatchPurposeEnv] = "deploy"
				rec.Env = env
			} else {
				rec.Settings = editSettingsEnv(t, rec.Settings, func(env map[string]any) { env[config.DispatchPurposeEnv] = "deploy" })
			}
			f := newResumeFixture(t, "")
			f.writeRecord(t, rec)
			f.writeTranscript(t, resumeTestSessionID)
			_, stderr, err := runResumeCmd(t, resumeTestInstance)
			if err == nil {
				t.Fatalf("resume succeeded; want a refusal\nstderr:\n%s", stderr)
			}
			for _, w := range []string{config.DispatchPurposeEnv, `"deploy"`} {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("refusal lacks %q: %v", w, err)
				}
			}
			if calls := f.calls(t); len(calls) != 0 {
				t.Errorf("stub claude was called: %q", calls)
			}
			if _, err := workspace.ReadSessionMapping(f.root, resumeTestSessionID); err == nil {
				t.Errorf("a session mapping was written")
			}
		})
	}
}

// TestRetaskWakeCarriesRecordedPurpose: a retask wake's process environment
// holds the purpose the worker was dispatched with, never the caller's own,
// and none when the record has none.
func TestRetaskWakeCarriesRecordedPurpose(t *testing.T) {
	for _, c := range []struct {
		name, recorded, shell, want string
	}{
		{"evaluation from a delivery shell", "evaluation", "delivery", "evaluation"},
		{"delivery from a plain shell", "delivery", "", "delivery"},
		{"none recorded from an evaluation shell", "", "evaluation", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			rf := newRetaskFixture(t, func(f *retaskFixture, s *retaskSetup) {
				withRecordedMode(t, "auto")(f, s)
				if c.recorded != "" {
					s.Record.Env[config.DispatchPurposeEnv] = c.recorded
					s.Record.Settings = editSettingsEnv(t, s.Record.Settings, func(env map[string]any) { env[config.DispatchPurposeEnv] = c.recorded })
					s.Mapping.Purpose = c.recorded
				}
			})
			t.Setenv(config.DispatchPurposeEnv, c.shell)
			wakeEnv := captureWakeEnv(t)
			if _, stderr, err := rf.run(t, resumeTestInstance, retaskTestPrompt); err != nil {
				t.Fatalf("retask: %v\nstderr:\n%s", err, stderr)
			}
			var seen []string
			for _, kv := range *wakeEnv {
				if strings.HasPrefix(kv, config.DispatchPurposeEnv+"=") {
					seen = append(seen, kv)
				}
			}
			switch {
			case c.want == "" && len(seen) != 0:
				t.Errorf("wake env holds %q, want none", seen)
			case c.want != "" && !slices.Equal(seen, []string{config.DispatchPurposeEnv + "=" + c.want}):
				t.Errorf("wake env holds %q, want exactly %s=%s", seen, config.DispatchPurposeEnv, c.want)
			}
		})
	}
}
