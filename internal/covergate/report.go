package covergate

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
)

// Report wire schemas. inventory.json freezes the denominator and source
// provenance; report.json records only measurements for that same inventory.
// They are kept side by side in the --out directory.
const (
	InventorySchema = "covergate.inventory/v1"
	ReportSchema    = "covergate.report/v1"
	FailureSchema   = "covergate.failure/v1"

	StatusPass = "pass"
	StatusFail = "fail"
)

// Platform identifies the native Go target that selected and measured sources.
type Platform struct {
	GOOS   string `json:"goos"`
	GOARCH string `json:"goarch"`
}

// ModuleIdentity is the module path only: source paths stay module-relative.
type ModuleIdentity struct {
	Path string `json:"path"`
}

// CommitProvenance records the exact CI expectation and the actual checkout.
// GITHUB_SHA supplies Expected in CI; Actual is the checked-out HEAD. Local mode
// explicitly allows an unborn or dirty checkout. CI mode requires Actual ==
// Expected and no dirty worktree.
type CommitProvenance struct {
	Mode             string `json:"mode"`
	Expected         string `json:"expected"`
	Actual           string `json:"actual"`
	Dirty            bool   `json:"dirty"`
	AllowUncommitted bool   `json:"allow_uncommitted"`
}

// Provenance is duplicated exactly in inventory.json and report.json.
type Provenance struct {
	Commit    CommitProvenance `json:"commit"`
	GoVersion string           `json:"go_version"`
	Build     BuildEnvironment `json:"build"`
}

// BuildEnvironment audits the frozen Go environment used for source selection
// and both test runs.
type BuildEnvironment struct {
	GOFLAGS          string `json:"goflags"`
	GOWORK           string `json:"gowork"`
	GO111Module      string `json:"go111module"`
	StatementGOFLAGS string `json:"statement_goflags"`
	CGOEnabled       string `json:"cgo_enabled"`
	CGOProbeEnabled  string `json:"cgo_probe_enabled"`
	GOENV            string `json:"goenv"`
	GOTOOLCHAIN      string `json:"gotoolchain"`
	GOEXPERIMENT     string `json:"goexperiment"`
	GODEBUG          string `json:"godebug"`
}

// frozenBuildEnvironment is the single build-config contract emitted by Collect
// and required by ValidateInventory/ValidatePair.
func frozenBuildEnvironment() BuildEnvironment {
	return BuildEnvironment{
		GOFLAGS:          "",
		GOWORK:           "off",
		GO111Module:      "on",
		StatementGOFLAGS: statementGoFlags,
		CGOEnabled:       frozenCGOEnabled,
		CGOProbeEnabled:  frozenCGOProbeEnabled,
		GOENV:            frozenGOENV,
		GOTOOLCHAIN:      frozenGOToolchain,
		GOEXPERIMENT:     "",
		GODEBUG:          "",
	}
}

func validateBuildEnvironment(build BuildEnvironment) error {
	expected := frozenBuildEnvironment()
	fields := []struct {
		name string
		got  string
		want string
	}{
		{"goflags", build.GOFLAGS, expected.GOFLAGS},
		{"gowork", build.GOWORK, expected.GOWORK},
		{"go111module", build.GO111Module, expected.GO111Module},
		{"statement_goflags", build.StatementGOFLAGS, expected.StatementGOFLAGS},
		{"cgo_enabled", build.CGOEnabled, expected.CGOEnabled},
		{"cgo_probe_enabled", build.CGOProbeEnabled, expected.CGOProbeEnabled},
		{"goenv", build.GOENV, expected.GOENV},
		{"gotoolchain", build.GOTOOLCHAIN, expected.GOTOOLCHAIN},
		{"goexperiment", build.GOEXPERIMENT, expected.GOEXPERIMENT},
		{"godebug", build.GODEBUG, expected.GODEBUG},
	}
	for _, field := range fields {
		if field.got != field.want {
			return fmt.Errorf(
				"covergate: inventory build config %s = %q, want frozen value %q",
				field.name, field.got, field.want,
			)
		}
	}
	return nil
}

// SourceRecord is one fixed selected production source in inventory.json.
type SourceRecord struct {
	Path   string `json:"path"`
	Digest string `json:"digest"`
}

// InventoryFile is coverage/inventory.json.
type InventoryFile struct {
	Schema     string         `json:"schema"`
	Platform   Platform       `json:"platform"`
	Provenance Provenance     `json:"provenance"`
	Module     ModuleIdentity `json:"module"`
	Sources    []SourceRecord `json:"sources"`
	Decisions  []Outcome      `json:"decisions"`
	Statements []Statement    `json:"statements"`
}

// TestExecution proves tests ran for one measured Go test invocation.
type TestExecution struct {
	Ran      bool     `json:"ran"`
	Cases    int      `json:"cases"`
	Packages []string `json:"packages"`
	HitFiles int      `json:"hit_files,omitempty"`
}

// TestRuns proves both the ordinary statement run and the overlay decision run
// executed tests.
type TestRuns struct {
	Statement TestExecution `json:"statement"`
	Decision  TestExecution `json:"decision"`
}

// StatementCoverage records statement-block hits only; the denominator is in
// inventory.json.
type StatementCoverage struct {
	Measured bool              `json:"measured"`
	Hits     map[string]uint64 `json:"hits"`
	Covered  int               `json:"covered_statements"`
	Total    int               `json:"total_statements"`
}

// DecisionCoverage records decision-outcome hits only; the denominator is in
// inventory.json.
type DecisionCoverage struct {
	Measured bool              `json:"measured"`
	Hits     map[string]uint64 `json:"hits"`
}

// ReportFile is coverage/report.json.
type ReportFile struct {
	Schema          string            `json:"schema"`
	Status          string            `json:"status"`
	Platform        Platform          `json:"platform"`
	Provenance      Provenance        `json:"provenance"`
	InventorySHA256 string            `json:"inventory_sha256"`
	Tests           TestRuns          `json:"tests"`
	Statements      StatementCoverage `json:"statements"`
	Decisions       DecisionCoverage  `json:"decisions"`
}

// FailureFile is coverage/failure.json. It is written only after stale passing
// artifacts have been removed, so it can never be mistaken for a passing run.
type FailureFile struct {
	Schema string `json:"schema"`
	Error  string `json:"error"`
}

// encodeJSON renders one artifact with the schema v1 two-space indentation and
// trailing newline. Every encoder and writer shares this exact byte contract.
func encodeJSON(kind string, value any) ([]byte, error) {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("covergate: encode %s: %w", kind, err)
	}
	return append(data, '\n'), nil
}

func digestBytes(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func writeEncodedJSON(dir, name, kind string, value any) ([]byte, error) {
	data, err := encodeJSON(kind, value)
	if err != nil {
		return nil, err
	}
	if err := writeFileAtomic(filepath.Join(dir, name), data); err != nil {
		return nil, err
	}
	return data, nil
}

// EncodeInventory returns deterministic inventory bytes. Callers must supply
// sorted, unique entries.
func EncodeInventory(inv InventoryFile) ([]byte, error) {
	return encodeJSON("inventory", inv)
}

// DigestInventory returns the SHA-256 of the exact inventory.json bytes.
//
// InventoryFile contains only strings, integers, and slices or structs of
// those, so encoding is total. EncodeInventory remains the checked entry point
// for callers that encode arbitrary values.
func DigestInventory(inv InventoryFile) string {
	data, _ := EncodeInventory(inv)
	return digestBytes(data)
}

// WriteInventory validates and atomically writes inventory.json, returning the
// digest that must appear in report.json.
func WriteInventory(dir string, inv InventoryFile) (string, error) {
	if err := ValidateInventory(inv); err != nil {
		return "", err
	}
	data, err := writeEncodedJSON(dir, "inventory.json", "inventory", inv)
	if err != nil {
		return "", err
	}
	return digestBytes(data), nil
}

// EncodeReport returns deterministic report bytes. Maps are encoded with
// sorted keys by encoding/json.
func EncodeReport(report ReportFile) ([]byte, error) {
	return encodeJSON("report", report)
}

// WriteReport atomically writes report.json.
func WriteReport(dir string, report ReportFile) error {
	_, err := writeEncodedJSON(dir, "report.json", "report", report)
	return err
}

// WriteFailure atomically writes failure.json.
func WriteFailure(dir string, failure error) error {
	_, err := writeEncodedJSON(dir, "failure.json", "failure", FailureFile{
		Schema: FailureSchema,
		Error:  failure.Error(),
	})
	return err
}

// ReadInventory reads inventory.json.
func ReadInventory(path string) (InventoryFile, error) {
	var inv InventoryFile
	if err := readJSON(path, &inv); err != nil {
		return InventoryFile{}, err
	}
	return inv, nil
}

// ReadReport reads report.json.
func ReadReport(path string) (ReportFile, error) {
	var report ReportFile
	if err := readJSON(path, &report); err != nil {
		return ReportFile{}, err
	}
	return report, nil
}

func readJSON(path string, value any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("covergate: read %s: %w", path, err)
	}
	if err := json.Unmarshal(data, value); err != nil {
		return fmt.Errorf("covergate: decode %s: %w", path, err)
	}
	return nil
}

// ValidateInventory checks the fixed-denominator invariants, including sorted
// unique sources, decisions, and statement blocks. Nil decision or statement
// slices are rejected so a missing denominator cannot look like a valid empty
// one; an explicitly empty slice is valid.
func ValidateInventory(inv InventoryFile) error {
	if inv.Schema != InventorySchema {
		return fmt.Errorf("covergate: inventory schema = %q, want %q", inv.Schema, InventorySchema)
	}
	if inv.Platform.GOOS == "" || inv.Platform.GOARCH == "" {
		return errors.New("covergate: inventory has no platform")
	}
	if inv.Module.Path == "" {
		return errors.New("covergate: inventory has no module path")
	}
	if inv.Provenance.GoVersion == "" {
		return errors.New("covergate: inventory has no Go version provenance")
	}
	if inv.Provenance.Commit.Mode != "ci" && inv.Provenance.Commit.Mode != "local" {
		return fmt.Errorf("covergate: inventory commit mode = %q", inv.Provenance.Commit.Mode)
	}
	if err := validateBuildEnvironment(inv.Provenance.Build); err != nil {
		return err
	}
	if len(inv.Sources) == 0 {
		return errors.New("covergate: inventory has no sources")
	}
	if inv.Decisions == nil {
		return errors.New("covergate: nil decision inventory")
	}
	if inv.Statements == nil {
		return errors.New("covergate: nil statement inventory")
	}

	previousSource := ""
	for _, source := range inv.Sources {
		if source.Path == "" || source.Digest == "" {
			return errors.New("covergate: source record is missing path or digest")
		}
		if !moduleRelative(source.Path) {
			return fmt.Errorf("covergate: source %q is not module-relative", source.Path)
		}
		if previousSource != "" && previousSource >= source.Path {
			return fmt.Errorf("covergate: sources are not sorted and unique at %q", source.Path)
		}
		previousSource = source.Path
	}

	decisionIDs := make(map[string]struct{}, len(inv.Decisions))
	var previousDecision *Outcome
	for index := range inv.Decisions {
		outcome := inv.Decisions[index]
		if err := outcome.validate(); err != nil {
			return fmt.Errorf("covergate: invalid decision %+v: %w", outcome, err)
		}
		id := outcome.ID()
		if _, ok := decisionIDs[id]; ok {
			return fmt.Errorf("covergate: duplicate decision %q", id)
		}
		decisionIDs[id] = struct{}{}
		if previousDecision != nil && !outcomeBefore(*previousDecision, outcome) {
			return fmt.Errorf("covergate: decisions are not sorted and unique at %q", id)
		}
		previous := outcome
		previousDecision = &previous
	}

	statementIDs := make(map[string]struct{}, len(inv.Statements))
	var previousStatement *Statement
	for index := range inv.Statements {
		block := inv.Statements[index]
		if err := block.validate(); err != nil {
			return fmt.Errorf("covergate: invalid statement %+v: %w", block, err)
		}
		id := block.ID()
		if _, ok := statementIDs[id]; ok {
			return fmt.Errorf("covergate: duplicate statement %q", id)
		}
		statementIDs[id] = struct{}{}
		if previousStatement != nil && !statementBefore(*previousStatement, block) {
			return fmt.Errorf("covergate: statements are not sorted and unique at %q", id)
		}
		previous := block
		previousStatement = &previous
	}
	return nil
}

func outcomeBefore(a, b Outcome) bool {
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
}

func statementBefore(a, b Statement) bool {
	if a.File != b.File {
		return a.File < b.File
	}
	if a.StartLine != b.StartLine {
		return a.StartLine < b.StartLine
	}
	if a.StartColumn != b.StartColumn {
		return a.StartColumn < b.StartColumn
	}
	if a.EndLine != b.EndLine {
		return a.EndLine < b.EndLine
	}
	return a.EndColumn < b.EndColumn
}

func moduleRelative(name string) bool {
	return name != "" && name != "." && name != ".." &&
		!strings.HasPrefix(name, "/") && !strings.HasPrefix(name, "../") &&
		!strings.Contains(name, "\\")
}

// ValidatePair verifies that report.json is a complete measurement of exactly
// the supplied inventory.json. It does not merge platforms.
func ValidatePair(inv InventoryFile, report ReportFile) error {
	if err := ValidateInventory(inv); err != nil {
		return err
	}
	if report.Schema != ReportSchema {
		return fmt.Errorf("covergate: report schema = %q, want %q", report.Schema, ReportSchema)
	}
	if report.Status != StatusPass {
		return fmt.Errorf("covergate: report status = %q, want %q", report.Status, StatusPass)
	}
	if report.Platform != inv.Platform {
		return fmt.Errorf("covergate: report platform %+v != inventory platform %+v", report.Platform, inv.Platform)
	}
	if !reflect.DeepEqual(report.Provenance, inv.Provenance) {
		return fmt.Errorf("covergate: report provenance differs from inventory provenance")
	}
	digest := DigestInventory(inv)
	if report.InventorySHA256 != digest {
		return fmt.Errorf("covergate: report inventory digest %q != %q", report.InventorySHA256, digest)
	}
	if !report.Tests.Statement.Ran || report.Tests.Statement.Cases == 0 {
		return errors.New("covergate: statement run did not execute tests")
	}
	if !report.Tests.Decision.Ran || report.Tests.Decision.Cases == 0 {
		return errors.New("covergate: decision run did not execute tests")
	}
	if err := validateTestExecutionPackages("statement", report.Tests.Statement); err != nil {
		return err
	}
	if err := validateTestExecutionPackages("decision", report.Tests.Decision); err != nil {
		return err
	}
	if !report.Statements.Measured {
		return errors.New("covergate: statement hits were not measured")
	}
	if !report.Decisions.Measured {
		return errors.New("covergate: decision hits were not measured")
	}
	if err := VerifyStatements(inv.Statements, report.Statements.Hits); err != nil {
		return err
	}
	if err := Verify(inv.Decisions, report.Decisions.Hits); err != nil {
		return err
	}

	// VerifyStatements above already required every expected block to have a
	// positive hit, so the covered count is the whole denominator.
	total := totalStatements(inv.Statements)
	if report.Statements.Covered != total || report.Statements.Total != total {
		return fmt.Errorf(
			"covergate: report statement summary = %d/%d, want %d/%d",
			report.Statements.Covered, report.Statements.Total, total, total,
		)
	}
	return nil
}

func totalStatements(statements []Statement) int {
	total := 0
	for _, block := range statements {
		total += block.Statements
	}
	return total
}

func validateTestExecutionPackages(name string, execution TestExecution) error {
	if len(execution.Packages) == 0 {
		return fmt.Errorf("covergate: %s test execution names no packages", name)
	}
	for _, pkg := range execution.Packages {
		if strings.TrimSpace(pkg) == "" {
			return fmt.Errorf("covergate: %s test execution names an empty package", name)
		}
	}
	return nil
}

// syncedFile is the file operations needed to publish one artifact.
type syncedFile interface {
	Write([]byte) (int, error)
	Sync() error
	Close() error
}

// publishTempFile writes, flushes, closes, and renames one temporary file into
// place. Each stage reports its own failure so an interrupted atomic replace is
// distinguishable from a create or rename failure.
func publishTempFile(path, tempPath string, file syncedFile, data []byte) error {
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		return fmt.Errorf("covergate: write temporary %s: %w", path, err)
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return fmt.Errorf("covergate: sync temporary %s: %w", path, err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("covergate: close temporary %s: %w", path, err)
	}
	if err := os.Rename(tempPath, path); err != nil {
		return fmt.Errorf("covergate: replace %s: %w", path, err)
	}
	return nil
}

func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	temp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return fmt.Errorf("covergate: create temporary %s: %w", path, err)
	}
	tempName := temp.Name()
	defer os.Remove(tempName)
	return publishTempFile(path, tempName, temp, data)
}
