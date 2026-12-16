package cli

import (
	"context"
	"errors"
	"os"
	"strings"

	"github.com/tsukumogami/niwa/internal/removal"
	"github.com/tsukumogami/niwa/internal/workspace"
)

// instanceDeletedBy and workspaceDeletedBy say what deletes a counted file,
// in the notes an instance destroy and a workspace destroy print.
const (
	instanceDeletedBy  = "--force or a confirmed destroy"
	workspaceDeletedBy = "a confirmed workspace destroy"
)

// destroyRefusal is the error an unforced destroy returns when the scan
// counted work and no terminal can confirm: the refusal names each thing it
// counted, one line each, so the person can see what is at risk without
// reaching for --force. When some counted file is one the person's own git
// status doesn't show, the refusal names those files again and says --force
// would delete them; where that couldn't be checked, it says so and why.
func destroyRefusal(scan workspace.InstanceScan) error {
	var b strings.Builder
	b.WriteString("instance has unpushed work and stdin is not a terminal; aborting (resolve unpushed work, or use --force to destroy without confirmation). destroy counted:")
	for _, line := range scan.LossLines() {
		b.WriteString("\n  ")
		b.WriteString(line)
	}
	for _, note := range destroyHiddenNotes([]workspace.InstanceScan{scan}, instanceDeletedBy, false) {
		b.WriteString("\n")
		b.WriteString(note)
	}
	return errors.New(b.String())
}

// destroyHiddenNotes are the notes on the counted untracked files the
// person's own git status may not show: one naming the files only their own
// ignore file hides, and one naming each working tree where that couldn't be
// checked, with why. Each is left out when it has nothing to name. deletedBy
// says what deletes the files. With prefix, each line starts with its
// instance's name, for a listing that covers several instances.
func destroyHiddenNotes(scans []workspace.InstanceScan, deletedBy string, prefix bool) []string {
	var hidden, unchecked []string
	for _, s := range scans {
		at := ""
		if prefix {
			at = s.InstanceName + "/"
		}
		for _, line := range s.HiddenLines() {
			hidden = append(hidden, at+line)
		}
		for _, line := range s.HiddenUncheckedLines() {
			unchecked = append(unchecked, at+line)
		}
	}
	var notes []string
	if len(hidden) > 0 {
		notes = append(notes, destroyNote("hidden from your own git status (only your own ignore file ignores them), and deleted by "+deletedBy+":", hidden))
	}
	if len(unchecked) > 0 {
		notes = append(notes, destroyNote("couldn't check which untracked files only your own ignore file hides, so some of them may be hidden from your own git status, and deleted by "+deletedBy+":", unchecked))
	}
	return notes
}

// markDestroyHidden marks, in every scan, the counted untracked files the
// person's own git status doesn't show, asking git through scanEnv with the
// configuration the person's own git reads; where that can't be asked, the
// finding records why. It reads only, and changes nothing a scan counts.
func markDestroyHidden(ctx context.Context, scanEnv *removal.Env, scans []workspace.InstanceScan) {
	user := removal.UserGitEnvFrom(os.Getenv)
	for i := range scans {
		scans[i].MarkHidden(func(tree string, files []string) ([]string, error) {
			return scanEnv.HiddenByUserIgnore(ctx, tree, files, user)
		})
	}
}

// destroyNote is head followed by each line, indented, on a line of its own.
func destroyNote(head string, lines []string) string {
	var b strings.Builder
	b.WriteString(head)
	for _, line := range lines {
		b.WriteString("\n  ")
		b.WriteString(line)
	}
	return b.String()
}
