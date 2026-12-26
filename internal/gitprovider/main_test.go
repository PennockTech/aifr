// Copyright 2026 — see LICENSE file for terms.
package gitprovider

import (
	"os"
	"testing"
)

// TestMain isolates tests from the developer's git configuration: go-git
// honours commit.gpgSign, and fails to commit when it is set.
func TestMain(m *testing.M) {
	os.Setenv("GIT_CONFIG_GLOBAL", os.DevNull) //nolint:errcheck
	os.Setenv("GIT_CONFIG_NOSYSTEM", "1")      //nolint:errcheck
	os.Exit(m.Run())
}
