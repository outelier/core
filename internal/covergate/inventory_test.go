package covergate

import (
	"go/ast"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const decisionsSource = `package sample

func decide(a, b bool, xs []int, ch chan int) int {
    if a && b {
        return 1
    }
    for i := 0; i < len(xs); i++ {
        if xs[i] > 0 {
            return i
        }
    }
    for range xs {
    }
    switch len(xs) {
    case 0:
        return 0
    case 1:
        return 1
    }
    switch v := any(a).(type) {
    case bool:
        _ = v
    default:
        _ = v
    }
    select {
    case <-ch:
        return 2
    default:
    }
    return 3
}
`

func fixtureModule(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	writeTestFile(t, root, "go.mod", "module example.com/fixture\n\ngo 1.27.4\n")
	return root
}

func writeTestFile(t *testing.T, root, rel, content string) string {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("create fixture directory: %v", err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write fixture %s: %v", rel, err)
	}
	return path
}

func oc(pkg, file string, line, column int, edge string) Outcome {
	return Outcome{Package: pkg, File: file, Line: line, Column: column, Edge: edge}
}

func TestInventoryDetectsEveryDecisionOutcome(t *testing.T) {
	root := fixtureModule(t)
	source := writeTestFile(t, root, "decisions.go", decisionsSource)

	got, err := Inventory([]string{source})
	if err != nil {
		t.Fatalf("Inventory: %v", err)
	}

	want := []Outcome{
		oc("sample", "decisions.go", 4, 5, "false"),
		oc("sample", "decisions.go", 4, 5, "true"),
		oc("sample", "decisions.go", 4, 13, "short-circuit-evaluated"),
		oc("sample", "decisions.go", 4, 13, "short-circuit-skipped"),
		oc("sample", "decisions.go", 7, 5, "loop-body"),
		oc("sample", "decisions.go", 7, 5, "loop-exit"),
		oc("sample", "decisions.go", 8, 9, "false"),
		oc("sample", "decisions.go", 8, 9, "true"),
		oc("sample", "decisions.go", 12, 5, "loop-body"),
		oc("sample", "decisions.go", 12, 5, "loop-exit"),
		oc("sample", "decisions.go", 14, 5, "no-match"),
		oc("sample", "decisions.go", 15, 5, "case"),
		oc("sample", "decisions.go", 17, 5, "case"),
		oc("sample", "decisions.go", 21, 5, "case"),
		oc("sample", "decisions.go", 23, 5, "default"),
		oc("sample", "decisions.go", 27, 5, "case"),
		oc("sample", "decisions.go", 29, 5, "default"),
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Inventory outcomes mismatch\n got: %v\nwant: %v", got, want)
	}
}

func TestInventoryDetectsShortCircuitAlternatives(t *testing.T) {
	root := fixtureModule(t)
	source := writeTestFile(t, root, "or.go", `package sample

func choose(a, b bool) bool {
    return a || b
}
`)

	got, err := Inventory([]string{source})
	if err != nil {
		t.Fatalf("Inventory: %v", err)
	}
	want := []Outcome{
		oc("sample", "or.go", 4, 17, "short-circuit-evaluated"),
		oc("sample", "or.go", 4, 17, "short-circuit-skipped"),
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Inventory outcomes mismatch\n got: %v\nwant: %v", got, want)
	}
}

func TestInventoryRangeLoopRequiresBodyAndExit(t *testing.T) {
	root := fixtureModule(t)
	source := writeTestFile(t, root, "range.go", `package sample

func total() int {
    n := 0
    for _, x := range []int{1, 2} {
        n += x
    }
    return n
}
`)

	got, err := Inventory([]string{source})
	if err != nil {
		t.Fatalf("Inventory: %v", err)
	}
	want := []Outcome{
		oc("sample", "range.go", 5, 5, "loop-body"),
		oc("sample", "range.go", 5, 5, "loop-exit"),
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Inventory outcomes mismatch\n got: %v\nwant: %v", got, want)
	}
}

func TestInventoryExplicitBreakIsCoveredByConditionalDecision(t *testing.T) {
	root := fixtureModule(t)
	source := writeTestFile(t, root, "break.go", `package sample

func find(xs []int) bool {
    for _, x := range xs {
        if x == 0 {
            break
        }
    }
    return false
}
`)

	got, err := Inventory([]string{source})
	if err != nil {
		t.Fatalf("Inventory: %v", err)
	}
	want := []Outcome{
		oc("sample", "break.go", 4, 5, "loop-body"),
		oc("sample", "break.go", 4, 5, "loop-exit"),
		oc("sample", "break.go", 5, 9, "false"),
		oc("sample", "break.go", 5, 9, "true"),
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Inventory outcomes mismatch\n got: %v\nwant: %v", got, want)
	}
}

func TestInventoryIncludesPackageInitializerDecisions(t *testing.T) {
	root := fixtureModule(t)
	source := writeTestFile(t, root, "init.go", `package sample

var enabled = first && second
`)

	got, err := Inventory([]string{source})
	if err != nil {
		t.Fatalf("Inventory: %v", err)
	}
	want := []Outcome{
		oc("sample", "init.go", 3, 24, "short-circuit-evaluated"),
		oc("sample", "init.go", 3, 24, "short-circuit-skipped"),
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Inventory outcomes mismatch\n got: %v\nwant: %v", got, want)
	}
}

func TestInventoryUsesPhysicalPositionForLineDirectives(t *testing.T) {
	root := fixtureModule(t)
	source := writeTestFile(t, root, "line.go", `package sample

func F(ok bool) {
//line generated.go:100
    if ok {
    }
}
`)

	got, err := Inventory([]string{source})
	if err != nil {
		t.Fatalf("Inventory: %v", err)
	}
	want := []Outcome{
		oc("sample", "line.go", 5, 5, "false"),
		oc("sample", "line.go", 5, 5, "true"),
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Inventory outcomes mismatch\n got: %v\nwant: %v", got, want)
	}
}

func TestInventoryInfiniteLoopRequiresOnlyBodyOutcome(t *testing.T) {
	root := fixtureModule(t)
	source := writeTestFile(t, root, "spin.go", `package sample

func spin() {
    for {
        break
    }
}
`)

	got, err := Inventory([]string{source})
	if err != nil {
		t.Fatalf("Inventory: %v", err)
	}
	want := []Outcome{oc("sample", "spin.go", 4, 5, "loop-body")}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Inventory outcomes mismatch\n got: %v\nwant: %v", got, want)
	}
}

func TestInventoryUsesRealPackageNameAndModuleRelativeFile(t *testing.T) {
	root := fixtureModule(t)
	source := writeTestFile(t, root, "nested/notpkg.go", `package realpkg

func F(ok bool) {
    if ok {
    }
}
`)

	got, err := Inventory([]string{source})
	if err != nil {
		t.Fatalf("Inventory: %v", err)
	}
	want := []Outcome{
		oc("realpkg", "nested/notpkg.go", 4, 5, "false"),
		oc("realpkg", "nested/notpkg.go", 4, 5, "true"),
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Inventory outcomes mismatch\n got: %v\nwant: %v", got, want)
	}
}

func TestInventoryIsDeterministicAcrossSourceOrderAndDuplicates(t *testing.T) {
	root := fixtureModule(t)
	a := writeTestFile(t, root, "a.go", `package alpha

func A(flag bool) {
    if flag {
    }
}
`)
	z := writeTestFile(t, root, "z.go", `package zed

func Z(flag bool) {
    for flag {
        flag = false
    }
}
`)

	first, err := Inventory([]string{z, a})
	if err != nil {
		t.Fatalf("Inventory first: %v", err)
	}
	second, err := Inventory([]string{a, z, a, filepath.Join(root, ".", "a.go")})
	if err != nil {
		t.Fatalf("Inventory second: %v", err)
	}
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("Inventory is not deterministic\nfirst:  %v\nsecond: %v", first, second)
	}
	if len(first) != 4 {
		t.Fatalf("Inventory deduplicated outcomes = %d, want 4", len(first))
	}

	want := []Outcome{
		oc("alpha", "a.go", 4, 5, "false"),
		oc("alpha", "a.go", 4, 5, "true"),
		oc("zed", "z.go", 4, 5, "loop-body"),
		oc("zed", "z.go", 4, 5, "loop-exit"),
	}
	if !reflect.DeepEqual(first, want) {
		t.Fatalf("Inventory outcomes mismatch\n got: %v\nwant: %v", first, want)
	}
}

func TestInventoryFileIdentityIsModuleRelative(t *testing.T) {
	root := fixtureModule(t)
	absolute := writeTestFile(t, root, "a.go", `package alpha

func A(flag bool) {
    if flag {
    }
}
`)

	fromAbsolute, err := Inventory([]string{absolute})
	if err != nil {
		t.Fatalf("Inventory absolute: %v", err)
	}
	t.Chdir(root)
	fromRelative, err := Inventory([]string{"a.go"})
	if err != nil {
		t.Fatalf("Inventory relative: %v", err)
	}
	if !reflect.DeepEqual(fromAbsolute, fromRelative) {
		t.Fatalf("file identity depends on input form\nabsolute: %v\nrelative: %v", fromAbsolute, fromRelative)
	}
}

func TestInventoryRejectsMixedModules(t *testing.T) {
	outer := fixtureModule(t)
	outerFile := writeTestFile(t, outer, "outer.go", `package outer

func F(ok bool) {
    if ok {
    }
}
`)
	writeTestFile(t, outer, "nested/go.mod", "module example.com/nested\n\ngo 1.27.4\n")
	innerFile := writeTestFile(t, outer, "nested/inner.go", `package inner

func G(ok bool) {
    if ok {
    }
}
`)

	for _, sources := range [][]string{{outerFile, innerFile}, {innerFile, outerFile}} {
		_, err := Inventory(sources)
		if err == nil {
			t.Fatalf("Inventory accepted sources from nested modules: %v", sources)
		}
		if !strings.Contains(err.Error(), "module") {
			t.Fatalf("Inventory error does not explain the module mismatch: %v", err)
		}
	}
}

func TestEnumerateDecisionsFailsClosedOnUnsupportedShape(t *testing.T) {
	wrap := func(stmt ast.Stmt) *ast.File {
		return &ast.File{Decls: []ast.Decl{&ast.FuncDecl{
			Name: ast.NewIdent("f"),
			Type: &ast.FuncType{Params: &ast.FieldList{}},
			Body: &ast.BlockStmt{List: []ast.Stmt{stmt}},
		}}}
	}

	cases := []struct {
		name string
		file *ast.File
	}{
		{
			name: "switch with unsupported clause",
			file: wrap(&ast.SwitchStmt{Body: &ast.BlockStmt{List: []ast.Stmt{
				&ast.ExprStmt{X: ast.NewIdent("notacase")},
			}}}),
		},
		{
			name: "switch without body",
			file: wrap(&ast.SwitchStmt{}),
		},
		{
			name: "type switch without body",
			file: wrap(&ast.TypeSwitchStmt{}),
		},
		{
			name: "select without body",
			file: wrap(&ast.SelectStmt{}),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := enumerateDecisions(tc.file); err == nil {
				t.Fatal("enumerateDecisions skipped an unsupported shape")
			}
		})
	}
}

func TestInventoryAcceptsSourceWithoutDecisions(t *testing.T) {
	root := fixtureModule(t)
	source := writeTestFile(t, root, "plain.go", `package sample

func add(a, b int) int {
    return a + b
}
`)

	got, err := Inventory([]string{source})
	if err != nil {
		t.Fatalf("Inventory: %v", err)
	}
	if got == nil {
		t.Fatal("Inventory returned a nil inventory for a valid source with no decisions")
	}
	if len(got) != 0 {
		t.Fatalf("Inventory returned %d outcomes, want 0", len(got))
	}
}

func TestInventoryRejectsFallthrough(t *testing.T) {
	root := fixtureModule(t)
	source := writeTestFile(t, root, "fallthrough.go", `package sample

func F(x int) int {
    switch x {
    case 1:
        fallthrough
    case 2:
        return 2
    }
    return 0
}
`)

	_, err := Inventory([]string{source})
	if err == nil {
		t.Fatal("Inventory accepted a switch fallthrough without modeling its selected-case edge")
	}
	if !strings.Contains(err.Error(), "fallthrough") {
		t.Fatalf("Inventory error does not name fallthrough: %v", err)
	}
}

func TestInventoryRejectsParsedEmptySelect(t *testing.T) {
	root := fixtureModule(t)
	source := writeTestFile(t, root, "emptyselect.go", `package sample

func F() {
    select {}
}
`)

	_, err := Inventory([]string{source})
	if err == nil {
		t.Fatal("Inventory accepted a parsed select with no alternatives")
	}
	if !strings.Contains(err.Error(), "select") {
		t.Fatalf("Inventory error does not name the empty select: %v", err)
	}
}

func TestInventoryRejectsInvalidSources(t *testing.T) {
	root := fixtureModule(t)
	writeTestFile(t, root, "readme.txt", "not Go source")
	writeTestFile(t, root, "x_test.go", "package sample\n")
	writeTestFile(t, root, "bad.go", "package sample\nfunc {")
	directory := filepath.Join(root, "adir")
	if err := os.Mkdir(directory, 0o755); err != nil {
		t.Fatalf("create fixture directory: %v", err)
	}

	outsideModule := t.TempDir()
	outside := writeTestFile(t, outsideModule, "outside.go", "package outside\n")

	cases := []struct {
		name    string
		sources []string
	}{
		{name: "no sources"},
		{name: "blank path", sources: []string{"  "}},
		{name: "missing file", sources: []string{filepath.Join(root, "missing.go")}},
		{name: "directory", sources: []string{directory}},
		{name: "non Go file", sources: []string{filepath.Join(root, "readme.txt")}},
		{name: "test file", sources: []string{filepath.Join(root, "x_test.go")}},
		{name: "parse error", sources: []string{filepath.Join(root, "bad.go")}},
		{name: "outside module", sources: []string{outside}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Inventory(tc.sources); err == nil {
				t.Fatal("Inventory accepted an invalid source")
			}
		})
	}
}

func TestInventoryErrorsMentionInvalidSource(t *testing.T) {
	root := fixtureModule(t)
	path := filepath.Join(root, "readme.txt")
	writeTestFile(t, root, "readme.txt", "not Go source")

	_, err := Inventory([]string{path})
	if err == nil {
		t.Fatal("Inventory accepted a non-Go source")
	}
	if !strings.Contains(err.Error(), "readme.txt") {
		t.Fatalf("Inventory error does not identify the source: %v", err)
	}
}

func TestOutcomeIDIsCanonical(t *testing.T) {
	got := oc("net/http", "internal/covergate/gate.go", 12, 7, "true").ID()
	want := "net/http:internal/covergate/gate.go:12:7:true"
	if got != want {
		t.Fatalf("Outcome.ID() = %q, want %q", got, want)
	}
}

func TestArtifactCoverageOutcomeValidateRejectsEveryMissingField(t *testing.T) {
	valid := Outcome{Package: "a", File: "a/a.go", Line: 1, Column: 1, Edge: edgeTrue}
	cases := []struct {
		name   string
		mutate func(*Outcome)
		want   string
	}{
		{name: "package", mutate: func(o *Outcome) { o.Package = "" }, want: "empty package"},
		{name: "file", mutate: func(o *Outcome) { o.File = "" }, want: "empty file"},
		{name: "line", mutate: func(o *Outcome) { o.Line = 0 }, want: "line"},
		{name: "column", mutate: func(o *Outcome) { o.Column = 0 }, want: "column"},
		{name: "edge", mutate: func(o *Outcome) { o.Edge = "" }, want: "empty edge"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			outcome := valid
			tc.mutate(&outcome)
			err := outcome.validate()
			if err == nil {
				t.Fatal("Outcome.validate accepted a missing field")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestArtifactCoverageEnumerateDecisionsRejectsUnsupportedSelectClause(t *testing.T) {
	// go/parser never emits a non-CommClause select body entry, but the
	// enumerator must still fail closed on a hand-built AST.
	file := &ast.File{Decls: []ast.Decl{&ast.FuncDecl{
		Name: ast.NewIdent("f"),
		Type: &ast.FuncType{Params: &ast.FieldList{}},
		Body: &ast.BlockStmt{List: []ast.Stmt{&ast.SelectStmt{Body: &ast.BlockStmt{List: []ast.Stmt{
			&ast.ExprStmt{X: ast.NewIdent("notacommclause")},
		}}}}},
	}}}
	_, err := enumerateDecisions(file)
	if err == nil {
		t.Fatal("enumerateDecisions accepted a non-CommClause select entry")
	}
	if !strings.Contains(err.Error(), "unsupported select clause") {
		t.Fatalf("error = %v, want unsupported select clause", err)
	}
}
