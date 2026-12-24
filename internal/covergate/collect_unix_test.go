//go:build unix

package covergate

import (
	"os"
	"path/filepath"
	"testing"
)

// This regression is Unix-only because unprivileged directory symlink creation
// is available on the supported Unix hosts. Windows symlink creation requires
// extra privilege, so the cross-platform PWD filtering contract is covered by
// TestArtifactCoverageBaseEnvironmentDropsPWD in source_test.go instead.
//
// An inherited PWD that spells the module root through a symlink must not make
// the overlay decision run miss its canonicalized source keys.
func TestCollectDecidesWithSymlinkedInheritedPWD(t *testing.T) {
	t.Setenv("GITHUB_SHA", "")
	root := fixtureModule(t)
	writeTestFile(t, root, "lib.go", "package sample\n\nfunc Decide(flag bool) bool {\n\tif flag {\n\t\treturn true\n\t}\n\treturn false\n}\n")
	writeTestFile(t, root, "lib_test.go", `package sample

import "testing"

func TestDecide(t *testing.T) {
	if !Decide(true) || Decide(false) {
		t.Fatal("bad decision")
	}
}
`)
	physical, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve fixture root: %v", err)
	}
	alias := filepath.Join(t.TempDir(), "module-alias")
	if err := os.Symlink(physical, alias); err != nil {
		t.Fatalf("create directory symlink: %v", err)
	}
	t.Setenv("PWD", alias)

	out := t.TempDir()
	inv, rep := mustCollect(t, physical, out)
	if err := ValidatePair(inv, rep); err != nil {
		t.Fatalf("ValidatePair: %v", err)
	}
	if hits := decisionHits(t, inv, rep, "lib.go", "true"); hits == 0 {
		t.Fatal("symlinked PWD produced no true decision hits")
	}
	if hits := decisionHits(t, inv, rep, "lib.go", "false"); hits == 0 {
		t.Fatal("symlinked PWD produced no false decision hits")
	}
}
