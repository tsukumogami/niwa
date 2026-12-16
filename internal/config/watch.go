package config

// WatchConfig is the workspace-level [watch] table: one switch per source of
// `niwa watch`. Nothing in it names a document type or a stage: which stage
// follows is the workflow plugin's call, not the workspace's.
//
// Documents turns on the document source: a pass then notices a watched
// BRIEF or PRD whose frontmatter status turns Accepted on a declared
// repository's default branch and stages one session for it. It is off
// unless set.
//
// Reviews turns the review source off when set to false: a pass then polls
// no pull request and stages, continues or records no review. Unset, or
// true, the review source runs, as it did before the key existed, so a
// workspace that wants only document sessions sets documents = true and
// reviews = false. Read it through ReviewsEnabled.
type WatchConfig struct {
	Documents bool  `toml:"documents,omitempty"`
	Reviews   *bool `toml:"reviews,omitempty"`
}

// ReviewsEnabled reports whether the review source runs: true unless the
// workspace set reviews = false.
func (w WatchConfig) ReviewsEnabled() bool {
	return w.Reviews == nil || *w.Reviews
}
