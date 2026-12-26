// Package launchplan works out how a worker session is started: the
// environment its process and its settings document get, the settings document
// itself, niwa's own telemetry attributes, the model and permission mode, the
// tool servers approved by name, the plugin directories niwa delivers, and the
// resume hook. niwa dispatch, niwa resume, niwa retask, niwa watch and the
// library's PrepareInstance and ComposeLaunch share it.
//
// It starts nothing and writes no file. What it has to say goes to a writer
// its caller passes, or comes back as a value.
package launchplan
