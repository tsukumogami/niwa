//go:build niwa_functional

package buildinfo

import "testing"

func TestFunctional_IsTestBuildWithTheTag(t *testing.T) {
	if !IsTestBuild() {
		t.Fatal("IsTestBuild() = false in the niwa_functional build")
	}
}
