package config

import (
	"fmt"
	"regexp"
	"strings"
)

// WatchConfig is the workspace-level [watch] table: one switch per source of
// `niwa watch`, and, for the document source, what it watches and what a
// staged session runs. niwa knows no workflow plugin and no document layout
// of its own: both come from here.
//
// Documents turns on the document source: a pass then notices a watched
// document whose frontmatter status turns Accepted on a declared
// repository's default branch and stages one session for it. It is off
// unless set, and it stays off, saying why on every pass, until the
// workspace also gives DocumentSession and DocumentKinds.
//
// Reviews turns the review source off when set to false: a pass then polls
// no pull request and stages, continues or records no review. Unset, or
// true, the review source runs, as it did before the key existed, so a
// workspace that wants only document sessions sets documents = true and
// reviews = false. Read it through ReviewsEnabled.
//
// DocumentSession ([watch.document_session]) names the plugin a staged
// document session is launched with and the command of it the session's
// prompt opens with, as /<plugin>:<command> <topic>. DocumentKinds
// ([[watch.document_kinds]]) lists the document kinds in stage order: each
// kind's file-name prefix, the directories its documents live in, and
// whether an acceptance of one stages a session. A kind listed after
// another is a later stage: an accepted document whose topic already has a
// later stage's document stages nothing. The two are given together or not
// at all, and every value is checked against its fixed form when the config
// loads (ValidateDocumentWatch).
type WatchConfig struct {
	Documents       bool                   `toml:"documents,omitempty"`
	Reviews         *bool                  `toml:"reviews,omitempty"`
	DocumentSession *DocumentSessionConfig `toml:"document_session,omitempty"`
	DocumentKinds   []DocumentKindConfig   `toml:"document_kinds,omitempty"`
}

// DocumentSessionConfig is [watch.document_session]: the plugin a staged
// document session gets as its one plugin directory, and the command of it
// the session's prompt runs. The topic is always the command's one
// argument; neither value is a template.
type DocumentSessionConfig struct {
	Plugin  string `toml:"plugin"`
	Command string `toml:"command"`
}

// DocumentKindConfig is one [[watch.document_kinds]] entry: documents named
// <Prefix><topic>.md in any of Directories, relative to the repository's
// root. Watched kinds stage a session when one of their documents is
// accepted; the others are read only to tell whether a later stage exists.
type DocumentKindConfig struct {
	Prefix      string   `toml:"prefix"`
	Directories []string `toml:"directories"`
	Watched     bool     `toml:"watched,omitempty"`
}

// ReviewsEnabled reports whether the review source runs: true unless the
// workspace set reviews = false.
func (w WatchConfig) ReviewsEnabled() bool {
	return w.Reviews == nil || *w.Reviews
}

// HasDocumentLayout reports whether the config says what the document
// source watches and runs: [watch.document_session] or any
// [[watch.document_kinds]] entry is present. A config that loaded has both
// or neither.
func (w WatchConfig) HasDocumentLayout() bool {
	return w.DocumentSession != nil || len(w.DocumentKinds) > 0
}

// The bounds on [[watch.document_kinds]]. The pass lists every directory in
// one forge query, so their number is capped.
const (
	MaxDocumentKinds         = 8
	MaxDocumentKindDirs      = 4
	MaxDocumentDirs          = 16
	maxDocumentDirSegments   = 8
	maxDocumentDirPathLength = 255
)

// DocumentPluginPattern is the form a document session's plugin name must
// have; DocumentCommandPattern the form of its command. Both reach the
// prompt's first line and the command is also a path segment (the plugin's
// skills/<command>/SKILL.md), so neither may hold a slash, a dot, a colon,
// a space or any other character a prompt or a path could read as syntax.
var (
	DocumentPluginPattern  = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
	DocumentCommandPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
	// DocumentPrefixPattern is the form of a kind's file-name prefix: it
	// starts a file name, so it holds no slash and no dot.
	DocumentPrefixPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,31}$`)
	// documentDirSegmentPattern is the form of each slash-separated part of
	// a kind's directory. A part starts with a letter, a digit or an
	// underscore, so "." and ".." and hidden directories are refused.
	documentDirSegmentPattern = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,63}$`)
)

// ValidDocumentDirectory reports why dir isn't a document directory, or ""
// when it is: a relative path of one to eight slash-separated parts, each
// matching documentDirSegmentPattern, no longer than 255 bytes. No part can
// be "." or "..", and the path can't start or end with a slash or hold an
// empty part, so a directory never leaves the repository it names a place
// in.
func ValidDocumentDirectory(dir string) string {
	if dir == "" {
		return "is empty"
	}
	if len(dir) > maxDocumentDirPathLength {
		return fmt.Sprintf("is longer than %d bytes", maxDocumentDirPathLength)
	}
	parts := strings.Split(dir, "/")
	if len(parts) > maxDocumentDirSegments {
		return fmt.Sprintf("has more than %d parts", maxDocumentDirSegments)
	}
	for _, p := range parts {
		if !documentDirSegmentPattern.MatchString(p) {
			return fmt.Sprintf("has the part %q, which doesn't match %s (a relative path whose parts start with a letter, a digit or an underscore)", p, documentDirSegmentPattern)
		}
	}
	return ""
}

// ValidateDocumentWatch checks the document source's layout keys: none, or
// [watch.document_session] with a plugin and a command and between one and
// MaxDocumentKinds [[watch.document_kinds]] entries, at least one watched,
// every value in its fixed form, no prefix given twice or starting another
// kind's prefix (PRD- and PRD-X- would both match PRD-X-a.md), no directory
// given twice in one kind, and at most MaxDocumentDirs distinct directories.
func ValidateDocumentWatch(w WatchConfig) error {
	if !w.HasDocumentLayout() {
		return nil
	}
	s := w.DocumentSession
	if s == nil {
		return fmt.Errorf("[[watch.document_kinds]] is set but [watch.document_session] isn't: the document source needs both, the session's plugin and command and the kinds it watches")
	}
	if !DocumentPluginPattern.MatchString(s.Plugin) {
		return fmt.Errorf("[watch.document_session] plugin %q: must match %s", s.Plugin, DocumentPluginPattern)
	}
	if !DocumentCommandPattern.MatchString(s.Command) {
		return fmt.Errorf("[watch.document_session] command %q: must match %s", s.Command, DocumentCommandPattern)
	}
	if len(w.DocumentKinds) == 0 {
		return fmt.Errorf("[watch.document_session] is set but no [[watch.document_kinds]] is: the document source needs both, the session's plugin and command and the kinds it watches")
	}
	if len(w.DocumentKinds) > MaxDocumentKinds {
		return fmt.Errorf("[[watch.document_kinds]] lists %d kinds; at most %d are allowed", len(w.DocumentKinds), MaxDocumentKinds)
	}
	prefixes := map[string]bool{}
	allDirs := map[string]bool{}
	watched := false
	for i, k := range w.DocumentKinds {
		at := fmt.Sprintf("[[watch.document_kinds]] entry %d", i+1)
		if !DocumentPrefixPattern.MatchString(k.Prefix) {
			return fmt.Errorf("%s: prefix %q must match %s", at, k.Prefix, DocumentPrefixPattern)
		}
		if prefixes[k.Prefix] {
			return fmt.Errorf("%s: prefix %q is given by an earlier kind", at, k.Prefix)
		}
		prefixes[k.Prefix] = true
		for j, earlier := range w.DocumentKinds[:i] {
			if strings.HasPrefix(k.Prefix, earlier.Prefix) || strings.HasPrefix(earlier.Prefix, k.Prefix) {
				return fmt.Errorf("%s: prefix %q and entry %d's prefix %q: one starts with the other, so a file named with the longer one matches both kinds; give the two kinds prefixes where neither starts the other", at, k.Prefix, j+1, earlier.Prefix)
			}
		}
		if len(k.Directories) == 0 {
			return fmt.Errorf("%s (prefix %q): directories is empty; give at least one", at, k.Prefix)
		}
		if len(k.Directories) > MaxDocumentKindDirs {
			return fmt.Errorf("%s (prefix %q): directories lists %d; at most %d are allowed", at, k.Prefix, len(k.Directories), MaxDocumentKindDirs)
		}
		seen := map[string]bool{}
		for _, d := range k.Directories {
			if why := ValidDocumentDirectory(d); why != "" {
				return fmt.Errorf("%s (prefix %q): directory %q %s", at, k.Prefix, d, why)
			}
			if seen[d] {
				return fmt.Errorf("%s (prefix %q): directory %q is given twice", at, k.Prefix, d)
			}
			seen[d] = true
			allDirs[d] = true
		}
		watched = watched || k.Watched
	}
	if len(allDirs) > MaxDocumentDirs {
		return fmt.Errorf("[[watch.document_kinds]] names %d distinct directories; at most %d are allowed", len(allDirs), MaxDocumentDirs)
	}
	if !watched {
		return fmt.Errorf("[[watch.document_kinds]] has no kind with watched = true, so no acceptance would stage a session")
	}
	return nil
}
