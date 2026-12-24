// Package formatcheck holds the files niwa writes in its published formats to
// the definitions under formats/. It is tests only: niwa's own writers
// produce the files, so the check fails when a writer and a definition part.
//
// scenarios_test.go is the table of what the writers are asked for, and holds
// niwa's readers. check_test.go holds files and readers to the definitions.
package formatcheck
