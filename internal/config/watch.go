package config

// WatchConfig is the workspace-level [watch] table.
//
// Documents turns on the document source of `niwa watch`: a pass then
// notices a watched BRIEF or PRD whose frontmatter status turns Accepted on a
// declared repository's default branch and stages one session for it. It is
// off unless set. The table holds no other key, and nothing in it names a
// document type or a stage: which stage follows is the workflow plugin's
// call, not the workspace's.
type WatchConfig struct {
	Documents bool `toml:"documents,omitempty"`
}
