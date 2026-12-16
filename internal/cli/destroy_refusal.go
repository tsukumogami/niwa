package cli

import (
	"errors"
	"strings"

	"github.com/tsukumogami/niwa/internal/workspace"
)

// destroyRefusal is the error an unforced destroy returns when the scan
// counted work and no terminal can confirm: the refusal names each thing it
// counted, one line each, so the person can see what is at risk without
// reaching for --force. When some counted file is one the person's own git
// status doesn't show, the refusal names those files again and says --force
// would delete them.
func destroyRefusal(scan workspace.InstanceScan) error {
	var b strings.Builder
	b.WriteString("instance has unpushed work and stdin is not a terminal; aborting (resolve unpushed work, or use --force to destroy without confirmation). destroy counted:")
	for _, line := range scan.LossLines() {
		b.WriteString("\n  ")
		b.WriteString(line)
	}
	if scan.HasHidden() {
		b.WriteString("\n")
		b.WriteString(destroyHiddenNote(scan))
	}
	return errors.New(b.String())
}

// destroyHiddenNote names the counted files the person's own git status
// doesn't show, and says --force would delete them.
func destroyHiddenNote(scan workspace.InstanceScan) string {
	var b strings.Builder
	b.WriteString("hidden from your own git status (only your own ignore file ignores them), and deleted by --force or a confirmed destroy:")
	for _, line := range scan.HiddenLines() {
		b.WriteString("\n  ")
		b.WriteString(line)
	}
	return b.String()
}
