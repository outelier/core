// Package covergate defines the fixed decision-outcome denominator for a Go
// source set and verifies observed outcome counts against it.
package covergate

import (
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// Edge names one possible outcome of a decision point. They are part of the
// stable identifier emitted by Inventory.
const (
	edgeTrue                  = "true"
	edgeFalse                 = "false"
	edgeShortCircuitEvaluated = "short-circuit-evaluated"
	edgeShortCircuitSkipped   = "short-circuit-skipped"
	edgeLoopBody              = "loop-body"
	edgeLoopExit              = "loop-exit"
	edgeCase                  = "case"
	edgeDefault               = "default"
	edgeNoMatch               = "no-match"
)

// Outcome is one required decision outcome in the fixed coverage inventory.
// File is the slash-separated path relative to the file's Go module root, so
// the identifier does not depend on a machine-specific absolute path. Line and
// Column are physical positions: //line directives do not change them.
type Outcome struct {
	Package string `json:"package"`
	File    string `json:"file"`
	Line    int    `json:"line"`
	Column  int    `json:"column"`
	Edge    string `json:"edge"`
}

// ID returns the stable package:file:line:column:edge identifier used in
// observed coverage reports.
func (o Outcome) ID() string {
	return o.Package + ":" + o.File + ":" +
		strconv.Itoa(o.Line) + ":" + strconv.Itoa(o.Column) + ":" + o.Edge
}

func (o Outcome) validate() error {
	switch {
	case o.Package == "":
		return errors.New("empty package")
	case o.File == "":
		return errors.New("empty file")
	case o.Line <= 0:
		return errors.New("line must be positive")
	case o.Column <= 0:
		return errors.New("column must be positive")
	case o.Edge == "":
		return errors.New("empty edge")
	}
	return nil
}

// Inventory computes the fixed denominator for the given production Go source
// files. It parses each file's AST; it never reads hit data, so changing tests,
// test order, or observation counts cannot change the result.
//
// Sources are matched to their nearest go.mod to derive module-relative,
// slash-separated file identities, and are deduplicated and sorted before
// parsing. Every source must belong to the same module; a mixed-module set is
// rejected rather than merged. _test.go files are rejected: the caller selects
// production sources. A valid source set with no decisions returns a non-nil
// empty slice, which Verify distinguishes from a missing (nil) inventory.
//
// Every decision outcome in the supported set is required; structural forms
// that cannot be enumerated produce an error instead of being skipped.
// Package-scope initializer expressions are part of the file AST and are
// included; F2b must record them when the package initializes, even when no
// test body calls the package.
//
// Inventory and Instrument share loadSources, so both derive identities from
// the same parsed files instead of walking and parsing the set twice.
func Inventory(sources []string) ([]Outcome, error) {
	loaded, err := loadSources(sources)
	if err != nil {
		return nil, err
	}
	return loaded.outcomes(), nil
}

// loadedSource is one validated, parsed production source in a loadedSources
// set. fset and file are shared: Instrument rewrites file in place using the
// same positions Inventory used, and points is the one decision enumeration for
// the set.
type loadedSource struct {
	abs    string
	rel    string
	pkg    string
	fset   *token.FileSet
	file   *ast.File
	points []decisionPoint
}

// outcome derives the stable identifier for one enumerated decision from the
// same physical position helper the instrumenter records with.
func (f *loadedSource) outcome(point decisionPoint) Outcome {
	return outcomeFor(f.pkg, f.rel, f.fset, point.Node, point.Edge)
}

// outcomes returns this file's outcomes in enumeration order.
func (f *loadedSource) outcomes() []Outcome {
	out := make([]Outcome, 0, len(f.points))
	for _, point := range f.points {
		out = append(out, f.outcome(point))
	}
	return out
}

// loadedSources is the canonical source set shared by Inventory and Instrument.
// Sources are resolved, validated, deduplicated, and sorted once; each file is
// parsed once with comments so the instrumenter can preserve directives.
type loadedSources struct {
	files []*loadedSource
}

// outcomes returns the full inventory sorted by package, file, position and
// edge. A set with no decisions returns a non-nil empty slice.
//
// Identifiers cannot collide: loadSources deduplicates by cleaned absolute
// path, enforces one module root, and derives each module-relative path by
// trimming that shared root, so distinct files always have distinct
// file identities and enumerateDecisions emits each node/edge pair once.
func (s *loadedSources) outcomes() []Outcome {
	outcomes := make([]Outcome, 0)
	for _, source := range s.files {
		outcomes = append(outcomes, source.outcomes()...)
	}

	sort.Slice(outcomes, func(i, j int) bool {
		a, b := outcomes[i], outcomes[j]
		if a.Package != b.Package {
			return a.Package < b.Package
		}
		if a.File != b.File {
			return a.File < b.File
		}
		if a.Line != b.Line {
			return a.Line < b.Line
		}
		if a.Column != b.Column {
			return a.Column < b.Column
		}
		return a.Edge < b.Edge
	})
	return outcomes
}

// loadSources resolves and validates the source set, then parses each file once
// and enumerates its decisions. It is the single loader behind both Inventory
// and Instrument: the returned ASTs are the ones Instrument rewrites, so a
// second read, parse, or walk of the same sources cannot observe different
// content. Comments are parsed to preserve build directives in instrumented
// copies; they do not affect decision enumeration or physical positions.
func loadSources(sources []string) (*loadedSources, error) {
	if len(sources) == 0 {
		return nil, errors.New("covergate: inventory requires at least one source")
	}

	type resolved struct {
		abs string
		rel string
	}
	byAbs := make(map[string]struct{}, len(sources))
	ordered := make([]resolved, 0, len(sources))
	moduleRoot := ""
	for _, source := range sources {
		if strings.TrimSpace(source) == "" {
			return nil, errors.New("covergate: empty source path")
		}
		lexical, absErr := filepath.Abs(source)
		info, statErr := os.Stat(lexical)
		abs, evalErr := filepath.EvalSymlinks(lexical)
		if err := errors.Join(absErr, statErr, evalErr); err != nil {
			return nil, fmt.Errorf("covergate: source %q: %w", source, err)
		}
		if _, ok := byAbs[abs]; ok {
			continue
		}
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("covergate: source %q is not a regular file", source)
		}
		if filepath.Ext(abs) != ".go" {
			return nil, fmt.Errorf("covergate: source %q is not a Go file", source)
		}
		if strings.HasSuffix(abs, "_test.go") {
			return nil, fmt.Errorf("covergate: source %q is a test file, not production source", source)
		}
		root, rel, err := moduleIdentity(abs)
		if err != nil {
			return nil, fmt.Errorf("covergate: source %q: %w", source, err)
		}
		if moduleRoot == "" {
			moduleRoot = root
		} else if root != moduleRoot {
			return nil, fmt.Errorf(
				"covergate: sources span multiple Go modules (%q and %q); inventory supports one module per invocation",
				moduleRoot, root,
			)
		}
		byAbs[abs] = struct{}{}
		ordered = append(ordered, resolved{abs: abs, rel: rel})
	}

	sort.Slice(ordered, func(i, j int) bool { return ordered[i].rel < ordered[j].rel })

	fset := token.NewFileSet()
	loaded := &loadedSources{files: make([]*loadedSource, 0, len(ordered))}
	for _, source := range ordered {
		file, err := parser.ParseFile(fset, source.abs, nil, parser.ParseComments|parser.SkipObjectResolution)
		if err != nil {
			return nil, fmt.Errorf("covergate: parse %s: %w", source.rel, err)
		}
		points, err := enumerateDecisions(file)
		if err != nil {
			return nil, fmt.Errorf("covergate: enumerate %s: %w", source.rel, err)
		}
		loaded.files = append(loaded.files, &loadedSource{
			abs:    source.abs,
			rel:    source.rel,
			pkg:    file.Name.Name,
			fset:   fset,
			file:   file,
			points: points,
		})
	}
	return loaded, nil
}

// moduleIdentity resolves a source to its module root and module-relative,
// slash-separated path. F2b should reuse it together with outcomeFor so report
// identities are derived exactly like inventory identities.
func moduleIdentity(abs string) (string, string, error) {
	dir := filepath.Dir(abs)
	for {
		mod := filepath.Join(dir, "go.mod")
		if info, err := os.Stat(mod); err == nil && info.Mode().IsRegular() {
			// dir is an ancestor of abs by construction, so trimming the root
			// and one separator yields the module-relative path directly.
			rel := strings.TrimPrefix(abs, dir)
			rel = strings.TrimPrefix(rel, string(filepath.Separator))
			return dir, filepath.ToSlash(rel), nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", "", errors.New("no go.mod found in any parent directory")
		}
		dir = parent
	}
}

// outcomeFor is the single physical-identifier constructor. PositionFor with
// adjust=false ignores //line directives, so the ID always names the real
// module-relative source file and physical line/column rather than a generated
// name. F2b's instrumenter must call this helper with the same package and
// module-relative path and the FileSet used for enumerateDecisions, instead of
// re-deriving positions or identifiers.
func outcomeFor(pkg, file string, fset *token.FileSet, node ast.Node, edge string) Outcome {
	pos := fset.PositionFor(node.Pos(), false)
	return Outcome{
		Package: pkg,
		File:    file,
		Line:    pos.Line,
		Column:  pos.Column,
		Edge:    edge,
	}
}

// decisionPoint binds one outcome edge to the AST node that carries it. It is
// the single enumerator behind Inventory. A future overlay instrumenter must
// reuse enumerateDecisions with the same go/parser FileSet and pass each point
// to outcomeFor, rather than re-walking the AST or re-deriving identifiers, so
// its counters match this denominator exactly.
type decisionPoint struct {
	Node ast.Node
	Edge string
}

// enumerateDecisions covers the complete Go decision set: if true/false,
// short-circuit && and || right operands, loop body/exit for condition and
// range loops, switch/type-switch alternatives plus no-match when no default
// exists, and select alternatives.
//
// loop-exit means the condition evaluated false for a condition loop, or the
// range was exhausted normally (including an empty range) for a range loop.
// break, return, goto, and panic are not loop-exit; a conditional break is
// covered by the enclosing decision (typically the if true/false outcomes).
// F2b must therefore instrument the condition-false/range-exhaustion path, not
// a blanket post-loop counter, which would incorrectly count break exits.
// Unconditional for {} has no condition decision and emits loop-body only.
//
// Structural shapes that cannot be enumerated return an error rather than
// silently dropping an outcome, including empty selects and fallthrough.
func enumerateDecisions(file *ast.File) ([]decisionPoint, error) {
	var points []decisionPoint
	var walkErr error
	add := func(node ast.Node, edge string) {
		points = append(points, decisionPoint{Node: node, Edge: edge})
	}

	ast.Inspect(file, func(node ast.Node) bool {
		if walkErr != nil {
			return false
		}
		switch n := node.(type) {
		case *ast.IfStmt:
			add(n, edgeTrue)
			add(n, edgeFalse)
		case *ast.ForStmt:
			add(n, edgeLoopBody)
			if n.Cond != nil {
				add(n, edgeLoopExit)
			}
		case *ast.RangeStmt:
			add(n, edgeLoopBody)
			add(n, edgeLoopExit)
		case *ast.SwitchStmt:
			hasDefault, err := addCaseEdges(n.Body, add)
			if err != nil {
				walkErr = err
				return false
			}
			if !hasDefault {
				add(n, edgeNoMatch)
			}
		case *ast.TypeSwitchStmt:
			hasDefault, err := addCaseEdges(n.Body, add)
			if err != nil {
				walkErr = err
				return false
			}
			if !hasDefault {
				add(n, edgeNoMatch)
			}
		case *ast.SelectStmt:
			if n.Body == nil {
				walkErr = errors.New("select statement has no body")
				return false
			}
			if len(n.Body.List) == 0 {
				walkErr = errors.New("select statement has no alternatives")
				return false
			}
			for _, stmt := range n.Body.List {
				clause, ok := stmt.(*ast.CommClause)
				if !ok {
					walkErr = fmt.Errorf("unsupported select clause %T", stmt)
					return false
				}
				if clause.Comm == nil {
					add(clause, edgeDefault)
				} else {
					add(clause, edgeCase)
				}
			}
		case *ast.BinaryExpr:
			if n.Op == token.LAND || n.Op == token.LOR {
				add(n.Y, edgeShortCircuitEvaluated)
				add(n.Y, edgeShortCircuitSkipped)
			}
		}
		return true
	})
	if walkErr != nil {
		return nil, walkErr
	}
	return points, nil
}

func addCaseEdges(body *ast.BlockStmt, add func(ast.Node, string)) (bool, error) {
	if body == nil {
		return false, errors.New("switch statement has no body")
	}
	hasDefault := false
	for _, stmt := range body.List {
		clause, ok := stmt.(*ast.CaseClause)
		if !ok {
			return false, fmt.Errorf("unsupported switch clause %T", stmt)
		}
		if hasFallthrough(clause) {
			return false, errors.New("unsupported fallthrough in switch case")
		}
		if clause.List == nil {
			hasDefault = true
			add(clause, edgeDefault)
			continue
		}
		add(clause, edgeCase)
	}
	return hasDefault, nil
}

func hasFallthrough(clause *ast.CaseClause) bool {
	found := false
	ast.Inspect(clause, func(node ast.Node) bool {
		if branch, ok := node.(*ast.BranchStmt); ok && branch.Tok == token.FALLTHROUGH {
			found = true
			return false
		}
		return true
	})
	return found
}
