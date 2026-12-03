package covergate

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/constant"
	"go/format"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// HitsEnvVar names the environment variable an instrumented process reads to
// find the file where it appends one line per observed decision outcome. Every
// process must receive its own path; observations from separate processes are
// never merged implicitly.
const HitsEnvVar = "COVERGATE_HITS_PATH"

// HitsDirEnvVar names an optional directory where each instrumented process
// writes its own hit file named with its PID. All packages in one process share
// that process's file, while separate processes (including test helper
// subprocesses) never merge implicitly. An explicit HitsEnvVar path takes
// precedence, preserving fixture and single-process callers.
const HitsDirEnvVar = "COVERGATE_HITS_DIR"

// Instrumented is the prepared build overlay for a fixed source set. Replace
// maps original absolute source paths to instrumented copies and maps virtual
// per-package runtime files (which do not exist on disk) to generated backing
// files. Inventory is the unchanged F2a denominator for the same sources.
type Instrumented struct {
	OverlayPath string
	Inventory   []Outcome
	Replace     map[string]string
}

// Instrument prepares a Go build overlay that records the F2a decision
// outcomes without rewriting any original source. The returned overlay can be
// passed to `go build` or `go test` as -overlay. Instrumented processes append
// observed outcome IDs to the file named by HitsEnvVar; use ReadHits to parse
// one process's observations.
//
// Instrument reuses loadSources, the same loader behind Inventory, so it
// rewrites the parsed files and decision enumeration that produced the
// denominator instead of reading and walking the sources a second time.
// Identifiers come from the same outcomeFor positions, so emitted hits always
// name the fixed denominator. Any enumerated outcome that the instrumentation
// cannot record, and any emitted outcome that is not in the denominator, is an
// error rather than a silently skipped observation.
//
// Package initializer expressions are instrumented, so importing the package
// records their decisions. Condition-loop exits are measured at the
// condition-false evaluation, never by a post-loop counter, so break, return,
// goto, and panic are not mistaken for normal exhaustion. Range-loop exits are
// measured by a post-loop hit. A break that targets the range is redirected to
// a generated goto label after that hit, so normal exhaustion is still measured
// while break, return, goto, and panic are not. Compile-time constant decisions
// are rejected for the same reason: they have no runtime evaluation to record.
//
// workDir receives only generated files (instrumented copies, runtime files and
// overlay.json); the caller owns it. Nothing is written into the module.
func Instrument(sources []string, workDir string) (*Instrumented, error) {
	loaded, err := loadSources(sources)
	if err != nil {
		return nil, err
	}
	expected := loaded.outcomes()
	if strings.TrimSpace(workDir) == "" {
		return nil, errors.New("covergate: instrument requires a work directory")
	}
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		return nil, fmt.Errorf("covergate: create work directory: %w", err)
	}

	replace := make(map[string]string, len(loaded.files)+1)
	type runtimePlan struct {
		name string
	}
	runtimes := make(map[string]runtimePlan)
	var packageDirs []string

	for index, source := range loaded.files {
		rel := source.rel
		pkg := source.pkg
		if err := rejectCgo(source.file); err != nil {
			return nil, fmt.Errorf("covergate: %s: %w", rel, err)
		}

		required := make(map[string]struct{}, len(source.points))
		for _, point := range source.points {
			required[source.outcome(point).ID()] = struct{}{}
		}

		// Collect comment spans before rewriting: wrapping an initializer
		// expression replaces its left-most node, so Expr.Pos() would no longer
		// name the original physical start.
		commentSpans := instrumentedCommentSpans(source.file)
		in := &instrumenter{
			fset:  source.fset,
			pkg:   pkg,
			file:  rel,
			seen:  make(map[string]int),
			names: collectIdentifiers(source.file),
		}
		if err := in.fileAST(source.file); err != nil {
			return nil, fmt.Errorf("covergate: instrument %s: %w", rel, err)
		}
		filterInstrumentedComments(source.file, commentSpans)
		if err := verifyInstrumented(rel, required, in.seen); err != nil {
			return nil, err
		}

		instrumentedPath := filepath.Join(workDir, fmt.Sprintf("instrumented-%03d.go", index))
		if err := writeInstrumentedSource(instrumentedPath, source.fset, source.file); err != nil {
			return nil, fmt.Errorf("covergate: instrument %s: %w", rel, err)
		}
		replace[source.abs] = instrumentedPath

		dir := filepath.Dir(source.abs)
		plan, ok := runtimes[dir]
		if !ok {
			plan = runtimePlan{name: pkg}
			runtimes[dir] = plan
			packageDirs = append(packageDirs, dir)
		} else if plan.name != pkg {
			return nil, fmt.Errorf("covergate: directory %q contains packages %q and %q", dir, plan.name, pkg)
		}
	}

	sort.Strings(packageDirs)
	for index, dir := range packageDirs {
		plan := runtimes[dir]
		virtual := filepath.Join(dir, "zz_covergate_runtime_overlay.go")
		if _, err := os.Stat(virtual); err == nil {
			return nil, fmt.Errorf("covergate: %q already exists; refusing to shadow a real source file", virtual)
		} else if !os.IsNotExist(err) {
			return nil, fmt.Errorf("covergate: stat %q: %w", virtual, err)
		}
		runtimePath := filepath.Join(workDir, fmt.Sprintf("runtime-%03d.go", index))
		if err := os.WriteFile(runtimePath, []byte(runtimeSource(plan.name)), 0o644); err != nil {
			return nil, fmt.Errorf("covergate: write runtime for %q: %w", dir, err)
		}
		replace[virtual] = runtimePath
	}

	// A map of strings is fully encodable, so MarshalIndent cannot fail here.
	overlayData, _ := json.MarshalIndent(struct {
		Replace map[string]string
	}{Replace: replace}, "", "  ")
	overlayPath := filepath.Join(workDir, "overlay.json")
	if err := os.WriteFile(overlayPath, append(overlayData, '\n'), 0o644); err != nil {
		return nil, fmt.Errorf("covergate: write overlay: %w", err)
	}

	return &Instrumented{
		OverlayPath: overlayPath,
		Inventory:   expected,
		Replace:     replace,
	}, nil
}

// writeInstrumentedSource renders node and writes it to path in one step. It
// accepts any node because go/format does; production passes the parsed file.
func writeInstrumentedSource(path string, fset *token.FileSet, node any) error {
	var out bytes.Buffer
	if err := format.Node(&out, fset, node); err != nil {
		return fmt.Errorf("format instrumented source: %w", err)
	}
	if err := os.WriteFile(path, out.Bytes(), 0o644); err != nil {
		return fmt.Errorf("write instrumented source: %w", err)
	}
	return nil
}

// verifyInstrumented enforces that the instrumenter emitted exactly the
// inventory's identifiers for one file. Missing, extra, and duplicate emissions
// are hard errors: a silently dropped or double-counted counter would change the
// fixed denominator. Keeping the comparison separate lets structural cases that
// a valid AST walk cannot produce be tested directly, without injecting faults
// into the walk itself.
func verifyInstrumented(rel string, required map[string]struct{}, seen map[string]int) error {
	for id := range required {
		if seen[id] == 0 {
			return fmt.Errorf("covergate: %s: inventory outcome %q was not instrumented", rel, id)
		}
	}
	for id, count := range seen {
		if _, ok := required[id]; !ok {
			return fmt.Errorf("covergate: %s: instrumented outcome %q is not in the inventory", rel, id)
		}
		if count > 1 {
			return fmt.Errorf("covergate: %s: outcome %q was instrumented %d times", rel, id, count)
		}
	}
	return nil
}

// ReadHits parses the observations of one instrumented process. The hit file
// records one outcome ID per line; repeated IDs are counted. A missing file is
// an error, not an empty observation set, so an absent measurement cannot be
// mistaken for a measured zero.
func ReadHits(path string) (map[string]uint64, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("covergate: read hits %q: %w", path, err)
	}
	hits := make(map[string]uint64)
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSuffix(line, "\r")
		if line == "" {
			continue
		}
		hits[line]++
	}
	return hits, nil
}

// instrumenter rewrites one parsed file in place and enforces that the IDs it
// emits are exactly the IDs enumerateDecisions derived for that file.
type labelRefs struct {
	breaks    int
	continues int
	gotos     int
}

type funcContext struct {
	refs map[string]labelRefs
}

type instrumenter struct {
	fset    *token.FileSet
	pkg     string
	file    string
	seen    map[string]int
	names   map[string]struct{}
	nameSeq int
	funcs   []*funcContext
}

func collectIdentifiers(file *ast.File) map[string]struct{} {
	names := make(map[string]struct{})
	ast.Inspect(file, func(node ast.Node) bool {
		if ident, ok := node.(*ast.Ident); ok {
			names[ident.Name] = struct{}{}
		}
		return true
	})
	return names
}

func (in *instrumenter) freshName(prefix string) string {
	for {
		name := fmt.Sprintf("%s%d", prefix, in.nameSeq)
		in.nameSeq++
		if _, ok := in.names[name]; ok {
			continue
		}
		in.names[name] = struct{}{}
		return name
	}
}

func (in *instrumenter) funcBody(body *ast.BlockStmt) error {
	in.funcs = append(in.funcs, &funcContext{refs: collectLabelRefs(body)})
	list, err := in.stmts(body.List)
	in.funcs = in.funcs[:len(in.funcs)-1]
	if err != nil {
		return err
	}
	body.List = list
	return nil
}

// collectLabelRefs counts branch references per label in one function body. It
// is statement-only and does not descend into nested function literals, matching
// label scope: a branch inside a literal cannot target an outer label.
func collectLabelRefs(body *ast.BlockStmt) map[string]labelRefs {
	refs := make(map[string]labelRefs)
	var walkList func([]ast.Stmt)
	var walkStmt func(ast.Stmt)
	walkList = func(list []ast.Stmt) {
		for _, stmt := range list {
			walkStmt(stmt)
		}
	}
	walkStmt = func(stmt ast.Stmt) {
		switch n := stmt.(type) {
		case *ast.BranchStmt:
			if n.Label == nil {
				return
			}
			entry := refs[n.Label.Name]
			switch n.Tok {
			case token.BREAK:
				entry.breaks++
			case token.CONTINUE:
				entry.continues++
			case token.GOTO:
				entry.gotos++
			}
			refs[n.Label.Name] = entry
		case *ast.BlockStmt:
			walkList(n.List)
		case *ast.IfStmt:
			walkList(n.Body.List)
			if n.Else != nil {
				walkStmt(n.Else)
			}
		case *ast.ForStmt:
			walkList(n.Body.List)
		case *ast.RangeStmt:
			walkList(n.Body.List)
		case *ast.SwitchStmt:
			if n.Body != nil {
				for _, clauseStmt := range n.Body.List {
					if clause, ok := clauseStmt.(*ast.CaseClause); ok {
						walkList(clause.Body)
					}
				}
			}
		case *ast.TypeSwitchStmt:
			if n.Body != nil {
				for _, clauseStmt := range n.Body.List {
					if clause, ok := clauseStmt.(*ast.CaseClause); ok {
						walkList(clause.Body)
					}
				}
			}
		case *ast.SelectStmt:
			if n.Body != nil {
				for _, clauseStmt := range n.Body.List {
					if clause, ok := clauseStmt.(*ast.CommClause); ok {
						walkList(clause.Body)
					}
				}
			}
		case *ast.LabeledStmt:
			walkStmt(n.Stmt)
		}
	}
	if body != nil {
		walkList(body.List)
	}
	return refs
}

// keepLabel reports whether a label on an instrumented range still has a
// non-break reference after target breaks are rewritten to goto. A label used
// only by breaks would become unused and break the generated build, so the
// caller drops it; continues and gotos keep their original meaning.
func (in *instrumenter) keepLabel(name string) (bool, error) {
	if len(in.funcs) == 0 {
		return false, errors.New("labeled statement outside a function body")
	}
	refs := in.funcs[len(in.funcs)-1].refs[name]
	return refs.continues > 0 || refs.gotos > 0, nil
}

func (in *instrumenter) id(node ast.Node, edge string) string {
	return outcomeFor(in.pkg, in.file, in.fset, node, edge).ID()
}

func (in *instrumenter) position(node ast.Node) string {
	return in.fset.PositionFor(node.Pos(), false).String()
}

func (in *instrumenter) record(id string) {
	in.seen[id]++
}

type commentSpan struct {
	start token.Pos
	end   token.Pos
}

// instrumentedCommentSpans returns the regions whose comments are removed from
// the generated copy: function bodies and package-level var initializer
// expressions. It must run before instrumentation rewrites any expression.
// Declaration validation belongs to fileAST; unsupported declaration types are
// simply not comment-span carriers here.
func instrumentedCommentSpans(file *ast.File) []commentSpan {
	var spans []commentSpan
	for _, decl := range file.Decls {
		switch n := decl.(type) {
		case *ast.FuncDecl:
			if n.Body != nil {
				spans = append(spans, commentSpan{n.Body.Lbrace, n.Body.Rbrace})
			}
		case *ast.GenDecl:
			if n.Tok != token.VAR {
				continue
			}
			for _, spec := range n.Specs {
				value, ok := spec.(*ast.ValueSpec)
				if !ok {
					continue
				}
				for _, expr := range value.Values {
					if expr != nil {
						spans = append(spans, commentSpan{expr.Pos(), expr.End()})
					}
				}
			}
		}
	}
	return spans
}

// filterInstrumentedComments drops comments inside the given regions. The
// printer positions comments relative to the injected no-position
// instrumentation nodes; an ordinary comment there can be moved into an
// injected call and force a newline before ")", which is a syntax error. Build
// constraints, //go:embed, //go:linkname and similar directives live at file or
// declaration level and are kept.
func filterInstrumentedComments(file *ast.File, spans []commentSpan) {
	kept := file.Comments[:0]
	for _, group := range file.Comments {
		drop := false
		for _, region := range spans {
			if group.Pos() <= region.end && group.End() >= region.start {
				drop = true
				break
			}
		}
		if !drop {
			kept = append(kept, group)
		}
	}
	file.Comments = kept
}

func rejectCgo(file *ast.File) error {
	for _, spec := range file.Imports {
		if spec.Path != nil && spec.Path.Value == `"C"` {
			return errors.New("unsupported cgo source; cgo preamble comments are semantic and cannot be instrumented safely")
		}
	}
	return nil
}

func (in *instrumenter) fileAST(file *ast.File) error {
	for _, decl := range file.Decls {
		if err := in.decl(decl); err != nil {
			return err
		}
	}
	return nil
}

func (in *instrumenter) decl(decl ast.Decl) error {
	switch n := decl.(type) {
	case *ast.FuncDecl:
		if n.Body == nil {
			return nil
		}
		return in.funcBody(n.Body)
	case *ast.GenDecl:
		return in.genDecl(n)
	default:
		return fmt.Errorf("unsupported declaration %T", decl)
	}
}

func (in *instrumenter) genDecl(decl *ast.GenDecl) error {
	switch decl.Tok {
	case token.IMPORT:
		return nil
	case token.CONST, token.TYPE:
		for _, spec := range decl.Specs {
			if err := in.rejectCompileTimeDecision(spec); err != nil {
				return err
			}
		}
		return nil
	case token.VAR:
		for _, spec := range decl.Specs {
			value, ok := spec.(*ast.ValueSpec)
			if !ok {
				return fmt.Errorf("unsupported var spec %T", spec)
			}
			for index := range value.Values {
				expr, err := in.expr(value.Values[index])
				if err != nil {
					return err
				}
				value.Values[index] = expr
			}
		}
		return nil
	default:
		return fmt.Errorf("unsupported declaration token %s", decl.Tok)
	}
}

// rejectCompileTimeDecision fails closed on decisions that only exist while
// compiling. F2a inventories them from the AST, but they have no runtime
// evaluation an instrumented build could record, so the denominator could never
// be satisfied.
func (in *instrumenter) rejectCompileTimeDecision(spec ast.Spec) error {
	var found string
	ast.Inspect(spec, func(node ast.Node) bool {
		if found != "" {
			return false
		}
		switch n := node.(type) {
		case *ast.BinaryExpr:
			if n.Op == token.LAND || n.Op == token.LOR {
				found = fmt.Sprintf("short-circuit at %s", in.position(n))
			}
		case *ast.IfStmt, *ast.ForStmt, *ast.RangeStmt, *ast.SwitchStmt, *ast.TypeSwitchStmt, *ast.SelectStmt:
			found = fmt.Sprintf("control-flow decision at %s", in.position(node))
		}
		return found == ""
	})
	if found != "" {
		return fmt.Errorf("covergate: unsupported decision in constant/type declaration (%s); "+
			"compile-time decisions have no runtime evaluation to record", found)
	}
	return nil
}

func (in *instrumenter) stmts(list []ast.Stmt) ([]ast.Stmt, error) {
	out := make([]ast.Stmt, 0, len(list))
	for _, stmt := range list {
		generated, err := in.stmt(stmt)
		if err != nil {
			return nil, err
		}
		out = append(out, generated...)
	}
	return out, nil
}

func (in *instrumenter) stmt(stmt ast.Stmt) ([]ast.Stmt, error) {
	switch n := stmt.(type) {
	case *ast.BlockStmt:
		list, err := in.stmts(n.List)
		if err != nil {
			return nil, err
		}
		n.List = list
		return []ast.Stmt{n}, nil

	case *ast.IfStmt:
		if n.Init != nil {
			initStmt, err := in.single(n.Init)
			if err != nil {
				return nil, err
			}
			n.Init = initStmt
		}
		if value, ok := constantBoolValue(n.Cond); ok {
			unreachable := edgeFalse
			if !value {
				unreachable = edgeTrue
			}
			return nil, fmt.Errorf("covergate: unsupported constant if condition at %s (always %t); the %s outcome can never be measured, so the fixed denominator is unsatisfiable; make the condition dynamic", in.position(n.Cond), value, unreachable)
		}
		cond, err := in.expr(n.Cond)
		if err != nil {
			return nil, err
		}
		n.Cond = cond

		if n.Body == nil {
			return nil, errors.New("if statement has no body")
		}
		body, err := in.stmts(n.Body.List)
		if err != nil {
			return nil, err
		}
		n.Body.List = append([]ast.Stmt{in.hit(in.id(n, edgeTrue))}, body...)

		falseID := in.id(n, edgeFalse)
		switch els := n.Else.(type) {
		case nil:
			n.Else = &ast.BlockStmt{List: []ast.Stmt{in.hit(falseID)}}
		case *ast.BlockStmt:
			elseBody, err := in.stmts(els.List)
			if err != nil {
				return nil, err
			}
			els.List = append([]ast.Stmt{in.hit(falseID)}, elseBody...)
		case *ast.IfStmt:
			elseStmt, err := in.single(els)
			if err != nil {
				return nil, err
			}
			n.Else = &ast.BlockStmt{List: []ast.Stmt{in.hit(falseID), elseStmt}}
		default:
			return nil, fmt.Errorf("unsupported else statement %T", n.Else)
		}
		return []ast.Stmt{n}, nil

	case *ast.ForStmt:
		if n.Init != nil {
			initStmt, err := in.single(n.Init)
			if err != nil {
				return nil, err
			}
			n.Init = initStmt
		}
		if n.Post != nil {
			postStmt, err := in.single(n.Post)
			if err != nil {
				return nil, err
			}
			n.Post = postStmt
		}
		if n.Cond != nil {
			if value, ok := constantBoolValue(n.Cond); ok {
				unreachable := edgeLoopExit
				if !value {
					unreachable = edgeLoopBody
				}
				return nil, fmt.Errorf("covergate: unsupported constant for condition at %s (always %t); the %s outcome can never be measured, so the fixed denominator is unsatisfiable; make the condition dynamic", in.position(n.Cond), value, unreachable)
			}
			cond, err := in.expr(n.Cond)
			if err != nil {
				return nil, err
			}
			exitID := in.id(n, edgeLoopExit)
			in.record(exitID)
			n.Cond = in.call("covergateLoopCond", stringLit(exitID), cond)
		}
		if n.Body == nil {
			return nil, errors.New("for statement has no body")
		}
		body, err := in.stmts(n.Body.List)
		if err != nil {
			return nil, err
		}
		n.Body.List = append([]ast.Stmt{in.hit(in.id(n, edgeLoopBody))}, body...)
		return []ast.Stmt{n}, nil

	case *ast.RangeStmt:
		return in.rangeStmt(n, nil)

	case *ast.SwitchStmt:
		if err := in.rejectConstantSwitch(n); err != nil {
			return nil, err
		}
		if n.Init != nil {
			initStmt, err := in.single(n.Init)
			if err != nil {
				return nil, err
			}
			n.Init = initStmt
		}
		if n.Tag != nil {
			tag, err := in.expr(n.Tag)
			if err != nil {
				return nil, err
			}
			n.Tag = tag
		}
		if n.Body == nil {
			return nil, errors.New("switch statement has no body")
		}
		clauses, err := in.clauses(n.Body.List, n)
		if err != nil {
			return nil, err
		}
		n.Body.List = clauses
		return []ast.Stmt{n}, nil

	case *ast.TypeSwitchStmt:
		if n.Init != nil {
			initStmt, err := in.single(n.Init)
			if err != nil {
				return nil, err
			}
			n.Init = initStmt
		}
		if n.Assign != nil {
			assign, err := in.single(n.Assign)
			if err != nil {
				return nil, err
			}
			n.Assign = assign
		}
		if n.Body == nil {
			return nil, errors.New("type switch statement has no body")
		}
		clauses, err := in.clauses(n.Body.List, n)
		if err != nil {
			return nil, err
		}
		n.Body.List = clauses
		return []ast.Stmt{n}, nil

	case *ast.SelectStmt:
		if n.Body == nil {
			return nil, errors.New("select statement has no body")
		}
		if len(n.Body.List) == 0 {
			return nil, errors.New("select statement has no alternatives")
		}
		clauses := make([]ast.Stmt, 0, len(n.Body.List))
		for _, stmt := range n.Body.List {
			clause, ok := stmt.(*ast.CommClause)
			if !ok {
				return nil, fmt.Errorf("unsupported select clause %T", stmt)
			}
			if clause.Comm != nil {
				comm, err := in.single(clause.Comm)
				if err != nil {
					return nil, err
				}
				clause.Comm = comm
			}
			body, err := in.stmts(clause.Body)
			if err != nil {
				return nil, err
			}
			edge := edgeCase
			if clause.Comm == nil {
				edge = edgeDefault
			}
			clause.Body = append([]ast.Stmt{in.hit(in.id(clause, edge))}, body...)
			clauses = append(clauses, clause)
		}
		n.Body.List = clauses
		return []ast.Stmt{n}, nil

	case *ast.LabeledStmt:
		labels := make([]string, 0, 2)
		nodes := make([]*ast.LabeledStmt, 0, 2)
		innermost := n
		for {
			labels = append(labels, innermost.Label.Name)
			nodes = append(nodes, innermost)
			next, ok := innermost.Stmt.(*ast.LabeledStmt)
			if !ok {
				break
			}
			innermost = next
		}
		if rangeStmt, ok := innermost.Stmt.(*ast.RangeStmt); ok {
			generated, err := in.rangeStmt(rangeStmt, labels)
			if err != nil {
				return nil, err
			}
			kept := make([]*ast.LabeledStmt, 0, len(nodes))
			for _, node := range nodes {
				keep, err := in.keepLabel(node.Label.Name)
				if err != nil {
					return nil, err
				}
				if keep {
					kept = append(kept, node)
				}
			}
			var labeled ast.Stmt = generated[0]
			for index := len(kept) - 1; index >= 0; index-- {
				labeled = &ast.LabeledStmt{Label: kept[index].Label, Colon: kept[index].Colon, Stmt: labeled}
			}
			return append([]ast.Stmt{labeled}, generated[1:]...), nil
		}
		inner, err := in.stmt(n.Stmt)
		if err != nil {
			return nil, err
		}
		n.Stmt = inner[0]
		return append([]ast.Stmt{n}, inner[1:]...), nil

	case *ast.ReturnStmt:
		for index := range n.Results {
			result, err := in.expr(n.Results[index])
			if err != nil {
				return nil, err
			}
			n.Results[index] = result
		}
		return []ast.Stmt{n}, nil

	case *ast.AssignStmt:
		for index := range n.Lhs {
			lhs, err := in.expr(n.Lhs[index])
			if err != nil {
				return nil, err
			}
			n.Lhs[index] = lhs
		}
		for index := range n.Rhs {
			rhs, err := in.expr(n.Rhs[index])
			if err != nil {
				return nil, err
			}
			n.Rhs[index] = rhs
		}
		return []ast.Stmt{n}, nil

	case *ast.ExprStmt:
		expr, err := in.expr(n.X)
		if err != nil {
			return nil, err
		}
		n.X = expr
		return []ast.Stmt{n}, nil

	case *ast.IncDecStmt:
		expr, err := in.expr(n.X)
		if err != nil {
			return nil, err
		}
		n.X = expr
		return []ast.Stmt{n}, nil

	case *ast.SendStmt:
		channel, err := in.expr(n.Chan)
		if err != nil {
			return nil, err
		}
		n.Chan = channel
		value, err := in.expr(n.Value)
		if err != nil {
			return nil, err
		}
		n.Value = value
		return []ast.Stmt{n}, nil

	case *ast.GoStmt:
		// expr always returns the same *ast.CallExpr for this field and rewrites
		// it in place, so no re-assertion is needed.
		if _, err := in.expr(n.Call); err != nil {
			return nil, err
		}
		return []ast.Stmt{n}, nil

	case *ast.DeferStmt:
		if _, err := in.expr(n.Call); err != nil {
			return nil, err
		}
		return []ast.Stmt{n}, nil

	case *ast.DeclStmt:
		decl, ok := n.Decl.(*ast.GenDecl)
		if !ok {
			return nil, fmt.Errorf("unsupported declaration statement %T", n.Decl)
		}
		if err := in.genDecl(decl); err != nil {
			return nil, err
		}
		return []ast.Stmt{n}, nil

	case *ast.BranchStmt, *ast.EmptyStmt:
		return []ast.Stmt{n}, nil

	case *ast.BadStmt:
		return nil, errors.New("bad statement")

	default:
		return nil, fmt.Errorf("unsupported statement %T", stmt)
	}
}

func (in *instrumenter) clauses(list []ast.Stmt, owner ast.Node) ([]ast.Stmt, error) {
	hasDefault := false
	out := make([]ast.Stmt, 0, len(list)+1)
	for _, stmt := range list {
		clause, ok := stmt.(*ast.CaseClause)
		if !ok {
			return nil, fmt.Errorf("unsupported switch clause %T", stmt)
		}
		for index := range clause.List {
			expr, err := in.expr(clause.List[index])
			if err != nil {
				return nil, err
			}
			clause.List[index] = expr
		}
		body, err := in.stmts(clause.Body)
		if err != nil {
			return nil, err
		}
		edge := edgeCase
		if clause.List == nil {
			hasDefault = true
			edge = edgeDefault
		}
		clause.Body = append([]ast.Stmt{in.hit(in.id(clause, edge))}, body...)
		out = append(out, clause)
	}
	if !hasDefault {
		noMatch := in.hit(in.id(owner, edgeNoMatch))
		out = append(out, &ast.CaseClause{Body: []ast.Stmt{noMatch}})
	}
	return out, nil
}

func (in *instrumenter) single(stmt ast.Stmt) (ast.Stmt, error) {
	list, err := in.stmt(stmt)
	if err != nil {
		return nil, err
	}
	if len(list) != 1 {
		return nil, fmt.Errorf("covergate: statement expanded to %d statements where one was required", len(list))
	}
	return list[0], nil
}

func (in *instrumenter) hit(id string) ast.Stmt {
	in.record(id)
	return &ast.ExprStmt{X: in.call("covergateHit", stringLit(id))}
}

func (in *instrumenter) expr(expr ast.Expr) (ast.Expr, error) {
	switch n := expr.(type) {
	case nil:
		return nil, nil
	case *ast.BadExpr:
		return nil, errors.New("bad expression")

	case *ast.BinaryExpr:
		return in.binary(n)

	case *ast.ParenExpr:
		inner, err := in.expr(n.X)
		if err != nil {
			return nil, err
		}
		n.X = inner

	case *ast.CallExpr:
		fun, err := in.expr(n.Fun)
		if err != nil {
			return nil, err
		}
		n.Fun = fun
		for index := range n.Args {
			arg, err := in.expr(n.Args[index])
			if err != nil {
				return nil, err
			}
			n.Args[index] = arg
		}

	case *ast.SelectorExpr:
		sel, err := in.expr(n.X)
		if err != nil {
			return nil, err
		}
		n.X = sel

	case *ast.IndexExpr:
		x, err := in.expr(n.X)
		if err != nil {
			return nil, err
		}
		n.X = x
		index, err := in.expr(n.Index)
		if err != nil {
			return nil, err
		}
		n.Index = index

	case *ast.IndexListExpr:
		x, err := in.expr(n.X)
		if err != nil {
			return nil, err
		}
		n.X = x
		for index := range n.Indices {
			item, err := in.expr(n.Indices[index])
			if err != nil {
				return nil, err
			}
			n.Indices[index] = item
		}

	case *ast.SliceExpr:
		x, err := in.expr(n.X)
		if err != nil {
			return nil, err
		}
		n.X = x
		for _, part := range []*ast.Expr{&n.Low, &n.High, &n.Max} {
			item, err := in.expr(*part)
			if err != nil {
				return nil, err
			}
			*part = item
		}

	case *ast.TypeAssertExpr:
		x, err := in.expr(n.X)
		if err != nil {
			return nil, err
		}
		n.X = x

	case *ast.StarExpr:
		x, err := in.expr(n.X)
		if err != nil {
			return nil, err
		}
		n.X = x

	case *ast.UnaryExpr:
		x, err := in.expr(n.X)
		if err != nil {
			return nil, err
		}
		n.X = x

	case *ast.CompositeLit:
		for index := range n.Elts {
			elt, err := in.expr(n.Elts[index])
			if err != nil {
				return nil, err
			}
			n.Elts[index] = elt
		}

	case *ast.KeyValueExpr:
		key, err := in.expr(n.Key)
		if err != nil {
			return nil, err
		}
		n.Key = key
		value, err := in.expr(n.Value)
		if err != nil {
			return nil, err
		}
		n.Value = value

	case *ast.FuncLit:
		if n.Body == nil {
			return nil, errors.New("function literal has no body")
		}
		if err := in.funcBody(n.Body); err != nil {
			return nil, err
		}

	case *ast.Ellipsis:
		if n.Elt != nil {
			elt, err := in.expr(n.Elt)
			if err != nil {
				return nil, err
			}
			n.Elt = elt
		}

	case *ast.Ident, *ast.BasicLit:
		// Leaves.

	case *ast.ArrayType, *ast.StructType, *ast.FuncType, *ast.InterfaceType, *ast.MapType, *ast.ChanType:
		// Type expressions have no runtime decisions. If F2a enumerated one
		// here, the exact inventory check above reports the missing emitted ID.

	default:
		return nil, fmt.Errorf("unsupported expression %T", expr)
	}
	return expr, nil
}

func (in *instrumenter) binary(expr *ast.BinaryExpr) (ast.Expr, error) {
	if expr.Op != token.LAND && expr.Op != token.LOR {
		left, err := in.expr(expr.X)
		if err != nil {
			return nil, err
		}
		expr.X = left
		right, err := in.expr(expr.Y)
		if err != nil {
			return nil, err
		}
		expr.Y = right
		return expr, nil
	}

	if value, ok := constantBoolValue(expr.X); ok {
		unreachable := edgeShortCircuitSkipped
		if (expr.Op == token.LAND && !value) || (expr.Op == token.LOR && value) {
			unreachable = edgeShortCircuitEvaluated
		}
		return nil, fmt.Errorf("covergate: unsupported constant short-circuit left operand (%t) at %s; the %s outcome can never be measured; make the left operand dynamic", value, in.position(expr.X), unreachable)
	}

	// Derive both IDs from the original right operand before rewriting any
	// child, so //line directives and replacing n.Y cannot drift identity.
	evaluatedID := in.id(expr.Y, edgeShortCircuitEvaluated)
	skippedID := in.id(expr.Y, edgeShortCircuitSkipped)

	left, err := in.expr(expr.X)
	if err != nil {
		return nil, err
	}
	right, err := in.expr(expr.Y)
	if err != nil {
		return nil, err
	}

	in.record(evaluatedID)
	in.record(skippedID)
	helper := "covergateAndLeft"
	if expr.Op == token.LOR {
		helper = "covergateOrLeft"
	}
	expr.X = in.call(helper, stringLit(evaluatedID), stringLit(skippedID), left)
	expr.Y = right
	return expr, nil
}

// constantValue reports a provably compile-time value for literal-based
// expressions. Named constants, conversions, shifts, and selector constants are
// intentionally not resolved; the collector may add type-aware detection later.
// It never guesses: an unrecognized or invalid expression reports ok=false.
func constantValue(expr ast.Expr) (constant.Value, bool) {
	switch n := expr.(type) {
	case *ast.BasicLit:
		value := constant.MakeFromLiteral(n.Value, n.Kind, 0)
		if value.Kind() == constant.Unknown {
			return nil, false
		}
		return value, true
	case *ast.Ident:
		switch n.Name {
		case "true":
			return constant.MakeBool(true), true
		case "false":
			return constant.MakeBool(false), true
		}
	case *ast.ParenExpr:
		return constantValue(n.X)
	case *ast.UnaryExpr:
		value, ok := constantValue(n.X)
		if !ok {
			return nil, false
		}
		return constantUnary(n.Op, value)
	case *ast.BinaryExpr:
		return constantBinary(n)
	}
	return nil, false
}

func constantUnary(op token.Token, value constant.Value) (result constant.Value, ok bool) {
	defer func() {
		if recover() != nil {
			result, ok = nil, false
		}
	}()
	switch op {
	case token.ADD, token.SUB, token.XOR:
		switch value.Kind() {
		case constant.Int, constant.Float, constant.Complex:
			return constant.UnaryOp(op, value, 0), true
		}
	case token.NOT:
		if value.Kind() == constant.Bool {
			return constant.UnaryOp(token.NOT, value, 0), true
		}
	}
	return nil, false
}

func constantBinary(expr *ast.BinaryExpr) (result constant.Value, ok bool) {
	defer func() {
		if recover() != nil {
			result, ok = nil, false
		}
	}()
	left, leftOK := constantValue(expr.X)
	right, rightOK := constantValue(expr.Y)
	if !leftOK || !rightOK {
		return nil, false
	}
	switch expr.Op {
	case token.LAND, token.LOR:
		if left.Kind() != constant.Bool || right.Kind() != constant.Bool {
			return nil, false
		}
		a, b := constant.BoolVal(left), constant.BoolVal(right)
		if expr.Op == token.LAND {
			return constant.MakeBool(a && b), true
		}
		return constant.MakeBool(a || b), true
	case token.EQL, token.NEQ, token.LSS, token.LEQ, token.GTR, token.GEQ:
		if !constantComparable(left, right) {
			return nil, false
		}
		return constant.MakeBool(constant.Compare(left, expr.Op, right)), true
	case token.ADD, token.SUB, token.MUL, token.QUO, token.REM, token.AND, token.OR, token.XOR, token.AND_NOT:
		return constant.BinaryOp(left, expr.Op, right), true
	}
	return nil, false
}

func constantComparable(left, right constant.Value) bool {
	if left.Kind() == right.Kind() {
		return true
	}
	numeric := func(kind constant.Kind) bool {
		return kind == constant.Int || kind == constant.Float
	}
	return numeric(left.Kind()) && numeric(right.Kind())
}

func constantBoolValue(expr ast.Expr) (bool, bool) {
	if value, ok := constantValue(expr); ok && value.Kind() == constant.Bool {
		return constant.BoolVal(value), true
	}
	// A literal false dominates && and a literal true dominates ||, even when
	// the other operand is dynamic: the condition's value is still fixed.
	if binary, ok := expr.(*ast.BinaryExpr); ok {
		switch binary.Op {
		case token.LAND:
			if value, ok := constantBoolValue(binary.X); ok && !value {
				return false, true
			}
			if value, ok := constantBoolValue(binary.Y); ok && !value {
				return false, true
			}
		case token.LOR:
			if value, ok := constantBoolValue(binary.X); ok && value {
				return true, true
			}
			if value, ok := constantBoolValue(binary.Y); ok && value {
				return true, true
			}
		}
	}
	return false, false
}

func constantEqual(left, right constant.Value) (bool, bool) {
	if left == nil || right == nil {
		return false, false
	}
	if left.Kind() == constant.Unknown || right.Kind() == constant.Unknown {
		return false, false
	}
	if !constantComparable(left, right) {
		return false, false
	}
	return constant.Compare(left, token.EQL, right), true
}

// rejectConstantSwitch fails closed when a constant tag and constant case
// expressions prove that at least one alternative edge can never be taken.
// Dynamic cases are treated as possibly matching, so `switch true { case x: }`
// is allowed; only a provably dead constant case, a constant case that always
// matches, or a clause after such a case is rejected.
func (in *instrumenter) rejectConstantSwitch(n *ast.SwitchStmt) error {
	if n.Body == nil {
		return nil
	}
	tag := constant.MakeBool(true)
	tagOK := true
	if n.Tag != nil {
		if value, ok := constantBoolValue(n.Tag); ok {
			tag = constant.MakeBool(value)
		} else {
			tag, tagOK = constantValue(n.Tag)
		}
	}
	if !tagOK {
		return nil
	}
	for _, stmt := range n.Body.List {
		clause, ok := stmt.(*ast.CaseClause)
		if !ok {
			return nil
		}
		if clause.List == nil {
			continue
		}
		hasDynamic, hasMatch, hasDead := false, false, false
		for _, expr := range clause.List {
			value, ok := constantValue(expr)
			if !ok {
				hasDynamic = true
				continue
			}
			equal, comparable := constantEqual(value, tag)
			if !comparable {
				hasDynamic = true
				continue
			}
			if equal {
				hasMatch = true
			} else {
				hasDead = true
			}
		}
		if hasMatch {
			return in.constantSwitchError(n, "a constant case always matches, so the remaining alternatives are unreachable")
		}
		if hasDead && !hasDynamic {
			return in.constantSwitchError(n, "a case can never match the constant tag")
		}
	}
	return nil
}

func (in *instrumenter) constantSwitchError(n *ast.SwitchStmt, reason string) error {
	return fmt.Errorf("covergate: unsupported constant switch at %s: %s; the fixed denominator cannot be satisfied; remove the constant decision or make every alternative observable", in.position(n), reason)
}

// rangeStmt instruments a range loop. The original range operand is left in
// place: Go deliberately skips evaluating a constant-length array operand when
// the loop has at most one iteration variable, and wrapping it would introduce a
// nil-receiver or nil-pointer panic. Instead, target breaks are rewritten to a
// generated local goto label placed after the exit hit. Normal exhaustion falls
// through to the hit; a target break jumps over it. The label is generated
// fresh and the goto stays inside the same block with no intervening
// declarations.
func (in *instrumenter) rangeStmt(n *ast.RangeStmt, labels []string) ([]ast.Stmt, error) {
	if n.Body == nil {
		return nil, errors.New("range statement has no body")
	}
	target, err := in.expr(n.X)
	if err != nil {
		return nil, err
	}
	body, err := in.stmts(n.Body.List)
	if err != nil {
		return nil, err
	}
	body = append([]ast.Stmt{in.hit(in.id(n, edgeLoopBody))}, body...)

	exitLabel := in.freshName("covergateRangeExit")
	rewritten, count := in.rewriteRangeBreaks(body, labels, exitLabel)
	n.X = target
	n.Body.List = rewritten

	exitID := in.id(n, edgeLoopExit)
	stmts := []ast.Stmt{n, in.hit(exitID)}
	if count > 0 {
		stmts = append(stmts, &ast.LabeledStmt{
			Label: ast.NewIdent(exitLabel),
			Stmt:  &ast.EmptyStmt{},
		})
	}
	return stmts, nil
}

// rewriteRangeBreaks redirects only breaks that target the range identified by
// labels to the generated exit label. It walks statements only: break
// statements cannot live in expressions, and deliberately not descending into
// function literals prevents a closure-local break from being attributed to an
// outer range. Nested switches and loops still allow labeled breaks that target
// the outer range to be found. The body has already passed in.stmts, which
// rejects unsupported statement shapes, so this traversal cannot fail.
func (in *instrumenter) rewriteRangeBreaks(stmts []ast.Stmt, labels []string, exitLabel string) ([]ast.Stmt, int) {
	labelSet := make(map[string]struct{}, len(labels))
	for _, label := range labels {
		labelSet[label] = struct{}{}
	}
	count := 0
	redirect := func(branch *ast.BranchStmt) {
		branch.Tok = token.GOTO
		branch.Label = ast.NewIdent(exitLabel)
	}
	targets := func(branch *ast.BranchStmt, nested bool) bool {
		if branch.Tok != token.BREAK {
			return false
		}
		if branch.Label != nil {
			_, ok := labelSet[branch.Label.Name]
			return ok
		}
		return !nested
	}
	var walkList func([]ast.Stmt, bool) []ast.Stmt
	var walkStmt func(ast.Stmt, bool) ast.Stmt
	walkList = func(list []ast.Stmt, nested bool) []ast.Stmt {
		out := make([]ast.Stmt, 0, len(list))
		for _, stmt := range list {
			out = append(out, walkStmt(stmt, nested))
		}
		return out
	}
	walkStmt = func(stmt ast.Stmt, nested bool) ast.Stmt {
		switch n := stmt.(type) {
		case *ast.BranchStmt:
			if targets(n, nested) {
				count++
				redirect(n)
			}
			return n
		case *ast.BlockStmt:
			n.List = walkList(n.List, nested)
			return n
		case *ast.IfStmt:
			n.Body.List = walkList(n.Body.List, nested)
			switch els := n.Else.(type) {
			case *ast.BlockStmt:
				els.List = walkList(els.List, nested)
			case *ast.IfStmt:
				n.Else = walkStmt(els, nested)
			}
			return n
		case *ast.ForStmt:
			n.Body.List = walkList(n.Body.List, true)
			return n
		case *ast.RangeStmt:
			n.Body.List = walkList(n.Body.List, true)
			return n
		case *ast.SwitchStmt:
			if n.Body != nil {
				n.Body.List = walkList(n.Body.List, true)
			}
			return n
		case *ast.TypeSwitchStmt:
			if n.Body != nil {
				n.Body.List = walkList(n.Body.List, true)
			}
			return n
		case *ast.SelectStmt:
			if n.Body != nil {
				n.Body.List = walkList(n.Body.List, true)
			}
			return n
		case *ast.CaseClause:
			n.Body = walkList(n.Body, true)
			return n
		case *ast.CommClause:
			n.Body = walkList(n.Body, true)
			return n
		case *ast.LabeledStmt:
			if branch, ok := n.Stmt.(*ast.BranchStmt); ok && targets(branch, nested) {
				count++
				redirect(branch)
				return n
			}
			n.Stmt = walkStmt(n.Stmt, nested)
			return n
		default:
			// Do not descend into expressions, declarations, go/defer calls, or
			// nested function literals: a break there cannot target this range.
			return stmt
		}
	}
	return walkList(stmts, false), count
}

func stringLit(value string) *ast.BasicLit {
	return &ast.BasicLit{Kind: token.STRING, Value: strconv.Quote(value)}
}

func (in *instrumenter) call(name string, args ...ast.Expr) *ast.CallExpr {
	return &ast.CallExpr{Fun: ast.NewIdent(name), Args: args}
}

const runtimeTemplate = `// Code generated by covergate instrumentation; DO NOT EDIT.
package %s

import (
	"os"
	"path/filepath"
	"strconv"
	"sync"
)

var (
	covergateOnce sync.Once
	covergateFile *os.File
	covergateMu   sync.Mutex
	covergateSkip bool
)

func covergateHitsPath() (string, bool) {
	if path := os.Getenv("%s"); path != "" {
		return path, true
	}
	if dir := os.Getenv("%s"); dir != "" {
		return filepath.Join(dir, "covergate-"+strconv.Itoa(os.Getpid())+".hits"), true
	}
	return "", false
}

func covergateHit(id string) {
	covergateOnce.Do(func() {
		path, ok := covergateHitsPath()
		if !ok {
			covergateSkip = true
			return
		}
		file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err != nil {
			panic("covergate: open hits file: " + err.Error())
		}
		covergateFile = file
	})
	if covergateSkip {
		return
	}
	line := id + "\n"
	covergateMu.Lock()
	written, err := covergateFile.WriteString(line)
	covergateMu.Unlock()
	if err != nil {
		panic("covergate: write hit: " + err.Error())
	}
	if written != len(line) {
		panic("covergate: short hit write")
	}
}

func covergateLoopCond[T ~bool](exitID string, value T) T {
	if !value {
		covergateHit(exitID)
	}
	return value
}

func covergateAndLeft[T ~bool](evaluatedID, skippedID string, value T) T {
	if value {
		covergateHit(evaluatedID)
	} else {
		covergateHit(skippedID)
	}
	return value
}

func covergateOrLeft[T ~bool](evaluatedID, skippedID string, value T) T {
	if value {
		covergateHit(skippedID)
	} else {
		covergateHit(evaluatedID)
	}
	return value
}
`

func runtimeSource(pkg string) string {
	return fmt.Sprintf(runtimeTemplate, pkg, HitsEnvVar, HitsDirEnvVar)
}
