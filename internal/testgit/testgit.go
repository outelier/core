// Package testgit isolates test fixtures from inherited Git repository state.
package testgit

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// Fixture re-execs inherit this marker and retain their own Git environment.
const isolatedEnv = "OUTELIER_CORE_TEST_GIT_ENVIRONMENT_ISOLATED"

// IsolateGitEnvironment removes inherited repository-local Git variables once,
// leaving fixture-specific variables intact in subsequently re-executed tests.
func IsolateGitEnvironment() error {
	if _, ok := os.LookupEnv(isolatedEnv); ok {
		return nil
	}
	names, err := localEnvNames()
	if err != nil {
		return err
	}
	for _, name := range names {
		// Git only reports names that are valid environment variable names.
		_ = os.Unsetenv(name)
	}

	_ = os.Setenv(isolatedEnv, "1")
	return nil
}

// localEnvNames asks Git for the names of the variables that are local to a
// repository. The probe reads no repository and asks Git itself, so the list
// stays correct across Git versions.
func localEnvNames() ([]string, error) {
	out, err := exec.Command("git", "rev-parse", "--local-env-vars").Output()
	if err != nil {
		return nil, fmt.Errorf("testgit: list local Git environment names: %w", err)
	}
	return strings.Fields(string(out)), nil
}
