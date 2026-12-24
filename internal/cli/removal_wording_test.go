package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tsukumogami/niwa/internal/clidoc"
	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/removalpass"
)

// vetFailure is a real job-directory vet failure: held, a directory other
// accounts can write to with nothing closed above it, or could-not-check, a
// vet whose time ran out. It returns the error and the job directory.
func vetFailure(t *testing.T, held bool) (error, string) {
	t.Helper()
	home, jobs, jobDir := vetHome(t, ownerSID[:8])
	ctx := context.Background()
	if held {
		openChainAbove(t, jobDir)
		if err := os.Chmod(jobDir, 0o777); err != nil {
			t.Fatal(err)
		}
	} else {
		var cancel context.CancelFunc
		ctx, cancel = context.WithCancel(ctx)
		cancel()
	}
	err := removal.VetJobDir(ctx, jobs, home, ownerSID, ownerSID[:8])
	if err == nil {
		t.Fatal("the vet passed")
	}
	return err, jobDir
}

// The two answers a job-directory vet gives read the same on every command
// that vets: a held refusal carries the one sentence for why and the one for
// the way out, and a could-not-check one names no chmod and says to run the
// command again. Neither offers force or discarding as the way out.
func TestVetAnswersReadTheSameOnEveryCommand(t *testing.T) {
	forbidden := []string{"--force", "unpushed", "--" + cleanupDiscardUnpushedFlag, "not on any remote"}

	heldErr, jobDir := vetFailure(t, true)
	cncErr, _ := vetFailure(t, false)

	if got := removalpass.VetAnswer(heldErr); got != clidoc.AnswerHeld {
		t.Errorf("a writable directory answers %q, want held", got)
	}
	if got := removalpass.VetAnswer(cncErr); got != clidoc.AnswerCouldNotCheck {
		t.Errorf("a vet that ran out of time answers %q, want could-not-check", got)
	}

	heldWay := removal.WritableWhy + " " + removal.WritableWayOut(removal.ShellWord(jobDir))
	surfaces := map[string]func(error) string{
		"destroy": func(err error) string { return destroyVetRefusal(err).Error() },
		// cleanup and retask word a vet refusal from the same two helpers.
		"cleanup/retask": func(err error) string { return err.Error() + removalpass.VetRemedy(err) },
		"the reap pass": func(err error) string {
			return removalpass.DisagreementReason(removal.Disagreement{Step: removalpass.MarkStepVet, Message: err.Error() + removalpass.VetRemedy(err)})
		},
	}
	for name, text := range surfaces {
		t.Run(name, func(t *testing.T) {
			held := text(heldErr)
			if !strings.Contains(held, heldWay) {
				t.Errorf("held text lacks %q:\n%s", heldWay, held)
			}
			cnc := text(cncErr)
			if !strings.Contains(cnc, "Run this again.") {
				t.Errorf("could-not-check text doesn't say to run again:\n%s", cnc)
			}
			if strings.Contains(cnc, "chmod") {
				t.Errorf("could-not-check text names a chmod:\n%s", cnc)
			}
			for _, f := range forbidden {
				for _, s := range []string{held, cnc} {
					if strings.Contains(s, f) {
						t.Errorf("text has %q:\n%s", f, s)
					}
				}
			}
		})
	}

	t.Run("watch discard", func(t *testing.T) {
		other := filepath.Join(filepath.Dir(jobDir), "other")
		var out bytes.Buffer
		d := &discarder{out: &out, writable: []string{jobDir, other}}
		d.report()
		want := "niwa watch: " + removal.WritableWhy + " " +
			removal.WritableWayOut(removal.ShellWord(jobDir)+" "+removal.ShellWord(other))
		if !strings.Contains(out.String(), want) {
			t.Errorf("report lacks %q:\n%s", want, out.String())
		}
		for _, f := range forbidden {
			if strings.Contains(out.String(), f) {
				t.Errorf("report has %q:\n%s", f, out.String())
			}
		}
	})
}
