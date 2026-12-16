package covergate

import (
	"fmt"
	"os"
	"testing"

	"github.com/outelier/core/internal/testgit"
)

func TestMain(m *testing.M) {
	if err := testgit.IsolateGitEnvironment(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(m.Run())
}
