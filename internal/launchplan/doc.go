// Package launchplan works out how a worker session is started: the
// environment its process and its settings document get, the settings document
// itself, niwa's own telemetry attributes and the person's own carried beside
// them, the model and permission mode, the dispatch profile, the tool servers
// approved by name, the plugin directories niwa delivers, and the resume hook.
// For a session started again it also checks the launch record, finds the
// transcript, and checks the hooks and the trust of the directory the session
// starts in. niwa dispatch, niwa resume, niwa retask and niwa watch share it.
//
// It starts nothing and writes no file. What it has to say goes to a writer
// its caller passes, or comes back as a value.
package launchplan
