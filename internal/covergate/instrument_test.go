package covergate

import (
	"encoding/json"
	"go/ast"
	"go/constant"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// instrumentFixture writes a temporary module with the given files and
// instruments its non-test sources. It returns the module root and the
// prepared overlay.
func instrumentFixture(t *testing.T, files map[string]string) (string, *Instrumented) {
	t.Helper()
	root := fixtureModule(t)
	var sources []string
	for rel, content := range files {
		path := writeTestFile(t, root, rel, content)
		if !strings.HasSuffix(rel, "_test.go") {
			sources = append(sources, path)
		}
	}
	sort.Strings(sources)
	inst, err := Instrument(sources, t.TempDir())
	if err != nil {
		t.Fatalf("Instrument: %v", err)
	}
	return root, inst
}

func runFixtureGo(t *testing.T, root string, extraEnv []string, args ...string) (string, error) {
	t.Helper()
	// Go's overlay lookup uses path spelling; match the physical overlay keys.
	physicalRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("resolve fixture module root: %v", err)
	}
	cmd := exec.Command("go", args...)
	cmd.Dir = physicalRoot
	cmd.Env = append(os.Environ(), "GOWORK=off", "GO111MODULE=on", "GOFLAGS=")
	cmd.Env = append(cmd.Env, extraEnv...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func runInstrumented(t *testing.T, root string, inst *Instrumented, hitsPath string, args ...string) {
	t.Helper()
	callArgs := append([]string{"test", "-count=1", "-overlay=" + inst.OverlayPath}, args...)
	out, err := runFixtureGo(t, root, []string{HitsEnvVar + "=" + hitsPath}, callArgs...)
	if err != nil {
		t.Fatalf("instrumented go test failed: %v\n%s", err, out)
	}
}

func readHitsOrFatal(t *testing.T, path string) map[string]uint64 {
	t.Helper()
	hits, err := ReadHits(path)
	if err != nil {
		t.Fatalf("ReadHits: %v", err)
	}
	return hits
}

func edgeIDs(t *testing.T, inventory []Outcome, base, edge string) string {
	t.Helper()
	for _, outcome := range inventory {
		if outcome.File == base && outcome.Edge == edge {
			return outcome.ID()
		}
	}
	t.Fatalf("inventory for %s has no %q outcome: %v", base, edge, inventory)
	return ""
}

func hitPaths(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "hits.txt")
}

// statementCoverage runs an ordinary Go statement profile (no overlay) and
// returns covered/total basic-block statements.
func statementCoverage(t *testing.T, root string) (covered, total int) {
	t.Helper()
	profile := filepath.Join(t.TempDir(), "source.cover")
	out, err := runFixtureGo(t, root, nil, "test", "-count=1", "-coverprofile="+profile, "./...")
	if err != nil {
		t.Fatalf("ordinary go test failed: %v\n%s", err, out)
	}
	data, err := os.ReadFile(profile)
	if err != nil {
		t.Fatalf("read coverage profile: %v", err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		if line == "" || strings.HasPrefix(line, "mode:") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 3 {
			t.Fatalf("malformed coverage profile line %q", line)
		}
		statements, err := strconv.Atoi(fields[1])
		if err != nil {
			t.Fatalf("coverage profile statements %q: %v", fields[1], err)
		}
		count, err := strconv.Atoi(fields[2])
		if err != nil {
			t.Fatalf("coverage profile count %q: %v", fields[2], err)
		}
		total += statements
		if count > 0 {
			covered += statements
		}
	}
	return covered, total
}

func TestInstrumentRejectsNeverEvaluatedShortCircuitOperand(t *testing.T) {
	files := map[string]string{
		"and.go": `package sample

func Decide(a, b bool) {
	_ = a && b
}
`,
		"and_test.go": `package sample

import "testing"

func TestDecide(t *testing.T) {
	Decide(false, false)
}
`,
	}
	root, inst := instrumentFixture(t, files)

	covered, total := statementCoverage(t, root)
	if total == 0 || covered != total {
		t.Fatalf("ordinary statement coverage = %d/%d, want 100%%", covered, total)
	}

	hitsPath := hitPaths(t)
	runInstrumented(t, root, inst, hitsPath)
	observed := readHitsOrFatal(t, hitsPath)

	evaluated := edgeIDs(t, inst.Inventory, "and.go", edgeShortCircuitEvaluated)
	skipped := edgeIDs(t, inst.Inventory, "and.go", edgeShortCircuitSkipped)
	if _, ok := observed[evaluated]; ok {
		t.Fatalf("never-evaluated right operand emitted %q", evaluated)
	}
	if observed[skipped] == 0 {
		t.Fatalf("short-circuited right operand did not emit %q; hits=%v", skipped, observed)
	}

	err := Verify(inst.Inventory, observed)
	if err == nil {
		t.Fatal("Verify accepted a never-evaluated && operand despite 100% statement coverage")
	}
	if !strings.Contains(err.Error(), evaluated) {
		t.Fatalf("Verify error does not name the missing measured hit %q: %v", evaluated, err)
	}
	if strings.Contains(err.Error(), "unexpected") {
		t.Fatalf("instrumentation emitted an outcome outside the inventory: %v", err)
	}

	if got, want := readFileOrFatal(t, filepath.Join(root, "and.go")), files["and.go"]; got != want {
		t.Fatal("Instrument rewrote the original product source")
	}
}

func TestInstrumentAcceptsFullyCoveredShortCircuit(t *testing.T) {
	files := map[string]string{
		"and.go": `package sample

func Decide(a, b bool) {
	_ = a && b
}
`,
		"and_test.go": `package sample

import "testing"

func TestDecide(t *testing.T) {
	Decide(false, false)
	Decide(true, true)
}
`,
	}
	root, inst := instrumentFixture(t, files)

	covered, total := statementCoverage(t, root)
	if total == 0 || covered != total {
		t.Fatalf("ordinary statement coverage = %d/%d, want 100%%", covered, total)
	}

	hitsPath := hitPaths(t)
	runInstrumented(t, root, inst, hitsPath)
	observed := readHitsOrFatal(t, hitsPath)
	if err := Verify(inst.Inventory, observed); err != nil {
		t.Fatalf("Verify rejected fully covered short-circuit outcomes: %v", err)
	}
}

func TestInstrumentMeasuresPackageInitializer(t *testing.T) {
	files := map[string]string{
		"init.go": `package sample

var Initialized = func() int {
	total := 0
	for i := 0; i < 2; i++ {
		total += i
	}
	return total
}()
`,
		"init_test.go": `package sample

import "testing"

func TestNothing(t *testing.T) {
}
`,
	}
	root, inst := instrumentFixture(t, files)

	hitsPath := hitPaths(t)
	runInstrumented(t, root, inst, hitsPath)
	observed := readHitsOrFatal(t, hitsPath)

	for _, edge := range []string{edgeLoopBody, edgeLoopExit} {
		id := edgeIDs(t, inst.Inventory, "init.go", edge)
		if observed[id] == 0 {
			t.Fatalf("package initializer did not emit %q; hits=%v", id, observed)
		}
	}
	if err := Verify(inst.Inventory, observed); err != nil {
		t.Fatalf("Verify rejected fully covered initializer decisions: %v", err)
	}
}

func TestInstrumentMeasuresSwitchTypeSwitchAndSelect(t *testing.T) {
	files := map[string]string{
		"decide.go": `package sample

func classify(x int) string {
	switch {
	case x < 0:
		return "neg"
	case x == 0:
		return "zero"
	}
	return "pos"
}

func kind(v any) string {
	switch v.(type) {
	case int:
		return "int"
	default:
		return "other"
	}
}

func ready(ch chan int) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}
`,
		"decide_test.go": `package sample

import "testing"

func TestClassify(t *testing.T) {
	if classify(-1) != "neg" || classify(0) != "zero" || classify(1) != "pos" {
		t.Fatalf("classify results = %q, %q, %q", classify(-1), classify(0), classify(1))
	}
	if kind(1) != "int" || kind("s") != "other" {
		t.Fatal("kind")
	}
	readyCh := make(chan int, 1)
	readyCh <- 1
	if !ready(readyCh) {
		t.Fatal("ready with value")
	}
	if ready(make(chan int)) {
		t.Fatal("ready without value")
	}
}
`,
	}
	root, inst := instrumentFixture(t, files)

	hitsPath := hitPaths(t)
	runInstrumented(t, root, inst, hitsPath)
	observed := readHitsOrFatal(t, hitsPath)
	if err := Verify(inst.Inventory, observed); err != nil {
		t.Fatalf("Verify rejected fully covered switch/type-switch/select outcomes: %v", err)
	}
}

func TestInstrumentDoesNotCountBreakAsLoopExit(t *testing.T) {
	files := map[string]string{
		"loop.go": `package sample

func scan(xs []int) int {
	n := 0
	for i := 0; i < len(xs); i++ {
		if xs[i] == 0 {
			break
		}
		n++
	}
	return n
}
`,
		"loop_test.go": `package sample

import "testing"

func TestScan(t *testing.T) {
	scan([]int{1, 0})
}
`,
	}
	root, inst := instrumentFixture(t, files)

	covered, total := statementCoverage(t, root)
	if total == 0 || covered != total {
		t.Fatalf("ordinary statement coverage = %d/%d, want 100%%", covered, total)
	}

	hitsPath := hitPaths(t)
	runInstrumented(t, root, inst, hitsPath)
	observed := readHitsOrFatal(t, hitsPath)

	exit := edgeIDs(t, inst.Inventory, "loop.go", edgeLoopExit)
	body := edgeIDs(t, inst.Inventory, "loop.go", edgeLoopBody)
	if observed[body] == 0 {
		t.Fatalf("break-only loop did not emit loop-body; hits=%v", observed)
	}
	if observed[exit] != 0 {
		t.Fatalf("break was falsely counted as loop-exit %q; hits=%v", exit, observed)
	}
	if err := Verify(inst.Inventory, observed); err == nil || !strings.Contains(err.Error(), exit) {
		t.Fatalf("Verify did not require the untaken loop-exit %q: %v", exit, err)
	}
}

func TestInstrumentCountsNormalLoopExitAfterBreakPath(t *testing.T) {
	files := map[string]string{
		"loop.go": `package sample

func scan(xs []int) int {
	n := 0
	for i := 0; i < len(xs); i++ {
		if xs[i] == 0 {
			break
		}
		n++
	}
	return n
}
`,
		"loop_test.go": `package sample

import "testing"

func TestScan(t *testing.T) {
	scan([]int{1, 0})
	scan([]int{1})
}
`,
	}
	root, inst := instrumentFixture(t, files)

	hitsPath := hitPaths(t)
	runInstrumented(t, root, inst, hitsPath)
	observed := readHitsOrFatal(t, hitsPath)
	if err := Verify(inst.Inventory, observed); err != nil {
		t.Fatalf("Verify rejected normal loop exhaustion: %v", err)
	}
}

func TestInstrumentHandlesNestedAndNoMatchShapes(t *testing.T) {
	files := map[string]string{
		"shapes.go": `package sample

func nested(a, b, c bool) bool {
	if a && b && c {
		return true
	} else if a || b {
		return false
	}
	return false
}

func typeKind(v any) string {
	switch v.(type) {
	case int, int64:
		return "int"
	case string:
		return "string"
	}
	return "other"
}

func pick(send chan int, recv chan int) int {
	select {
	case send <- 1:
		return 1
	case v := <-recv:
		return v
	}
}
`,
		"shapes_test.go": `package sample

import "testing"

func TestShapes(t *testing.T) {
	if !nested(true, true, true) || nested(false, false, false) || nested(false, true, false) || nested(true, false, false) {
		t.Fatal("nested returned an unexpected result")
	}
	if typeKind(1) != "int" || typeKind("s") != "string" || typeKind(1.5) != "other" {
		t.Fatal("typeKind returned an unexpected result")
	}
	sendCh := make(chan int, 1)
	if got := pick(sendCh, make(chan int)); got != 1 {
		t.Fatalf("pick send case = %d", got)
	}
	recvCh := make(chan int, 1)
	recvCh <- 7
	if got := pick(make(chan int), recvCh); got != 7 {
		t.Fatalf("pick recv case = %d", got)
	}
}
`,
	}
	root, inst := instrumentFixture(t, files)

	hitsPath := hitPaths(t)
	runInstrumented(t, root, inst, hitsPath)
	observed := readHitsOrFatal(t, hitsPath)
	if err := Verify(inst.Inventory, observed); err != nil {
		t.Fatalf("Verify rejected fully covered nested/no-match shapes: %v", err)
	}
}

func TestInstrumentRangeGotoIsNotExhaustion(t *testing.T) {
	files := map[string]string{
		"goto.go": `package sample

func leave(xs []int) {
	for range xs {
		goto out
	}
out:
}
`,
		"goto_test.go": `package sample

import "testing"

func TestLeave(t *testing.T) {
	leave([]int{1})
}
`,
	}
	root, inst := instrumentFixture(t, files)

	hitsPath := hitPaths(t)
	runInstrumented(t, root, inst, hitsPath)
	observed := readHitsOrFatal(t, hitsPath)

	exit := edgeIDs(t, inst.Inventory, "goto.go", edgeLoopExit)
	body := edgeIDs(t, inst.Inventory, "goto.go", edgeLoopBody)
	if observed[body] == 0 {
		t.Fatalf("range body was not emitted: %v", observed)
	}
	if observed[exit] != 0 {
		t.Fatalf("goto was falsely counted as range exhaustion %q: %v", exit, observed)
	}
	if err := Verify(inst.Inventory, observed); err == nil || !strings.Contains(err.Error(), exit) {
		t.Fatalf("Verify did not require the untaken range exit %q: %v", exit, err)
	}
}

func TestInstrumentUnconditionalLoopHasOnlyBodyOutcome(t *testing.T) {
	files := map[string]string{
		"spin.go": `package sample

func spin() {
	for {
		break
	}
}
`,
		"spin_test.go": `package sample

import "testing"

func TestSpin(t *testing.T) {
	spin()
}
`,
	}
	root, inst := instrumentFixture(t, files)

	hitsPath := hitPaths(t)
	runInstrumented(t, root, inst, hitsPath)
	observed := readHitsOrFatal(t, hitsPath)
	if err := Verify(inst.Inventory, observed); err != nil {
		t.Fatalf("Verify rejected a fully covered unconditional loop: %v", err)
	}
	if len(inst.Inventory) != 1 || inst.Inventory[0].Edge != edgeLoopBody {
		t.Fatalf("unconditional loop inventory = %v, want one loop-body outcome", inst.Inventory)
	}
}

func TestInstrumentRangeLoopReportsNormalExhaustion(t *testing.T) {
	files := map[string]string{
		"range.go": `package sample

func sum(xs []int) int {
	n := 0
	for _, x := range xs {
		n += x
	}
	return n
}
`,
		"range_test.go": `package sample

import "testing"

func TestSum(t *testing.T) {
	sum([]int{1, 2})
	sum(nil)
}
`,
	}
	root, inst := instrumentFixture(t, files)

	hitsPath := hitPaths(t)
	runInstrumented(t, root, inst, hitsPath)
	observed := readHitsOrFatal(t, hitsPath)

	for _, edge := range []string{edgeLoopBody, edgeLoopExit} {
		id := edgeIDs(t, inst.Inventory, "range.go", edge)
		if observed[id] == 0 {
			t.Fatalf("range loop did not emit %q; hits=%v", id, observed)
		}
	}
	if err := Verify(inst.Inventory, observed); err != nil {
		t.Fatalf("Verify rejected fully covered range outcomes: %v", err)
	}
}

func builtBinaryName() string {
	if runtime.GOOS == "windows" {
		return "app.exe"
	}
	return "app"
}

func runBinary(t *testing.T, binary, hitsPath string, args ...string) {
	t.Helper()
	cmd := exec.Command(binary, args...)
	cmd.Env = append(os.Environ(), HitsEnvVar+"="+hitsPath)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("instrumented binary failed: %v\n%s", err, out)
	}
}

func TestInstrumentMeasuresBuiltBinary(t *testing.T) {
	root := fixtureModule(t)
	source := writeTestFile(t, root, "main.go", `package main

import "os"

func main() {
	if len(os.Args) > 1 {
		return
	}
}
`)
	inst, err := Instrument([]string{source}, t.TempDir())
	if err != nil {
		t.Fatalf("Instrument: %v", err)
	}

	binary := filepath.Join(t.TempDir(), builtBinaryName())
	if out, err := runFixtureGo(t, root, nil, "build", "-overlay="+inst.OverlayPath, "-o", binary, "."); err != nil {
		t.Fatalf("build instrumented binary: %v\n%s", err, out)
	}

	trueID := edgeIDs(t, inst.Inventory, "main.go", edgeTrue)
	falseID := edgeIDs(t, inst.Inventory, "main.go", edgeFalse)

	withoutArg := hitPaths(t)
	runBinary(t, binary, withoutArg)
	without := readHitsOrFatal(t, withoutArg)
	if without[falseID] == 0 || without[trueID] != 0 {
		t.Fatalf("binary without argument hits = %v, want only %q", without, falseID)
	}

	withArg := hitPaths(t)
	runBinary(t, binary, withArg, "arg")
	with := readHitsOrFatal(t, withArg)
	if with[trueID] == 0 || with[falseID] != 0 {
		t.Fatalf("binary with argument hits = %v, want only %q", with, trueID)
	}
}

func TestInstrumentPreservesUserBooleanTypes(t *testing.T) {
	files := map[string]string{
		"flag.go": `package sample

type Flag bool

func drain(flag Flag) Flag {
	for flag {
		flag = false
	}
	return flag
}

func label(flag Flag) string {
	if flag {
		return "on"
	} else {
		return "off"
	}
}

func both(a, b Flag) Flag {
	return a && b
}

func either(a, b Flag) Flag {
	return a || b
}
`,
		"flag_test.go": `package sample

import "testing"

func TestFlag(t *testing.T) {
	drain(Flag(true))
	drain(Flag(false))
	label(Flag(true))
	label(Flag(false))
	both(Flag(false), Flag(true))
	both(Flag(true), Flag(true))
	either(Flag(true), Flag(true))
	either(Flag(false), Flag(true))
}
`,
	}
	root, inst := instrumentFixture(t, files)

	hitsPath := hitPaths(t)
	runInstrumented(t, root, inst, hitsPath)
	observed := readHitsOrFatal(t, hitsPath)
	if err := Verify(inst.Inventory, observed); err != nil {
		t.Fatalf("Verify rejected fully covered user-boolean outcomes: %v", err)
	}
}

func TestInstrumentUsesPhysicalIdentityWithLineDirectives(t *testing.T) {
	files := map[string]string{
		"line.go": `package sample

func F(flag bool) {
//line generated.go:100
	if flag {
	}
}
`,
		"line_test.go": `package sample

import "testing"

func TestF(t *testing.T) {
	F(true)
	F(false)
}
`,
	}
	root, inst := instrumentFixture(t, files)
	for _, outcome := range inst.Inventory {
		if outcome.File != "line.go" {
			t.Fatalf("inventory used a //line-mapped file identity: %+v", outcome)
		}
	}

	hitsPath := hitPaths(t)
	runInstrumented(t, root, inst, hitsPath)
	observed := readHitsOrFatal(t, hitsPath)
	if err := Verify(inst.Inventory, observed); err != nil {
		t.Fatalf("Verify rejected physical identities with //line directives: %v", err)
	}
}

func TestInstrumentPreservesBuildConstraintsAndComments(t *testing.T) {
	root := fixtureModule(t)
	const sourceText = `//go:build !covergate_ignore

package sample

// Decide documents the decision.
func Decide(flag bool) {
	if flag {
		// reached
	}
}

func Both(a, b bool) bool {
	return a && /* right operand */ b
}
`
	source := writeTestFile(t, root, "sample.go", sourceText)
	writeTestFile(t, root, "sample_test.go", `package sample

import "testing"

func TestSample(t *testing.T) {
	Decide(true)
	Decide(false)
	Both(false, false)
	Both(true, true)
}
`)
	inst, err := Instrument([]string{source}, t.TempDir())
	if err != nil {
		t.Fatalf("Instrument: %v", err)
	}
	absSource, err := filepath.EvalSymlinks(source)
	if err != nil {
		t.Fatalf("abs source: %v", err)
	}
	instrumented := readFileOrFatal(t, inst.Replace[absSource])
	for _, want := range []string{"//go:build !covergate_ignore", "// Decide documents the decision."} {
		if !strings.Contains(instrumented, want) {
			t.Fatalf("instrumented source lost %q:\n%s", want, instrumented)
		}
	}

	hitsPath := hitPaths(t)
	runInstrumented(t, root, inst, hitsPath)
	observed := readHitsOrFatal(t, hitsPath)
	if err := Verify(inst.Inventory, observed); err != nil {
		t.Fatalf("Verify rejected commented instrumented source: %v", err)
	}
	if got := readFileOrFatal(t, source); got != sourceText {
		t.Fatal("Instrument rewrote the original source with comments")
	}
}

func TestInstrumentKeepsBuildExcludedFilesExcluded(t *testing.T) {
	root := fixtureModule(t)
	works := writeTestFile(t, root, "works.go", `package sample

func Works(flag bool) {
	if flag {
	}
}
`)
	excluded := writeTestFile(t, root, "excluded.go", `//go:build ignore

package sample

func broken() {
	undefinedIdentifier()
}
`)

	inst, err := Instrument([]string{works, excluded}, t.TempDir())
	if err != nil {
		t.Fatalf("Instrument: %v", err)
	}
	if out, err := runFixtureGo(t, root, nil, "build", "-overlay="+inst.OverlayPath, "."); err != nil {
		t.Fatalf("build included a source excluded by its preserved build constraint: %v\n%s", err, out)
	}
}

func TestInstrumentPreservesTopLevelCommentsAroundInitializer(t *testing.T) {
	root := fixtureModule(t)
	const sourceText = `//go:build !covergate_ignore

package sample

// Enabled documents the initializer.
var Enabled = // why
	first && second

var first, second = true, true
`
	source := writeTestFile(t, root, "sample.go", sourceText)
	inst, err := Instrument([]string{source}, t.TempDir())
	if err != nil {
		t.Fatalf("Instrument: %v", err)
	}
	absSource, err := filepath.EvalSymlinks(source)
	if err != nil {
		t.Fatalf("abs source: %v", err)
	}
	instrumented := readFileOrFatal(t, inst.Replace[absSource])
	for _, want := range []string{"//go:build !covergate_ignore", "// Enabled documents the initializer."} {
		if !strings.Contains(instrumented, want) {
			t.Fatalf("instrumented source lost %q:\n%s", want, instrumented)
		}
	}
	if out, err := runFixtureGo(t, root, nil, "build", "-overlay="+inst.OverlayPath, "."); err != nil {
		t.Fatalf("instrumented initializer package did not compile: %v\n%s", err, out)
	}
}

func TestInstrumentPreservesEmbedDirectives(t *testing.T) {
	root := fixtureModule(t)
	source := writeTestFile(t, root, "embed.go", `package sample

import _ "embed"

//go:embed data.txt
var Data string

var (
	//go:embed other.txt
	Other string
)
`)
	inst, err := Instrument([]string{source}, t.TempDir())
	if err != nil {
		t.Fatalf("Instrument: %v", err)
	}
	absSource, err := filepath.EvalSymlinks(source)
	if err != nil {
		t.Fatalf("abs source: %v", err)
	}
	instrumented := readFileOrFatal(t, inst.Replace[absSource])
	for _, want := range []string{"//go:embed data.txt", "//go:embed other.txt"} {
		if !strings.Contains(instrumented, want) {
			t.Fatalf("instrumented source lost %q:\n%s", want, instrumented)
		}
	}
}

func TestInstrumentRejectsCgo(t *testing.T) {
	root := fixtureModule(t)
	source := writeTestFile(t, root, "cgo.go", `package sample

/*
#include <stdlib.h>
*/
import "C"

func F(flag bool) {
	if flag {
	}
}
`)

	_, err := Instrument([]string{source}, t.TempDir())
	if err == nil {
		t.Fatal("Instrument accepted a cgo source")
	}
	if !strings.Contains(err.Error(), "cgo") {
		t.Fatalf("Instrument error does not name cgo: %v", err)
	}
}

const rangeBreakOnlySource = `package sample

func Unlabeled(xs []int) int {
	total := 0
	for _, x := range xs {
		if x == 0 {
			break
		}
		total += x
	}
	return total
}

func Labeled(xs []int) int {
	total := 0
Inner:
	for _, x := range xs {
		if x == 0 {
			break Inner
		}
		total += x
	}
	return total
}
`

const rangeAccountingSource = `package sample

var order []string

func track(name string, xs []int) []int {
	order = append(order, name)
	return xs
}

func Unlabeled(xs []int) int {
	total := 0
	for _, x := range track("range", xs) {
		if x == 0 {
			break
		}
		total += x
	}
	return total
}

func Labeled(xs []int) int {
	total := 0
Inner:
	for _, x := range xs {
		if x == 0 {
			break Inner
		}
		total += x
	}
	return total
}

func Nested(xs []int) int {
	total := 0
	for _, x := range xs {
		switch x {
		case 0:
			break
		}
		for {
			break
		}
		func() {
			for {
				break
			}
		}()
		total += x
	}
	return total
}

func NestedLabeled(xs []int) int {
	total := 0
	for _, x := range xs {
	Inner:
		for {
			break Inner
		}
		total += x
	}
	return total
}

func Reenter(xs []int, breakFirst bool) int {
	total := 0
	first := breakFirst
L:
	for _, x := range xs {
		total += x
		if first && x == 0 {
			first = false
			break
		}
	}
	if breakFirst {
		breakFirst = false
		goto L
	}
	return total
}

func LabeledContinue(xs []int) int {
	total := 0
Outer:
	for _, x := range xs {
		if x == 0 {
			break Outer
		}
		if x < 0 {
			continue Outer
		}
		total += x
	}
	return total
}

func BreakOuterFromNested(xs []int) int {
	total := 0
Outer:
	for _, x := range xs {
		for {
			if x == 0 {
				break Outer
			}
			break
		}
		total += x
	}
	return total
}
`

func TestInstrumentRangeBreakIsNotExhaustion(t *testing.T) {
	files := map[string]string{
		"range.go": rangeBreakOnlySource,
		"range_test.go": `package sample

import "testing"

func TestBreaks(t *testing.T) {
	if got := Unlabeled([]int{1, 0, 2}); got != 1 {
		t.Fatalf("Unlabeled = %d", got)
	}
	if got := Labeled([]int{1, 0, 2}); got != 1 {
		t.Fatalf("Labeled = %d", got)
	}
}
`,
	}
	root, inst := instrumentFixture(t, files)

	hitsPath := hitPaths(t)
	runInstrumented(t, root, inst, hitsPath)
	observed := readHitsOrFatal(t, hitsPath)

	var exits []string
	for _, outcome := range inst.Inventory {
		if outcome.Edge == edgeLoopExit {
			exits = append(exits, outcome.ID())
		}
	}
	if len(exits) != 2 {
		t.Fatalf("range exit inventory = %v, want two exits", exits)
	}
	for _, id := range exits {
		if observed[id] != 0 {
			t.Fatalf("break was falsely counted as range exhaustion %q; hits=%v", id, observed)
		}
	}
	err := Verify(inst.Inventory, observed)
	if err == nil || !strings.Contains(err.Error(), exits[0]) {
		t.Fatalf("Verify did not require an untaken range exit: %v", err)
	}
}

func TestInstrumentRangeBreakAccountingAndObservableResults(t *testing.T) {
	files := map[string]string{
		"range.go": rangeAccountingSource,
		"range_test.go": `package sample

import "testing"

func TestRangeAccounting(t *testing.T) {
	order = nil
	if got := Unlabeled([]int{1, 0, 2}); got != 1 {
		t.Fatalf("Unlabeled break path = %d", got)
	}
	if len(order) != 1 || order[0] != "range" {
		t.Fatalf("range expression evaluations = %v, want one", order)
	}
	order = nil
	if got := Unlabeled([]int{1, 2}); got != 3 {
		t.Fatalf("Unlabeled exhaustion path = %d", got)
	}
	if len(order) != 1 || order[0] != "range" {
		t.Fatalf("range expression evaluations = %v, want one", order)
	}

	if got := Labeled([]int{1, 0, 2}); got != 1 {
		t.Fatalf("Labeled break path = %d", got)
	}
	if got := Labeled([]int{1, 2}); got != 3 {
		t.Fatalf("Labeled exhaustion path = %d", got)
	}

	if got := Nested([]int{0, 1, 2}); got != 3 {
		t.Fatalf("Nested = %d", got)
	}
	if got := NestedLabeled([]int{1, 2}); got != 3 {
		t.Fatalf("NestedLabeled = %d", got)
	}
	if got := Reenter([]int{0, 1}, true); got != 1 {
		t.Fatalf("Reenter = %d", got)
	}
	if got := LabeledContinue([]int{1, 0, 2}); got != 1 {
		t.Fatalf("LabeledContinue break = %d", got)
	}
	if got := LabeledContinue([]int{1, 2}); got != 3 {
		t.Fatalf("LabeledContinue exhaustion = %d", got)
	}
	if got := LabeledContinue([]int{1, -1, 2}); got != 3 {
		t.Fatalf("LabeledContinue continue = %d", got)
	}
	if got := BreakOuterFromNested([]int{1, 0, 2}); got != 1 {
		t.Fatalf("BreakOuterFromNested break = %d", got)
	}
	if got := BreakOuterFromNested([]int{1, 2}); got != 3 {
		t.Fatalf("BreakOuterFromNested exhaustion = %d", got)
	}
}
`,
	}
	root, inst := instrumentFixture(t, files)

	hitsPath := hitPaths(t)
	runInstrumented(t, root, inst, hitsPath)
	observed := readHitsOrFatal(t, hitsPath)
	if err := Verify(inst.Inventory, observed); err != nil {
		t.Fatalf("Verify rejected break-aware range coverage: %v", err)
	}
}

func TestInstrumentRejectsConstantShortCircuitOperand(t *testing.T) {
	root := fixtureModule(t)
	source := writeTestFile(t, root, "constant.go", `package sample

func F(flag bool) bool {
	return true && flag
}
`)

	_, err := Instrument([]string{source}, t.TempDir())
	if err == nil {
		t.Fatal("Instrument accepted a statically short-circuited operand")
	}
	if !strings.Contains(err.Error(), "constant short-circuit") {
		t.Fatalf("Instrument error does not name the unsupported constant operand: %v", err)
	}
}

func TestInstrumentRejectsConstantDecision(t *testing.T) {
	root := fixtureModule(t)
	source := writeTestFile(t, root, "const.go", `package sample

const enabled = true && false
`)

	_, err := Instrument([]string{source}, t.TempDir())
	if err == nil {
		t.Fatal("Instrument accepted a compile-time decision it cannot record")
	}
	if !strings.Contains(err.Error(), "const") {
		t.Fatalf("Instrument error does not name the unsupported constant context: %v", err)
	}
}

func TestInstrumentRejectsConstantConditions(t *testing.T) {
	cases := []struct {
		name   string
		source string
		want   string
	}{
		{name: "constant if", source: "package sample\nfunc F() { if true { } }\n", want: "constant if condition"},
		{name: "constant if comparison", source: "package sample\nfunc F() { if 1 == 1 { } }\n", want: "constant if condition"},
		{name: "constant for false", source: "package sample\nfunc F() { for false { } }\n", want: "constant for condition"},
		{name: "constant for true", source: "package sample\nfunc F() { for true { } }\n", want: "constant for condition"},
		{name: "dominated and", source: "package sample\nfunc F(x bool) { if x && false { } }\n", want: "constant if condition"},
		{name: "dominated or", source: "package sample\nfunc F(x bool) { for x || true { } }\n", want: "constant for condition"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := fixtureModule(t)
			source := writeTestFile(t, root, "sample.go", tc.source)
			_, err := Instrument([]string{source}, t.TempDir())
			if err == nil {
				t.Fatalf("Instrument accepted %s", tc.name)
			}
			for _, want := range []string{tc.want, "unsatisfiable"} {
				if !strings.Contains(err.Error(), want) {
					t.Fatalf("Instrument error does not mention %q: %v", want, err)
				}
			}
		})
	}
}

func TestInstrumentRejectsDeterministicConstantSwitches(t *testing.T) {
	cases := []struct {
		name   string
		source string
	}{
		{name: "matching constant", source: "package sample\nfunc F() { switch 1 { case 1: } }\n"},
		{name: "dead constant", source: "package sample\nfunc F() { switch 1 { case 2: } }\n"},
		{name: "dead constant beside dynamic case", source: "package sample\nfunc F(flag bool) { switch true { case false: case flag: } }\n"},
		{name: "default after match", source: "package sample\nfunc F() { switch 1 { case 1: default: } }\n"},
		{name: "boolean match", source: "package sample\nfunc F() { switch true { case true: } }\n"},
		{name: "dominated constant tag", source: "package sample\nfunc F(x bool) { switch x && false { case true: } }\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := fixtureModule(t)
			source := writeTestFile(t, root, "sample.go", tc.source)
			_, err := Instrument([]string{source}, t.TempDir())
			if err == nil {
				t.Fatalf("Instrument accepted %s", tc.name)
			}
			for _, want := range []string{"constant switch", "cannot be satisfied"} {
				if !strings.Contains(err.Error(), want) {
					t.Fatalf("Instrument error does not mention %q: %v", want, err)
				}
			}
		})
	}
}

func TestInstrumentAllowsConstantTagWithDynamicCases(t *testing.T) {
	files := map[string]string{
		"dyn.go": `package sample

func F(flag bool) bool {
	switch true {
	case flag:
		return true
	}
	return false
}
`,
		"dyn_test.go": `package sample

import "testing"

func TestF(t *testing.T) {
	if !F(true) {
		t.Fatal("F(true) = false")
	}
	if F(false) {
		t.Fatal("F(false) = true")
	}
}
`,
	}
	root, inst := instrumentFixture(t, files)

	hitsPath := hitPaths(t)
	runInstrumented(t, root, inst, hitsPath)
	observed := readHitsOrFatal(t, hitsPath)
	if err := Verify(inst.Inventory, observed); err != nil {
		t.Fatalf("Verify rejected a constant tag with a dynamic case: %v", err)
	}
}

func TestInstrumentAllowsConstantRightShortCircuitOperand(t *testing.T) {
	files := map[string]string{
		"and.go": `package sample

func F(flag bool) bool {
	return flag && true
}
`,
		"and_test.go": `package sample

import "testing"

func TestF(t *testing.T) {
	if F(false) || !F(true) {
		t.Fatal("F changed observable behavior")
	}
}
`,
	}
	root, inst := instrumentFixture(t, files)

	hitsPath := hitPaths(t)
	runInstrumented(t, root, inst, hitsPath)
	observed := readHitsOrFatal(t, hitsPath)
	if err := Verify(inst.Inventory, observed); err != nil {
		t.Fatalf("Verify rejected a constant right operand with both outcomes reachable: %v", err)
	}
}

func TestInstrumentPreservesShortCircuitEvaluationOrder(t *testing.T) {
	files := map[string]string{
		"order.go": `package sample

var order []string

func note(name string, value bool) bool {
	order = append(order, name)
	return value
}

func And(a, b bool) bool {
	return note("left", a) && note("right", b)
}

func Or(a, b bool) bool {
	return note("left", a) || note("right", b)
}

type Flag bool

func noteFlag(name string, value Flag) Flag {
	order = append(order, name)
	return value
}

func Both(a, b Flag) Flag {
	return noteFlag("left", a) && noteFlag("right", b)
}
`,
		"order_test.go": `package sample

import "testing"

func TestOrder(t *testing.T) {
	order = nil
	if And(false, true) {
		t.Fatal("And(false, true)")
	}
	if len(order) != 1 || order[0] != "left" {
		t.Fatalf("And short-circuit order = %v", order)
	}

	order = nil
	if !And(true, true) {
		t.Fatal("And(true, true)")
	}
	if len(order) != 2 || order[0] != "left" || order[1] != "right" {
		t.Fatalf("And evaluation order = %v", order)
	}

	order = nil
	if !Or(true, false) {
		t.Fatal("Or(true, false)")
	}
	if len(order) != 1 || order[0] != "left" {
		t.Fatalf("Or short-circuit order = %v", order)
	}

	order = nil
	if Or(false, false) {
		t.Fatal("Or(false, false)")
	}
	if len(order) != 2 || order[0] != "left" || order[1] != "right" {
		t.Fatalf("Or evaluation order = %v", order)
	}

	order = nil
	if bool(Both(Flag(false), Flag(true))) {
		t.Fatal("Both(Flag(false), Flag(true))")
	}
	if len(order) != 1 || order[0] != "left" {
		t.Fatalf("user-bool short-circuit order = %v", order)
	}

	order = nil
	if !bool(Both(Flag(true), Flag(true))) {
		t.Fatal("Both(Flag(true), Flag(true))")
	}
	if len(order) != 2 || order[0] != "left" || order[1] != "right" {
		t.Fatalf("user-bool evaluation order = %v", order)
	}
}
`,
	}
	root, inst := instrumentFixture(t, files)

	hitsPath := hitPaths(t)
	runInstrumented(t, root, inst, hitsPath)
	observed := readHitsOrFatal(t, hitsPath)
	if err := Verify(inst.Inventory, observed); err != nil {
		t.Fatalf("Verify rejected fully covered short-circuit evaluation order: %v", err)
	}
}

func TestInstrumentCurrentCovergatePackage(t *testing.T) {
	// This pins that the instrumenter can compile and run its own package under
	// the overlay. It deliberately runs one selected existing test; it does not
	// claim complete self-coverage of the instrumented covergate package.
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	dir := filepath.Dir(thisFile)
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read package directory: %v", err)
	}
	var sources []string
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") || strings.HasSuffix(entry.Name(), "_test.go") {
			continue
		}
		sources = append(sources, filepath.Join(dir, entry.Name()))
	}
	sort.Strings(sources)
	if len(sources) == 0 {
		t.Fatal("no production sources found")
	}

	inst, err := Instrument(sources, t.TempDir())
	if err != nil {
		t.Fatalf("Instrument on current internal/covergate: %v", err)
	}
	if out, err := runFixtureGo(t, dir, nil, "build", "-overlay="+inst.OverlayPath, "."); err != nil {
		t.Fatalf("instrumented current package did not build: %v\n%s", err, out)
	}
	hitsPath := hitPaths(t)
	out, err := runFixtureGo(t, dir, []string{HitsEnvVar + "=" + hitsPath},
		"test", "-count=1", "-overlay="+inst.OverlayPath, "-run", "^TestInventoryAcceptsSourceWithoutDecisions$", ".")
	if err != nil {
		t.Fatalf("instrumented current package test failed: %v\n%s", err, out)
	}
}

func TestInstrumentedCommentSpansDefersDeclarationValidation(t *testing.T) {
	file := &ast.File{Decls: []ast.Decl{&ast.BadDecl{}}}
	if spans := instrumentedCommentSpans(file); len(spans) != 0 {
		t.Fatalf("instrumentedCommentSpans collected %d spans from a BadDecl", len(spans))
	}
	in := instrumentCoverageInstrumenter()
	if err := in.fileAST(file); err == nil || !strings.Contains(err.Error(), "unsupported declaration *ast.BadDecl") {
		t.Fatalf("fileAST error = %v, want the BadDecl rejection", err)
	}
}

func TestInstrumentPreservesArrayRangeNonEvaluation(t *testing.T) {
	files := map[string]string{
		"array.go": `package sample

type holder struct {
	buf [8]byte
}

func One(h *holder) int {
	total := 0
	for i := range h.buf {
		total += i
	}
	return total
}

func OneBreak(h *holder, stop int) int {
	total := 0
	for i := range h.buf {
		if i == stop {
			break
		}
		total += i
	}
	return total
}

func Zero(h *holder) (total int) {
	for range h.buf {
		total++
	}
	return total
}

func PtrOne(p *[4]int) int {
	total := 0
	for i := range p {
		total += i
	}
	return total
}

func PtrZero(p *[4]int) (total int) {
	for range p {
		total++
	}
	return total
}
`,
		"array_test.go": `package sample

import "testing"

func TestArrayRange(t *testing.T) {
	if got := One(nil); got != 28 {
		t.Fatalf("One(nil) = %d, range operand was evaluated", got)
	}
	if got := OneBreak(nil, 2); got != 1 {
		t.Fatalf("OneBreak(nil, 2) = %d, range operand was evaluated", got)
	}
	if got := OneBreak(nil, 99); got != 28 {
		t.Fatalf("OneBreak(nil, 99) = %d, range operand was evaluated", got)
	}
	if got := Zero(nil); got != 8 {
		t.Fatalf("Zero(nil) = %d, range operand was evaluated", got)
	}
	if got := PtrOne(nil); got != 6 {
		t.Fatalf("PtrOne(nil) = %d, range operand was evaluated", got)
	}
	if got := PtrZero(nil); got != 4 {
		t.Fatalf("PtrZero(nil) = %d, range operand was evaluated", got)
	}
}
`,
	}
	root, inst := instrumentFixture(t, files)

	absSource, err := filepath.EvalSymlinks(filepath.Join(root, "array.go"))
	if err != nil {
		t.Fatalf("abs source: %v", err)
	}
	instrumented := readFileOrFatal(t, inst.Replace[absSource])
	for _, forbidden := range []string{"covergateRangeInit", "covergateRangeForce", "covergateRangeExhausted"} {
		if strings.Contains(instrumented, forbidden) {
			t.Fatalf("instrumentation wrapped the range operand with %s:\n%s", forbidden, instrumented)
		}
	}
	for _, want := range []string{"range h.buf", "range p"} {
		if !strings.Contains(instrumented, want) {
			t.Fatalf("instrumented source lost the original range operand %q:\n%s", want, instrumented)
		}
	}

	hitsPath := hitPaths(t)
	runInstrumented(t, root, inst, hitsPath)
	observed := readHitsOrFatal(t, hitsPath)
	for _, outcome := range inst.Inventory {
		if outcome.Edge == edgeLoopExit && observed[outcome.ID()] == 0 {
			t.Fatalf("array range did not record exit %q; hits=%v", outcome.ID(), observed)
		}
	}
	if err := Verify(inst.Inventory, observed); err != nil {
		t.Fatalf("Verify rejected array-range outcomes: %v", err)
	}
}

func TestInstrumentDefersNamedConstantConditionToHits(t *testing.T) {
	files := map[string]string{
		"named.go": `package sample

const enabled = true

func F() {
	if enabled {
	}
}
`,
		"named_test.go": `package sample

import "testing"

func TestF(t *testing.T) {
	F()
}
`,
	}
	root, inst := instrumentFixture(t, files)

	hitsPath := hitPaths(t)
	runInstrumented(t, root, inst, hitsPath)
	observed := readHitsOrFatal(t, hitsPath)

	falseID := edgeIDs(t, inst.Inventory, "named.go", edgeFalse)
	if observed[falseID] != 0 {
		t.Fatalf("named constant unexpectedly measured false edge %q", falseID)
	}
	err := Verify(inst.Inventory, observed)
	if err == nil || !strings.Contains(err.Error(), falseID) {
		t.Fatalf("Verify did not truthfully report the deferred named-constant hit as missing: %v", err)
	}
}

func TestInstrumenterRejectsMalformedASTNodes(t *testing.T) {
	in := &instrumenter{fset: token.NewFileSet(), names: map[string]struct{}{}}
	cases := []struct {
		name string
		call func() error
	}{
		{name: "BadDecl", call: func() error { return in.decl(&ast.BadDecl{}) }},
		{name: "illegal GenDecl", call: func() error { return in.genDecl(&ast.GenDecl{Tok: token.ILLEGAL}) }},
		{name: "BadStmt", call: func() error { _, err := in.stmt(&ast.BadStmt{}); return err }},
		{name: "CaseClause as stmt", call: func() error { _, err := in.stmt(&ast.CaseClause{}); return err }},
		{name: "BadExpr", call: func() error { _, err := in.expr(&ast.BadExpr{}); return err }},
		{name: "FuncLit without body", call: func() error { _, err := in.expr(&ast.FuncLit{}); return err }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.call(); err == nil {
				t.Fatalf("%s did not fail closed", tc.name)
			}
		})
	}
}

func TestInstrumentCollectsHitsPerProcess(t *testing.T) {
	files := map[string]string{
		"and.go": `package sample

func Decide(a, b bool) {
	_ = a && b
}
`,
		"and_test.go": `package sample

import "testing"

func TestLeft(t *testing.T) {
	Decide(false, false)
}

func TestRight(t *testing.T) {
	Decide(true, true)
}
`,
	}
	root, inst := instrumentFixture(t, files)
	evaluated := edgeIDs(t, inst.Inventory, "and.go", edgeShortCircuitEvaluated)
	skipped := edgeIDs(t, inst.Inventory, "and.go", edgeShortCircuitSkipped)

	leftHits := hitPaths(t)
	runInstrumented(t, root, inst, leftHits, "-run", "^TestLeft$")
	left := readHitsOrFatal(t, leftHits)
	if left[skipped] == 0 || left[evaluated] != 0 {
		t.Fatalf("left subprocess hits = %v, want only %q", left, skipped)
	}

	rightHits := hitPaths(t)
	runInstrumented(t, root, inst, rightHits, "-run", "^TestRight$")
	right := readHitsOrFatal(t, rightHits)
	if right[evaluated] == 0 || right[skipped] != 0 {
		t.Fatalf("right subprocess hits = %v, want only %q", right, evaluated)
	}
}

func inventoryFor(inventory []Outcome, pkg string) []Outcome {
	filtered := make([]Outcome, 0, len(inventory))
	for _, outcome := range inventory {
		if outcome.Package == pkg {
			filtered = append(filtered, outcome)
		}
	}
	return filtered
}

func TestInstrumentHandlesMultiplePackagesIndependently(t *testing.T) {
	files := map[string]string{
		"lib/lib.go": `package lib

func F(flag bool) {
	if flag {
	}
}
`,
		"lib/lib_test.go": `package lib

import "testing"

func TestF(t *testing.T) {
	F(true)
	F(false)
}
`,
		"other/other.go": `package other

func G(flag bool) {
	if flag {
	}
}
`,
		"other/other_test.go": `package other

import "testing"

func TestG(t *testing.T) {
	G(true)
	G(false)
}
`,
	}
	root, inst := instrumentFixture(t, files)

	for _, tc := range []struct {
		pkg string
		dir string
	}{
		{pkg: "lib", dir: "./lib"},
		{pkg: "other", dir: "./other"},
	} {
		hitsPath := hitPaths(t)
		out, err := runFixtureGo(t, root, []string{HitsEnvVar + "=" + hitsPath},
			"test", "-count=1", "-overlay="+inst.OverlayPath, tc.dir)
		if err != nil {
			t.Fatalf("instrumented %s test failed: %v\n%s", tc.pkg, err, out)
		}
		observed := readHitsOrFatal(t, hitsPath)
		for id := range observed {
			if !strings.HasPrefix(id, tc.pkg+":") {
				t.Fatalf("%s subprocess observed another package's hit %q", tc.pkg, id)
			}
		}
		if err := Verify(inventoryFor(inst.Inventory, tc.pkg), observed); err != nil {
			t.Fatalf("Verify rejected fully covered package %s: %v", tc.pkg, err)
		}
	}
}

func TestInstrumentOverlayDoesNotTouchModule(t *testing.T) {
	files := map[string]string{
		"sample.go": `package sample

func F(flag bool) {
	if flag {
	}
}
`,
	}
	root, inst := instrumentFixture(t, files)

	for original, replacement := range inst.Replace {
		if !strings.HasPrefix(replacement, inst.OverlayPath[:strings.LastIndex(inst.OverlayPath, string(filepath.Separator))]) {
			t.Fatalf("replacement %q escapes the work directory", replacement)
		}
		if original == replacement {
			t.Fatalf("overlay replaces %q with itself", original)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "zz_covergate_runtime_overlay.go")); !os.IsNotExist(err) {
		t.Fatalf("Instrumentation created a runtime file inside the module: %v", err)
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatalf("read module root: %v", err)
	}
	for _, entry := range entries {
		if entry.Name() == "overlay.json" || strings.HasPrefix(entry.Name(), "instrumented-") {
			t.Fatalf("Instrumentation wrote %q into the module root", entry.Name())
		}
	}
}

func TestReadHitsRejectsMissingFile(t *testing.T) {
	if _, err := ReadHits(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Fatal("ReadHits accepted a missing hit file")
	}
}

func TestInstrumentUsesPerProcessHitDirectory(t *testing.T) {
	files := map[string]string{
		"a/a.go": `package a

func Decide(flag bool) bool {
	if flag {
		return true
	}
	return false
}
`,
		"b/b.go": `package b

import "example.com/fixture/a"

func Decide(flag bool) bool {
	if flag {
		return a.Decide(true)
	}
	return false
}
`,
		"b/b_test.go": `package b

import (
	"testing"

	"example.com/fixture/a"
)

func TestBoth(t *testing.T) {
	if !a.Decide(true) || a.Decide(false) || !Decide(true) || Decide(false) {
		t.Fatal("bad decisions")
	}
}
`,
	}
	root, inst := instrumentFixture(t, files)
	hitsDir := t.TempDir()
	out, err := runFixtureGo(t, root, []string{HitsDirEnvVar + "=" + hitsDir}, "test", "-count=1", "-overlay="+inst.OverlayPath, "./b")
	if err != nil {
		t.Fatalf("instrumented go test failed: %v\n%s", err, out)
	}
	entries, err := os.ReadDir(hitsDir)
	if err != nil {
		t.Fatalf("read hit directory: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("hit files = %v, want one file shared by both packages in the same process", entries)
	}
	if !strings.HasPrefix(entries[0].Name(), "covergate-") || !strings.HasSuffix(entries[0].Name(), ".hits") {
		t.Fatalf("hit file name = %q, want covergate-<pid>.hits", entries[0].Name())
	}
	hits := readHitsOrFatal(t, filepath.Join(hitsDir, entries[0].Name()))
	if len(hits) != 4 {
		t.Fatalf("hits = %v, want four outcomes across both packages in the same file", hits)
	}
}

func TestInstrumentScrubbedChildKeepsBehaviorWithoutHits(t *testing.T) {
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
	"runtime"
	"testing"
)

func TestScrubbedChild(t *testing.T) {
	binaryName := "child"
	if runtime.GOOS == "windows" {
		binaryName += ".exe"
	}
	binary := filepath.Join(t.TempDir(), binaryName)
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
	flags, err := overlayGoFlags(inst.OverlayPath)
	if err != nil {
		t.Fatal(err)
	}
	hitsDir := t.TempDir()
	env := setEnvironment(frozenEnvironment(nil), "GOFLAGS", flags)
	env = setEnvironment(env, HitsDirEnvVar, hitsDir)
	out, err := runGo(root, env, "test", "-count=1", "./...")
	if err != nil {
		t.Fatalf("instrumented scrubbed-child test failed: %v\n%s", err, out)
	}
	entries, err := os.ReadDir(hitsDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("scrubbed child produced hits instead of no-op: %v", entries)
	}
}

func TestInstrumentExplicitHitPathWinsOverDirectory(t *testing.T) {
	files := map[string]string{
		"and.go": `package sample

func Decide(a, b bool) {
	_ = a && b
}
`,
		"and_test.go": `package sample

import "testing"

func TestDecide(t *testing.T) { Decide(true, true) }
`,
	}
	root, inst := instrumentFixture(t, files)
	explicit := filepath.Join(t.TempDir(), "explicit.hits")
	dir := t.TempDir()
	out, err := runFixtureGo(t, root, []string{
		HitsEnvVar + "=" + explicit,
		HitsDirEnvVar + "=" + dir,
	}, "test", "-count=1", "-overlay="+inst.OverlayPath)
	if err != nil {
		t.Fatalf("instrumented go test failed: %v\n%s", err, out)
	}
	if hits := readHitsOrFatal(t, explicit); len(hits) == 0 {
		t.Fatal("explicit COVERGATE_HITS_PATH was ignored")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read hit directory: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("directory was used despite an explicit path: %v", entries)
	}
}

func TestInstrumentUsesPhysicalOverlayIdentityThroughDirectorySymlink(t *testing.T) {
	root := fixtureModule(t)
	writeTestFile(t, root, "sample.go", `package sample

func F(flag bool) {
	if flag {
	}
}
`)
	writeTestFile(t, root, "sample_test.go", `package sample

import "testing"

func TestF(t *testing.T) {
	F(true)
	F(false)
}
`)
	aliasRoot := filepath.Join(t.TempDir(), "module")
	if err := os.Symlink(root, aliasRoot); err != nil {
		t.Skipf("directory symlink unavailable: %v", err)
	}

	inst, err := Instrument([]string{filepath.Join(aliasRoot, "sample.go")}, t.TempDir())
	if err != nil {
		t.Fatalf("Instrument: %v", err)
	}
	physicalSource, err := filepath.EvalSymlinks(filepath.Join(aliasRoot, "sample.go"))
	if err != nil {
		t.Fatalf("resolve physical source: %v", err)
	}
	if inst.Replace[physicalSource] == "" {
		t.Fatalf("overlay does not use physical source identity %q: %v", physicalSource, inst.Replace)
	}

	hitsPath := hitPaths(t)
	runInstrumented(t, aliasRoot, inst, hitsPath)
	if hits := readHitsOrFatal(t, hitsPath); len(hits) != 2 {
		t.Fatalf("hits = %v, want both physical-path decisions", hits)
	}
}

func TestInstrumentWritesOverlayJSON(t *testing.T) {
	root := fixtureModule(t)
	source := writeTestFile(t, root, "sample.go", `package sample

func F(flag bool) {
	if flag {
	}
}
`)
	inst, err := Instrument([]string{source}, t.TempDir())
	if err != nil {
		t.Fatalf("Instrument: %v", err)
	}
	data, err := os.ReadFile(inst.OverlayPath)
	if err != nil {
		t.Fatalf("read overlay: %v", err)
	}
	var config struct {
		Replace map[string]string
	}
	if err := json.Unmarshal(data, &config); err != nil {
		t.Fatalf("parse overlay: %v", err)
	}
	absSource, err := filepath.EvalSymlinks(source)
	if err != nil {
		t.Fatalf("abs source: %v", err)
	}
	if config.Replace[absSource] == "" {
		t.Fatalf("overlay does not replace %q: %v", absSource, config.Replace)
	}
}

func readFileOrFatal(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(data)
}

const instrumentCoverageDecisionSource = `package sample

func F(flag bool) {
	if flag {
	}
}
`

const instrumentCoverageRichSource = `package sample

var initialized = initValue()

func initValue() int {
	total := 0
	for i := 0; i < 2; i++ {
		if i > 0 {
			total += i
		}
	}
	return total
}

func identity[T any](value T) T { return value }

func scan(xs []int) int {
	total := 0
Outer:
	for _, x := range xs {
		if x < 0 {
			break Outer
		}
		if x == 0 {
			continue
		}
		total += x
	}
	return total
}

func rich(flag bool, xs []int, value any, ch chan int) (out []int) {
	var local = flag && len(xs) > 0
	for range []struct{}{{}} {
		switch n := len(xs); n {
		case 0:
			out = nil
		case 1:
			out = xs[:1]
		default:
			out = append(out, xs[1:]...)
		}
		switch v := value.(type) {
		case []int:
			out = append(out, v...)
		default:
			out = append(out, 0)
		}
		select {
		case ch <- len(out):
		default:
		}
	}
	go func(x int) { _ = x }(len(out))
	defer func() { out = append(out, -1) }()
	inc := 0
	inc++
	if flag {
		out = append(out, identity[int](inc))
	} else if len(xs) > 2 {
		out = append(out, xs[0], xs[1])
	} else {
		out = append(out, []int{2, 3}...)
	}
	_ = local
	_ = -len(out)
	_ = *&flag
	_ = map[string]int{"len": len(out)}
	_ = xs[:0:0]
	return out
}
`

func TestInstrumentCoverageRichSyntaxOverlay(t *testing.T) {
	files := map[string]string{
		"rich.go": instrumentCoverageRichSource,
		"rich_test.go": `package sample

import (
	"slices"
	"testing"
)

func TestRich(t *testing.T) {
	if initialized != 1 {
		t.Fatalf("initialized = %d, want 1", initialized)
	}
	if got := scan([]int{-1}); got != 0 {
		t.Fatalf("scan break = %d, want 0", got)
	}
	if got := scan([]int{0}); got != 0 {
		t.Fatalf("scan continue = %d, want 0", got)
	}
	if got := scan([]int{1}); got != 1 {
		t.Fatalf("scan exhaust = %d, want 1", got)
	}

	empty := make(chan int, 1)
	if got, want := rich(true, []int{9}, []int{}, empty), []int{9, 1, -1}; !slices.Equal(got, want) {
		t.Fatalf("rich case A = %v, want %v", got, want)
	}

	full := make(chan int, 1)
	full <- 0
	if got, want := rich(false, []int{1, 2, 3}, 7, full), []int{2, 3, 0, 1, 2, -1}; !slices.Equal(got, want) {
		t.Fatalf("rich case B = %v, want %v", got, want)
	}
	if got, want := rich(false, nil, []int{}, nil), []int{2, 3, -1}; !slices.Equal(got, want) {
		t.Fatalf("rich case C = %v, want %v", got, want)
	}
}
`,
	}
	root, inst := instrumentFixture(t, files)
	hitsPath := hitPaths(t)
	runInstrumented(t, root, inst, hitsPath)
	observed := readHitsOrFatal(t, hitsPath)
	if err := Verify(inst.Inventory, observed); err != nil {
		t.Fatalf("Verify rejected rich syntax overlay: %v", err)
	}
}

func instrumentCoverageInstrumenter() *instrumenter {
	return &instrumenter{
		fset:  token.NewFileSet(),
		pkg:   "sample",
		file:  "sample.go",
		seen:  make(map[string]int),
		names: make(map[string]struct{}),
	}
}

type instrumentCoverageUnsupportedExpr struct{ ast.Expr }

func instrumentCoverageLit(kind token.Token, value string) *ast.BasicLit {
	return &ast.BasicLit{Kind: kind, Value: value}
}

func TestInstrumentCoverageDirectNegatives(t *testing.T) {
	cases := []struct {
		name string
		run  func(t *testing.T)
	}{
		{"range statement without body", func(t *testing.T) {
			in := instrumentCoverageInstrumenter()
			_, err := in.rangeStmt(&ast.RangeStmt{}, nil)
			if err == nil || err.Error() != "range statement has no body" {
				t.Fatalf("rangeStmt error = %v, want range statement has no body", err)
			}
		}},
		{"switch statement rejects malformed clause before rewriting", func(t *testing.T) {
			in := instrumentCoverageInstrumenter()
			_, err := in.stmt(&ast.SwitchStmt{Body: &ast.BlockStmt{List: []ast.Stmt{&ast.BadStmt{}}}})
			if err == nil || !strings.Contains(err.Error(), "unsupported switch clause") {
				t.Fatalf("stmt error = %v, want unsupported switch clause", err)
			}
		}},
		{"if statement rejects malformed else before rewriting", func(t *testing.T) {
			in := instrumentCoverageInstrumenter()
			_, err := in.stmt(&ast.IfStmt{Body: &ast.BlockStmt{}, Else: &ast.BadStmt{}})
			if err == nil || !strings.Contains(err.Error(), "unsupported else statement") {
				t.Fatalf("stmt error = %v, want unsupported else statement", err)
			}
		}},
		{"single rejects multi-statement range", func(t *testing.T) {
			in := instrumentCoverageInstrumenter()
			_, err := in.single(&ast.RangeStmt{Body: &ast.BlockStmt{}})
			want := "covergate: statement expanded to 2 statements where one was required"
			if err == nil || err.Error() != want {
				t.Fatalf("single error = %v, want %q", err, want)
			}
		}},
		{"unsupported expression node", func(t *testing.T) {
			in := instrumentCoverageInstrumenter()
			_, err := in.expr(&instrumentCoverageUnsupportedExpr{})
			if err == nil || !strings.Contains(err.Error(), "unsupported expression") {
				t.Fatalf("expr error = %v, want unsupported expression", err)
			}
		}},
		{"collectLabelRefs ignores malformed bodies", func(t *testing.T) {
			if refs := collectLabelRefs(nil); len(refs) != 0 {
				t.Fatalf("collectLabelRefs(nil) = %#v, want empty", refs)
			}
			body := &ast.BlockStmt{List: []ast.Stmt{
				&ast.SwitchStmt{Body: &ast.BlockStmt{List: []ast.Stmt{&ast.CaseClause{Body: []ast.Stmt{&ast.BranchStmt{Tok: token.BREAK, Label: ast.NewIdent("B")}}}}}},
				&ast.SwitchStmt{},
				&ast.SwitchStmt{Body: &ast.BlockStmt{List: []ast.Stmt{&ast.BadStmt{}}}},
				&ast.TypeSwitchStmt{Body: &ast.BlockStmt{List: []ast.Stmt{&ast.CaseClause{Body: []ast.Stmt{&ast.BranchStmt{Tok: token.CONTINUE, Label: ast.NewIdent("C")}}}}}},
				&ast.TypeSwitchStmt{},
				&ast.TypeSwitchStmt{Body: &ast.BlockStmt{List: []ast.Stmt{&ast.BadStmt{}}}},
				&ast.SelectStmt{Body: &ast.BlockStmt{List: []ast.Stmt{&ast.CommClause{Body: []ast.Stmt{&ast.BranchStmt{Tok: token.GOTO, Label: ast.NewIdent("G")}}}}}},
				&ast.SelectStmt{},
				&ast.SelectStmt{Body: &ast.BlockStmt{List: []ast.Stmt{&ast.BadStmt{}}}},
				&ast.BranchStmt{Tok: token.FALLTHROUGH, Label: ast.NewIdent("ignored")},
			}}
			refs := collectLabelRefs(body)
			if refs["B"].breaks != 1 || refs["C"].continues != 1 || refs["G"].gotos != 1 {
				t.Fatalf("collectLabelRefs = %#v, want B:break C:continue G:goto", refs)
			}
			if ignored := refs["ignored"]; ignored.breaks != 0 || ignored.continues != 0 || ignored.gotos != 0 {
				t.Fatalf("fallthrough label refs = %#v, want zero counts", ignored)
			}
		}},
		{"comment spans accept non-value var specs", func(t *testing.T) {
			file := &ast.File{Decls: []ast.Decl{
				&ast.FuncDecl{},
				&ast.GenDecl{Tok: token.VAR, Specs: []ast.Spec{&ast.ImportSpec{}, &ast.ValueSpec{Values: []ast.Expr{nil}}}},
				&ast.GenDecl{Tok: token.CONST, Specs: []ast.Spec{&ast.ValueSpec{}}},
			}}
			spans := instrumentedCommentSpans(file)
			if len(spans) != 0 {
				t.Fatalf("instrumentedCommentSpans = %v, want no spans", spans)
			}
		}},
		{"constant evaluation boundaries", func(t *testing.T) {
			if value, ok := constantValue(instrumentCoverageLit(token.INT, "0x")); ok || value != nil {
				t.Fatalf("invalid literal = %v, %v, want nil, false", value, ok)
			}
			if value, ok := constantValue(&ast.ParenExpr{X: ast.NewIdent("true")}); !ok || !constant.BoolVal(value) {
				t.Fatalf("parenthesized true = %v, %v, want true", value, ok)
			}
			if _, ok := constantValue(&ast.UnaryExpr{Op: token.NOT, X: ast.NewIdent("x")}); ok {
				t.Fatal("unary of a dynamic operand reported a constant")
			}
			sum := &ast.BinaryExpr{X: instrumentCoverageLit(token.INT, "2"), Op: token.ADD, Y: instrumentCoverageLit(token.INT, "3")}
			if value, ok := constantValue(sum); !ok || value.ExactString() != "5" {
				t.Fatalf("2 + 3 = %v, %v, want 5", value, ok)
			}
			if _, ok := constantBinary(&ast.BinaryExpr{X: instrumentCoverageLit(token.INT, "1"), Op: token.SHL, Y: instrumentCoverageLit(token.INT, "2")}); ok {
				t.Fatal("unsupported binary operator reported a constant")
			}
			if _, ok := constantBinary(&ast.BinaryExpr{X: instrumentCoverageLit(token.STRING, strconv.Quote("a")), Op: token.REM, Y: instrumentCoverageLit(token.STRING, strconv.Quote("b"))}); ok {
				t.Fatal("invalid constant binary operation did not fail closed")
			}
			if _, ok := constantUnary(token.XOR, constant.MakeFloat64(1.5)); ok {
				t.Fatal("invalid constant unary operation did not fail closed")
			}
			if !constantComparable(constant.MakeInt64(1), constant.MakeFloat64(2)) || constantComparable(constant.MakeInt64(1), constant.MakeString("x")) {
				t.Fatal("constantComparable numeric/mixed result = unexpected")
			}
			if equal, ok := constantEqual(constant.MakeUnknown(), constant.MakeBool(true)); ok || equal {
				t.Fatal("constantEqual accepted an unknown value")
			}
			if equal, ok := constantEqual(constant.MakeInt64(1), constant.MakeFloat64(1)); !ok || !equal {
				t.Fatal("constantEqual rejected equal numeric values")
			}
			if value, ok := constantBoolValue(&ast.BinaryExpr{X: ast.NewIdent("false"), Op: token.LAND, Y: ast.NewIdent("x")}); !ok || value {
				t.Fatalf("false && dynamic = %v, %v, want false, true", value, ok)
			}
			if value, ok := constantBoolValue(&ast.BinaryExpr{X: ast.NewIdent("true"), Op: token.LOR, Y: ast.NewIdent("x")}); !ok || !value {
				t.Fatalf("true || dynamic = %v, %v, want true, true", value, ok)
			}
		}},
		{"instrument rejects empty work directory", func(t *testing.T) {
			root := fixtureModule(t)
			source := writeTestFile(t, root, "sample.go", instrumentCoverageDecisionSource)
			_, err := Instrument([]string{source}, "  ")
			if err == nil || err.Error() != "covergate: instrument requires a work directory" {
				t.Fatalf("Instrument error = %v, want a work-directory error", err)
			}
		}},
		{"instrument rejects a file work directory", func(t *testing.T) {
			root := fixtureModule(t)
			source := writeTestFile(t, root, "sample.go", instrumentCoverageDecisionSource)
			blocked := writeTestFile(t, root, "workdir", "not a directory")
			_, err := Instrument([]string{source}, blocked)
			if err == nil || !strings.Contains(err.Error(), "create work directory") {
				t.Fatalf("Instrument error = %v, want a create-work-directory error", err)
			}
		}},
		{"instrument rejects mixed packages in one directory", func(t *testing.T) {
			root := fixtureModule(t)
			first := writeTestFile(t, root, "first.go", "package first\n\nfunc F(flag bool) {\n\tif flag {\n\t}\n}\n")
			second := writeTestFile(t, root, "second.go", "package second\n\nfunc G(flag bool) {\n\tif flag {\n\t}\n}\n")
			_, err := Instrument([]string{first, second}, t.TempDir())
			if err == nil || !strings.Contains(err.Error(), "contains packages") {
				t.Fatalf("Instrument error = %v, want a mixed-package error", err)
			}
		}},
		{"instrument refuses to shadow a runtime file", func(t *testing.T) {
			root := fixtureModule(t)
			source := writeTestFile(t, root, "sample.go", instrumentCoverageDecisionSource)
			writeTestFile(t, root, "zz_covergate_runtime_overlay.go", "package sample\n")
			_, err := Instrument([]string{source}, t.TempDir())
			if err == nil || !strings.Contains(err.Error(), "refusing to shadow") {
				t.Fatalf("Instrument error = %v, want a shadow-refusal error", err)
			}
		}},
		{"instrument reports instrumented write conflict", func(t *testing.T) {
			root := fixtureModule(t)
			source := writeTestFile(t, root, "sample.go", instrumentCoverageDecisionSource)
			work := t.TempDir()
			if err := os.Mkdir(filepath.Join(work, "instrumented-000.go"), 0o755); err != nil {
				t.Fatal(err)
			}
			_, err := Instrument([]string{source}, work)
			if err == nil || !strings.Contains(err.Error(), "write instrumented") {
				t.Fatalf("Instrument error = %v, want an instrumented-write error", err)
			}
		}},
		{"instrument reports overlay write conflict", func(t *testing.T) {
			root := fixtureModule(t)
			source := writeTestFile(t, root, "sample.go", instrumentCoverageDecisionSource)
			work := t.TempDir()
			if err := os.Mkdir(filepath.Join(work, "overlay.json"), 0o755); err != nil {
				t.Fatal(err)
			}
			_, err := Instrument([]string{source}, work)
			if err == nil || !strings.Contains(err.Error(), "write overlay") {
				t.Fatalf("Instrument error = %v, want an overlay-write error", err)
			}
		}},
		{"instrument fails closed on decisions in value-spec types", func(t *testing.T) {
			root := fixtureModule(t)
			source := writeTestFile(t, root, "gap.go", "package sample\n\nvar bad [true && false]int\n")
			_, err := Instrument([]string{source}, t.TempDir())
			if err == nil || !strings.Contains(err.Error(), "was not instrumented") {
				t.Fatalf("Instrument error = %v, want an inventory outcome that was not instrumented", err)
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, tc.run)
	}
}

type instrumentCoverageUnsupportedStmt struct{ ast.Stmt }

func instrumentCoverageBlock(list ...ast.Stmt) *ast.BlockStmt {
	return &ast.BlockStmt{List: list}
}

func instrumentCoverageAssertError(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil {
		t.Fatalf("no error, want %q", want)
	}
	if err.Error() != want {
		t.Fatalf("error = %q, want %q", err, want)
	}
}

func instrumentCoverageAssertContains(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil {
		t.Fatalf("no error, want error containing %q", want)
	}
	if !strings.Contains(err.Error(), want) {
		t.Fatalf("error = %q, want it to contain %q", err, want)
	}
}

func TestInstrumentCoverageStatementBoundaryErrors(t *testing.T) {
	badBody := func(child ast.Stmt) *ast.BlockStmt { return instrumentCoverageBlock(child) }
	cases := []struct {
		name string
		stmt ast.Stmt
		want string
	}{
		{"block propagates child error", badBody(&ast.BadStmt{}), "bad statement"},
		{"if init error", &ast.IfStmt{Init: &ast.BadStmt{}, Cond: ast.NewIdent("x"), Body: instrumentCoverageBlock()}, "bad statement"},
		{"if condition error", &ast.IfStmt{Cond: &ast.BadExpr{}, Body: instrumentCoverageBlock()}, "bad expression"},
		{"if body missing", &ast.IfStmt{Cond: ast.NewIdent("x")}, "if statement has no body"},
		{"if body error", &ast.IfStmt{Cond: ast.NewIdent("x"), Body: badBody(&ast.BadStmt{})}, "bad statement"},
		{"if else block error", &ast.IfStmt{Cond: ast.NewIdent("x"), Body: instrumentCoverageBlock(), Else: badBody(&ast.BadStmt{})}, "bad statement"},
		{"if else-if error", &ast.IfStmt{Cond: ast.NewIdent("x"), Body: instrumentCoverageBlock(), Else: &ast.IfStmt{Cond: ast.NewIdent("y")}}, "if statement has no body"},
		{"if unsupported else", &ast.IfStmt{Cond: ast.NewIdent("x"), Body: instrumentCoverageBlock(), Else: &ast.BadStmt{}}, "unsupported else statement *ast.BadStmt"},
		{"for init error", &ast.ForStmt{Init: &ast.BadStmt{}, Body: instrumentCoverageBlock()}, "bad statement"},
		{"for post error", &ast.ForStmt{Post: &ast.BadStmt{}, Body: instrumentCoverageBlock()}, "bad statement"},
		{"for condition error", &ast.ForStmt{Cond: &ast.BadExpr{}, Body: instrumentCoverageBlock()}, "bad expression"},
		{"for body missing", &ast.ForStmt{Cond: ast.NewIdent("x")}, "for statement has no body"},
		{"for body error", &ast.ForStmt{Cond: ast.NewIdent("x"), Body: badBody(&ast.BadStmt{})}, "bad statement"},
		{"switch init error", &ast.SwitchStmt{Init: &ast.BadStmt{}, Body: instrumentCoverageBlock()}, "bad statement"},
		{"switch tag error", &ast.SwitchStmt{Tag: &ast.BadExpr{}, Body: instrumentCoverageBlock()}, "bad expression"},
		{"switch body missing", &ast.SwitchStmt{Tag: ast.NewIdent("x")}, "switch statement has no body"},
		{"switch clause error", &ast.SwitchStmt{Body: badBody(&ast.BadStmt{})}, "unsupported switch clause *ast.BadStmt"},
		{"type switch init error", &ast.TypeSwitchStmt{Init: &ast.BadStmt{}, Body: instrumentCoverageBlock()}, "bad statement"},
		{"type switch assign error", &ast.TypeSwitchStmt{Assign: &ast.BadStmt{}, Body: instrumentCoverageBlock()}, "bad statement"},
		{"type switch body missing", &ast.TypeSwitchStmt{}, "type switch statement has no body"},
		{"type switch clause error", &ast.TypeSwitchStmt{Body: badBody(&ast.BadStmt{})}, "unsupported switch clause *ast.BadStmt"},
		{"select body missing", &ast.SelectStmt{}, "select statement has no body"},
		{"select has no alternatives", &ast.SelectStmt{Body: instrumentCoverageBlock()}, "select statement has no alternatives"},
		{"select clause error", &ast.SelectStmt{Body: badBody(&ast.BadStmt{})}, "unsupported select clause *ast.BadStmt"},
		{"select comm error", &ast.SelectStmt{Body: instrumentCoverageBlock(&ast.CommClause{Comm: &ast.BadStmt{}})}, "bad statement"},
		{"select clause body error", &ast.SelectStmt{Body: instrumentCoverageBlock(&ast.CommClause{Body: instrumentCoverageBlock(&ast.BadStmt{}).List})}, "bad statement"},
		{"labeled range body missing", &ast.LabeledStmt{Label: ast.NewIdent("L"), Stmt: &ast.RangeStmt{}}, "range statement has no body"},
		{"labeled range outside function", &ast.LabeledStmt{Label: ast.NewIdent("L"), Stmt: &ast.RangeStmt{X: ast.NewIdent("xs"), Body: instrumentCoverageBlock()}}, "labeled statement outside a function body"},
		{"labeled child error", &ast.LabeledStmt{Label: ast.NewIdent("L"), Stmt: &ast.BadStmt{}}, "bad statement"},
		{"return result error", &ast.ReturnStmt{Results: []ast.Expr{&ast.BadExpr{}}}, "bad expression"},
		{"assign lhs error", &ast.AssignStmt{Lhs: []ast.Expr{&ast.BadExpr{}}, Rhs: []ast.Expr{ast.NewIdent("x")}}, "bad expression"},
		{"assign rhs error", &ast.AssignStmt{Lhs: []ast.Expr{ast.NewIdent("x")}, Rhs: []ast.Expr{&ast.BadExpr{}}}, "bad expression"},
		{"expression statement error", &ast.ExprStmt{X: &ast.BadExpr{}}, "bad expression"},
		{"inc-dec error", &ast.IncDecStmt{X: &ast.BadExpr{}}, "bad expression"},
		{"send channel error", &ast.SendStmt{Chan: &ast.BadExpr{}, Value: ast.NewIdent("v")}, "bad expression"},
		{"send value error", &ast.SendStmt{Chan: ast.NewIdent("ch"), Value: &ast.BadExpr{}}, "bad expression"},
		{"go expression error", &ast.GoStmt{Call: &ast.CallExpr{Fun: &ast.BadExpr{}}}, "bad expression"},
		{"defer expression error", &ast.DeferStmt{Call: &ast.CallExpr{Fun: &ast.BadExpr{}}}, "bad expression"},
		{"declaration statement non-gen", &ast.DeclStmt{Decl: &ast.FuncDecl{}}, "unsupported declaration statement *ast.FuncDecl"},
		{"declaration statement var error", &ast.DeclStmt{Decl: &ast.GenDecl{Tok: token.VAR, Specs: []ast.Spec{&ast.ValueSpec{Values: []ast.Expr{&ast.BadExpr{}}}}}}, "bad expression"},
		{"unsupported statement", &instrumentCoverageUnsupportedStmt{}, "unsupported statement *covergate.instrumentCoverageUnsupportedStmt"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := instrumentCoverageInstrumenter()
			_, err := in.stmt(tc.stmt)
			instrumentCoverageAssertError(t, err, tc.want)
		})
	}
}

func TestInstrumentCoverageExpressionBoundaryErrors(t *testing.T) {
	cases := []struct {
		name string
		expr ast.Expr
	}{
		{"parenthesized child", &ast.ParenExpr{X: &ast.BadExpr{}}},
		{"call function", &ast.CallExpr{Fun: &ast.BadExpr{}}},
		{"call argument", &ast.CallExpr{Fun: ast.NewIdent("f"), Args: []ast.Expr{&ast.BadExpr{}}}},
		{"selector operand", &ast.SelectorExpr{X: &ast.BadExpr{}, Sel: ast.NewIdent("s")}},
		{"index operand", &ast.IndexExpr{X: &ast.BadExpr{}, Index: ast.NewIdent("i")}},
		{"index argument", &ast.IndexExpr{X: ast.NewIdent("xs"), Index: &ast.BadExpr{}}},
		{"index list operand", &ast.IndexListExpr{X: &ast.BadExpr{}, Indices: []ast.Expr{ast.NewIdent("A")}}},
		{"index list argument", &ast.IndexListExpr{X: ast.NewIdent("g"), Indices: []ast.Expr{ast.NewIdent("A"), &ast.BadExpr{}}}},
		{"slice operand", &ast.SliceExpr{X: &ast.BadExpr{}}},
		{"slice low bound", &ast.SliceExpr{X: ast.NewIdent("xs"), Low: &ast.BadExpr{}}},
		{"type assertion operand", &ast.TypeAssertExpr{X: &ast.BadExpr{}}},
		{"star operand", &ast.StarExpr{X: &ast.BadExpr{}}},
		{"unary operand", &ast.UnaryExpr{Op: token.SUB, X: &ast.BadExpr{}}},
		{"composite element", &ast.CompositeLit{Elts: []ast.Expr{&ast.BadExpr{}}}},
		{"key-value key", &ast.KeyValueExpr{Key: &ast.BadExpr{}, Value: ast.NewIdent("v")}},
		{"key-value value", &ast.KeyValueExpr{Key: ast.NewIdent("k"), Value: &ast.BadExpr{}}},
		{"ellipsis element", &ast.Ellipsis{Elt: &ast.BadExpr{}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := instrumentCoverageInstrumenter()
			_, err := in.expr(tc.expr)
			instrumentCoverageAssertError(t, err, "bad expression")
		})
	}
}

func TestInstrumentCoverageBinaryBoundaryErrors(t *testing.T) {
	cases := []struct {
		name     string
		expr     *ast.BinaryExpr
		contains string
	}{
		{"non-logical left", &ast.BinaryExpr{X: &ast.BadExpr{}, Op: token.ADD, Y: ast.NewIdent("y")}, "bad expression"},
		{"non-logical right", &ast.BinaryExpr{X: ast.NewIdent("x"), Op: token.ADD, Y: &ast.BadExpr{}}, "bad expression"},
		{"constant or left", &ast.BinaryExpr{X: ast.NewIdent("true"), Op: token.LOR, Y: ast.NewIdent("x")}, "constant short-circuit left operand (true)"},
		{"constant and left", &ast.BinaryExpr{X: ast.NewIdent("false"), Op: token.LAND, Y: ast.NewIdent("x")}, "constant short-circuit left operand (false)"},
		{"short-circuit left child", &ast.BinaryExpr{X: &ast.UnaryExpr{Op: token.SUB, X: &ast.BadExpr{}}, Op: token.LAND, Y: ast.NewIdent("y")}, "bad expression"},
		{"short-circuit right child", &ast.BinaryExpr{X: ast.NewIdent("x"), Op: token.LAND, Y: &ast.BadExpr{}}, "bad expression"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := instrumentCoverageInstrumenter()
			_, err := in.binary(tc.expr)
			if tc.name == "non-logical left" || tc.name == "non-logical right" || strings.HasPrefix(tc.name, "short-circuit") {
				instrumentCoverageAssertError(t, err, tc.contains)
				return
			}
			instrumentCoverageAssertContains(t, err, tc.contains)
		})
	}
}

func TestInstrumentCoverageClauseBoundaryErrors(t *testing.T) {
	cases := []struct {
		name  string
		list  []ast.Stmt
		owner ast.Node
		want  string
	}{
		{"non-case clause", []ast.Stmt{&ast.BadStmt{}}, &ast.SwitchStmt{}, "unsupported switch clause *ast.BadStmt"},
		{"case expression", []ast.Stmt{&ast.CaseClause{List: []ast.Expr{&ast.BadExpr{}}}}, &ast.SwitchStmt{}, "bad expression"},
		{"case body", []ast.Stmt{&ast.CaseClause{Body: []ast.Stmt{&ast.BadStmt{}}}}, &ast.SwitchStmt{}, "bad statement"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := instrumentCoverageInstrumenter()
			_, err := in.clauses(tc.list, tc.owner)
			instrumentCoverageAssertError(t, err, tc.want)
		})
	}
}

func TestInstrumentCoverageRangeBoundaryErrors(t *testing.T) {
	cases := []struct {
		name string
		r    *ast.RangeStmt
		want string
	}{
		{"target expression", &ast.RangeStmt{X: &ast.BadExpr{}, Body: instrumentCoverageBlock()}, "bad expression"},
		{"body statement", &ast.RangeStmt{X: ast.NewIdent("xs"), Body: instrumentCoverageBlock(&ast.BadStmt{})}, "bad statement"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := instrumentCoverageInstrumenter()
			_, err := in.rangeStmt(tc.r, nil)
			instrumentCoverageAssertError(t, err, tc.want)
		})
	}
}

func TestInstrumentCoverageRangeBreakValidationAtFirstBoundary(t *testing.T) {
	badIf := func() ast.Stmt {
		return &ast.IfStmt{Body: instrumentCoverageBlock(), Else: &ast.BadStmt{}}
	}
	cases := []struct {
		name string
		stmt ast.Stmt
		want string
	}{
		{"block child", instrumentCoverageBlock(badIf()), "unsupported else statement *ast.BadStmt"},
		{"if body", &ast.IfStmt{Body: instrumentCoverageBlock(badIf())}, "unsupported else statement *ast.BadStmt"},
		{"if else block", &ast.IfStmt{Body: instrumentCoverageBlock(), Else: instrumentCoverageBlock(badIf())}, "unsupported else statement *ast.BadStmt"},
		{"if else-if", &ast.IfStmt{Body: instrumentCoverageBlock(), Else: badIf()}, "unsupported else statement *ast.BadStmt"},
		{"for body", &ast.ForStmt{Body: instrumentCoverageBlock(badIf())}, "unsupported else statement *ast.BadStmt"},
		{"range body", &ast.RangeStmt{Body: instrumentCoverageBlock(badIf())}, "unsupported else statement *ast.BadStmt"},
		{"switch clause body", &ast.SwitchStmt{Body: instrumentCoverageBlock(&ast.CaseClause{Body: []ast.Stmt{badIf()}})}, "unsupported else statement *ast.BadStmt"},
		{"type switch clause", &ast.TypeSwitchStmt{Body: instrumentCoverageBlock(&ast.BadStmt{})}, "unsupported switch clause *ast.BadStmt"},
		{"type switch clause body", &ast.TypeSwitchStmt{Body: instrumentCoverageBlock(&ast.CaseClause{Body: []ast.Stmt{badIf()}})}, "unsupported else statement *ast.BadStmt"},
		{"select clause", &ast.SelectStmt{Body: instrumentCoverageBlock(&ast.BadStmt{})}, "unsupported select clause *ast.BadStmt"},
		{"select clause body", &ast.SelectStmt{Body: instrumentCoverageBlock(&ast.CommClause{Body: []ast.Stmt{badIf()}})}, "unsupported else statement *ast.BadStmt"},
		{"labeled child", &ast.LabeledStmt{Label: ast.NewIdent("L"), Stmt: badIf()}, "unsupported else statement *ast.BadStmt"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := instrumentCoverageInstrumenter()
			_, err := in.stmt(tc.stmt)
			instrumentCoverageAssertError(t, err, tc.want)
		})
	}
}

func TestInstrumentCoverageRewriteRangeBreakShapes(t *testing.T) {
	t.Run("empty and container shapes", func(t *testing.T) {
		in := instrumentCoverageInstrumenter()
		stmts := []ast.Stmt{
			instrumentCoverageBlock(&ast.EmptyStmt{}),
			&ast.IfStmt{Body: instrumentCoverageBlock()},
			&ast.ForStmt{Body: instrumentCoverageBlock()},
			&ast.RangeStmt{Body: instrumentCoverageBlock()},
			&ast.SwitchStmt{},
			&ast.SwitchStmt{Body: instrumentCoverageBlock()},
			&ast.SwitchStmt{Body: instrumentCoverageBlock(&ast.CaseClause{Body: instrumentCoverageBlock().List})},
			&ast.TypeSwitchStmt{},
			&ast.TypeSwitchStmt{Body: instrumentCoverageBlock()},
			&ast.TypeSwitchStmt{Body: instrumentCoverageBlock(&ast.CaseClause{Body: instrumentCoverageBlock().List})},
			&ast.SelectStmt{},
			&ast.SelectStmt{Body: instrumentCoverageBlock(&ast.CommClause{})},
			&ast.IfStmt{Body: instrumentCoverageBlock(), Else: &ast.IfStmt{Body: instrumentCoverageBlock()}},
		}
		if _, count := in.rewriteRangeBreaks(stmts, nil, "exit"); count != 0 {
			t.Fatalf("rewriteRangeBreaks = count %d, want no rewrite", count)
		}
	})

	t.Run("labeled target break", func(t *testing.T) {
		in := instrumentCoverageInstrumenter()
		branch := &ast.BranchStmt{Tok: token.BREAK, Label: ast.NewIdent("L")}
		stmts := []ast.Stmt{&ast.LabeledStmt{Label: ast.NewIdent("L"), Stmt: branch}}
		out, count := in.rewriteRangeBreaks(stmts, []string{"L"}, "exit")
		if count != 1 || len(out) != 1 {
			t.Fatalf("rewriteRangeBreaks = count %d, len %d", count, len(out))
		}
		if branch.Tok != token.GOTO || branch.Label == nil || branch.Label.Name != "exit" {
			t.Fatalf("branch = %v %v, want goto exit", branch.Tok, branch.Label)
		}
	})
}

func TestInstrumentCoverageAcceptedASTShapes(t *testing.T) {
	t.Run("ellipsis with element", func(t *testing.T) {
		in := instrumentCoverageInstrumenter()
		ellipsis := &ast.Ellipsis{Elt: ast.NewIdent("int")}
		out, err := in.expr(ellipsis)
		if err != nil || out != ellipsis {
			t.Fatalf("expr(ellipsis) = %T, err %v, want the same node and no error", out, err)
		}
	})

	t.Run("ellipsis without element", func(t *testing.T) {
		in := instrumentCoverageInstrumenter()
		ellipsis := &ast.Ellipsis{}
		out, err := in.expr(ellipsis)
		if err != nil || out != ellipsis {
			t.Fatalf("expr(empty ellipsis) = %T, err %v, want the same node and no error", out, err)
		}
	})

	t.Run("generic index list", func(t *testing.T) {
		in := instrumentCoverageInstrumenter()
		expr := &ast.IndexListExpr{X: ast.NewIdent("pair"), Indices: []ast.Expr{ast.NewIdent("int"), ast.NewIdent("string")}}
		out, err := in.expr(expr)
		if err != nil || out != expr {
			t.Fatalf("expr(index list) = %T, err %v, want the same node and no error", out, err)
		}
	})

	t.Run("nested labeled non-range statement", func(t *testing.T) {
		in := instrumentCoverageInstrumenter()
		stmt := &ast.LabeledStmt{
			Label: ast.NewIdent("Outer"),
			Stmt:  &ast.LabeledStmt{Label: ast.NewIdent("Inner"), Stmt: &ast.EmptyStmt{}},
		}
		out, err := in.stmt(stmt)
		if err != nil || len(out) != 1 {
			t.Fatalf("stmt(nested labels) = %d statements, err %v, want one statement and no error", len(out), err)
		}
		if inner, ok := out[0].(*ast.LabeledStmt); !ok || inner.Label.Name != "Outer" {
			t.Fatalf("stmt(nested labels) = %T, want the outer label", out[0])
		}
	})
}

func TestInstrumentCoverageDeclarationBoundaryErrors(t *testing.T) {
	t.Run("var spec is not a value spec", func(t *testing.T) {
		in := instrumentCoverageInstrumenter()
		err := in.genDecl(&ast.GenDecl{Tok: token.VAR, Specs: []ast.Spec{&ast.ImportSpec{}}})
		instrumentCoverageAssertError(t, err, "unsupported var spec *ast.ImportSpec")
	})

	t.Run("var value error", func(t *testing.T) {
		in := instrumentCoverageInstrumenter()
		err := in.genDecl(&ast.GenDecl{Tok: token.VAR, Specs: []ast.Spec{&ast.ValueSpec{Values: []ast.Expr{&ast.BadExpr{}}}}})
		instrumentCoverageAssertError(t, err, "bad expression")
	})

	t.Run("single child error", func(t *testing.T) {
		in := instrumentCoverageInstrumenter()
		_, err := in.single(&ast.BadStmt{})
		instrumentCoverageAssertError(t, err, "bad statement")
	})

	t.Run("function literal body error", func(t *testing.T) {
		in := instrumentCoverageInstrumenter()
		lit := &ast.FuncLit{Type: &ast.FuncType{Params: &ast.FieldList{}}, Body: instrumentCoverageBlock(&ast.BadStmt{})}
		_, err := in.expr(lit)
		instrumentCoverageAssertError(t, err, "bad statement")
	})

	t.Run("import without path", func(t *testing.T) {
		if err := rejectCgo(&ast.File{Imports: []*ast.ImportSpec{{}}}); err != nil {
			t.Fatalf("rejectCgo(pathless import) = %v, want nil", err)
		}
	})
}

func TestInstrumentCoverageFreshNameSkipsExisting(t *testing.T) {
	in := instrumentCoverageInstrumenter()
	in.names["covergateRangeExit0"] = struct{}{}
	in.names["covergateRangeExit1"] = struct{}{}
	if got := in.freshName("covergateRangeExit"); got != "covergateRangeExit2" {
		t.Fatalf("freshName = %q, want covergateRangeExit2", got)
	}
}

func TestInstrumentCoverageConstantBoundaries(t *testing.T) {
	t.Run("literal kinds", func(t *testing.T) {
		cases := []struct {
			kind  token.Token
			value string
			want  constant.Kind
		}{
			{token.INT, "42", constant.Int},
			{token.FLOAT, "1.25", constant.Float},
			{token.IMAG, "2i", constant.Complex},
			{token.CHAR, "'a'", constant.Int},
			{token.STRING, strconv.Quote("hi"), constant.String},
		}
		for _, tc := range cases {
			value, ok := constantValue(instrumentCoverageLit(tc.kind, tc.value))
			if !ok || value.Kind() != tc.want {
				t.Fatalf("constantValue(%v %q) = %v, %v, want kind %v", tc.kind, tc.value, value, ok, tc.want)
			}
		}
	})

	t.Run("unrecognized identifier", func(t *testing.T) {
		if value, ok := constantValue(ast.NewIdent("notAConstant")); ok || value != nil {
			t.Fatalf("constantValue(identifier) = %v, %v, want nil, false", value, ok)
		}
	})

	t.Run("unary expression value", func(t *testing.T) {
		expr := &ast.UnaryExpr{Op: token.SUB, X: instrumentCoverageLit(token.INT, "2")}
		value, ok := constantValue(expr)
		if !ok || value.ExactString() != "-2" {
			t.Fatalf("constantValue(-2) = %v, %v, want -2", value, ok)
		}
	})

	t.Run("unary operations", func(t *testing.T) {
		cases := []struct {
			op   token.Token
			in   constant.Value
			want string
		}{
			{token.ADD, constant.MakeInt64(2), "2"},
			{token.SUB, constant.MakeInt64(2), "-2"},
			{token.XOR, constant.MakeInt64(2), "-3"},
			{token.NOT, constant.MakeBool(true), "false"},
		}
		for _, tc := range cases {
			value, ok := constantUnary(tc.op, tc.in)
			if !ok || value.ExactString() != tc.want {
				t.Fatalf("constantUnary(%v) = %v, %v, want %s", tc.op, value, ok, tc.want)
			}
		}
		if _, ok := constantUnary(token.NOT, constant.MakeInt64(1)); ok {
			t.Fatal("constantUnary(NOT, int) reported a constant")
		}
		if _, ok := constantUnary(token.MUL, constant.MakeInt64(1)); ok {
			t.Fatal("constantUnary(MUL) reported a constant")
		}
		if _, ok := constantUnary(token.ADD, constant.MakeString("x")); ok {
			t.Fatal("constantUnary(ADD, string) reported a constant")
		}
	})

	t.Run("binary operations", func(t *testing.T) {
		if value, ok := constantBinary(&ast.BinaryExpr{X: ast.NewIdent("true"), Op: token.LAND, Y: ast.NewIdent("true")}); !ok || !constant.BoolVal(value) {
			t.Fatalf("true && true = %v, %v, want true", value, ok)
		}
		if value, ok := constantBinary(&ast.BinaryExpr{X: ast.NewIdent("false"), Op: token.LOR, Y: ast.NewIdent("false")}); !ok || constant.BoolVal(value) {
			t.Fatalf("false || false = %v, %v, want false", value, ok)
		}
		if value, ok := constantBinary(&ast.BinaryExpr{X: ast.NewIdent("false"), Op: token.LAND, Y: ast.NewIdent("true")}); !ok || constant.BoolVal(value) {
			t.Fatalf("false && true = %v, %v, want false", value, ok)
		}
		if value, ok := constantBinary(&ast.BinaryExpr{X: ast.NewIdent("true"), Op: token.LOR, Y: ast.NewIdent("false")}); !ok || !constant.BoolVal(value) {
			t.Fatalf("true || false = %v, %v, want true", value, ok)
		}
		if _, ok := constantBinary(&ast.BinaryExpr{X: instrumentCoverageLit(token.INT, "1"), Op: token.LAND, Y: ast.NewIdent("true")}); ok {
			t.Fatal("constantBinary(1 && true) reported a constant")
		}
		cases := []struct {
			op   token.Token
			want string
		}{
			{token.ADD, "6"},
			{token.SUB, "2"},
			{token.MUL, "8"},
			{token.QUO, "2"},
			{token.REM, "0"},
			{token.AND, "0"},
			{token.OR, "6"},
			{token.XOR, "6"},
			{token.AND_NOT, "4"},
		}
		for _, tc := range cases {
			value, ok := constantBinary(&ast.BinaryExpr{X: instrumentCoverageLit(token.INT, "4"), Op: tc.op, Y: instrumentCoverageLit(token.INT, "2")})
			if !ok || value.ExactString() != tc.want {
				t.Fatalf("4 %v 2 = %v, %v, want %s", tc.op, value, ok, tc.want)
			}
		}
	})

	t.Run("comparisons", func(t *testing.T) {
		cases := []struct {
			op    token.Token
			left  ast.Expr
			right ast.Expr
			want  bool
		}{
			{token.EQL, instrumentCoverageLit(token.INT, "2"), instrumentCoverageLit(token.INT, "2"), true},
			{token.NEQ, instrumentCoverageLit(token.INT, "2"), instrumentCoverageLit(token.INT, "3"), true},
			{token.LSS, instrumentCoverageLit(token.INT, "1"), instrumentCoverageLit(token.FLOAT, "1.5"), true},
			{token.LEQ, instrumentCoverageLit(token.INT, "2"), instrumentCoverageLit(token.INT, "2"), true},
			{token.GTR, instrumentCoverageLit(token.STRING, strconv.Quote("b")), instrumentCoverageLit(token.STRING, strconv.Quote("a")), true},
			{token.GEQ, instrumentCoverageLit(token.STRING, strconv.Quote("a")), instrumentCoverageLit(token.STRING, strconv.Quote("a")), true},
		}
		for _, tc := range cases {
			value, ok := constantBinary(&ast.BinaryExpr{X: tc.left, Op: tc.op, Y: tc.right})
			if !ok || constant.BoolVal(value) != tc.want {
				t.Fatalf("comparison %v = %v, %v, want %t", tc.op, value, ok, tc.want)
			}
		}
		if _, ok := constantBinary(&ast.BinaryExpr{X: instrumentCoverageLit(token.INT, "1"), Op: token.LSS, Y: instrumentCoverageLit(token.STRING, strconv.Quote("a"))}); ok {
			t.Fatal("incomparable constant comparison reported a constant")
		}
	})

	t.Run("division by zero", func(t *testing.T) {
		if _, ok := constantBinary(&ast.BinaryExpr{X: instrumentCoverageLit(token.INT, "1"), Op: token.QUO, Y: instrumentCoverageLit(token.INT, "0")}); ok {
			t.Fatal("constant division by zero did not fail closed")
		}
	})

	t.Run("comparability", func(t *testing.T) {
		if !constantComparable(constant.MakeString("a"), constant.MakeString("b")) {
			t.Fatal("constantComparable rejected same-kind strings")
		}
		if constantComparable(constant.MakeString("a"), constant.MakeInt64(1)) {
			t.Fatal("constantComparable accepted mixed string and int")
		}
		if equal, ok := constantEqual(constant.MakeInt64(1), constant.MakeString("1")); ok || equal {
			t.Fatal("constantEqual accepted incomparable values")
		}
		if equal, ok := constantEqual(nil, constant.MakeInt64(1)); ok || equal {
			t.Fatal("constantEqual accepted a nil constant")
		}
		if equal, ok := constantEqual(constant.MakeUnknown(), constant.MakeInt64(1)); ok || equal {
			t.Fatal("constantEqual accepted an unknown constant")
		}
		complexTwo := constant.MakeImag(constant.MakeInt64(2))
		if equal, ok := constantEqual(complexTwo, complexTwo); !ok || !equal {
			t.Fatal("constantEqual rejected equal complex constants")
		}
	})

	t.Run("constant switch shapes", func(t *testing.T) {
		in := instrumentCoverageInstrumenter()
		if err := in.rejectConstantSwitch(&ast.SwitchStmt{}); err != nil {
			t.Fatalf("rejectConstantSwitch(nil body) = %v, want nil", err)
		}
		if err := in.rejectConstantSwitch(&ast.SwitchStmt{Body: instrumentCoverageBlock(&ast.BadStmt{})}); err != nil {
			t.Fatalf("rejectConstantSwitch(non-case) = %v, want nil", err)
		}
		switchStmt := &ast.SwitchStmt{
			Tag: instrumentCoverageLit(token.INT, "1"),
			Body: instrumentCoverageBlock(&ast.CaseClause{
				List: []ast.Expr{instrumentCoverageLit(token.STRING, strconv.Quote("x"))},
			}),
		}
		if err := in.rejectConstantSwitch(switchStmt); err != nil {
			t.Fatalf("rejectConstantSwitch(incomparable case) = %v, want nil", err)
		}
	})

	t.Run("compile-time control flow", func(t *testing.T) {
		in := instrumentCoverageInstrumenter()
		spec := &ast.ValueSpec{Values: []ast.Expr{&ast.FuncLit{
			Type: &ast.FuncType{Params: &ast.FieldList{}},
			Body: instrumentCoverageBlock(&ast.IfStmt{}),
		}}}
		instrumentCoverageAssertContains(t, in.rejectCompileTimeDecision(spec), "control-flow decision")
	})
}

func TestInstrumentCoverageInstrumentAPIDuplicateAndDeclarations(t *testing.T) {
	root := fixtureModule(t)
	source := writeTestFile(t, root, "decl.go", `package sample

import "fmt"

const answer = 42

type pair struct{ A, B int }

var global = answer

func asmValue(x int) int

func Use(flag bool) string {
	if flag {
		return fmt.Sprint(global)
	}
	return "no"
}
`)

	inst, err := Instrument([]string{source, source}, t.TempDir())
	if err != nil {
		t.Fatalf("Instrument accepted declarations and a duplicate source path: %v", err)
	}
	if len(inst.Inventory) != 2 {
		t.Fatalf("inventory outcomes = %d, want the two if outcomes", len(inst.Inventory))
	}
	if len(inst.Replace) != 2 {
		t.Fatalf("replace entries = %d, want one instrumented source and one runtime", len(inst.Replace))
	}
	physical, err := filepath.EvalSymlinks(source)
	if err != nil {
		t.Fatal(err)
	}
	instrumented := readFileOrFatal(t, inst.Replace[physical])
	for _, want := range []string{"func asmValue(x int) int", "covergateHit"} {
		if !strings.Contains(instrumented, want) {
			t.Fatalf("instrumented declaration source does not contain %q:\n%s", want, instrumented)
		}
	}
}

func TestInstrumentDuplicateSourcesKeepSharedPhysicalIdentity(t *testing.T) {
	root := fixtureModule(t)
	source := writeTestFile(t, root, "sample.go", `package sample

func F(ok bool) bool {
//line generated.go:100
	if ok {
		return true
	}
	return false
}
`)
	writeTestFile(t, root, "sample_test.go", `package sample

import "testing"

func TestF(t *testing.T) {
	F(true)
	F(false)
}
`)

	loaded, err := loadSources([]string{source, source, filepath.Join(root, ".", "sample.go")})
	if err != nil {
		t.Fatalf("loadSources: %v", err)
	}
	if len(loaded.files) != 1 {
		t.Fatalf("loadSources kept %d files, want one canonical source", len(loaded.files))
	}
	if loaded.files[0].rel != "sample.go" {
		t.Fatalf("loaded rel = %q, want sample.go", loaded.files[0].rel)
	}
	if len(loaded.files[0].points) != 2 {
		t.Fatalf("loaded points = %d, want the two if outcomes", len(loaded.files[0].points))
	}

	inventory, err := Inventory([]string{source})
	if err != nil {
		t.Fatalf("Inventory: %v", err)
	}
	for _, outcome := range inventory {
		if outcome.File != "sample.go" {
			t.Fatalf("inventory used a //line-mapped file identity: %+v", outcome)
		}
	}

	inst, err := Instrument([]string{source, source, filepath.Join(root, ".", "sample.go")}, t.TempDir())
	if err != nil {
		t.Fatalf("Instrument: %v", err)
	}
	if !reflect.DeepEqual(inst.Inventory, inventory) {
		t.Fatalf("Instrument inventory differs from Inventory\n got: %v\nwant: %v", inst.Inventory, inventory)
	}
	if len(inst.Replace) != 2 {
		t.Fatalf("replace entries = %d, want one instrumented source and one runtime", len(inst.Replace))
	}

	hitsPath := hitPaths(t)
	runInstrumented(t, root, inst, hitsPath)
	observed := readHitsOrFatal(t, hitsPath)
	if err := Verify(inventory, observed); err != nil {
		t.Fatalf("Verify rejected a duplicate-source run: %v", err)
	}
	for id := range observed {
		if !strings.Contains(id, ":sample.go:") {
			t.Fatalf("observed identifier %q does not use the physical module-relative file", id)
		}
	}
}

func TestVerifyInstrumentedFailsClosedOnMismatchedEmissions(t *testing.T) {
	const id = "sample:a.go:1:1:true"
	cases := []struct {
		name     string
		required map[string]struct{}
		seen     map[string]int
		want     string
	}{
		{
			name:     "missing inventory outcome",
			required: map[string]struct{}{id: {}},
			seen:     map[string]int{},
			want:     "was not instrumented",
		},
		{
			name:     "extra emitted outcome",
			required: map[string]struct{}{},
			seen:     map[string]int{id: 1},
			want:     "is not in the inventory",
		},
		{
			name:     "duplicate emitted outcome",
			required: map[string]struct{}{id: {}},
			seen:     map[string]int{id: 2},
			want:     "was instrumented 2 times",
		},
		{
			name:     "matching emissions",
			required: map[string]struct{}{id: {}},
			seen:     map[string]int{id: 1},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := verifyInstrumented("a.go", tc.required, tc.seen)
			if tc.want == "" {
				if err != nil {
					t.Fatalf("verifyInstrumented rejected a matching emission: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatal("verifyInstrumented accepted a mismatched emission")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestInstrumentReportsUnreadableRuntimeProbe(t *testing.T) {
	root := fixtureModule(t)
	source := writeTestFile(t, root, "sample.go", instrumentCoverageDecisionSource)
	// A self-referential symlink makes os.Stat fail with ELOOP, which is not
	// os.IsNotExist, so the runtime-probe path must report the real failure
	// instead of treating it as a free virtual file name.
	probe := filepath.Join(root, "zz_covergate_runtime_overlay.go")
	if err := os.Symlink(filepath.Base(probe), probe); err != nil {
		t.Skipf("symlink loop unavailable on this platform: %v", err)
	}
	_, err := Instrument([]string{source}, t.TempDir())
	instrumentCoverageAssertContains(t, err, "stat ")
}

func TestWriteInstrumentedSourceReportsFormatterFailure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "instrumented.go")
	err := writeInstrumentedSource(path, token.NewFileSet(), struct{}{})
	if err == nil || !strings.Contains(err.Error(), "format instrumented source") {
		t.Fatalf("writeInstrumentedSource error = %v, want a format error", err)
	}
	if _, statErr := os.Stat(path); !os.IsNotExist(statErr) {
		t.Fatalf("writeInstrumentedSource wrote %s despite a format error", path)
	}
}

func TestInstrumentCoverageInstrumentAPIRuntimeWriteConflict(t *testing.T) {
	root := fixtureModule(t)
	source := writeTestFile(t, root, "sample.go", instrumentCoverageDecisionSource)
	work := t.TempDir()
	if err := os.Mkdir(filepath.Join(work, "runtime-000.go"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := Instrument([]string{source}, work)
	instrumentCoverageAssertContains(t, err, "write runtime for")
}

const instrumentCoverageRich2Source = `package sample

func pair[A, B any](a A, b B) (A, B) { return a, b }

func sum(xs ...int) int {
	total := 0
	for _, x := range xs {
		total += x
	}
	return total
}

func scan(xs []int) int {
	total := 0
Outer:
	for _, x := range xs {
		if x < 0 {
			break Outer
		}
		if x == 0 {
			continue Outer
		}
		total += x
	}
	return total
}

func nested(value, other any, xs []int) int {
	total := 0
	switch n := len(xs); v := value.(type) {
	case []int:
		{
			total += len(v) + n
		}
		switch inner := other; w := inner.(type) {
		case int:
			total += w
		case string:
			total += len(w)
		default:
			total += n
		}
	case int:
		total += v + n
	default:
		total += n
	}
	return total
}

func literal() int {
	arr := [...]int{1, 2, 3}
	total := 0
	for _, v := range arr {
		total += v
	}
	return total
}

func generic() (int, string) {
	x, y := pair[int, string](1, "one")
	return x + sum(2, 3), y
}
`

func TestInstrumentCoverageGenericIndexAndNestedTypeSwitchOverlay(t *testing.T) {
	files := map[string]string{
		"rich2.go": instrumentCoverageRich2Source,
		"rich2_test.go": `package sample

import "testing"

func TestRich2(t *testing.T) {
	if a, b := generic(); a != 6 || b != "one" {
		t.Fatalf("generic = %d, %q, want 6, one", a, b)
	}
	if sum() != 0 || sum(2, 3) != 5 {
		t.Fatal("sum changed observable behavior")
	}
	if scan([]int{-1}) != 0 || scan([]int{0}) != 0 || scan([]int{1, 2}) != 3 {
		t.Fatal("scan changed observable behavior")
	}
	cases := []struct {
		value any
		other any
		want  int
	}{
		{[]int{1}, 3, 6},
		{[]int{1}, "ab", 5},
		{[]int{1}, true, 5},
		{7, 3, 9},
		{"x", 3, 2},
	}
	for _, tc := range cases {
		if got := nested(tc.value, tc.other, []int{9, 8}); got != tc.want {
			t.Fatalf("nested(%v, %v) = %d, want %d", tc.value, tc.other, got, tc.want)
		}
	}
	if literal() != 6 {
		t.Fatal("literal changed observable behavior")
	}
}
`,
	}
	root, inst := instrumentFixture(t, files)
	hitsPath := hitPaths(t)
	runInstrumented(t, root, inst, hitsPath)
	observed := readHitsOrFatal(t, hitsPath)
	if err := Verify(inst.Inventory, observed); err != nil {
		t.Fatalf("Verify rejected generic index and nested type switch overlay: %v", err)
	}
}
