package cli

import (
	"slices"
	"strings"

	"github.com/tsukumogami/niwa/internal/removalpass"
	"github.com/tsukumogami/niwa/internal/watch"
)

// editedSettingsFiles is the review's settings files a discard deletes with
// the instance though they were edited: each is a regular file in the settings
// digest its record holds, a regular file now, and its content has changed
// since. The person asked to discard the review, and discard names each one.
//
// A file added since the digest, or one replaced by a link, isn't among them,
// so the removal rule judges it like any other file and keeps the instance.
// With no digest to compare, recorded or current, there are none. A document
// session has none either.
func editedSettingsFiles(rec watch.StagedRecord) []string {
	if rec.IsDocument() || rec.SettingsDigest == "" {
		return nil
	}
	current, err := watch.ReviewSettingsDigest(rec.InstancePath)
	if err != nil {
		return nil
	}
	edited, err := watch.ReviewSettingsDigestEditedFiles(rec.SettingsDigest, current)
	if err != nil {
		return nil
	}
	return edited
}

// findEditedSettings sets each row's edited files, before the question.
func (r *discardRun) findEditedSettings(rows []discardRow) {
	for i := range rows {
		if rows[i].refused.Reason == "" {
			rows[i].edited = editedSettingsFiles(rows[i].rec)
			r.setEdited(rows[i].handle, rows[i].edited)
		}
	}
}

// setEdited records the edited files a review's result names.
func (r *discardRun) setEdited(handle string, files []string) {
	if r.edited == nil {
		r.edited = map[string][]string{}
	}
	r.edited[handle] = files
}

// editedNote names the edited settings files for the list and the question.
func editedNote(files []string) string {
	return "settings files edited since it was staged go with it: " + editedList(files)
}

func editedList(files []string) string {
	shown := make([]string, len(files))
	for i, f := range files {
		shown[i] = safeText(f)
	}
	return strings.Join(shown, ", ")
}

// takeEditedSettings works the edited files out again under the instance
// lock and keeps them for every time this discard asks the removal rule. A
// file discard didn't name before it started keeps the review, asked or not.
func (d *discarder) takeEditedSettings(row discardRow) removalpass.KeepWhy {
	d.edited = editedSettingsFiles(row.rec)
	unnamed := slices.DeleteFunc(slices.Clone(d.edited), func(f string) bool { return slices.Contains(row.edited, f) })
	if len(unnamed) > 0 {
		return removalpass.HeldWhy("settings files in its instance were edited after discard listed what goes: " + editedList(unnamed) + "; run discard again to see them named")
	}
	return removalpass.KeepWhy{}
}
