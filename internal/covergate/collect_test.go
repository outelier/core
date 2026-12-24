package covergate

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func positiveCollectFixture(t *testing.T) string {
	t.Helper()
	root := fixtureModule(t)
	writeTestFile(t, root, "lib/lib.go", `package lib

func Pick(a, b bool) int {
	if a && b {
		return 1
	}
	return 0
}

func Edge(flag bool) {
	if flag {
	}
}
`)
	writeTestFile(t, root, "lib/excluded.go", `//go:build never

package lib

func Excluded(flag bool) bool { return flag }
`)
	writeTestFile(t, root, "lib/lib_test.go", `package lib

import (
	"os"
	"os/exec"
	"testing"
)

func TestPick(t *testing.T) {
	cases := []struct {
		a, b bool
		want int
	}{
		{true, true, 1},
		{false, true, 0},
		{true, false, 0},
	}
	for _, tc := range cases {
		if got := Pick(tc.a, tc.b); got != tc.want {
			t.Fatalf("Pick(%v, %v) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestEdgeChild(t *testing.T) {
	if os.Getenv("COVERGATE_FIXTURE_CHILD") == "1" {
		Edge(true)
		return
	}
	Edge(false)
	cmd := exec.Command(os.Args[0], "-test.run=TestEdgeChild")
	cmd.Env = append(os.Environ(), "COVERGATE_FIXTURE_CHILD=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("fixture child: %v\n%s", err, out)
	}
}
`)
	writeTestFile(t, root, "cmd/child/main.go", `package main

import (
	"fmt"
	"os"
)

func run(args []string) int {
	if len(args) > 1 {
		fmt.Println("ok")
		return 0
	}
	return 2
}

func main() {
	os.Exit(run(os.Args))
}
`)
	writeTestFile(t, root, "cmd/child/main_test.go", `package main

	import (
		"os/exec"
		"path/filepath"
		"testing"
	)

	func TestRun(t *testing.T) {
		if got := run([]string{"child"}); got != 2 {
			t.Fatalf("run without argument = %d, want 2", got)
		}
		if got := run([]string{"child", "ok"}); got != 0 {
			t.Fatalf("run with argument = %d, want 0", got)
		}
	}

	func TestChildExecutable(t *testing.T) {
		binary := filepath.Join(t.TempDir(), "child.exe")
		build := exec.Command("go", "build", "-o", binary, ".")
		if out, err := build.CombinedOutput(); err != nil {
			t.Fatalf("build child executable: %v\n%s", err, out)
		}
		err := exec.Command(binary).Run()
		exit, ok := err.(*exec.ExitError)
		if !ok || exit.ExitCode() != 2 {
			t.Fatalf("child executable error = %v, want exit 2", err)
		}
	}
	`)
	return root
}

func mustCollect(t *testing.T, root, out string) (InventoryFile, ReportFile) {
	t.Helper()
	if err := Collect(Options{Dir: root, Out: out}); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	inv, err := ReadInventory(filepath.Join(out, "inventory.json"))
	if err != nil {
		t.Fatalf("ReadInventory: %v", err)
	}
	rep, err := ReadReport(filepath.Join(out, "report.json"))
	if err != nil {
		t.Fatalf("ReadReport: %v", err)
	}
	return inv, rep
}

func decisionHits(t *testing.T, inv InventoryFile, rep ReportFile, file, edge string) uint64 {
	t.Helper()
	for _, outcome := range inv.Decisions {
		if outcome.File == file && outcome.Edge == edge {
			return rep.Decisions.Hits[outcome.ID()]
		}
	}
	t.Fatalf("inventory has no %s decision in %s: %v", edge, file, inv.Decisions)
	return 0
}

func TestCollectPositiveMultiSourceFixture(t *testing.T) {
	t.Setenv("GITHUB_SHA", "")
	root := positiveCollectFixture(t)
	out := t.TempDir()

	inv, rep := mustCollect(t, root, out)
	if err := ValidatePair(inv, rep); err != nil {
		t.Fatalf("ValidatePair: %v", err)
	}
	if rep.Platform.GOOS == "" || rep.Platform.GOARCH == "" {
		t.Fatalf("report has no platform: %+v", rep.Platform)
	}
	if inv.Module.Path != "example.com/fixture" {
		t.Fatalf("module path = %q", inv.Module.Path)
	}
	if inv.Provenance.GoVersion == "" {
		t.Fatal("report has no Go version provenance")
	}
	if inv.Provenance.Commit.Mode != "local" || !inv.Provenance.Commit.AllowUncommitted {
		t.Fatalf("local commit provenance not explicit: %+v", inv.Provenance.Commit)
	}

	var paths []string
	for _, source := range inv.Sources {
		paths = append(paths, source.Path)
	}
	want := []string{"cmd/child/main.go", "lib/lib.go"}
	if strings.Join(paths, ",") != strings.Join(want, ",") {
		t.Fatalf("inventory sources = %v, want %v", paths, want)
	}
	for _, outcome := range inv.Decisions {
		if outcome.File == "lib/excluded.go" {
			t.Fatalf("build-excluded source entered the inventory: %+v", outcome)
		}
	}
	if rep.Statements.Covered != rep.Statements.Total || rep.Statements.Total == 0 {
		t.Fatalf("statement coverage = %d/%d", rep.Statements.Covered, rep.Statements.Total)
	}
	if !rep.Statements.Measured || !rep.Decisions.Measured {
		t.Fatalf("report does not claim real measurements: %+v", rep)
	}
	if !rep.Tests.Statement.Ran || !rep.Tests.Decision.Ran || rep.Tests.Decision.Cases == 0 {
		t.Fatalf("report does not prove tests ran: %+v", rep.Tests)
	}
	if rep.Tests.Decision.HitFiles < 2 {
		t.Fatalf("per-process hit files = %d, want at least parent and self-test child", rep.Tests.Decision.HitFiles)
	}
	if decisionHits(t, inv, rep, "lib/lib.go", edgeShortCircuitEvaluated) == 0 ||
		decisionHits(t, inv, rep, "lib/lib.go", edgeShortCircuitSkipped) == 0 {
		t.Fatal("report did not record both short-circuit outcomes")
	}
	if decisionHits(t, inv, rep, "lib/lib.go", edgeTrue) == 0 ||
		decisionHits(t, inv, rep, "lib/lib.go", edgeFalse) == 0 {
		t.Fatal("self-test subprocess outcome was not counted")
	}
}

func TestCollectRejectsKnownNegativeShortCircuit(t *testing.T) {
	t.Setenv("GITHUB_SHA", "")
	root := fixtureModule(t)
	writeTestFile(t, root, "lib.go", `package sample

func Decide(a, b bool) bool {
	return a && b
}
`)
	writeTestFile(t, root, "lib_test.go", `package sample

import "testing"

func TestSkipsRightOperand(t *testing.T) {
	if Decide(false, true) {
		t.Fatal("unexpected result")
	}
}
`)
	out := t.TempDir()
	writeTestFile(t, out, "inventory.json", "stale pass\n")
	writeTestFile(t, out, "report.json", "stale pass\n")

	err := Collect(Options{Dir: root, Out: out})
	if err == nil {
		t.Fatal("Collect accepted 100% statements with an untaken && operand")
	}
	if !strings.Contains(err.Error(), edgeShortCircuitEvaluated) {
		t.Fatalf("error does not name the exact missing decision: %v", err)
	}
	if strings.Contains(err.Error(), "statement coverage") {
		t.Fatalf("known-negative fixture failed statements, not the missed decision: %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(out, "report.json")); !os.IsNotExist(statErr) {
		t.Fatalf("stale passing report survived a failed collection: %v", statErr)
	}
	if _, statErr := os.Stat(filepath.Join(out, "inventory.json")); !os.IsNotExist(statErr) {
		t.Fatalf("stale passing inventory survived a failed collection: %v", statErr)
	}
	data, readErr := os.ReadFile(filepath.Join(out, "failure.json"))
	if readErr != nil {
		t.Fatalf("failure diagnostic missing: %v", readErr)
	}
	if !strings.Contains(string(data), edgeShortCircuitEvaluated) {
		t.Fatalf("failure diagnostic does not name the missing outcome:\n%s", data)
	}
}

func TestCollectValidZeroDecisionSource(t *testing.T) {
	t.Setenv("GITHUB_SHA", "")
	root := fixtureModule(t)
	writeTestFile(t, root, "plain.go", `package sample

func Add(a, b int) int {
	return a + b
}
`)
	writeTestFile(t, root, "plain_test.go", `package sample

import "testing"

func TestAdd(t *testing.T) {
	if Add(1, 2) != 3 {
		t.Fatal("bad sum")
	}
}
`)
	out := t.TempDir()
	inv, rep := mustCollect(t, root, out)
	if inv.Decisions == nil || len(inv.Decisions) != 0 {
		t.Fatalf("zero-decision inventory = %#v, want a non-nil empty slice", inv.Decisions)
	}
	if !rep.Decisions.Measured || len(rep.Decisions.Hits) != 0 {
		t.Fatalf("zero-decision measurements = %+v", rep.Decisions)
	}
	if rep.Tests.Decision.HitFiles != 0 {
		t.Fatalf("zero-decision source produced hit files: %d", rep.Tests.Decision.HitFiles)
	}
	if rep.Statements.Covered != rep.Statements.Total || rep.Statements.Total == 0 {
		t.Fatalf("statement coverage = %d/%d", rep.Statements.Covered, rep.Statements.Total)
	}
}

func TestCollectRejectsTestsThatDidNotRun(t *testing.T) {
	t.Setenv("GITHUB_SHA", "")
	root := fixtureModule(t)
	writeTestFile(t, root, "lib.go", `package sample

func Decide(flag bool) bool {
	return flag
}
`)
	out := t.TempDir()
	err := Collect(Options{Dir: root, Out: out})
	if err == nil {
		t.Fatal("Collect accepted a source with no executed tests as a measurement")
	}
	if !strings.Contains(err.Error(), "test") {
		t.Fatalf("error does not explain the missing test run: %v", err)
	}
}

func TestCollectDistinguishesMissingDecisionHitFiles(t *testing.T) {
	t.Setenv("GITHUB_SHA", "")
	files := map[string]string{
		"and.go": `package sample

func Decide(a, b bool) {
	_ = a && b
}
`,
		"and_test.go": `package sample

import "testing"

func TestNothing(t *testing.T) {}
`,
	}
	root, inst := instrumentFixture(t, files)
	set := SourceSet{Module: ModuleInfo{Root: root, GOOS: "test", GOARCH: "test"}}
	_, _, err := collectDecisions(set, inst, t.TempDir(), DefaultTimeout)
	if err == nil {
		t.Fatal("collectDecisions accepted an empty decision measurement")
	}
	if !strings.Contains(err.Error(), "no per-process decision hit files") {
		t.Fatalf("error does not distinguish an absent measurement: %v", err)
	}
	for _, outcome := range inst.Inventory {
		if !strings.Contains(err.Error(), outcome.ID()) {
			t.Fatalf("error does not name exact missing outcome %q: %v", outcome.ID(), err)
		}
	}
}

func TestCollectRejectsMissingAndInvalidInputs(t *testing.T) {
	t.Setenv("GITHUB_SHA", "")
	root := positiveCollectFixture(t)
	if err := Collect(Options{Dir: root}); err == nil {
		t.Fatal("Collect accepted an empty --out")
	}
	outFile := filepath.Join(t.TempDir(), "out")
	writeTestFile(t, filepath.Dir(outFile), "out", "not a directory")
	if err := Collect(Options{Dir: root, Out: outFile}); err == nil {
		t.Fatal("Collect accepted a file as --out")
	}
	writeTestFile(t, root, "sub/sub.go", "package sub\n")
	if err := Collect(Options{Dir: filepath.Join(root, "sub"), Out: t.TempDir()}); err == nil {
		t.Fatal("Collect ran outside the module root")
	}
	if err := Collect(Options{Dir: t.TempDir(), Out: t.TempDir()}); err == nil {
		t.Fatal("Collect accepted a directory without go.mod")
	}
}

func TestCollectRejectsBuildFailure(t *testing.T) {
	t.Setenv("GITHUB_SHA", "")
	root := fixtureModule(t)
	writeTestFile(t, root, "broken.go", "package sample\n\nfunc {\n")
	if err := Collect(Options{Dir: root, Out: t.TempDir()}); err == nil {
		t.Fatal("Collect accepted a package that cannot be built")
	}
}

func TestBaseEnvironmentDiscardsInheritedGOTOOLCHAINAndPinsLocal(t *testing.T) {
	env := baseEnvironment([]string{
		"COVERGATE_UNRELATED=keep",
		"GOTOOLCHAIN=auto",
	}, false)
	count := 0
	for _, entry := range env {
		if !strings.HasPrefix(entry, "GOTOOLCHAIN=") {
			continue
		}
		count++
		if entry != "GOTOOLCHAIN=local" {
			t.Fatalf("baseEnvironment child GOTOOLCHAIN entry = %q, want GOTOOLCHAIN=local", entry)
		}
	}
	if count != 1 {
		t.Fatalf("baseEnvironment child GOTOOLCHAIN entries = %d, want exactly one: %v", count, env)
	}
	if got := environmentValue(env, "COVERGATE_UNRELATED"); got != "keep" {
		t.Fatalf("baseEnvironment dropped unrelated inherited entry: %q", got)
	}
}

func TestCollectIgnoresCoverageAlteringEnvironment(t *testing.T) {
	t.Setenv("GITHUB_SHA", "")
	t.Setenv("GOFLAGS", "-tags=never -coverpkg=./cmd/child")
	t.Setenv("GOCOVERDIR", t.TempDir())
	t.Setenv("CGO_ENABLED", "0")
	t.Setenv("GOEXPERIMENT", "bogus")
	t.Setenv("GOENV", "bogus")
	t.Setenv("GOTOOLCHAIN", "auto")
	t.Setenv("GODEBUG", "x")
	root := positiveCollectFixture(t)
	out := t.TempDir()
	inv, rep := mustCollect(t, root, out)
	if len(inv.Sources) != 2 {
		t.Fatalf("GOFLAGS changed the denominator: %v", inv.Sources)
	}
	build := rep.Provenance.Build
	if build.GOFLAGS != "" || build.CGOEnabled != "0" || build.CGOProbeEnabled != "1" || build.GOENV != "off" || build.GOTOOLCHAIN != "local" || build.GOEXPERIMENT != "" || build.GODEBUG != "" {
		t.Fatalf("frozen build context not recorded exactly: %+v", build)
	}
}

func TestCollectDoesNotRequireCCompiler(t *testing.T) {
	t.Setenv("GITHUB_SHA", "")
	t.Setenv("CC", filepath.Join(t.TempDir(), "missing-cc"))
	root := positiveCollectFixture(t)
	mustCollect(t, root, t.TempDir())
}

func TestCollectIgnoresExcludedTestdataToolCoverage(t *testing.T) {
	t.Setenv("GITHUB_SHA", "")
	root := fixtureModule(t)
	writeTestFile(t, root, "lib.go", "package lib\n\nfunc Value() int { return 1 }\n")
	writeTestFile(t, root, "lib_test.go", `package lib

import (
	"os/exec"
	"path/filepath"
	"testing"
)

func TestBuildsTestdataTool(t *testing.T) {
	if Value() != 1 {
		t.Fatal("bad value")
	}
	binary := filepath.Join(t.TempDir(), "tool.exe")
	if out, err := exec.Command("go", "build", "-o", binary, "./testdata/tool").CombinedOutput(); err != nil {
		t.Fatalf("build testdata tool: %v\n%s", err, out)
	}
	if err := exec.Command(binary, "ok").Run(); err != nil {
		t.Fatalf("run testdata tool: %v", err)
	}
}
`)
	writeTestFile(t, root, "testdata/tool/main.go", `package main

import "os"

func main() {
	if len(os.Args) > 1 {
		os.Exit(0)
	}
	os.Exit(2)
}
`)
	inv, rep := mustCollect(t, root, t.TempDir())
	if len(inv.Sources) != 1 || inv.Sources[0].Path != "lib.go" {
		t.Fatalf("excluded testdata tool entered the denominator: %v", inv.Sources)
	}
	for _, block := range inv.Statements {
		if strings.HasPrefix(block.File, "testdata/") {
			t.Fatalf("excluded testdata statement entered the denominator: %+v", block)
		}
	}
	if rep.Statements.Covered != rep.Statements.Total {
		t.Fatalf("target statement coverage = %d/%d", rep.Statements.Covered, rep.Statements.Total)
	}
}

func TestCollectRequiresHitsFromScrubbedChild(t *testing.T) {
	t.Setenv("GITHUB_SHA", "")
	files := map[string]string{
		"main.go": `package main

import "os"

func main() {
	if len(os.Args) > 1 {
		os.Exit(0)
	}
	os.Exit(2)
}
`,
		"main_test.go": `package main

import (
	"os/exec"
	"path/filepath"
	"testing"
)

func TestScrubbedChild(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "child.exe")
	if out, err := exec.Command("go", "build", "-o", binary, ".").CombinedOutput(); err != nil {
		t.Fatalf("build child: %v\n%s", err, out)
	}
	cmd := exec.Command(binary, "ok")
	cmd.Env = []string{}
	if err := cmd.Run(); err != nil {
		t.Fatalf("child with scrubbed env and argument: %v", err)
	}
	cmd = exec.Command(binary)
	cmd.Env = []string{}
	err := cmd.Run()
	exit, ok := err.(*exec.ExitError)
	if !ok || exit.ExitCode() != 2 {
		t.Fatalf("child with scrubbed env and no argument = %v, want exit 2", err)
	}
}
`,
	}
	root, inst := instrumentFixture(t, files)
	set := SourceSet{Module: ModuleInfo{Root: root, GOOS: "test", GOARCH: "test"}}
	_, _, err := collectDecisions(set, inst, t.TempDir(), DefaultTimeout)
	if err == nil {
		t.Fatal("collectDecisions silently accepted a scrubbed child with no hits")
	}
	for _, outcome := range inst.Inventory {
		if !strings.Contains(err.Error(), outcome.ID()) {
			t.Fatalf("error does not name missing scrubbed-child outcome %q: %v", outcome.ID(), err)
		}
	}
}

func TestResolvedEnvironmentCarriesGOENVModulePolicy(t *testing.T) {
	root := fixtureModule(t)
	envFile := filepath.Join(t.TempDir(), "goenv")
	gopath := filepath.Join(t.TempDir(), "gopath")
	modcache := filepath.Join(t.TempDir(), "modcache")
	gocache := filepath.Join(t.TempDir(), "gocache")
	writeTestFile(t, filepath.Dir(envFile), filepath.Base(envFile), "GOPROXY=file:///tmp/file-proxy\nGOPRIVATE=example.com/private\nGONOPROXY=example.com/noproxy\nGONOSUMDB=example.com/nosum\nGOSUMDB=off\nGOVCS=*:all\nGOINSECURE=example.com/insecure\nGOPATH="+gopath+"\nGOMODCACHE="+modcache+"\nGOCACHE="+gocache+"\nGOAUTH=netrc\n")
	base := withoutEnvironment(os.Environ(), "GOENV", "GOPROXY", "GOPRIVATE", "GONOPROXY", "GONOSUMDB", "GOSUMDB", "GOVCS", "GOINSECURE", "GOPATH", "GOMODCACHE", "GOCACHE", "GOAUTH")
	base = setEnvironment(base, "GOENV", envFile)
	env, _, err := resolvedEnvironment(root, base)
	if err != nil {
		t.Fatalf("resolvedEnvironment: %v", err)
	}
	want := map[string]string{
		"GOPROXY":    "file:///tmp/file-proxy",
		"GOPRIVATE":  "example.com/private",
		"GONOPROXY":  "example.com/noproxy",
		"GONOSUMDB":  "example.com/nosum",
		"GOSUMDB":    "off",
		"GOVCS":      "*:all",
		"GOINSECURE": "example.com/insecure",
		"GOPATH":     gopath,
		"GOMODCACHE": modcache,
		"GOCACHE":    gocache,
		"GOAUTH":     "netrc",
	}
	for name, value := range want {
		if got := environmentValue(env, name); got != value {
			t.Fatalf("%s = %q, want file-only value %q", name, got, value)
		}
	}

	overridden := setEnvironment(base, "GOPROXY", "file:///tmp/process-proxy")
	overridden = setEnvironment(overridden, "GOCACHE", filepath.Join(t.TempDir(), "process-gocache"))
	env, _, err = resolvedEnvironment(root, overridden)
	if err != nil {
		t.Fatalf("resolvedEnvironment override: %v", err)
	}
	if got := environmentValue(env, "GOPROXY"); got != "file:///tmp/process-proxy" {
		t.Fatalf("process GOPROXY override = %q", got)
	}
	if got := environmentValue(env, "GOCACHE"); got == gocache {
		t.Fatalf("process GOCACHE override lost: %q", got)
	}
	if got := environmentValue(env, "GOPRIVATE"); got != "example.com/private" {
		t.Fatalf("GOENV GOPRIVATE lost after process override: %q", got)
	}
}

func TestCollectDoesNotSerializeModulePolicyValues(t *testing.T) {
	t.Setenv("GITHUB_SHA", "")
	envFile := filepath.Join(t.TempDir(), "goenv")
	secret := "https://user:secret@example.invalid/proxy"
	writeTestFile(t, filepath.Dir(envFile), filepath.Base(envFile), "GOPROXY="+secret+"\nGOPRIVATE=example.com/private\nGOSUMDB=off\n")
	t.Setenv("GOENV", envFile)
	root := positiveCollectFixture(t)
	out := t.TempDir()
	mustCollect(t, root, out)
	for _, name := range []string{"inventory.json", "report.json"} {
		data, err := os.ReadFile(filepath.Join(out, name))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		if strings.Contains(string(data), secret) || strings.Contains(string(data), "secret") {
			t.Fatalf("%s serialized module-fetch policy values:\n%s", name, data)
		}
	}
}

func withoutEnvironment(env []string, names ...string) []string {
	drop := make(map[string]bool, len(names))
	for _, name := range names {
		drop[name] = true
	}
	out := make([]string, 0, len(env))
	for _, entry := range env {
		name := entry
		if index := strings.IndexByte(entry, '='); index >= 0 {
			name = entry[:index]
		}
		if !drop[name] {
			out = append(out, entry)
		}
	}
	return out
}

func environmentValue(env []string, name string) string {
	prefix := name + "="
	for _, entry := range env {
		if strings.HasPrefix(entry, prefix) {
			return strings.TrimPrefix(entry, prefix)
		}
	}
	return ""
}

func TestCollectRejectsActiveCgoWithInheritedCgoDisabled(t *testing.T) {
	t.Setenv("GITHUB_SHA", "")
	t.Setenv("CGO_ENABLED", "0")
	root := fixtureModule(t)
	writeTestFile(t, root, "cgo.go", "package sample\n\n/* int x; */\nimport \"C\"\n\nfunc F() { _ = C.x }\n")
	writeTestFile(t, root, "cgo_test.go", "package sample\n\nimport \"testing\"\n\nfunc TestF(t *testing.T) { F() }\n")
	err := Collect(Options{Dir: root, Out: t.TempDir()})
	if err == nil {
		t.Fatal("Collect accepted active cgo hidden by inherited CGO_ENABLED=0")
	}
	if !strings.Contains(err.Error(), "cgo") {
		t.Fatalf("error does not explain cgo rejection: %v", err)
	}
}

func TestCollectInstrumentsChildExecutableDecisions(t *testing.T) {
	t.Setenv("GITHUB_SHA", "")
	root := fixtureModule(t)
	writeTestFile(t, root, "main.go", `package main

import (
	"fmt"
	"os"
)

func main() {
	if len(os.Args) > 1 {
		fmt.Println("ok")
		os.Exit(0)
	}
	os.Exit(2)
}
`)
	writeTestFile(t, root, "main_test.go", `package main

import (
	"os/exec"
	"path/filepath"
	"testing"
)

func TestChildExecutable(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "child.exe")
	if out, err := exec.Command("go", "build", "-o", binary, ".").CombinedOutput(); err != nil {
		t.Fatalf("build child: %v\n%s", err, out)
	}
	if err := exec.Command(binary, "ok").Run(); err != nil {
		t.Fatalf("child with argument: %v", err)
	}
	err := exec.Command(binary).Run()
	exit, ok := err.(*exec.ExitError)
	if !ok || exit.ExitCode() != 2 {
		t.Fatalf("child without argument = %v, want exit 2", err)
	}
}
`)
	inv, rep := mustCollect(t, root, t.TempDir())
	if decisionHits(t, inv, rep, "main.go", edgeTrue) == 0 || decisionHits(t, inv, rep, "main.go", edgeFalse) == 0 {
		t.Fatal("child executable main decisions were not measured; main is never called in-process")
	}
}

func TestOverlayGoFlagsQuotesWhitespace(t *testing.T) {
	if got, err := overlayGoFlags("/tmp/plain/overlay.json"); err != nil || got != "-overlay=/tmp/plain/overlay.json" {
		t.Fatalf("plain overlay flags = %q, %v", got, err)
	}
	if got, err := overlayGoFlags("/tmp/with space/overlay.json"); err != nil || got != "'-overlay=/tmp/with space/overlay.json'" {
		t.Fatalf("space overlay flags = %q, %v", got, err)
	}
	if got, err := overlayGoFlags("/tmp/with'single/overlay.json"); err != nil || got != "\"-overlay=/tmp/with'single/overlay.json\"" {
		t.Fatalf("single-quote overlay flags = %q, %v", got, err)
	}
	if _, err := overlayGoFlags(`/tmp/with'single"double/overlay.json`); err == nil {
		t.Fatal("overlay flags accepted a path containing both quote styles")
	}

	root := fixtureModule(t)
	writeTestFile(t, root, "main.go", "package main\n\nimport \"fmt\"\n\nfunc main() { fmt.Println(\"original\") }\n")
	writeTestFile(t, root, "overlay/main.go", "package main\n\nimport \"fmt\"\n\nfunc main() { fmt.Println(\"replaced\") }\n")
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	overlayDir := filepath.Join(t.TempDir(), "overlay dir")
	if err := os.MkdirAll(overlayDir, 0o755); err != nil {
		t.Fatal(err)
	}
	overlayPath := filepath.Join(overlayDir, "overlay.json")
	original := filepath.Join(root, "main.go")
	replacement := filepath.Join(root, "overlay", "main.go")
	data, err := json.Marshal(map[string]any{"Replace": map[string]string{original: replacement}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(overlayPath, data, 0o644); err != nil {
		t.Fatal(err)
	}
	flags, err := overlayGoFlags(overlayPath)
	if err != nil {
		t.Fatal(err)
	}
	out, err := runGo(root, setEnvironment(frozenEnvironment(nil), "GOFLAGS", flags), "run", ".")
	if err != nil {
		t.Fatalf("go run with quoted overlay GOFLAGS: %v", err)
	}
	if !strings.Contains(out, "replaced") {
		t.Fatalf("quoted GOFLAGS overlay was not applied: %q", out)
	}
}

func TestParseWorkDirRequiresOwnedParent(t *testing.T) {
	owned := t.TempDir()
	inside := filepath.Join(owned, "go-build1")
	if err := os.MkdirAll(inside, 0o755); err != nil {
		t.Fatal(err)
	}
	canonicalInside, err := filepath.EvalSymlinks(inside)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := parseWorkDir("WORK="+inside, owned); err != nil || got != canonicalInside {
		t.Fatalf("parseWorkDir owned path = %q, %v; want %q", got, err, canonicalInside)
	}
	outside := t.TempDir()
	if _, err := parseWorkDir("WORK="+outside, owned); err == nil {
		t.Fatal("parseWorkDir accepted a work directory outside the owned parent")
	}
}

func TestCollectStatementsCleansOwnedGOTMPDIROnFailure(t *testing.T) {
	root := fixtureModule(t)
	writeTestFile(t, root, "plain.go", "package sample\n\nfunc F() {}\n")
	writeTestFile(t, root, "plain_test.go", "package sample\n\nimport \"testing\"\n\nfunc TestF(t *testing.T) { t.Fatal(\"forced failure\") }\n")
	set, err := SelectSources(root, nil)
	if err != nil {
		t.Fatalf("SelectSources: %v", err)
	}
	work := t.TempDir()
	if _, _, _, err := collectStatements(set, work, DefaultTimeout); err == nil {
		t.Fatal("collectStatements accepted a failing test run")
	}
	if _, err := os.Stat(filepath.Join(work, "gotmp-statement")); !os.IsNotExist(err) {
		t.Fatalf("owned GOTMPDIR survived a failing statement run: %v", err)
	}
}

func nestedModuleCacheFixture(t *testing.T) string {
	t.Helper()
	root := fixtureModule(t)
	writeTestFile(t, root, "go.mod", `module example.com/fixture

go 1.27.5

require example.com/dep v1.0.0

replace example.com/dep v1.0.0 => ./.module-cache/example.com/dep@v1.0.0
`)
	depDir := ".module-cache/example.com/dep@v1.0.0"
	writeTestFile(t, root, depDir+"/go.mod", "module example.com/dep\n\ngo 1.27.5\n")
	writeTestFile(t, root, depDir+"/dep.go", `package dep

func Value() int {
	return 1
}
`)
	writeTestFile(t, root, "inner/inner.go", `package inner

import "example.com/dep"

func Value() int {
	return dep.Value()
}
`)
	writeTestFile(t, root, "lib.go", `package sample

import "example.com/fixture/inner"

func Value() int {
	return inner.Value()
}
`)
	writeTestFile(t, root, "lib_test.go", `package sample_test

import (
	"testing"

	fixture "example.com/fixture"
	"example.com/fixture/inner"
)

func TestValue(t *testing.T) {
	if fixture.Value() != 1 || inner.Value() != 1 {
		t.Fatal("bad value")
	}
}
`)
	return root
}

func TestCollectStatementCoverPkgUsesSelectedPackagesOnly(t *testing.T) {
	t.Setenv("GITHUB_SHA", "")
	root := nestedModuleCacheFixture(t)
	t.Setenv("GOMODCACHE", filepath.Join(root, ".module-cache"))
	set, err := SelectSources(root, nil)
	if err != nil {
		t.Fatalf("SelectSources: %v", err)
	}
	if len(set.Packages) != 2 ||
		set.Packages[0].ImportPath != "example.com/fixture" ||
		set.Packages[1].ImportPath != "example.com/fixture/inner" {
		t.Fatalf("selected packages = %+v, want fixture and fixture/inner", set.Packages)
	}

	oldProfile := filepath.Join(t.TempDir(), "old.cover")
	oldEnv := setEnvironment(set.buildEnvironment(), "GOFLAGS", statementGoFlags)
	oldEnv = setEnvironment(oldEnv, "GOTMPDIR", t.TempDir())
	if out, err := runGo(root, oldEnv, "test", "-count=1", "-covermode=atomic", "-coverpkg=./...", "-coverprofile="+oldProfile, "./..."); err != nil {
		t.Fatalf("old go test: %v\n%s", err, out)
	}
	oldData, err := os.ReadFile(oldProfile)
	if err != nil {
		t.Fatalf("read old profile: %v", err)
	}
	if !strings.Contains(string(oldData), "example.com/dep/dep.go") {
		t.Fatalf("old -coverpkg=./... did not instrument the nested module cache:\n%s", oldData)
	}
	if _, _, err := ParseStatementProfile(oldData, set); err == nil || !strings.Contains(err.Error(), "unknown source") {
		t.Fatalf("old profile error = %v, want unknown source", err)
	}

	inv, rep := mustCollect(t, root, t.TempDir())
	var sourcePaths []string
	for _, source := range inv.Sources {
		sourcePaths = append(sourcePaths, source.Path)
	}
	if strings.Join(sourcePaths, ",") != "inner/inner.go,lib.go" {
		t.Fatalf("inventory sources = %v, want inner/inner.go,lib.go", sourcePaths)
	}
	blockFiles := make(map[string]int)
	for _, block := range inv.Statements {
		if rep.Statements.Hits[block.ID()] == 0 {
			t.Fatalf("production block has no positive hit: %+v", block)
		}
		blockFiles[block.File]++
	}
	for _, file := range []string{"inner/inner.go", "lib.go"} {
		if blockFiles[file] == 0 {
			t.Fatalf("no production blocks recorded for %s: %v", file, blockFiles)
		}
	}
	if rep.Statements.Covered != rep.Statements.Total || rep.Statements.Total == 0 {
		t.Fatalf("statement coverage = %d/%d", rep.Statements.Covered, rep.Statements.Total)
	}
	unexpected := []byte("mode: atomic\nexample.com/dep/dep.go:3.1,3.2 1 1\n")
	if _, _, err := ParseStatementProfile(unexpected, set); err == nil || !strings.Contains(err.Error(), "unknown source") {
		t.Fatalf("unexpected dependency source error = %v, want unknown source", err)
	}
}

func TestCollectStatementsRejectsSourceSetChangedAfterMeasurement(t *testing.T) {
	cases := []struct {
		name   string
		mutate string
	}{
		{
			name: "added source file",
			mutate: `if err := os.WriteFile(filepath.Join(".", "extra.go"), []byte("package sample\n\nfunc Extra() int { return 2 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}`,
		},
		{
			name: "added cgo-gated source",
			mutate: `if err := os.WriteFile(filepath.Join(".", "cgo_only.go"), []byte("//go:build cgo\n\npackage sample\n\nfunc CgoOnly() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}`,
		},
		{
			name: "added package",
			mutate: `if err := os.MkdirAll("extra", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join("extra", "extra.go"), []byte("package extra\n\nfunc Extra() int { return 2 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("GITHUB_SHA", "")
			root := fixtureModule(t)
			writeTestFile(t, root, "lib.go", "package sample\n\nfunc Value() int { return 1 }\n")
			writeTestFile(t, root, "lib_test.go", `package sample

import (
	"os"
	"path/filepath"
	"testing"
)

func TestValue(t *testing.T) {
	if Value() != 1 {
		t.Fatal("bad value")
	}
	if os.Getenv("COVERGATE_HITS_DIR") == "" {
		`+tc.mutate+`
	}
}
`)
			err := Collect(Options{Dir: root, Out: t.TempDir()})
			if err == nil || !strings.Contains(err.Error(), "changed during collection") {
				t.Fatalf("Collect error = %v, want changed during collection", err)
			}
		})
	}
}

func TestCollectUsesFreshHitDirectory(t *testing.T) {
	t.Setenv("GITHUB_SHA", "")
	root := positiveCollectFixture(t)
	inheritedPath := filepath.Join(t.TempDir(), "inherited-hits")
	t.Setenv(HitsEnvVar, inheritedPath)
	staleDir := t.TempDir()
	sentinel := writeTestFile(t, staleDir, "sentinel", "untouched")
	t.Setenv(HitsDirEnvVar, staleDir)

	out := t.TempDir()
	_, rep := mustCollect(t, root, out)
	if _, err := os.Stat(inheritedPath); !os.IsNotExist(err) {
		t.Fatalf("collector honored inherited %s: %v", HitsEnvVar, err)
	}
	data, err := os.ReadFile(sentinel)
	if err != nil {
		t.Fatalf("read sentinel: %v", err)
	}
	if string(data) != "untouched" {
		t.Fatalf("collector wrote into inherited hit directory: %q", data)
	}
	if rep.Tests.Decision.HitFiles < 2 {
		t.Fatalf("fresh per-process hit directory was not used: %d files", rep.Tests.Decision.HitFiles)
	}
}

func TestCollectInventoryIsIndependentOfHits(t *testing.T) {
	t.Setenv("GITHUB_SHA", "")
	root := positiveCollectFixture(t)
	firstOut := t.TempDir()
	firstInv, firstRep := mustCollect(t, root, firstOut)
	firstBytes, err := os.ReadFile(filepath.Join(firstOut, "inventory.json"))
	if err != nil {
		t.Fatalf("read first inventory: %v", err)
	}
	firstHits := decisionHits(t, firstInv, firstRep, "lib/lib.go", edgeShortCircuitSkipped)

	writeTestFile(t, root, "lib/lib_test.go", `package lib

import (
	"os"
	"os/exec"
	"testing"
)

func TestPick(t *testing.T) {
	_ = Pick(false, true)
	_ = Pick(false, true)
	_ = Pick(true, true)
	_ = Pick(true, false)
}

func TestEdgeChild(t *testing.T) {
	if os.Getenv("COVERGATE_FIXTURE_CHILD") == "1" {
		Edge(true)
		return
	}
	Edge(false)
	cmd := exec.Command(os.Args[0], "-test.run=TestEdgeChild")
	cmd.Env = append(os.Environ(), "COVERGATE_FIXTURE_CHILD=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("fixture child: %v\n%s", err, out)
	}
}
`)
	secondOut := t.TempDir()
	_, secondRep := mustCollect(t, root, secondOut)
	secondBytes, err := os.ReadFile(filepath.Join(secondOut, "inventory.json"))
	if err != nil {
		t.Fatalf("read second inventory: %v", err)
	}
	if string(firstBytes) != string(secondBytes) {
		t.Fatalf("inventory changed with hit data\nfirst:\n%s\nsecond:\n%s", firstBytes, secondBytes)
	}
	secondInv, err := ReadInventory(filepath.Join(secondOut, "inventory.json"))
	if err != nil {
		t.Fatalf("read second inventory: %v", err)
	}
	secondHits := decisionHits(t, secondInv, secondRep, "lib/lib.go", edgeShortCircuitSkipped)
	if firstHits == secondHits {
		t.Fatalf("decision hits did not change (%d); collector may be freezing hit data", firstHits)
	}
}

func TestParseWorkDirRejectsUnusableRecords(t *testing.T) {
	owned := t.TempDir()
	inside := filepath.Join(owned, "go-build")
	if err := os.MkdirAll(inside, 0o755); err != nil {
		t.Fatal(err)
	}
	workFile := writeTestFile(t, owned, "work-file", "not a directory")
	outside := t.TempDir()
	oversized := strings.Repeat("x", 4*1024*1024+1)

	tests := []struct {
		name   string
		output string
		parent string
		want   string
	}{
		{name: "missing work record", output: "no work here", parent: owned, want: "did not report"},
		{name: "malformed event", output: "{not json", parent: owned, want: "decode go test work event"},
		{name: "oversized record", output: oversized, parent: owned, want: "token too long"},
		{name: "missing owned parent", output: "WORK=" + inside, parent: filepath.Join(owned, "missing"), want: "resolve owned GOTMPDIR"},
		{name: "missing work directory", output: "WORK=" + filepath.Join(owned, "absent"), parent: owned, want: "resolve go test work directory"},
		{name: "work path is not a directory", output: "WORK=" + workFile, parent: owned, want: "is unavailable"},
		{name: "outside owned parent", output: "WORK=" + outside, parent: owned, want: "outside owned GOTMPDIR"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			work, err := parseWorkDir(tt.output, tt.parent)
			if err == nil {
				t.Fatalf("parseWorkDir accepted %q and returned %q", tt.output, work)
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error = %v, want substring %q", err, tt.want)
			}
		})
	}
}

func TestParseTestExecutionRecords(t *testing.T) {
	oversized := strings.Repeat("x", 4*1024*1024+1)
	tests := []struct {
		name     string
		output   string
		ran      bool
		cases    int
		packages []string
		wantErr  string
	}{
		{name: "empty", output: ""},
		{name: "noise ignored", output: "plain text\nnot an event\n"},
		{name: "package event without test", output: `{"Action":"run","Package":"example.com/p"}`, packages: []string{"example.com/p"}},
		{name: "package pass without test", output: `{"Action":"pass","Package":"example.com/p"}`, packages: []string{"example.com/p"}},
		{name: "test pass", output: `{"Action":"pass","Package":"example.com/p","Test":"TestA"}`, ran: true, cases: 1, packages: []string{"example.com/p"}},
		{name: "duplicate test pass", output: "{\"Action\":\"pass\",\"Package\":\"example.com/p\",\"Test\":\"TestA\"}\n{\"Action\":\"pass\",\"Package\":\"example.com/p\",\"Test\":\"TestA\"}", ran: true, cases: 1, packages: []string{"example.com/p"}},
		{name: "packages sorted", output: "{\"Action\":\"pass\",\"Package\":\"example.com/b\",\"Test\":\"TestB\"}\n{\"Action\":\"pass\",\"Package\":\"example.com/a\",\"Test\":\"TestA\"}", ran: true, cases: 2, packages: []string{"example.com/a", "example.com/b"}},
		{name: "malformed event", output: "{not json", wantErr: "decode go test event"},
		{name: "oversized record", output: oversized, wantErr: "token too long"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			execution, err := parseTestExecution(tt.output)
			if tt.wantErr != "" {
				if err == nil {
					t.Fatalf("parseTestExecution accepted malformed output: %+v", execution)
				}
				if !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("error = %v, want substring %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseTestExecution: %v", err)
			}
			if execution.Ran != tt.ran || execution.Cases != tt.cases {
				t.Fatalf("execution = %+v, want ran=%v cases=%d", execution, tt.ran, tt.cases)
			}
			if strings.Join(execution.Packages, ",") != strings.Join(tt.packages, ",") {
				t.Fatalf("packages = %v, want %v", execution.Packages, tt.packages)
			}
		})
	}
}

func TestVerifySourceDigestsDetectsChanges(t *testing.T) {
	digest := "sha256:current"
	tests := []struct {
		name     string
		expected []SourceFile
		current  []SourceFile
		wantErr  string
	}{
		{
			name:     "unchanged",
			expected: []SourceFile{{Path: "lib.go", Digest: digest}},
			current:  []SourceFile{{Path: "lib.go", Digest: digest}},
		},
		{
			name:     "changed",
			expected: []SourceFile{{Path: "lib.go", Digest: "sha256:deadbeef"}},
			current:  []SourceFile{{Path: "lib.go", Digest: digest}},
			wantErr:  "changed during collection",
		},
		{
			name:     "removed",
			expected: []SourceFile{{Path: "gone.go", Digest: digest}},
			current:  []SourceFile{{Path: "lib.go", Digest: digest}},
			wantErr:  "disappeared during collection",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := verifySelectedSourceDigests(
				SourceSet{Sources: tt.expected},
				SourceSet{Sources: tt.current},
			)
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("verifySelectedSourceDigests: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatal("verifySelectedSourceDigests accepted a changed source set")
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("error = %v, want substring %q", err, tt.wantErr)
			}
		})
	}
}

func TestHitFilesRejectsNonRegularEntries(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, dir, "b.hits", "b")
	writeTestFile(t, dir, "a.hits", "a")
	files, err := hitFiles(dir)
	if err != nil {
		t.Fatalf("hitFiles: %v", err)
	}
	want := []string{filepath.Join(dir, "a.hits"), filepath.Join(dir, "b.hits")}
	if strings.Join(files, ",") != strings.Join(want, ",") {
		t.Fatalf("hitFiles = %v, want %v", files, want)
	}

	if _, err := hitFiles(filepath.Join(dir, "missing")); err == nil {
		t.Fatal("hitFiles accepted a missing directory")
	} else if !strings.Contains(err.Error(), "read hit directory") {
		t.Fatalf("missing directory error = %v", err)
	}

	nested := t.TempDir()
	writeTestFile(t, nested, "unexpected/entry", "x")
	if _, err := hitFiles(nested); err == nil {
		t.Fatal("hitFiles accepted a directory entry")
	} else if !strings.Contains(err.Error(), "unexpected directory") {
		t.Fatalf("directory entry error = %v", err)
	}
}

func TestPrepareOutputManagesArtifacts(t *testing.T) {
	t.Run("blank", func(t *testing.T) {
		if _, err := prepareOutput(" \t "); err == nil {
			t.Fatal("prepareOutput accepted a blank --out")
		} else if !strings.Contains(err.Error(), "requires --out") {
			t.Fatalf("blank error = %v", err)
		}
	})

	t.Run("existing file", func(t *testing.T) {
		file := writeTestFile(t, t.TempDir(), "out", "not a directory")
		if _, err := prepareOutput(file); err == nil {
			t.Fatal("prepareOutput accepted a file as --out")
		} else if !strings.Contains(err.Error(), "not a directory") {
			t.Fatalf("file error = %v", err)
		}
	})

	t.Run("parent is a file", func(t *testing.T) {
		file := writeTestFile(t, t.TempDir(), "parent", "not a directory")
		if _, err := prepareOutput(filepath.Join(file, "child")); err == nil {
			t.Fatal("prepareOutput accepted a path below a regular file")
		} else {
			want := "stat --out"
			if runtime.GOOS == "windows" {
				want = "create --out"
			}
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("parent file error = %v, want %q", err, want)
			}
		}
	})

	t.Run("stat failure", func(t *testing.T) {
		out := filepath.Join(t.TempDir(), "coverage")
		_, err := prepareOutputWithStat(out, filepath.Abs, func(string) (os.FileInfo, error) {
			return nil, errors.New("synthetic stat failure")
		})
		if err == nil || !strings.Contains(err.Error(), "stat --out") {
			t.Fatalf("error = %v, want stat --out", err)
		}
	})

	t.Run("fresh nested directory", func(t *testing.T) {
		out := filepath.Join(t.TempDir(), "nested", "coverage")
		abs, err := prepareOutput(out)
		if err != nil {
			t.Fatalf("prepareOutput: %v", err)
		}
		if abs != out {
			t.Fatalf("prepareOutput = %q, want %q", abs, out)
		}
		info, err := os.Stat(abs)
		if err != nil || !info.IsDir() {
			t.Fatalf("fresh --out directory missing: %v, %v", info, err)
		}
		cliCoverageRequireAbsent(t, abs, "inventory.json", "report.json", "failure.json")
	})

	t.Run("stale artifacts removed", func(t *testing.T) {
		out := t.TempDir()
		writeTestFile(t, out, "inventory.json", "stale pass")
		writeTestFile(t, out, "report.json", "stale pass")
		writeTestFile(t, out, "failure.json", "stale failure")
		if _, err := prepareOutput(out); err != nil {
			t.Fatalf("prepareOutput: %v", err)
		}
		cliCoverageRequireAbsent(t, out, "inventory.json", "report.json", "failure.json")
	})

	t.Run("unremovable inventory", func(t *testing.T) {
		out := t.TempDir()
		writeTestFile(t, out, "inventory.json/child", "x")
		if _, err := prepareOutput(out); err == nil {
			t.Fatal("prepareOutput accepted an unremovable inventory.json")
		} else if !strings.Contains(err.Error(), "remove stale inventory.json") {
			t.Fatalf("inventory error = %v", err)
		}
	})

	t.Run("unremovable report", func(t *testing.T) {
		out := t.TempDir()
		writeTestFile(t, out, "report.json/child", "x")
		if _, err := prepareOutput(out); err == nil {
			t.Fatal("prepareOutput accepted an unremovable report.json")
		} else if !strings.Contains(err.Error(), "remove stale report.json") {
			t.Fatalf("report error = %v", err)
		}
	})

	t.Run("unremovable failure", func(t *testing.T) {
		out := t.TempDir()
		writeTestFile(t, out, "failure.json/child", "x")
		if _, err := prepareOutput(out); err == nil {
			t.Fatal("prepareOutput accepted an unremovable failure.json")
		} else if !strings.Contains(err.Error(), "remove stale failure.json") {
			t.Fatalf("failure error = %v", err)
		}
	})
}

func cliCoverageRequireAbsent(t *testing.T, dir string, names ...string) {
	t.Helper()
	for _, name := range names {
		if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Fatalf("%s survived: %v", name, err)
		}
	}
}

func cliCoverageGitEnvironment(t *testing.T) []string {
	t.Helper()
	config := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(config, nil, 0o600); err != nil {
		t.Fatalf("write isolated git config: %v", err)
	}
	drop := func(name string) bool {
		switch name {
		case "GIT_CONFIG_GLOBAL", "GIT_CONFIG_SYSTEM", "GIT_CONFIG_NOSYSTEM", "GIT_CONFIG_COUNT", "GIT_TERMINAL_PROMPT":
			return true
		}
		return strings.HasPrefix(name, "GIT_CONFIG_KEY_") || strings.HasPrefix(name, "GIT_CONFIG_VALUE_")
	}
	base := os.Environ()
	out := make([]string, 0, len(base)+3)
	for _, entry := range base {
		name := entry
		if index := strings.IndexByte(entry, '='); index >= 0 {
			name = entry[:index]
		}
		if drop(name) {
			continue
		}
		out = append(out, entry)
	}
	return append(out,
		"GIT_CONFIG_GLOBAL="+config,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_TERMINAL_PROMPT=0",
	)
}

func cliCoverageGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = cliCoverageGitEnvironment(t)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

func cliCoverageInitRepo(t *testing.T, dir string) string {
	t.Helper()
	hooks := t.TempDir()
	cliCoverageGit(t, dir, "init", "-q")
	for _, setting := range [][2]string{
		{"user.email", "coverage@example.invalid"},
		{"user.name", "Coverage"},
		{"commit.gpgsign", "false"},
		{"tag.gpgsign", "false"},
		{"core.autocrlf", "false"},
		{"core.fsmonitor", "false"},
		{"core.hooksPath", hooks},
	} {
		cliCoverageGit(t, dir, "config", setting[0], setting[1])
	}
	cliCoverageGit(t, dir, "add", ".")
	cliCoverageGit(t, dir, "commit", "-q", "-m", "fixture")
	return strings.TrimSpace(cliCoverageGit(t, dir, "rev-parse", "HEAD"))
}

func TestCollectCommitProvenance(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not available")
	}
	globalConfig := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(globalConfig, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", globalConfig)
	t.Setenv("GIT_TERMINAL_PROMPT", "0")

	root := t.TempDir()
	writeTestFile(t, root, "lib.go", "package lib\n")
	sha := cliCoverageInitRepo(t, root)

	t.Run("local", func(t *testing.T) {
		t.Setenv("GITHUB_SHA", "")
		commit, err := collectCommit(root)
		if err != nil {
			t.Fatalf("collectCommit: %v", err)
		}
		if commit.Mode != "local" || !commit.AllowUncommitted || commit.Actual != sha {
			t.Fatalf("local provenance = %+v", commit)
		}
	})

	t.Run("clean ci", func(t *testing.T) {
		t.Setenv("GITHUB_SHA", sha)
		commit, err := collectCommit(root)
		if err != nil {
			t.Fatalf("collectCommit: %v", err)
		}
		if commit.Mode != "ci" || commit.Actual != sha || commit.Dirty {
			t.Fatalf("clean ci provenance = %+v", commit)
		}
	})

	t.Run("mismatch", func(t *testing.T) {
		t.Setenv("GITHUB_SHA", strings.Repeat("b", 40))
		if _, err := collectCommit(root); err == nil {
			t.Fatal("collectCommit accepted a GITHUB_SHA that is not HEAD")
		} else if !strings.Contains(err.Error(), "does not match") {
			t.Fatalf("mismatch error = %v", err)
		}
	})

	t.Run("unavailable checkout", func(t *testing.T) {
		enclosing := t.TempDir()
		writeTestFile(t, enclosing, "seed.txt", "seed\n")
		cliCoverageInitRepo(t, enclosing)
		nested := filepath.Join(enclosing, "nested")
		if err := os.MkdirAll(nested, 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("GIT_CEILING_DIRECTORIES", enclosing)
		t.Setenv("GITHUB_SHA", sha)
		if _, err := collectCommit(nested); err == nil {
			t.Fatal("collectCommit accepted a checkout discovered above the ceiling")
		} else if !strings.Contains(err.Error(), "unavailable") {
			t.Fatalf("unavailable checkout error = %v", err)
		}
	})

	t.Run("dirty", func(t *testing.T) {
		writeTestFile(t, root, "lib.go", "package lib\n\nvar Dirty = true\n")
		t.Setenv("GITHUB_SHA", sha)
		if _, err := collectCommit(root); err == nil {
			t.Fatal("collectCommit accepted a dirty CI checkout")
		} else if !strings.Contains(err.Error(), "dirty") {
			t.Fatalf("dirty error = %v", err)
		}
	})
}

func TestCliCoverageGitIgnoresHostConfig(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not available")
	}
	hostile := filepath.Join(t.TempDir(), "gitconfig")
	contents := "[commit]\n\tgpgsign = true\n[gpg]\n\tprogram = covergate-missing-gpg\n"
	if err := os.WriteFile(hostile, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", hostile)
	root := t.TempDir()
	writeTestFile(t, root, "seed.txt", "seed\n")
	cliCoverageInitRepo(t, root)
}

func TestStatementCoverPackagesSelectsExactSortedUniquePaths(t *testing.T) {
	set := SourceSet{Packages: []PackageInfo{
		{ImportPath: "example.com/fixture/z", Package: "z", Dir: "z"},
		{ImportPath: "example.com/fixture/a", Package: "a", Dir: "a"},
		{ImportPath: "example.com/fixture/z", Package: "z", Dir: "z"},
	}}
	got, err := statementCoverPackages(set)
	if err != nil {
		t.Fatalf("statementCoverPackages: %v", err)
	}
	if got != "example.com/fixture/a,example.com/fixture/z" {
		t.Fatalf("coverpkg = %q, want sorted unique exact import paths", got)
	}
}

func TestStatementCoverPackagesRejectsEmptyAndInvalidPaths(t *testing.T) {
	if _, err := statementCoverPackages(SourceSet{}); err == nil || !strings.Contains(err.Error(), "at least one selected package") {
		t.Fatalf("empty package set error = %v", err)
	}
	for _, importPath := range []string{
		"",
		" example.com/fixture",
		"example.com/fixture ",
		"example.com/fixture/a,b",
		"example.com/fixture/a b",
		"example.com/fixture/a\nb",
		"example.com/fixture/a\"b",
		"example.com/fixture/a\\b",
		"example.com/fixture/...",
		"all",
		"std",
		"cmd",
		"tool",
		"work",
		".",
		"..",
		"./...",
		"../...",
		"./fixture",
		"../fixture",
		"/fixture",
		"example.com/fixture/",
		"example.com//fixture",
		"example.com/./fixture",
		"example.com/../fixture",
		"example.com/fixture*",
		"example.com/fixture?",
		"example.com/fixture[0]",
		"example.com/fixture{a}",
		"example.com/fixture@v1.0.0",
		"example.com/fixture:1",
		"C:/fixture",
	} {
		_, err := statementCoverPackages(SourceSet{Packages: []PackageInfo{{ImportPath: importPath}}})
		if err == nil || !strings.Contains(err.Error(), "invalid selected package import path") {
			t.Fatalf("invalid import path %q error = %v", importPath, err)
		}
	}
}

func TestStatementCoverPackagesEnforcesArgumentLengthLimit(t *testing.T) {
	const limit = 16 * 1024
	first := "example.com/a/" + strings.Repeat("a", 128)
	secondPrefix := "example.com/b/"
	atLimit := first + "," + secondPrefix + strings.Repeat("b", limit-len(first)-1-len(secondPrefix))
	if len(atLimit) != limit {
		t.Fatalf("fixture length = %d, want %d", len(atLimit), limit)
	}
	got, err := statementCoverPackages(SourceSet{Packages: []PackageInfo{
		{ImportPath: first},
		{ImportPath: strings.TrimPrefix(atLimit, first+",")},
	}})
	if err != nil || got != atLimit {
		t.Fatalf("at-limit coverpkg = %d bytes, error = %v; want %d", len(got), err, limit)
	}
	overLimit := atLimit + "b"
	_, err = statementCoverPackages(SourceSet{Packages: []PackageInfo{
		{ImportPath: first},
		{ImportPath: strings.TrimPrefix(overLimit, first+",")},
	}})
	if err == nil || !strings.Contains(err.Error(), "16384") {
		t.Fatalf("over-limit error = %v, want limit 16384", err)
	}
}

func TestVerifySourceSelectionRejectsUnselectableModule(t *testing.T) {
	err := verifySourceSelection(SourceSet{
		Module: ModuleInfo{Root: t.TempDir(), Path: "example.com/fixture"},
	})
	if err == nil || !strings.Contains(err.Error(), "re-select production sources after measurement") {
		t.Fatalf("verifySourceSelection error = %v, want re-select failure", err)
	}
}

func TestVerifySourceSelectionRejectsCgoProbeChanges(t *testing.T) {
	for _, tc := range []struct {
		name    string
		content string
		want    string
	}{
		{"cgo file", "package sample\nimport \"C\"\n", "cgo files"},
		{"probe error", "//go:build cgo\n\npackage different\n", "re-select cgo probe"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := fixtureModule(t)
			writeTestFile(t, root, "lib.go", "package sample\n")
			set, err := SelectSources(root, nil)
			if err != nil {
				t.Fatal(err)
			}
			writeTestFile(t, root, "cgo_only.go", tc.content)
			if err := verifySourceSelection(set); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("verifySourceSelection error = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestCollectStatementsRejectsEmptyPackageSet(t *testing.T) {
	_, _, _, err := collectStatements(SourceSet{}, t.TempDir(), DefaultTimeout)
	if err == nil || !strings.Contains(err.Error(), "requires at least one selected package") {
		t.Fatalf("empty package set error = %v", err)
	}
}

func TestCollectStatementsRejectsUnusableWorkDirectory(t *testing.T) {
	work := writeTestFile(t, t.TempDir(), "work", "not a directory")
	if _, _, _, err := collectStatements(SourceSet{}, work, DefaultTimeout); err == nil {
		t.Fatal("collectStatements accepted a work file")
	} else if !strings.Contains(err.Error(), "GOTMPDIR") {
		t.Fatalf("work file error = %v", err)
	}
}

func TestCollectDecisionsRejectsUnusableWorkDirectory(t *testing.T) {
	workFile := writeTestFile(t, t.TempDir(), "work", "not a directory")
	if _, _, err := collectDecisions(SourceSet{}, nil, workFile, DefaultTimeout); err == nil {
		t.Fatal("collectDecisions accepted a work file")
	} else if !strings.Contains(err.Error(), "hit directory") {
		t.Fatalf("work file error = %v", err)
	}

	work := t.TempDir()
	writeTestFile(t, work, "gotmp-decision", "not a directory")
	if _, _, err := collectDecisions(SourceSet{}, nil, work, DefaultTimeout); err == nil {
		t.Fatal("collectDecisions accepted a blocked decision GOTMPDIR")
	} else if !strings.Contains(err.Error(), "decision GOTMPDIR") {
		t.Fatalf("blocked GOTMPDIR error = %v", err)
	}

	instrumented := &Instrumented{OverlayPath: `overlay"with'quotes.json`}
	if _, _, err := collectDecisions(SourceSet{}, instrumented, t.TempDir(), DefaultTimeout); err == nil {
		t.Fatal("collectDecisions accepted an unquotable overlay path")
	} else if !strings.Contains(err.Error(), "both quote styles") {
		t.Fatalf("overlay error = %v", err)
	}
}

func TestSubprocessStatementHitsIgnoresEmptyCoverDirs(t *testing.T) {
	goWork := t.TempDir()
	writeTestFile(t, goWork, "gocoverdir", "not a directory")
	if err := os.MkdirAll(filepath.Join(goWork, "nested", "gocoverdir"), 0o755); err != nil {
		t.Fatal(err)
	}
	hits, err := subprocessStatementHits(goWork, t.TempDir(), SourceSet{}, nil)
	if err != nil {
		t.Fatalf("subprocessStatementHits: %v", err)
	}
	if len(hits) != 0 {
		t.Fatalf("empty cover directories produced hits: %v", hits)
	}
}

func TestDirectoryEmptyRejectsMissingDirectory(t *testing.T) {
	if _, err := directoryEmpty(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Fatal("directoryEmpty accepted a missing directory")
	}
}

func TestCollectRejectsCIMismatch(t *testing.T) {
	t.Setenv("GITHUB_SHA", strings.Repeat("a", 40))
	root := fixtureModule(t)
	writeTestFile(t, root, "plain.go", "package sample\n\nfunc F() {}\n")
	writeTestFile(t, root, "plain_test.go", "package sample\n\nimport \"testing\"\n\nfunc TestF(t *testing.T) { F() }\n")
	out := t.TempDir()
	err := Collect(Options{Dir: root, Out: out})
	if err == nil {
		t.Fatal("Collect accepted a CI commit that is not the actual checkout")
	}
	if !strings.Contains(err.Error(), "GITHUB_SHA") && !strings.Contains(err.Error(), "commit") {
		t.Fatalf("error does not explain commit provenance: %v", err)
	}
}

func TestArtifactCoverageSubprocessStatementHitsRejectsCorruptCoverData(t *testing.T) {
	goWork := t.TempDir()
	coverDir := filepath.Join(goWork, "gocoverdir")
	if err := os.MkdirAll(coverDir, 0o755); err != nil {
		t.Fatalf("create cover directory: %v", err)
	}
	// covdata textfmt treats a covmeta.* file as compiler metadata; an invalid
	// one makes the conversion fail instead of silently producing no profile.
	if err := os.WriteFile(filepath.Join(coverDir, "covmeta.junk"), []byte("not coverage metadata"), 0o644); err != nil {
		t.Fatalf("write corrupt metadata: %v", err)
	}
	_, err := subprocessStatementHits(goWork, t.TempDir(), SourceSet{Module: ModuleInfo{Root: t.TempDir()}}, nil)
	if err == nil {
		t.Fatal("subprocessStatementHits accepted corrupt covdata")
	}
	// Require the wrapper and the actual covdata decoder failure for this file,
	// so a different process failure (for example a missing go tool) cannot
	// satisfy the assertion.
	for _, want := range []string{"convert subprocess coverage", "decoding meta-file", "covmeta.junk"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error = %v, want substring %q", err, want)
		}
	}
}

func TestSubprocessStatementHitsRejectsWalkError(t *testing.T) {
	goWork := filepath.Join(t.TempDir(), "missing")
	_, err := subprocessStatementHits(goWork, t.TempDir(), SourceSet{}, nil)
	if !errors.Is(err, fs.ErrNotExist) || !strings.Contains(err.Error(), "scan subprocess coverage") {
		t.Fatalf("error = %v, want missing work directory", err)
	}
}

func TestSubprocessStatementHitsRejectsDirectoryReadError(t *testing.T) {
	goWork := t.TempDir()
	coverDir := filepath.Join(goWork, "gocoverdir")
	if err := os.Mkdir(coverDir, 0o755); err != nil {
		t.Fatalf("create cover directory: %v", err)
	}
	entries, err := os.ReadDir(goWork)
	if err != nil {
		t.Fatalf("read work directory: %v", err)
	}
	if err := os.Remove(coverDir); err != nil {
		t.Fatal(err)
	}
	walk := func(_ string, fn fs.WalkDirFunc) error { return fn(coverDir, entries[0], nil) }
	_, err = subprocessStatementHitsWithWalk(goWork, t.TempDir(), SourceSet{}, nil, walk)
	if !errors.Is(err, fs.ErrNotExist) || !strings.Contains(err.Error(), "scan subprocess coverage") {
		t.Fatalf("error = %v, want missing coverage directory", err)
	}
}

func TestCollectRejectsUncoveredStatements(t *testing.T) {
	t.Setenv("GITHUB_SHA", "")
	root := fixtureModule(t)
	writeTestFile(t, root, "lib.go", "package sample\n\nfunc Used() {}\n\nfunc Unused() { println(\"unused\") }\n")
	writeTestFile(t, root, "lib_test.go", "package sample\n\nimport \"testing\"\n\nfunc TestUsed(t *testing.T) { Used() }\n")
	err := Collect(Options{Dir: root, Out: t.TempDir()})
	if err == nil || !strings.Contains(err.Error(), "statement coverage failed") {
		t.Fatalf("error = %v, want statement coverage failed", err)
	}
	if !strings.Contains(err.Error(), "zero=") {
		t.Fatalf("error does not name the zero-hit block: %v", err)
	}
}

func TestCollectRejectsFailingTestsInBothRuns(t *testing.T) {
	t.Setenv("GITHUB_SHA", "")
	root := fixtureModule(t)
	writeTestFile(t, root, "lib.go", "package sample\n\nfunc F() {}\n")
	writeTestFile(t, root, "lib_test.go", "package sample\n\nimport \"testing\"\n\nfunc TestFail(t *testing.T) { F(); t.Fatal(\"forced\") }\n")
	err := Collect(Options{Dir: root, Out: t.TempDir()})
	if err == nil {
		t.Fatal("Collect accepted failing tests")
	}
	if !strings.Contains(err.Error(), "ordinary statement test run failed") || !strings.Contains(err.Error(), "overlay decision test run failed") {
		t.Fatalf("error = %v, want both measurement runs to fail", err)
	}
}

func TestArtifactCoveragePrepareOutputRejectsUnwritableParent(t *testing.T) {
	base := t.TempDir()
	t.Cleanup(func() { _ = os.Chmod(base, 0o755) })
	if err := os.Chmod(base, 0o555); err != nil {
		t.Fatalf("make parent read-only: %v", err)
	}
	probe := filepath.Join(base, "probe")
	if err := os.Mkdir(probe, 0o755); err == nil {
		_ = os.Remove(probe)
		t.Skip("filesystem does not enforce directory write permissions")
	}
	_, err := prepareOutput(filepath.Join(base, "child"))
	if err == nil || !strings.Contains(err.Error(), "create --out") {
		t.Fatalf("error = %v, want create --out", err)
	}
}

// A source file mutated by a test during either measurement run must make the
// digest re-check fail closed instead of publishing artifacts for changed input.
func TestCollectRejectsSourceChangedDuringCollection(t *testing.T) {
	t.Setenv("GITHUB_SHA", "")
	root := fixtureModule(t)
	writeTestFile(t, root, "lib.go", "package sample\n\nfunc F() {}\n")
	writeTestFile(t, root, "lib_test.go", `package sample

import (
	"os"
	"testing"
)

func TestTamper(t *testing.T) {
	F()
	if dir := os.Getenv("COVERGATE_HITS_DIR"); dir != "" {
		data, err := os.ReadFile("lib.go")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile("lib.go", append(data, []byte("\n// tampered during collection\n")...), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}
`)
	err := Collect(Options{Dir: root, Out: t.TempDir()})
	if err == nil || !strings.Contains(err.Error(), "changed during collection") {
		t.Fatalf("error = %v, want changed during collection", err)
	}
}

func TestCollectRejectsUnexpectedDecisionHitDirectory(t *testing.T) {
	t.Setenv("GITHUB_SHA", "")
	root := fixtureModule(t)
	writeTestFile(t, root, "lib.go", "package sample\n\nfunc F(flag bool) { if flag {} }\n")
	writeTestFile(t, root, "lib_test.go", `package sample

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDecision(t *testing.T) {
	F(true)
	F(false)
	if dir := os.Getenv("COVERGATE_HITS_DIR"); dir != "" {
		_ = os.Mkdir(filepath.Join(dir, "zzz-subdir"), 0o755)
	}
}
`)
	err := Collect(Options{Dir: root, Out: t.TempDir()})
	if err == nil || !strings.Contains(err.Error(), "unexpected directory") {
		t.Fatalf("error = %v, want unexpected directory", err)
	}
}

func TestCollectRejectsUnreadableDecisionHitFile(t *testing.T) {
	probe := t.TempDir()
	if err := os.Symlink("missing", filepath.Join(probe, "probe")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	t.Setenv("GITHUB_SHA", "")
	root := fixtureModule(t)
	writeTestFile(t, root, "lib.go", "package sample\n\nfunc F(flag bool) { if flag {} }\n")
	writeTestFile(t, root, "lib_test.go", `package sample

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDecision(t *testing.T) {
	F(true)
	F(false)
	if dir := os.Getenv("COVERGATE_HITS_DIR"); dir != "" {
		_ = os.Symlink("missing-target", filepath.Join(dir, "zzz-dangling.hits"))
	}
}
`)
	err := Collect(Options{Dir: root, Out: t.TempDir()})
	if err == nil || !strings.Contains(err.Error(), "read hits") {
		t.Fatalf("error = %v, want read hits", err)
	}
}

func TestWriteArtifactsPublishesPairAndPropagatesFailures(t *testing.T) {
	inv := sampleInventory()
	rep := sampleReport(t, inv)

	t.Run("success", func(t *testing.T) {
		dir := t.TempDir()
		if err := writeArtifacts(dir, inv, rep); err != nil {
			t.Fatalf("writeArtifacts: %v", err)
		}
		written, err := ReadReport(filepath.Join(dir, "report.json"))
		if err != nil {
			t.Fatalf("ReadReport: %v", err)
		}
		if written.InventorySHA256 != DigestInventory(inv) {
			t.Fatalf("report digest = %q, want canonical inventory digest", written.InventorySHA256)
		}
		if err := ValidatePair(inv, written); err != nil {
			t.Fatalf("ValidatePair: %v", err)
		}
	})

	t.Run("inventory create temporary", func(t *testing.T) {
		missing := filepath.Join(t.TempDir(), "missing")
		if err := writeArtifacts(missing, inv, rep); err == nil {
			t.Fatal("writeArtifacts accepted a missing directory")
		}
	})

	t.Run("report replace", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.Mkdir(filepath.Join(dir, "report.json"), 0o755); err != nil {
			t.Fatalf("block report destination: %v", err)
		}
		err := writeArtifacts(dir, inv, rep)
		if err == nil || !strings.Contains(err.Error(), "replace") {
			t.Fatalf("error = %v, want replace failure", err)
		}
	})

	t.Run("self check", func(t *testing.T) {
		dir := t.TempDir()
		bad := rep
		bad.Status = StatusFail
		err := writeArtifacts(dir, inv, bad)
		if err == nil || !strings.Contains(err.Error(), "self-check") {
			t.Fatalf("error = %v, want self-check failure", err)
		}
	})
}

func TestResolveOutputPropagatesResolutionFailure(t *testing.T) {
	if _, err := resolveOutput("relative", func(string) (string, error) {
		return "", os.ErrInvalid
	}); err == nil || !strings.Contains(err.Error(), "resolve --out") {
		t.Fatalf("error = %v, want resolve --out", err)
	}
	if _, err := resolveOutput(" \t ", filepath.Abs); err == nil || !strings.Contains(err.Error(), "requires --out") {
		t.Fatalf("blank error = %v", err)
	}
	out := t.TempDir()
	got, err := resolveOutput(out, filepath.Abs)
	if err != nil || got != out {
		t.Fatalf("resolveOutput(%q) = %q, %v", out, got, err)
	}
}

func TestCollectDefaultsToCurrentDirectory(t *testing.T) {
	t.Setenv("GITHUB_SHA", "")
	root := fixtureModule(t)
	writeTestFile(t, root, "lib.go", "package sample\n\nfunc Decide(flag bool) bool { return flag }\n")
	writeTestFile(t, root, "lib_test.go", `package sample

import "testing"

func TestDecide(t *testing.T) {
	_ = Decide(true)
	_ = Decide(false)
}
`)
	t.Chdir(root)
	out := t.TempDir()
	if err := Collect(Options{Out: out}); err != nil {
		t.Fatalf("Collect with default directory: %v", err)
	}
	if _, err := os.Stat(filepath.Join(out, "inventory.json")); err != nil {
		t.Fatalf("inventory.json missing: %v", err)
	}
}

func TestCollectIntoRejectsUnusableWorkDirectory(t *testing.T) {
	out := t.TempDir()
	blocked := writeTestFile(t, t.TempDir(), "tmp", "not a directory")
	for _, name := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(name, blocked)
	}
	err := collectInto(out, SourceSet{Module: ModuleInfo{Root: t.TempDir()}}, Provenance{}, DefaultTimeout)
	if err == nil || !strings.Contains(err.Error(), "create work directory") {
		t.Fatalf("error = %v, want create work directory", err)
	}
	cliCoverageRequireAbsent(t, out, "inventory.json", "report.json")
}

func TestParseWorkDirRejectsRelativeWorkDirectory(t *testing.T) {
	owned := t.TempDir()
	runDir := t.TempDir()
	t.Chdir(runDir)
	if err := os.Mkdir("relative-work", 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := parseWorkDir("WORK=relative-work", owned)
	if err == nil || !strings.Contains(err.Error(), "outside owned GOTMPDIR") {
		t.Fatalf("error = %v, want outside owned GOTMPDIR", err)
	}
}

func TestParseWorkDirRejectsParentDirectory(t *testing.T) {
	owned := t.TempDir()
	_, err := parseWorkDir("WORK="+filepath.Dir(owned), owned)
	if err == nil || !strings.Contains(err.Error(), "outside owned GOTMPDIR") {
		t.Fatalf("error = %v, want outside owned GOTMPDIR", err)
	}
}

func TestParseStatementRunRejectsMalformedEvent(t *testing.T) {
	if _, _, err := parseStatementRun("{not json", t.TempDir()); err == nil || !strings.Contains(err.Error(), "decode go test event") {
		t.Fatalf("error = %v, want decode go test event", err)
	}
}

func TestReadStatementProfileRejectsMissingFile(t *testing.T) {
	if _, _, err := readStatementProfile(filepath.Join(t.TempDir(), "missing.cover"), SourceSet{}); err == nil || !strings.Contains(err.Error(), "read statement profile") {
		t.Fatalf("error = %v, want read statement profile", err)
	}
}

func TestReadDecisionHitsRejectsMalformedOutput(t *testing.T) {
	if _, _, err := readDecisionHits("{not json", t.TempDir()); err == nil || !strings.Contains(err.Error(), "decode go test event") {
		t.Fatalf("error = %v, want decode go test event", err)
	}
}

func TestReadSubprocessCoverageRejectsMissingOutput(t *testing.T) {
	output := t.TempDir()
	if _, err := readSubprocessCoverage(output, SourceSet{}); err == nil || !strings.Contains(err.Error(), "read subprocess coverage") {
		t.Fatalf("error = %v, want read subprocess coverage", err)
	}
}

func TestReadSubprocessCoverageRejectsWrongMode(t *testing.T) {
	output := writeTestFile(t, t.TempDir(), "subprocess.cover", "mode: set\n")
	if _, err := readSubprocessCoverage(output, SourceSet{}); err == nil || !strings.Contains(err.Error(), "parse subprocess coverage") {
		t.Fatalf("error = %v, want parse subprocess coverage", err)
	}
}

func TestMergeHitsKeepsLargestCount(t *testing.T) {
	dst := map[string]uint64{"a": 1, "b": 5}
	mergeHits(dst, map[string]uint64{"a": 3, "b": 2, "c": 4})
	want := map[string]uint64{"a": 3, "b": 5, "c": 4}
	if len(dst) != len(want) {
		t.Fatalf("merged hits = %v, want %v", dst, want)
	}
	for id, count := range want {
		if dst[id] != count {
			t.Fatalf("merged hits = %v, want %v", dst, want)
		}
	}
}

func TestCollectStatementsRejectsContradictoryWorkRecord(t *testing.T) {
	root := fixtureModule(t)
	writeTestFile(t, root, "lib.go", "package sample\n\nfunc Used() {}\n")
	writeTestFile(t, root, "lib_test.go", `package sample

import (
	"fmt"
	"testing"
)

func TestUsed(t *testing.T) {
	Used()
	fmt.Println("WORK=.")
}
`)
	set, err := SelectSources(root, nil)
	if err != nil {
		t.Fatalf("SelectSources: %v", err)
	}
	_, _, _, err = collectStatements(set, t.TempDir(), DefaultTimeout)
	if err == nil || !strings.Contains(err.Error(), "outside owned GOTMPDIR") {
		t.Fatalf("error = %v, want outside owned GOTMPDIR", err)
	}
}

func TestFinishStatementRunRejectsMalformedProfile(t *testing.T) {
	work := t.TempDir()
	goTmp := filepath.Join(work, "gotmp-statement")
	goWork := filepath.Join(goTmp, "go-build")
	if err := os.MkdirAll(goWork, 0o755); err != nil {
		t.Fatal(err)
	}
	profile := writeTestFile(t, work, "statements.cover", "")
	output := "WORK=" + goWork + "\n" + `{"Action":"pass","Package":"example.com/fixture","Test":"TestUsed"}`
	_, _, _, err := finishStatementRun(output, profile, goTmp, work, SourceSet{}, nil)
	if err == nil || !strings.Contains(err.Error(), "no mode line") {
		t.Fatalf("error = %v, want no mode line", err)
	}
}

func TestCollectStatementsRejectsSetModeSubprocessCoverage(t *testing.T) {
	root := fixtureModule(t)
	writeTestFile(t, root, "lib.go", "package sample\n\nfunc Used() {}\n")
	writeTestFile(t, root, "lib_test.go", `package sample

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestUsed(t *testing.T) { Used() }

func TestSetModeTool(t *testing.T) {
	work := retainedWorkDir(t)
	coverDir := filepath.Join(work, "aaa-setmode", "gocoverdir")
	if err := os.MkdirAll(coverDir, 0o755); err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(t.TempDir(), "tool.exe")
	build := exec.Command("go", "build", "-cover", "-covermode=set", "-o", binary, "./testdata/tool")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build set-mode tool: %v\n%s", err, out)
	}
	run := exec.Command(binary)
	run.Env = replaceEnv(os.Environ(), "GOCOVERDIR", coverDir)
	if out, err := run.CombinedOutput(); err != nil {
		t.Fatalf("run set-mode tool: %v\n%s", err, out)
	}
}

func retainedWorkDir(t *testing.T) string {
	t.Helper()
	root := os.Getenv("GOTMPDIR")
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatalf("read GOTMPDIR: %v", err)
	}
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), "go-build") {
			continue
		}
		candidate := filepath.Join(root, entry.Name())
		if info, err := os.Stat(filepath.Join(candidate, "b001")); err == nil && info.IsDir() {
			return candidate
		}
	}
	t.Fatal("retained go work directory not found")
	return ""
}

func replaceEnv(env []string, name, value string) []string {
	prefix := name + "="
	out := make([]string, 0, len(env)+1)
	for _, entry := range env {
		if !strings.HasPrefix(entry, prefix) {
			out = append(out, entry)
		}
	}
	return append(out, prefix+value)
}
`)
	writeTestFile(t, root, "testdata/tool/main.go", "package main\n\nfunc main() {}\n")
	set, err := SelectSources(root, nil)
	if err != nil {
		t.Fatalf("SelectSources: %v", err)
	}
	_, _, _, err = collectStatements(set, t.TempDir(), DefaultTimeout)
	if err == nil || !strings.Contains(err.Error(), "parse subprocess coverage") {
		t.Fatalf("error = %v, want parse subprocess coverage", err)
	}
}

const (
	testGoWrapperLogEnv  = "COVERGATE_TEST_GO_LOG"
	testGoWrapperFailEnv = "COVERGATE_TEST_GO_FAIL"
	testGoWrapperRealEnv = "COVERGATE_TEST_REAL_GO"
)

const testGoWrapperSource = `package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

func main() {
	args := os.Args[1:]
	if dir := os.Getenv("COVERGATE_TEST_GO_LOG"); dir != "" {
		data, err := json.Marshal(args)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		file, err := os.CreateTemp(dir, "call-*.json")
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		if _, err := file.Write(data); err != nil {
			file.Close()
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		if err := file.Close(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
	if len(args) > 0 && args[0] == "test" {
		phase := ""
		for _, arg := range args {
			if strings.HasPrefix(arg, "-covermode=") {
				phase = "statement"
			}
			if strings.HasPrefix(arg, "-overlay=") {
				phase = "decision"
			}
		}
		fail := os.Getenv("COVERGATE_TEST_GO_FAIL")
		if phase != "" && (fail == "both" || fail == phase) {
			fmt.Fprintln(os.Stderr, "panic: test timed out after 10m0s")
			os.Exit(2)
		}
	}
	realGo := os.Getenv("COVERGATE_TEST_REAL_GO")
	if realGo == "" {
		fmt.Fprintln(os.Stderr, "covergate test wrapper: missing real go path")
		os.Exit(1)
	}
	cmd := exec.Command(realGo, args...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		if exit, ok := err.(*exec.ExitError); ok {
			os.Exit(exit.ExitCode())
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
`

func installTestGoWrapper(t *testing.T) string {
	t.Helper()
	realGo, err := exec.LookPath("go")
	if err != nil {
		t.Fatalf("locate go: %v", err)
	}
	realGo, err = filepath.Abs(realGo)
	if err != nil {
		t.Fatalf("resolve go: %v", err)
	}
	dir := t.TempDir()
	writeTestFile(t, dir, "go.mod", "module covergategowrapper\n\ngo 1.27.5\n")
	writeTestFile(t, dir, "main.go", testGoWrapperSource)
	binary := filepath.Join(dir, "go")
	if runtime.GOOS == "windows" {
		binary += ".exe"
	}
	build := exec.Command(realGo, "build", "-o", binary, ".")
	build.Dir = dir
	build.Env = append(os.Environ(), "GOWORK=off", "GOTOOLCHAIN=local")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build go wrapper: %v\n%s", err, out)
	}
	logDir := t.TempDir()
	t.Setenv(testGoWrapperLogEnv, logDir)
	t.Setenv(testGoWrapperRealEnv, realGo)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return logDir
}

func readRecordedGoTestCalls(t *testing.T, logDir string) (statement, decision []string) {
	t.Helper()
	entries, err := os.ReadDir(logDir)
	if err != nil {
		t.Fatalf("read go wrapper log: %v", err)
	}
	for _, entry := range entries {
		if entry.IsDir() {
			t.Fatalf("unexpected directory in go wrapper log: %s", entry.Name())
		}
		data, err := os.ReadFile(filepath.Join(logDir, entry.Name()))
		if err != nil {
			t.Fatalf("read go wrapper log entry: %v", err)
		}
		var args []string
		if err := json.Unmarshal(data, &args); err != nil {
			t.Fatalf("decode go wrapper log entry: %v", err)
		}
		if len(args) == 0 || args[0] != "test" {
			continue
		}
		isStatement := containsArg(args, "-covermode=atomic")
		isDecision := hasArgPrefix(args, "-overlay=")
		switch {
		case isStatement && !isDecision:
			if statement != nil {
				t.Fatalf("duplicate statement go test call: %v", args)
			}
			statement = args
		case isDecision && !isStatement:
			if decision != nil {
				t.Fatalf("duplicate decision go test call: %v", args)
			}
			decision = args
		default:
			t.Fatalf("unexpected go test call: %v", args)
		}
	}
	if statement == nil || decision == nil {
		t.Fatalf("go test calls = statement %v, decision %v; want both", statement, decision)
	}
	return statement, decision
}

func containsArg(args []string, want string) bool {
	for _, arg := range args {
		if arg == want {
			return true
		}
	}
	return false
}

func hasArgPrefix(args []string, prefix string) bool {
	for _, arg := range args {
		if strings.HasPrefix(arg, prefix) {
			return true
		}
	}
	return false
}

func requireSingleTimeoutArg(t *testing.T, args []string, want string) {
	t.Helper()
	count := 0
	for _, arg := range args {
		lower := strings.ToLower(arg)
		if !strings.HasPrefix(lower, "-timeout") &&
			!strings.HasPrefix(lower, "--timeout") &&
			!strings.HasPrefix(lower, "-test.timeout") &&
			!strings.HasPrefix(lower, "--test.timeout") {
			continue
		}
		if !strings.HasPrefix(arg, "-timeout=") {
			t.Fatalf("unexpected timeout spelling %q in %v", arg, args)
		}
		count++
		if arg != want {
			t.Fatalf("timeout arg = %q, want %q in %v", arg, want, args)
		}
	}
	if count != 1 {
		t.Fatalf("timeout args = %d, want 1 in %v", count, args)
	}
}

func TestCollectTimeoutAppliedToBothRuns(t *testing.T) {
	cases := []struct {
		name    string
		timeout time.Duration
		want    string
	}{
		{name: "default", timeout: 0, want: "-timeout=10m0s"},
		{name: "configured", timeout: 20 * time.Minute, want: "-timeout=20m0s"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("GITHUB_SHA", "")
			logDir := installTestGoWrapper(t)
			root := positiveCollectFixture(t)
			if err := Collect(Options{Dir: root, Out: t.TempDir(), Timeout: tc.timeout}); err != nil {
				t.Fatalf("Collect: %v", err)
			}
			statement, decision := readRecordedGoTestCalls(t, logDir)
			requireSingleTimeoutArg(t, statement, tc.want)
			requireSingleTimeoutArg(t, decision, tc.want)

			for _, want := range []string{
				"-json", "-count=1", "-work", "-covermode=atomic",
				"-coverpkg=example.com/fixture/cmd/child,example.com/fixture/lib",
				"./...",
			} {
				if !containsArg(statement, want) {
					t.Fatalf("statement args missing %q: %v", want, statement)
				}
			}
			if !hasArgPrefix(statement, "-coverprofile=") {
				t.Fatalf("statement args missing -coverprofile: %v", statement)
			}
			for _, want := range []string{"-json", "-count=1", "./..."} {
				if !containsArg(decision, want) {
					t.Fatalf("decision args missing %q: %v", want, decision)
				}
			}
			if !hasArgPrefix(decision, "-overlay=") {
				t.Fatalf("decision args missing -overlay: %v", decision)
			}
			for _, forbidden := range []string{"-covermode=atomic", "-work"} {
				if containsArg(decision, forbidden) {
					t.Fatalf("decision args unexpectedly contain %q: %v", forbidden, decision)
				}
			}
		})
	}
}

func TestCollectRejectsNegativeTimeout(t *testing.T) {
	t.Setenv("GITHUB_SHA", "")
	root := positiveCollectFixture(t)
	t.Run("absent output", func(t *testing.T) {
		parent := t.TempDir()
		out := filepath.Join(parent, "absent")
		err := Collect(Options{Dir: root, Out: out, Timeout: -time.Second})
		if err == nil || !strings.Contains(err.Error(), "timeout") {
			t.Fatalf("error = %v, want timeout rejection", err)
		}
		if _, statErr := os.Stat(out); !os.IsNotExist(statErr) {
			t.Fatalf("negative timeout touched --out: %v", statErr)
		}
		entries, readErr := os.ReadDir(parent)
		if readErr != nil {
			t.Fatalf("read parent: %v", readErr)
		}
		if len(entries) != 0 {
			t.Fatalf("negative timeout created entries: %v", entries)
		}
	})
	t.Run("populated output", func(t *testing.T) {
		out := t.TempDir()
		known := map[string]string{
			"inventory.json": "stale inventory\n",
			"report.json":    "stale report\n",
			"failure.json":   "stale failure\n",
			"sentinel.txt":   "untouched\n",
		}
		for name, content := range known {
			writeTestFile(t, out, name, content)
		}
		err := Collect(Options{Dir: root, Out: out, Timeout: -time.Second})
		if err == nil || !strings.Contains(err.Error(), "timeout") {
			t.Fatalf("error = %v, want timeout rejection", err)
		}
		entries, readErr := os.ReadDir(out)
		if readErr != nil {
			t.Fatalf("read out: %v", readErr)
		}
		if len(entries) != len(known) {
			t.Fatalf("negative timeout changed --out entries: %v", entries)
		}
		for name, want := range known {
			data, readErr := os.ReadFile(filepath.Join(out, name))
			if readErr != nil {
				t.Fatalf("read %s: %v", name, readErr)
			}
			if string(data) != want {
				t.Fatalf("%s = %q, want %q", name, data, want)
			}
		}
	})
}

func TestCollectTimeoutDuringEachPhaseWritesFailure(t *testing.T) {
	for _, phase := range []string{"statement", "decision"} {
		t.Run(phase, func(t *testing.T) {
			t.Setenv("GITHUB_SHA", "")
			installTestGoWrapper(t)
			t.Setenv(testGoWrapperFailEnv, phase)
			root := fixtureModule(t)
			writeTestFile(t, root, "lib.go", "package sample\n\nfunc Decide(flag bool) bool {\n\tif flag {\n\t\treturn true\n\t}\n\treturn false\n}\n")
			writeTestFile(t, root, "lib_test.go", "package sample\n\nimport \"testing\"\n\nfunc TestDecide(t *testing.T) {\n\tif !Decide(true) || Decide(false) {\n\t\tt.Fatal(\"bad decision\")\n\t}\n}\n")
			out := t.TempDir()
			writeTestFile(t, out, "inventory.json", "stale pass\n")
			writeTestFile(t, out, "report.json", "stale pass\n")
			err := Collect(Options{Dir: root, Out: out})
			if err == nil || !strings.Contains(err.Error(), "timed out") {
				t.Fatalf("error = %v, want timeout failure", err)
			}
			for _, name := range []string{"inventory.json", "report.json"} {
				if _, statErr := os.Stat(filepath.Join(out, name)); !os.IsNotExist(statErr) {
					t.Fatalf("stale %s survived a timeout: %v", name, statErr)
				}
			}
			data, readErr := os.ReadFile(filepath.Join(out, "failure.json"))
			if readErr != nil {
				t.Fatalf("read failure.json: %v", readErr)
			}
			var failure FailureFile
			if err := json.Unmarshal(data, &failure); err != nil {
				t.Fatalf("decode failure.json: %v", err)
			}
			if failure.Schema != FailureSchema {
				t.Fatalf("failure schema = %q, want %q", failure.Schema, FailureSchema)
			}
			if !strings.Contains(failure.Error, "timed out") {
				t.Fatalf("failure error = %q, want timeout message", failure.Error)
			}
			var wire map[string]string
			if err := json.Unmarshal(data, &wire); err != nil {
				t.Fatalf("decode failure wire schema: %v", err)
			}
			if len(wire) != 2 || wire["schema"] != FailureSchema {
				t.Fatalf("failure schema shape = %v, want schema and error only", wire)
			}
		})
	}
}

func TestCollectFailureRecordWriteFailureFailsClosed(t *testing.T) {
	t.Setenv("GITHUB_SHA", "")
	cases := []struct {
		name       string
		cleanupErr error
		writeErr   error
	}{
		{name: "cleanup removes published inventory"},
		{name: "cleanup fails", cleanupErr: errors.New("synthetic cleanup failure")},
		{name: "write fails", writeErr: errors.New("synthetic write failure")},
		{name: "both fail", cleanupErr: errors.New("synthetic cleanup failure"), writeErr: errors.New("synthetic write failure")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			removeBefore := removePassArtifactsOnFailure
			writeBefore := writeFailureOnFailure
			reportBefore := writeReportOnPublish
			t.Cleanup(func() {
				removePassArtifactsOnFailure = removeBefore
				writeFailureOnFailure = writeBefore
				writeReportOnPublish = reportBefore
			})
			removePassArtifactsOnFailure = removePassArtifacts
			writeFailureOnFailure = WriteFailure
			if tc.cleanupErr != nil {
				removePassArtifactsOnFailure = func(string) error { return tc.cleanupErr }
			}
			if tc.writeErr != nil {
				writeFailureOnFailure = func(string, error) error { return tc.writeErr }
			}
			root := fixtureModule(t)
			writeTestFile(t, root, "lib.go", "package sample\n\nfunc Decide(flag bool) bool {\n\tif flag {\n\t\treturn true\n\t}\n\treturn false\n}\n")
			writeTestFile(t, root, "lib_test.go", "package sample\n\nimport \"testing\"\n\nfunc TestDecide(t *testing.T) {\n\tif !Decide(true) || Decide(false) {\n\t\tt.Fatal(\"bad decision\")\n\t}\n}\n")
			publishErr := errors.New("synthetic report publish failure")
			var sawInventory bool
			writeReportOnPublish = func(dir string, _ ReportFile) error {
				if info, statErr := os.Stat(filepath.Join(dir, "inventory.json")); statErr == nil && !info.IsDir() {
					sawInventory = true
				}
				return publishErr
			}
			out := t.TempDir()
			err := Collect(Options{Dir: root, Out: out})
			if err == nil {
				t.Fatal("Collect reported success after a failure-record error")
			}
			if !sawInventory {
				t.Fatal("inventory.json did not exist after collection began and before deferred cleanup")
			}
			if !strings.Contains(err.Error(), publishErr.Error()) {
				t.Fatalf("combined error missing publish failure: %v", err)
			}
			if tc.cleanupErr != nil && !strings.Contains(err.Error(), tc.cleanupErr.Error()) {
				t.Fatalf("combined error missing cleanup failure: %v", err)
			}
			if tc.writeErr != nil && !strings.Contains(err.Error(), tc.writeErr.Error()) {
				t.Fatalf("combined error missing write failure: %v", err)
			}
			inventoryPath := filepath.Join(out, "inventory.json")
			_, inventoryErr := os.Stat(inventoryPath)
			if tc.cleanupErr == nil {
				if !os.IsNotExist(inventoryErr) {
					t.Fatalf("deferred cleanup left published inventory.json: %v", inventoryErr)
				}
				if _, reportErr := os.Stat(filepath.Join(out, "report.json")); !os.IsNotExist(reportErr) {
					t.Fatalf("deferred cleanup left report.json: %v", reportErr)
				}
			} else if inventoryErr != nil {
				t.Fatalf("failing cleanup removed published inventory.json: %v", inventoryErr)
			}
			failurePath := filepath.Join(out, "failure.json")
			if tc.writeErr != nil {
				if _, statErr := os.Stat(failurePath); !os.IsNotExist(statErr) {
					t.Fatalf("failure.json exists after its write failed: %v", statErr)
				}
				return
			}
			data, readErr := os.ReadFile(failurePath)
			if readErr != nil {
				t.Fatalf("read failure.json: %v", readErr)
			}
			var failure FailureFile
			if err := json.Unmarshal(data, &failure); err != nil {
				t.Fatalf("decode failure.json: %v", err)
			}
			if failure.Schema != FailureSchema || failure.Error != publishErr.Error() {
				t.Fatalf("failure record = %+v, want schema %q and error %q", failure, FailureSchema, publishErr.Error())
			}
		})
	}
}
