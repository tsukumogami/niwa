package childoutput

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os/exec"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/secret"
)

func failed(t *testing.T) error {
	t.Helper()
	_, err := exec.Command("sh", "-c", "echo planted >&2; exit 7").Output()
	if err == nil {
		t.Fatal("the child succeeded")
	}
	return err
}

func TestErrorIsTodaysWithoutTheMark(t *testing.T) {
	today := errors.New("today")
	if got := Error(context.Background(), Child{Err: failed(t)}, today); got != today {
		t.Errorf("Error = %v, want today's", got)
	}
}

func TestFailureShowsNoOutput(t *testing.T) {
	sentinel := errors.New("unreachable")
	err := Error(Apart(context.Background()), Child{Step: StepClone, Program: "git", Err: failed(t), Output: "planted", Sentinel: sentinel}, errors.New("today: planted"))
	wrapped := fmt.Errorf("creating: %w", err)
	var f *Failure
	if !errors.As(wrapped, &f) || f.Output() != "planted" || f.ExitStatus != 7 {
		t.Fatalf("the failure is %v", f)
	}
	if !errors.Is(wrapped, sentinel) {
		t.Error("the sentinel isn't found")
	}
	if want := "clone: git exited with status 7"; f.Error() != want {
		t.Errorf("Error = %q, want %q", f.Error(), want)
	}
	if !strings.Contains(Text(wrapped), "planted") {
		t.Errorf("Text = %q, want the output in it", Text(wrapped))
	}
	for _, v := range []any{wrapped, f, *f} {
		for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%d", "%x"} {
			if got := fmt.Sprintf(verb, v); strings.Contains(got, "planted") || strings.Contains(got, fmt.Sprintf("%x", "planted")) {
				t.Errorf("%s of %T shows the output: %s", verb, v, got)
			}
		}
		if data, _ := json.Marshal(v); strings.Contains(string(data), "planted") {
			t.Errorf("JSON of %T shows the output: %s", v, data)
		}
		var log bytes.Buffer
		slog.New(slog.NewJSONHandler(&log, nil)).Info("x", "v", v)
		slog.New(slog.NewTextHandler(&log, nil)).Info("x", "v", v)
		if strings.Contains(log.String(), "planted") {
			t.Errorf("a log of %T shows the output: %s", v, log.String())
		}
	}
}

func TestOutputIsScrubbedAndCut(t *testing.T) {
	red := secret.NewRedactor()
	red.Register([]byte("a-registered-secret"))
	ctx := secret.WithRedactor(Apart(context.Background()), red)
	var out Tail
	for range 40 {
		fmt.Fprintf(&out, "%s a-registered-secret\n", strings.Repeat("x", 10<<10))
	}
	var f *Failure
	if !errors.As(Error(ctx, Child{ExitStatus: 1, Output: out.String()}, nil), &f) {
		t.Fatal("no failure")
	}
	if got := f.Output(); len(got) != MaxOutput || strings.Contains(got, "a-registered-secret") {
		t.Errorf("Output has %d bytes, the secret in it: %v", len(got), strings.Contains(got, "a-registered-secret"))
	}
}

func TestAttachedKeepsItsTextAndAMessageWithoutIt(t *testing.T) {
	var f *Failure
	if !errors.As(Attached(Child{Step: StepGit, Program: "git", ExitStatus: 1, Output: "planted"}, "git: planted"), &f) {
		t.Fatal("no failure")
	}
	if f.Error() != "git: planted" || strings.Contains(f.Message(), "planted") {
		t.Errorf("Error = %q, Message = %q", f.Error(), f.Message())
	}
}
