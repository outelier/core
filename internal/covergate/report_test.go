package covergate

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func sampleInventory() InventoryFile {
	return InventoryFile{
		Schema: InventorySchema,
		Platform: Platform{
			GOOS:   "darwin",
			GOARCH: "arm64",
		},
		Provenance: Provenance{
			Commit: CommitProvenance{
				Mode:             "local",
				AllowUncommitted: true,
				Dirty:            true,
			},
			GoVersion: "go1.27.4",
			Build: BuildEnvironment{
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
			},
		},
		Module: ModuleIdentity{Path: "example.com/fixture"},
		Sources: []SourceRecord{
			{Path: "a/a.go", Digest: "sha256:aaa"},
			{Path: "b/b.go", Digest: "sha256:bbb"},
		},
		Decisions: []Outcome{
			{Package: "a", File: "a/a.go", Line: 3, Column: 5, Edge: edgeTrue},
		},
		Statements: []Statement{
			{File: "a/a.go", StartLine: 3, StartColumn: 1, EndLine: 3, EndColumn: 2, Statements: 1},
		},
	}
}

func sampleReport(t *testing.T, inv InventoryFile) ReportFile {
	t.Helper()
	return ReportFile{
		Schema:          ReportSchema,
		Status:          StatusPass,
		Platform:        inv.Platform,
		Provenance:      inv.Provenance,
		InventorySHA256: DigestInventory(inv),
		Tests: TestRuns{
			Statement: TestExecution{Ran: true, Cases: 2, Packages: []string{"a"}, HitFiles: 0},
			Decision:  TestExecution{Ran: true, Cases: 2, Packages: []string{"a"}, HitFiles: 1},
		},
		Statements: StatementCoverage{
			Hits:     map[string]uint64{inv.Statements[0].ID(): 1},
			Covered:  1,
			Total:    1,
			Measured: true,
		},
		Decisions: DecisionCoverage{
			Hits:     map[string]uint64{inv.Decisions[0].ID(): 3},
			Measured: true,
		},
	}
}

func TestArtifactCoverageModuleRelativeRejectsNonRelativeNames(t *testing.T) {
	cases := []struct {
		name  string
		input string
		want  bool
	}{
		{name: "empty", input: "", want: false},
		{name: "dot", input: ".", want: false},
		{name: "dot dot", input: "..", want: false},
		{name: "absolute", input: "/a/a.go", want: false},
		{name: "parent escape", input: "../a.go", want: false},
		{name: "backslash", input: `a\b.go`, want: false},
		{name: "nested relative", input: "a/a.go", want: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := moduleRelative(tc.input); got != tc.want {
				t.Fatalf("moduleRelative(%q) = %v, want %v", tc.input, got, tc.want)
			}
		})
	}
}

func TestValidatePairAcceptsMatchingReports(t *testing.T) {
	inv := sampleInventory()
	rep := sampleReport(t, inv)
	if err := ValidatePair(inv, rep); err != nil {
		t.Fatalf("ValidatePair: %v", err)
	}
}

func TestValidatePairRejectsChangedInventory(t *testing.T) {
	inv := sampleInventory()
	rep := sampleReport(t, inv)
	inv.Decisions[0].Line = 99
	if err := ValidatePair(inv, rep); err == nil {
		t.Fatal("ValidatePair accepted a report for a changed inventory")
	}
}

func TestValidatePairRejectsPlatformProvenanceAndMissingHits(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*ReportFile)
	}{
		{name: "platform", mutate: func(r *ReportFile) { r.Platform.GOARCH = "amd64" }},
		{name: "provenance", mutate: func(r *ReportFile) { r.Provenance.GoVersion = "go1.26.0" }},
		{name: "status", mutate: func(r *ReportFile) { r.Status = StatusFail }},
		{name: "covered summary", mutate: func(r *ReportFile) { r.Statements.Covered = 0 }},
		{name: "total summary", mutate: func(r *ReportFile) { r.Statements.Total = 2 }},
		{name: "missing statement hits", mutate: func(r *ReportFile) { r.Statements = StatementCoverage{Measured: true} }},
		{name: "missing decision hits", mutate: func(r *ReportFile) { r.Decisions = DecisionCoverage{Measured: true} }},
		{name: "tests did not run", mutate: func(r *ReportFile) { r.Tests.Decision.Ran = false }},
		{name: "statement tests did not run", mutate: func(r *ReportFile) { r.Tests.Statement.Ran = false }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			inv := sampleInventory()
			rep := sampleReport(t, inv)
			tc.mutate(&rep)
			if err := ValidatePair(inv, rep); err == nil {
				t.Fatal("ValidatePair accepted an invalid report")
			}
		})
	}
}

func TestInventoryRejectsDuplicateSources(t *testing.T) {
	inv := sampleInventory()
	inv.Sources = append(inv.Sources, inv.Sources[0])
	if err := ValidateInventory(inv); err == nil {
		t.Fatal("ValidateInventory accepted duplicate source records")
	}
}

func TestInventoryDecisionJSONSnakeCaseAndDigestRoundTrip(t *testing.T) {
	dir := t.TempDir()
	inv := sampleInventory()
	digest, err := WriteInventory(dir, inv)
	if err != nil {
		t.Fatalf("WriteInventory: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "inventory.json"))
	if err != nil {
		t.Fatalf("read inventory: %v", err)
	}
	if strings.Contains(string(data), `"Package"`) {
		t.Fatalf("decision JSON still uses Go field names:\n%s", data)
	}
	if !strings.Contains(string(data), "\n  \"schema\":") {
		t.Fatalf("inventory is not indented as schema v1:\n%s", data)
	}
	var raw struct {
		Decisions []map[string]json.RawMessage `json:"decisions"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatalf("decode inventory: %v", err)
	}
	if len(raw.Decisions) != 1 {
		t.Fatalf("decisions = %v", raw.Decisions)
	}
	wantKeys := []string{"package", "file", "line", "column", "edge"}
	if len(raw.Decisions[0]) != len(wantKeys) {
		t.Fatalf("decision keys = %v, want %v", raw.Decisions[0], wantKeys)
	}
	for _, key := range wantKeys {
		if _, ok := raw.Decisions[0][key]; !ok {
			t.Fatalf("decision JSON missing key %q: %s", key, data)
		}
	}
	readDigest, err := fileDigest(filepath.Join(dir, "inventory.json"))
	if err != nil {
		t.Fatalf("digest written inventory: %v", err)
	}
	if readDigest != digest {
		t.Fatalf("inventory digest round trip = %q, want %q", readDigest, digest)
	}

	secondDir := t.TempDir()
	secondDigest, err := WriteInventory(secondDir, inv)
	if err != nil {
		t.Fatalf("WriteInventory second: %v", err)
	}
	secondData, err := os.ReadFile(filepath.Join(secondDir, "inventory.json"))
	if err != nil {
		t.Fatalf("read second inventory: %v", err)
	}
	if secondDigest != digest || string(secondData) != string(data) {
		t.Fatalf("inventory bytes/digest are not deterministic")
	}
}

func TestValidateInventoryRequiresFrozenBuildConfig(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*BuildEnvironment)
	}{
		{name: "empty build config", mutate: func(b *BuildEnvironment) { *b = BuildEnvironment{} }},
		{name: "old cgo measurement", mutate: func(b *BuildEnvironment) { b.CGOEnabled = "1" }},
		{name: "empty cgo measurement", mutate: func(b *BuildEnvironment) { b.CGOEnabled = "" }},
		{name: "empty cgo probe", mutate: func(b *BuildEnvironment) { b.CGOProbeEnabled = "" }},
		{name: "old cgo probe", mutate: func(b *BuildEnvironment) { b.CGOProbeEnabled = "0" }},
		{name: "goflags", mutate: func(b *BuildEnvironment) { b.GOFLAGS = "-tags=never" }},
		{name: "workspace", mutate: func(b *BuildEnvironment) { b.GOWORK = "on" }},
		{name: "module mode", mutate: func(b *BuildEnvironment) { b.GO111Module = "off" }},
		{name: "statement flags", mutate: func(b *BuildEnvironment) { b.StatementGOFLAGS = "-cover" }},
		{name: "statement flags empty", mutate: func(b *BuildEnvironment) { b.StatementGOFLAGS = "" }},
		{name: "goenv enabled", mutate: func(b *BuildEnvironment) { b.GOENV = "" }},
		{name: "toolchain forced", mutate: func(b *BuildEnvironment) { b.GOTOOLCHAIN = "local" }},
		{name: "goexperiment", mutate: func(b *BuildEnvironment) { b.GOEXPERIMENT = "x" }},
		{name: "godebug", mutate: func(b *BuildEnvironment) { b.GODEBUG = "x" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			inv := sampleInventory()
			tc.mutate(&inv.Provenance.Build)
			if err := ValidateInventory(inv); err == nil {
				t.Fatal("ValidateInventory accepted forged build provenance")
			}
			rep := sampleReport(t, inv)
			if err := ValidatePair(inv, rep); err == nil {
				t.Fatal("ValidatePair accepted forged build provenance")
			}
		})
	}
}

func TestValidatePairRejectsForgedBuildProvenance(t *testing.T) {
	inv := sampleInventory()
	rep := sampleReport(t, inv)
	rep.Provenance.Build.CGOEnabled = "1"
	if err := ValidatePair(inv, rep); err == nil {
		t.Fatal("ValidatePair accepted a report with mismatched build provenance")
	}
}

func TestWriteReadInventoryAndReport(t *testing.T) {
	dir := t.TempDir()
	inv := sampleInventory()
	rep := sampleReport(t, inv)
	digest, err := WriteInventory(dir, inv)
	if err != nil {
		t.Fatalf("WriteInventory: %v", err)
	}
	rep.InventorySHA256 = digest
	if err := WriteReport(dir, rep); err != nil {
		t.Fatalf("WriteReport: %v", err)
	}

	readInv, err := ReadInventory(filepath.Join(dir, "inventory.json"))
	if err != nil {
		t.Fatalf("ReadInventory: %v", err)
	}
	readRep, err := ReadReport(filepath.Join(dir, "report.json"))
	if err != nil {
		t.Fatalf("ReadReport: %v", err)
	}
	if err := ValidatePair(readInv, readRep); err != nil {
		t.Fatalf("ValidatePair after read: %v", err)
	}

	data, err := os.ReadFile(filepath.Join(dir, "report.json"))
	if err != nil {
		t.Fatalf("read report: %v", err)
	}
	if strings.Contains(string(data), `"sources"`) {
		t.Fatalf("report.json duplicates the inventory source list:\n%s", data)
	}
}

func TestArtifactCoverageValidateInventoryRejectsEveryContractViolation(t *testing.T) {
	outcomeAt := func(line int) Outcome {
		return Outcome{Package: "a", File: "a/a.go", Line: line, Column: 5, Edge: edgeTrue}
	}
	statementAt := func(line int) Statement {
		return Statement{File: "a/a.go", StartLine: line, StartColumn: 1, EndLine: line, EndColumn: 2, Statements: 1}
	}
	swapSources := func(inv *InventoryFile) {
		inv.Sources[0], inv.Sources[1] = inv.Sources[1], inv.Sources[0]
	}
	cases := []struct {
		name   string
		mutate func(*InventoryFile)
		want   string
	}{
		{name: "schema", mutate: func(inv *InventoryFile) { inv.Schema = "covergate.inventory/v2" }, want: "schema"},
		{name: "platform", mutate: func(inv *InventoryFile) { inv.Platform = Platform{} }, want: "platform"},
		{name: "module", mutate: func(inv *InventoryFile) { inv.Module.Path = "" }, want: "module path"},
		{name: "go version", mutate: func(inv *InventoryFile) { inv.Provenance.GoVersion = "" }, want: "Go version"},
		{name: "commit mode", mutate: func(inv *InventoryFile) { inv.Provenance.Commit.Mode = "other" }, want: "commit mode"},
		{name: "no sources", mutate: func(inv *InventoryFile) { inv.Sources = nil }, want: "no sources"},
		{name: "nil decisions", mutate: func(inv *InventoryFile) { inv.Decisions = nil }, want: "nil decision"},
		{name: "nil statements", mutate: func(inv *InventoryFile) { inv.Statements = nil }, want: "nil statement"},
		{name: "source without path", mutate: func(inv *InventoryFile) { inv.Sources[0].Path = "" }, want: "missing path or digest"},
		{name: "source without digest", mutate: func(inv *InventoryFile) { inv.Sources[0].Digest = "" }, want: "missing path or digest"},
		{name: "source absolute", mutate: func(inv *InventoryFile) { inv.Sources[0].Path = "/a/a.go" }, want: "not module-relative"},
		{name: "source parent escape", mutate: func(inv *InventoryFile) { inv.Sources[0].Path = "../a/a.go" }, want: "not module-relative"},
		{name: "sources unsorted", mutate: swapSources, want: "sorted and unique"},
		{name: "decision package", mutate: func(inv *InventoryFile) { inv.Decisions[0].Package = "" }, want: "invalid decision"},
		{name: "decision file", mutate: func(inv *InventoryFile) { inv.Decisions[0].File = "" }, want: "invalid decision"},
		{name: "decision line", mutate: func(inv *InventoryFile) { inv.Decisions[0].Line = 0 }, want: "invalid decision"},
		{name: "decision column", mutate: func(inv *InventoryFile) { inv.Decisions[0].Column = 0 }, want: "invalid decision"},
		{name: "decision edge", mutate: func(inv *InventoryFile) { inv.Decisions[0].Edge = "" }, want: "invalid decision"},
		{
			name: "duplicate decision",
			mutate: func(inv *InventoryFile) {
				inv.Decisions = append(inv.Decisions, inv.Decisions[0])
			},
			want: "duplicate decision",
		},
		{
			name:   "decision order",
			mutate: func(inv *InventoryFile) { inv.Decisions = []Outcome{outcomeAt(9), outcomeAt(3)} },
			want:   "not sorted and unique",
		},
		{name: "statement file", mutate: func(inv *InventoryFile) { inv.Statements[0].File = "" }, want: "invalid statement"},
		{name: "statement start line", mutate: func(inv *InventoryFile) { inv.Statements[0].StartLine = 0 }, want: "invalid statement"},
		{name: "statement start column", mutate: func(inv *InventoryFile) { inv.Statements[0].StartColumn = -1 }, want: "invalid statement"},
		{name: "statement end line", mutate: func(inv *InventoryFile) { inv.Statements[0].EndLine = 0 }, want: "invalid statement"},
		{name: "statement end column", mutate: func(inv *InventoryFile) { inv.Statements[0].EndColumn = -1 }, want: "invalid statement"},
		{name: "statement count", mutate: func(inv *InventoryFile) { inv.Statements[0].Statements = 0 }, want: "invalid statement"},
		{
			name: "duplicate statement",
			mutate: func(inv *InventoryFile) {
				inv.Statements = append(inv.Statements, inv.Statements[0])
			},
			want: "duplicate statement",
		},
		{
			name:   "statement order",
			mutate: func(inv *InventoryFile) { inv.Statements = []Statement{statementAt(9), statementAt(3)} },
			want:   "not sorted and unique",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			inv := sampleInventory()
			tc.mutate(&inv)
			err := ValidateInventory(inv)
			if err == nil {
				t.Fatal("ValidateInventory accepted an invalid inventory")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want substring %q", err, tc.want)
			}
		})
	}

	empty := sampleInventory()
	empty.Decisions = []Outcome{}
	empty.Statements = []Statement{}
	if err := ValidateInventory(empty); err != nil {
		t.Fatalf("ValidateInventory rejected explicitly empty denominators: %v", err)
	}
}

func TestArtifactCoverageStatementOrderingUsesEveryField(t *testing.T) {
	base := Statement{File: "a/a.go", StartLine: 1, StartColumn: 1, EndLine: 2, EndColumn: 2, Statements: 1}
	with := func(mutate func(*Statement)) Statement {
		statement := base
		mutate(&statement)
		return statement
	}
	cases := []struct {
		name string
		b    Statement
	}{
		{name: "file", b: with(func(s *Statement) { s.File = "b/b.go" })},
		{name: "start line", b: with(func(s *Statement) { s.StartLine = 3 })},
		{name: "start column", b: with(func(s *Statement) { s.StartColumn = 2 })},
		{name: "end line", b: with(func(s *Statement) { s.EndLine = 3 })},
		{name: "end column", b: with(func(s *Statement) { s.EndColumn = 3 })},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if !statementBefore(base, tc.b) {
				t.Fatalf("statementBefore(%+v, %+v) = false, want true", base, tc.b)
			}
			if statementBefore(tc.b, base) {
				t.Fatalf("statementBefore(%+v, %+v) = true, want false", tc.b, base)
			}
		})
	}
	if statementBefore(base, base) {
		t.Fatal("statementBefore reported an identical statement as strictly before itself")
	}
}

func TestArtifactCoverageWriteAndReadPropagateErrors(t *testing.T) {
	inv := sampleInventory()
	rep := sampleReport(t, inv)

	t.Run("invalid inventory", func(t *testing.T) {
		bad := sampleInventory()
		bad.Schema = "covergate.inventory/v2"
		if _, err := WriteInventory(t.TempDir(), bad); err == nil {
			t.Fatal("WriteInventory accepted an invalid inventory")
		}
	})
	t.Run("inventory create temporary", func(t *testing.T) {
		missing := filepath.Join(t.TempDir(), "missing")
		if _, err := WriteInventory(missing, inv); err == nil {
			t.Fatal("WriteInventory accepted a missing directory")
		}
	})
	t.Run("report create temporary", func(t *testing.T) {
		missing := filepath.Join(t.TempDir(), "missing")
		if err := WriteReport(missing, rep); err == nil {
			t.Fatal("WriteReport accepted a missing directory")
		}
	})
	t.Run("failure create temporary", func(t *testing.T) {
		missing := filepath.Join(t.TempDir(), "missing")
		if err := WriteFailure(missing, errors.New("boom")); err == nil {
			t.Fatal("WriteFailure accepted a missing directory")
		}
	})
	t.Run("inventory destination directory", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.Mkdir(filepath.Join(dir, "inventory.json"), 0o755); err != nil {
			t.Fatalf("create destination directory: %v", err)
		}
		if _, err := WriteInventory(dir, inv); err == nil {
			t.Fatal("WriteInventory replaced a directory")
		}
	})
	t.Run("failure destination directory", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.Mkdir(filepath.Join(dir, "failure.json"), 0o755); err != nil {
			t.Fatalf("create destination directory: %v", err)
		}
		if err := WriteFailure(dir, errors.New("boom")); err == nil {
			t.Fatal("WriteFailure replaced a directory")
		}
	})
	t.Run("read missing inventory", func(t *testing.T) {
		if _, err := ReadInventory(filepath.Join(t.TempDir(), "inventory.json")); err == nil {
			t.Fatal("ReadInventory accepted a missing file")
		}
	})
	t.Run("read malformed inventory", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "inventory.json")
		if err := os.WriteFile(path, []byte("{"), 0o644); err != nil {
			t.Fatalf("write malformed inventory: %v", err)
		}
		if _, err := ReadInventory(path); err == nil {
			t.Fatal("ReadInventory accepted malformed JSON")
		}
	})
	t.Run("read missing report", func(t *testing.T) {
		if _, err := ReadReport(filepath.Join(t.TempDir(), "report.json")); err == nil {
			t.Fatal("ReadReport accepted a missing file")
		}
	})
	t.Run("read malformed report", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "report.json")
		if err := os.WriteFile(path, []byte("{"), 0o644); err != nil {
			t.Fatalf("write malformed report: %v", err)
		}
		if _, err := ReadReport(path); err == nil {
			t.Fatal("ReadReport accepted malformed JSON")
		}
	})
}

func TestArtifactCoverageEncodeJSONRejectsUnsupportedValues(t *testing.T) {
	unsupported := make(chan int)
	if data, err := encodeJSON("inventory", unsupported); err == nil {
		t.Fatal("encodeJSON accepted an unsupported value")
	} else if data != nil {
		t.Fatalf("encodeJSON returned bytes for an unsupported value: %q", data)
	}

	if _, err := writeEncodedJSON(t.TempDir(), "artifact.json", "artifact", unsupported); err == nil {
		t.Fatal("writeEncodedJSON accepted an unsupported value")
	}
}

type stageFile struct {
	writeErr error
	syncErr  error
	closeErr error
	closes   int
}

func (f *stageFile) Write([]byte) (int, error) {
	if f.writeErr != nil {
		return 0, f.writeErr
	}
	return 1, nil
}

func (f *stageFile) Sync() error { return f.syncErr }

func (f *stageFile) Close() error {
	f.closes++
	return f.closeErr
}

func TestArtifactCoveragePublishTempFileReportsFailingStage(t *testing.T) {
	path := filepath.Join(t.TempDir(), "artifact.json")
	tests := []struct {
		name   string
		file   *stageFile
		want   string
		closes int
	}{
		{name: "write", file: &stageFile{writeErr: errors.New("write failed")}, want: "write temporary", closes: 1},
		{name: "sync", file: &stageFile{syncErr: errors.New("sync failed")}, want: "sync temporary", closes: 1},
		{name: "close", file: &stageFile{closeErr: errors.New("close failed")}, want: "close temporary", closes: 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := publishTempFile(path, filepath.Join(t.TempDir(), "missing-temp"), tc.file, []byte("data"))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want %q", err, tc.want)
			}
			if tc.file.closes != tc.closes {
				t.Fatalf("Close calls = %d, want %d", tc.file.closes, tc.closes)
			}
		})
	}
}

func TestArtifactCoveragePublishTempFileReplacesDestination(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "artifact.json")
	temp, err := os.CreateTemp(dir, "temp-*")
	if err != nil {
		t.Fatalf("create temporary: %v", err)
	}
	if err := publishTempFile(target, temp.Name(), temp, []byte("payload")); err != nil {
		t.Fatalf("publishTempFile: %v", err)
	}
	data, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("read destination: %v", err)
	}
	if string(data) != "payload" {
		t.Fatalf("destination = %q, want payload", data)
	}
}

func TestArtifactCoverageWriteFailureRecordsSchema(t *testing.T) {
	dir := t.TempDir()
	if err := WriteFailure(dir, errors.New("boom")); err != nil {
		t.Fatalf("WriteFailure: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "failure.json"))
	if err != nil {
		t.Fatalf("read failure.json: %v", err)
	}
	var failure FailureFile
	if err := json.Unmarshal(data, &failure); err != nil {
		t.Fatalf("decode failure.json: %v", err)
	}
	if failure.Schema != FailureSchema || failure.Error != "boom" {
		t.Fatalf("failure = %+v, want schema %q and error %q", failure, FailureSchema, "boom")
	}
}

func TestArtifactCoverageValidatePairRejectsUnmeasuredRuns(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*ReportFile)
	}{
		{name: "statements", mutate: func(r *ReportFile) { r.Statements.Measured = false }},
		{name: "decisions", mutate: func(r *ReportFile) { r.Decisions.Measured = false }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			inv := sampleInventory()
			rep := sampleReport(t, inv)
			tc.mutate(&rep)
			if err := ValidatePair(inv, rep); err == nil {
				t.Fatal("ValidatePair accepted an unmeasured run")
			}
		})
	}
}
