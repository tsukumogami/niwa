package infisical

import (
	"context"
	"testing"
)

// session_test.go reuses fakeCommander (defined in infisical_test.go,
// same package) rather than introducing a second commander stub --
// its stdout/stderr/exitCode/runErr fields cover everything
// DetectSessionStatus's tests need.

func TestDetectSessionStatus_AuthenticatedWithOrganization(t *testing.T) {
	c := &fakeCommander{
		stdout: []byte(`{"sessions":[{"principalType":"user","status":"authenticated","domain":"app.infisical.com","authMethod":"oauth","tokenSource":"keyring","organization":"org-abc-123","verification":{"state":"verified"}}]}`),
	}
	status, err := DetectSessionStatus(context.Background(), c)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !status.Authenticated {
		t.Error("Authenticated = false, want true")
	}
	if status.Organization != "org-abc-123" {
		t.Errorf("Organization = %q, want org-abc-123", status.Organization)
	}
}

func TestDetectSessionStatus_AuthenticatedNoOrganization(t *testing.T) {
	// A machine-identity token session per Assumption C's documented
	// fallback: authenticated is true, but no organization field --
	// callers must fall back to classifying the management call's own
	// error rather than trusting this proactive signal.
	c := &fakeCommander{
		stdout: []byte(`{"sessions":[{"principalType":"machine","status":"authenticated"}]}`),
	}
	status, err := DetectSessionStatus(context.Background(), c)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !status.Authenticated {
		t.Error("Authenticated = false, want true")
	}
	if status.Organization != "" {
		t.Errorf("Organization = %q, want empty", status.Organization)
	}
}

func TestDetectSessionStatus_NoSession(t *testing.T) {
	c := &fakeCommander{
		stdout: []byte(`{"sessions":[]}`),
	}
	status, err := DetectSessionStatus(context.Background(), c)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if status.Authenticated {
		t.Error("Authenticated = true, want false")
	}
}

func TestDetectSessionStatus_NonZeroExit(t *testing.T) {
	c := &fakeCommander{
		exitCode: 1,
		stderr:   []byte("not logged in"),
	}
	status, err := DetectSessionStatus(context.Background(), c)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if status.Authenticated {
		t.Error("Authenticated = true, want false")
	}
}

func TestDetectSessionStatus_MalformedJSON(t *testing.T) {
	c := &fakeCommander{
		stdout: []byte("not json at all"),
	}
	status, err := DetectSessionStatus(context.Background(), c)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if status.Authenticated {
		t.Error("Authenticated = true, want false")
	}
}

func TestDetectSessionStatus_StartFailure(t *testing.T) {
	c := &fakeCommander{
		runErr: errStartFailureForTest,
	}
	status, err := DetectSessionStatus(context.Background(), c)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if status.Authenticated {
		t.Error("Authenticated = true, want false")
	}
}

// A nil commander falls back to defaultCommander, which runs the
// "infisical" on PATH: here a stub, never one the host has installed.
func TestDetectSessionStatus_NilCommanderDoesNotPanic(t *testing.T) {
	ctx, calls := onlyStubOnPath(t, `{"sessions":[{"status":"authenticated","organization":"org-from-stub"}]}`)
	status, err := DetectSessionStatus(ctx, nil)
	if err != nil {
		t.Errorf("unexpected error: %v", err)
	}
	if want := (SessionStatus{Authenticated: true, Organization: "org-from-stub"}); status != want {
		t.Errorf("status = %+v, want the stub's answer %+v", status, want)
	}
	if got, want := calls(), "login status --json\n"; got != want {
		t.Errorf("the stub was called with %q, want %q", got, want)
	}
}

// errStartFailureForTest is a stand-in for a process start failure
// (e.g. exec.ErrNotFound wrapped by the real commander).
var errStartFailureForTest = &testStartError{}

type testStartError struct{}

func (*testStartError) Error() string {
	return "exec: \"infisical\": executable file not found in $PATH"
}
