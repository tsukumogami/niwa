package watch

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The refusal names the file and every key that opens the sandbox, in a fixed
// order, and never what the file holds. Every file here is made up.
func TestCheckOwnSandboxSettings(t *testing.T) {
	const canary = "made-up-command-x7"
	for name, tc := range map[string]struct {
		body string
		want string // "" when the file passes
	}{
		"nothing of the sandbox":  {`{"model":"x"}`, ""},
		"an empty object":         {`{}`, ""},
		"the harmless values":     {`{"sandbox":{"excludedCommands":[],"enableWeakerNestedSandbox":false,"filesystem":{"disabled":false}}}`, ""},
		"null values":             {`{"sandbox":{"excludedCommands":null,"filesystem":null}}`, ""},
		"other sandbox keys":      {`{"sandbox":{"enabled":true,"filesystem":{"allowRead":["` + canary + `"]}}}`, ""},
		"excluded commands":       {`{"sandbox":{"excludedCommands":["` + canary + `"]}}`, "sandbox.excludedCommands"},
		"an odd excluded value":   {`{"sandbox":{"excludedCommands":"` + canary + `"}}`, "sandbox.excludedCommands"},
		"a weaker nested sandbox": {`{"sandbox":{"enableWeakerNestedSandbox":true}}`, "sandbox.enableWeakerNestedSandbox"},
		"no file system sandbox":  {`{"sandbox":{"filesystem":{"disabled":true}}}`, "sandbox.filesystem.disabled"},
		"all three": {`{"sandbox":{"filesystem":{"disabled":true},"enableWeakerNestedSandbox":true,"excludedCommands":["` + canary + `"]}}`,
			"sandbox.excludedCommands, sandbox.enableWeakerNestedSandbox, sandbox.filesystem.disabled"},
		"a write path":            {`{"sandbox":{"filesystem":{"allowWrite":["` + canary + `"]}}}`, "sandbox.filesystem.allowWrite"},
		"an allowed host":         {`{"sandbox":{"network":{"allowedDomains":["` + canary + `"]}}}`, "sandbox.network.allowedDomains"},
		"a unix socket":           {`{"sandbox":{"network":{"allowUnixSockets":["` + canary + `"]}}}`, "sandbox.network.allowUnixSockets"},
		"every unix socket":       {`{"sandbox":{"network":{"allowAllUnixSockets":true}}}`, "sandbox.network.allowAllUnixSockets"},
		"local ports":             {`{"sandbox":{"network":{"allowLocalBinding":true}}}`, "sandbox.network.allowLocalBinding"},
		"a Mach service":          {`{"sandbox":{"network":{"allowMachLookup":["` + canary + `"]}}}`, "sandbox.network.allowMachLookup"},
		"an HTTP proxy":           {`{"sandbox":{"network":{"httpProxyPort":47123}}}`, "sandbox.network.httpProxyPort"},
		"a SOCKS proxy":           {`{"sandbox":{"network":{"socksProxyPort":47123}}}`, "sandbox.network.socksProxyPort"},
		"Apple Events":            {`{"sandbox":{"allowAppleEvents":true}}`, "sandbox.allowAppleEvents"},
		"the trust service":       {`{"sandbox":{"enableWeakerNetworkIsolation":true}}`, "sandbox.enableWeakerNetworkIsolation"},
		"user namespaces":         {`{"sandbox":{"allowNestedUserNamespaces":true}}`, "sandbox.allowNestedUserNamespaces"},
		"new repositories":        {`{"sandbox":{"allowNewRepositories":true}}`, "sandbox.allowNewRepositories"},
		"a path to approve":       {`{"sandbox":{"filesystem":{"ask":["` + canary + `"]}}}`, "sandbox.filesystem.ask"},
		"a masked file":           {`{"sandbox":{"credentials":{"files":[{"path":"x","mode":"deny"},{"path":"` + canary + `","mode":"mask"}]}}}`, "a mask entry in sandbox.credentials.files"},
		"a denied file":           {`{"sandbox":{"credentials":{"files":[{"path":"x","mode":"deny"}]}}}`, ""},
		"odd credentials":         {`{"sandbox":{"credentials":{"files":"` + canary + `"}}}`, "can't be read"},
		"another folder":          {`{"permissions":{"additionalDirectories":["` + canary + `"]}}`, "permissions.additionalDirectories"},
		"an Edit rule":            {`{"permissions":{"allow":["Bash(ls)","Edit(` + canary + `)"]}}`, "an Edit rule in permissions.allow"},
		"a WebFetch rule":         {`{"permissions":{"allow":["WebFetch(domain:` + canary + `)"]}}`, "a WebFetch rule in permissions.allow"},
		"empty lists":             {`{"sandbox":{"allowAppleEvents":false,"filesystem":{"allowWrite":[]},"network":{"allowedDomains":[],"allowUnixSockets":[],"allowAllUnixSockets":false}},"permissions":{"additionalDirectories":[],"allow":[]}}`, ""},
		"what only closes":        {`{"sandbox":{"filesystem":{"denyWrite":["x"],"denyRead":["x"]},"network":{"deniedDomains":["x"],"strictAllowlist":true}}}`, ""},
		"rules that open nothing": {`{"permissions":{"allow":["Bash(ls)","Read(x)","WebSearch"],"deny":["Edit(x)","WebFetch(domain:x)"]}}`, ""},
		"an odd network":          {`{"sandbox":{"network":"` + canary + `"}}`, "can't be read"},
		"not JSON":                {`{"sandbox":` + canary, "can't be read"},
		"an odd sandbox":          {`{"sandbox":"` + canary + `"}`, "can't be read"},
		"an odd file system":      {`{"sandbox":{"filesystem":"` + canary + `"}}`, "can't be read"},
		"an empty file":           {``, "can't be read"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			fine, path := filepath.Join(dir, "fine.json"), filepath.Join(dir, "settings.json")
			for p, body := range map[string]string{fine: `{}`, path: tc.body} {
				if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			_, err := CheckOwnSandboxSettings(filepath.Join(dir, "none.json"), fine, path)
			if tc.want == "" {
				if err != nil {
					t.Fatalf("err = %v, want none", err)
				}
				return
			}
			if err == nil {
				t.Fatal("the file passed")
			}
			for _, want := range []string{path, tc.want} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("the refusal doesn't say %q: %v", want, err)
				}
			}
			if strings.Contains(err.Error(), canary) {
				t.Errorf("the refusal quotes the file: %v", err)
			}
		})
	}
	// These win over niwa's own from a managed file only, so in the person's
	// they pass. What repeats niwa's value, or only closes, passes everywhere.
	for name, tc := range map[string]struct {
		body string
		want string // of a managed file; "" when it passes
	}{
		"sandbox off":              {`{"sandbox":{"enabled":false}}`, "sandbox.enabled"},
		"no sandbox needed":        {`{"sandbox":{"failIfUnavailable":false}}`, "sandbox.failIfUnavailable"},
		"commands outside it":      {`{"sandbox":{"allowUnsandboxedCommands":true}}`, "sandbox.allowUnsandboxedCommands"},
		"hosts asked about":        {`{"sandbox":{"network":{"strictAllowlist":false}}}`, "sandbox.network.strictAllowlist"},
		"no hooks":                 {`{"disableAllHooks":true}`, "disableAllHooks"},
		"managed hooks only":       {`{"allowManagedHooksOnly":true}`, "allowManagedHooksOnly"},
		"managed rules only":       {`{"allowManagedPermissionRulesOnly":true}`, "allowManagedPermissionRulesOnly"},
		"plugins' own":             {`{"strictPluginOnlyCustomization":true}`, "strictPluginOnlyCustomization"},
		"plugins' hooks":           {`{"strictPluginOnlyCustomization":["skills","hooks"]}`, "strictPluginOnlyCustomization"},
		"plugins' skills":          {`{"strictPluginOnlyCustomization":["skills"]}`, ""},
		"an odd value":             {`{"sandbox":{"enabled":"` + canary + `"}}`, "sandbox.enabled"},
		"an odd plugin value":      {`{"strictPluginOnlyCustomization":"` + canary + `"}`, "strictPluginOnlyCustomization"},
		"niwa's values":            {`{"disableAllHooks":false,"allowManagedHooksOnly":false,"allowManagedPermissionRulesOnly":false,"strictPluginOnlyCustomization":false,"sandbox":{"enabled":true,"failIfUnavailable":true,"allowUnsandboxedCommands":false,"network":{"strictAllowlist":true}}}`, ""},
		"null values":              {`{"disableAllHooks":null,"sandbox":{"enabled":null,"network":{"strictAllowlist":null}}}`, ""},
		"the managed lists' locks": {`{"sandbox":{"network":{"allowManagedDomainsOnly":true},"filesystem":{"allowManagedReadPathsOnly":true}}}`, ""},
	} {
		t.Run("managed only/"+name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "settings.json")
			if err := os.WriteFile(path, []byte(tc.body), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := CheckOwnSandboxSettings(path); err != nil {
				t.Errorf("in the person's file: err = %v, want none", err)
			}
			_, err := CheckOwnSandboxSettings(filepath.Join(t.TempDir(), "none.json"), path)
			if tc.want == "" {
				if err != nil {
					t.Errorf("in a managed file: err = %v, want none", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), path+" sets "+tc.want+",") || strings.Contains(err.Error(), canary) {
				t.Errorf("in a managed file: err = %v, want it to name the file and %s, and no value", err, tc.want)
			}
		})
	}
	// There, and not a file that can be read.
	if _, err := CheckOwnSandboxSettings(t.TempDir()); err == nil {
		t.Error("a folder in the file's place passed")
	}
}
