package covergate

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

type mergeFixture struct {
	root    string
	reports string
	sha     string
	env     []string
}

func newMergeFixture(t *testing.T) *mergeFixture {
	t.Helper()
	isolateGitConfig(t)
	root := t.TempDir()
	writeTestFile(t, root, "go.mod", "module example.com/mergefixture\n\ngo 1.27.4\n")
	writeTestFile(t, root, "common.go", `package fixture

func Common(flag bool) bool {
	if flag {
		return true
	}
	return false
}
`)
	for _, platform := range mergePlatforms {
		writeTestFile(t, root, "target_"+platform.GOOS+"_"+platform.GOARCH+".go", `package fixture

func Target(flag bool) bool {
	if flag {
		return true
	}
	return false
}
`)
	}
	gitRun(t, root, "init", "-q")
	gitRun(t, root, "config", "user.email", "fixture@example.invalid")
	gitRun(t, root, "config", "user.name", "Fixture")
	gitRun(t, root, "add", ".")
	gitRun(t, root, "commit", "-q", "-m", "fixture")
	sha := strings.TrimSpace(gitRun(t, root, "rev-parse", "HEAD"))
	reports := filepath.Join(t.TempDir(), "reports")
	if err := os.MkdirAll(reports, 0o755); err != nil {
		t.Fatalf("create reports directory: %v", err)
	}
	fixture := &mergeFixture{
		root:    root,
		reports: reports,
		sha:     sha,
		env:     append(os.Environ(), "GITHUB_SHA="+sha),
	}
	for _, platform := range mergePlatforms {
		writeMergeArtifact(t, root, reports, platform, sha)
	}
	return fixture
}

func gitRun(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "commit.gpgsign=false", "-c", "core.autocrlf=false"}, args...)...)
	cmd.Dir = dir
	cmd.Env = gitEnvironment()
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return string(out)
}

// gitEnvironment keeps fixture repositories independent of the host's Git
// configuration, which may enable signing, hooks, or line-ending conversion.
func gitEnvironment() []string {
	env := make([]string, 0, len(os.Environ())+4)
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		if strings.HasPrefix(name, "GIT_") {
			continue
		}
		env = append(env, entry)
	}
	return append(env,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_CONFIG_SYSTEM="+os.DevNull,
		"GIT_TERMINAL_PROMPT=0",
	)
}

// isolateGitConfig makes the production Git calls in this test ignore the
// host's global and system configuration.
func isolateGitConfig(t *testing.T) {
	t.Helper()
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)
}

// blockGitDiscovery prevents Git from finding a repository above dir, so a
// temporary directory stays outside any checkout even when the host TMPDIR is
// inside one.
func blockGitDiscovery(t *testing.T, dir string) {
	t.Helper()
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(dir))
}

func writeMergeArtifact(t *testing.T, root, reports string, platform Platform, sha string) {
	t.Helper()
	set, err := selectSourcesForTarget(root, os.Environ(), platform)
	if err != nil {
		t.Fatalf("select %s/%s: %v", platform.GOOS, platform.GOARCH, err)
	}
	sources := make([]string, 0, len(set.Sources))
	for _, source := range set.Sources {
		sources = append(sources, filepath.Join(root, filepath.FromSlash(source.Path)))
	}
	decisions, err := Inventory(sources)
	if err != nil {
		t.Fatalf("inventory %s/%s: %v", platform.GOOS, platform.GOARCH, err)
	}

	records := make([]SourceRecord, 0, len(set.Sources))
	for _, source := range set.Sources {
		records = append(records, SourceRecord{Path: source.Path, Digest: source.Digest})
	}
	statements, err := witnessStatements(set, t.TempDir())
	if err != nil {
		t.Fatalf("witness statements %s/%s: %v", platform.GOOS, platform.GOARCH, err)
	}

	commit := CommitProvenance{Mode: "ci", Expected: sha, Actual: sha}
	inventory := InventoryFile{
		Schema:   InventorySchema,
		Platform: platform,
		Provenance: Provenance{
			Commit:    commit,
			GoVersion: set.Module.GoVersion,
			Build:     frozenBuildEnvironment(),
		},
		Module:     ModuleIdentity{Path: set.Module.Path},
		Sources:    records,
		Decisions:  decisions,
		Statements: statements,
	}

	dir := filepath.Join(reports, platformDirName(platform))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("create report directory: %v", err)
	}
	digest, err := WriteInventory(dir, inventory)
	if err != nil {
		t.Fatalf("write inventory %s/%s: %v", platform.GOOS, platform.GOARCH, err)
	}

	statementHits := make(map[string]uint64, len(statements))
	covered := 0
	for _, block := range statements {
		statementHits[block.ID()] = 1
		covered += block.Statements
	}
	decisionHits := make(map[string]uint64, len(decisions))
	for _, outcome := range decisions {
		decisionHits[outcome.ID()] = 1
	}
	report := ReportFile{
		Schema:          ReportSchema,
		Status:          StatusPass,
		Platform:        platform,
		Provenance:      inventory.Provenance,
		InventorySHA256: digest,
		Tests: TestRuns{
			Statement: TestExecution{Ran: true, Cases: 1, Packages: []string{set.Module.Path}},
			Decision:  TestExecution{Ran: true, Cases: 1, Packages: []string{set.Module.Path}, HitFiles: 1},
		},
		Statements: StatementCoverage{
			Measured: true,
			Hits:     statementHits,
			Covered:  covered,
			Total:    covered,
		},
		Decisions: DecisionCoverage{Measured: true, Hits: decisionHits},
	}
	if err := WriteReport(dir, report); err != nil {
		t.Fatalf("write report %s/%s: %v", platform.GOOS, platform.GOARCH, err)
	}
}

func cloneReports(t *testing.T, source string) string {
	t.Helper()
	destination := filepath.Join(t.TempDir(), "reports")
	if err := os.MkdirAll(destination, 0o755); err != nil {
		t.Fatalf("create report clone: %v", err)
	}
	entries, err := os.ReadDir(source)
	if err != nil {
		t.Fatalf("read reports: %v", err)
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		from := filepath.Join(source, entry.Name())
		to := filepath.Join(destination, entry.Name())
		if err := os.MkdirAll(to, 0o755); err != nil {
			t.Fatalf("create cloned platform: %v", err)
		}
		files, err := os.ReadDir(from)
		if err != nil {
			t.Fatalf("read platform reports: %v", err)
		}
		for _, file := range files {
			data, err := os.ReadFile(filepath.Join(from, file.Name()))
			if err != nil {
				t.Fatalf("read report file: %v", err)
			}
			if err := os.WriteFile(filepath.Join(to, file.Name()), data, 0o644); err != nil {
				t.Fatalf("write cloned report file: %v", err)
			}
		}
	}
	return destination
}

func mutateMergePair(t *testing.T, dir string, mutate func(*InventoryFile, *ReportFile)) {
	t.Helper()
	inventory, err := ReadInventory(filepath.Join(dir, "inventory.json"))
	if err != nil {
		t.Fatalf("read inventory: %v", err)
	}
	report, err := ReadReport(filepath.Join(dir, "report.json"))
	if err != nil {
		t.Fatalf("read report: %v", err)
	}
	mutate(&inventory, &report)
	digest, err := WriteInventory(dir, inventory)
	if err != nil {
		t.Fatalf("rewrite inventory: %v", err)
	}
	report.InventorySHA256 = digest
	if err := WriteReport(dir, report); err != nil {
		t.Fatalf("rewrite report: %v", err)
	}
}

func writeMergePairRaw(t *testing.T, dir string, inventory InventoryFile, report ReportFile) {
	t.Helper()
	data, err := json.MarshalIndent(inventory, "", "  ")
	if err != nil {
		t.Fatalf("encode inventory: %v", err)
	}
	data = append(data, '\n')
	if err := os.WriteFile(filepath.Join(dir, "inventory.json"), data, 0o644); err != nil {
		t.Fatalf("write raw inventory: %v", err)
	}
	sum := sha256.Sum256(data)
	report.InventorySHA256 = "sha256:" + hex.EncodeToString(sum[:])
	if err := WriteReport(dir, report); err != nil {
		t.Fatalf("write report: %v", err)
	}
}

func mergeOptions(fixture *mergeFixture, reports string) MergeOptions {
	return MergeOptions{ReportsDir: reports, Dir: fixture.root, Environment: fixture.env}
}

func TestMergeAcceptsSixPlatformReports(t *testing.T) {
	fixture := newMergeFixture(t)
	if err := Merge(mergeOptions(fixture, fixture.reports)); err != nil {
		t.Fatalf("Merge: %v", err)
	}
}

func TestWitnessStatementsMatchCollect(t *testing.T) {
	t.Setenv("GITHUB_SHA", "")
	root := fixtureModule(t)
	writeTestFile(t, root, "pkg/lib.go", `package pkg

func Decide(flag bool) bool {
	if flag {
		return true
	}
	return false
}

func Loop(n int) int {
	total := 0
	for i := 0; i < n; i++ {
		total += i
	}
	return total
}

func Switch(v int) int {
	switch v {
	case 1:
		return 10
	default:
		return 20
	}
}

var Global = Decide(true)
`)
	writeTestFile(t, root, "pkg/decl.go", `package pkg

const Name = "probe"

type Thing struct {
	Value int
}
`)
	writeTestFile(t, root, "pkg/lib_test.go", `package pkg

import "testing"

func TestDecide(t *testing.T) {
	if !Decide(true) || Decide(false) {
		t.Fatal("bad decision")
	}
}

func TestLoop(t *testing.T) {
	if Loop(0) != 0 || Loop(3) != 3 {
		t.Fatal("bad loop")
	}
}

func TestSwitch(t *testing.T) {
	if Switch(1) != 10 || Switch(2) != 20 {
		t.Fatal("bad switch")
	}
}
`)
	writeTestFile(t, root, "other/other.go", `package other

func Only(flag bool) bool {
	return flag
}
`)
	writeTestFile(t, root, "other/other_test.go", `package other

import "testing"

func TestOnly(t *testing.T) {
	if !Only(true) || Only(false) {
		t.Fatal("bad only")
	}
}
`)
	writeTestFile(t, root, "declonly/decl.go", `package declonly

const Name = "declonly"

type Thing struct {
	Value int
}
`)
	writeTestFile(t, root, "declonly/decl_test.go", `package declonly

import "testing"

func TestName(t *testing.T) {
	if Name != "declonly" {
		t.Fatal(Name)
	}
}
`)

	out := t.TempDir()
	if err := Collect(Options{Dir: root, Out: out}); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	inventory, err := ReadInventory(filepath.Join(out, "inventory.json"))
	if err != nil {
		t.Fatalf("ReadInventory: %v", err)
	}
	set, err := SelectSources(root, nil)
	if err != nil {
		t.Fatalf("SelectSources: %v", err)
	}
	witness, err := witnessStatements(set, t.TempDir())
	if err != nil {
		t.Fatalf("witnessStatements: %v", err)
	}
	if !slices.Equal(witness, inventory.Statements) {
		t.Fatalf("witness statements do not match collected statements\nwitness: %v\ncollect: %v", witness, inventory.Statements)
	}
	if len(witness) == 0 {
		t.Fatal("witness returned no statement blocks")
	}
	for _, block := range witness {
		if block.File == "pkg/decl.go" || block.File == "declonly/decl.go" {
			t.Fatalf("witness fabricated a block for a declaration-only source: %+v", block)
		}
	}
}

func TestMergeRejectsMissingReportEntries(t *testing.T) {
	fixture := newMergeFixture(t)
	cases := []struct {
		name   string
		remove string
	}{
		{name: "missing platform directory", remove: filepath.Join("coverage-linux-amd64")},
		{name: "missing inventory", remove: filepath.Join("coverage-darwin-arm64", "inventory.json")},
		{name: "missing report", remove: filepath.Join("coverage-windows-amd64", "report.json")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reports := cloneReports(t, fixture.reports)
			if err := os.RemoveAll(filepath.Join(reports, tc.remove)); err != nil {
				t.Fatalf("remove report entry: %v", err)
			}
			if err := Merge(mergeOptions(fixture, reports)); err == nil {
				t.Fatal("Merge accepted missing report entry")
			}
		})
	}
}

func TestMergeRejectsExtraReportEntries(t *testing.T) {
	fixture := newMergeFixture(t)
	cases := []struct {
		name   string
		create func(string) error
	}{
		{
			name: "extra platform directory",
			create: func(reports string) error {
				return os.MkdirAll(filepath.Join(reports, "coverage-plan9-amd64"), 0o755)
			},
		},
		{
			name: "extra platform file",
			create: func(reports string) error {
				return os.WriteFile(filepath.Join(reports, "coverage.txt"), []byte("extra"), 0o644)
			},
		},
		{
			name: "extra file inside platform",
			create: func(reports string) error {
				return os.WriteFile(filepath.Join(reports, "coverage-linux-amd64", "failure.json"), []byte("{}"), 0o644)
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reports := cloneReports(t, fixture.reports)
			if err := tc.create(reports); err != nil {
				t.Fatalf("create extra entry: %v", err)
			}
			if err := Merge(mergeOptions(fixture, reports)); err == nil {
				t.Fatal("Merge accepted an extra report entry")
			}
		})
	}
}

func TestMergeRejectsNonregularReportFiles(t *testing.T) {
	fixture := newMergeFixture(t)
	t.Run("symlink", func(t *testing.T) {
		reports := cloneReports(t, fixture.reports)
		dir := filepath.Join(reports, "coverage-linux-amd64")
		path := filepath.Join(dir, "report.json")
		if err := os.Remove(path); err != nil {
			t.Fatalf("remove report: %v", err)
		}
		target := filepath.Join(reports, "coverage-linux-arm64", "report.json")
		if err := os.Symlink(target, path); err != nil {
			t.Skipf("symlink unavailable: %v", err)
		}
		if err := Merge(mergeOptions(fixture, reports)); err == nil {
			t.Fatal("Merge accepted a symlinked report")
		}
	})
	t.Run("directory", func(t *testing.T) {
		reports := cloneReports(t, fixture.reports)
		path := filepath.Join(reports, "coverage-darwin-arm64", "inventory.json")
		if err := os.Remove(path); err != nil {
			t.Fatalf("remove inventory: %v", err)
		}
		if err := os.Mkdir(path, 0o755); err != nil {
			t.Fatalf("create inventory directory: %v", err)
		}
		if err := Merge(mergeOptions(fixture, reports)); err == nil {
			t.Fatal("Merge accepted a directory in place of inventory.json")
		}
	})
}

func TestMergeRejectsMismatchedPlatform(t *testing.T) {
	fixture := newMergeFixture(t)
	reports := cloneReports(t, fixture.reports)
	from := filepath.Join(reports, "coverage-linux-arm64")
	to := filepath.Join(reports, "coverage-darwin-amd64")
	for _, name := range []string{"inventory.json", "report.json"} {
		data, err := os.ReadFile(filepath.Join(from, name))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		if err := os.WriteFile(filepath.Join(to, name), data, 0o644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	err := Merge(mergeOptions(fixture, reports))
	if err == nil {
		t.Fatal("Merge accepted a mismatched platform")
	}
	if !strings.Contains(err.Error(), "mismatched") {
		t.Fatalf("error does not explain platform mismatch: %v", err)
	}
}

func TestMergeRejectsInvalidCommitProvenance(t *testing.T) {
	fixture := newMergeFixture(t)
	cases := []struct {
		name   string
		mutate func(*CommitProvenance)
	}{
		{name: "short sha", mutate: func(c *CommitProvenance) { c.Expected, c.Actual = "deadbeef", "deadbeef" }},
		{name: "non-hex sha", mutate: func(c *CommitProvenance) {
			c.Expected, c.Actual = strings.Repeat("z", 40), strings.Repeat("z", 40)
		}},
		{name: "artifact sha differs", mutate: func(c *CommitProvenance) {
			c.Expected, c.Actual = strings.Repeat("a", 40), strings.Repeat("a", 40)
		}},
		{name: "local mode", mutate: func(c *CommitProvenance) {
			c.Mode = "local"
			c.AllowUncommitted = true
		}},
		{name: "dirty", mutate: func(c *CommitProvenance) { c.Dirty = true }},
		{name: "uncommitted allowed", mutate: func(c *CommitProvenance) { c.AllowUncommitted = true }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reports := cloneReports(t, fixture.reports)
			mutateMergePair(t, filepath.Join(reports, "coverage-linux-amd64"), func(inv *InventoryFile, rep *ReportFile) {
				tc.mutate(&inv.Provenance.Commit)
				tc.mutate(&rep.Provenance.Commit)
			})
			if err := Merge(mergeOptions(fixture, reports)); err == nil {
				t.Fatal("Merge accepted invalid commit provenance")
			}
		})
	}
}

func TestMergeRejectsInvalidEnvironmentSHA(t *testing.T) {
	fixture := newMergeFixture(t)
	for _, sha := range []string{"", "deadbeef", strings.Repeat("z", 40)} {
		t.Run(sha, func(t *testing.T) {
			env := append([]string(nil), fixture.env...)
			env = append(env, "GITHUB_SHA="+sha)
			opts := mergeOptions(fixture, fixture.reports)
			opts.Environment = env
			if err := Merge(opts); err == nil {
				t.Fatalf("Merge accepted GITHUB_SHA=%q", sha)
			}
		})
	}
}

func TestMergeRejectsDifferentGoVersion(t *testing.T) {
	fixture := newMergeFixture(t)
	reports := cloneReports(t, fixture.reports)
	mutateMergePair(t, filepath.Join(reports, "coverage-windows-amd64"), func(inv *InventoryFile, rep *ReportFile) {
		inv.Provenance.GoVersion = "go1.26.0"
		rep.Provenance.GoVersion = "go1.26.0"
	})
	if err := Merge(mergeOptions(fixture, reports)); err == nil {
		t.Fatal("Merge accepted a different Go version")
	}
}

func TestMergeRejectsWrongModule(t *testing.T) {
	fixture := newMergeFixture(t)
	reports := cloneReports(t, fixture.reports)
	mutateMergePair(t, filepath.Join(reports, "coverage-darwin-arm64"), func(inv *InventoryFile, _ *ReportFile) {
		inv.Module.Path = "example.com/other"
	})
	if err := Merge(mergeOptions(fixture, reports)); err == nil {
		t.Fatal("Merge accepted a different module")
	}
}

func TestMergeRejectsTamperedInventory(t *testing.T) {
	fixture := newMergeFixture(t)
	cases := []struct {
		name   string
		mutate func(*InventoryFile, *ReportFile)
	}{
		{
			name: "changed source digest",
			mutate: func(inv *InventoryFile, _ *ReportFile) {
				inv.Sources[0].Digest = "sha256:" + strings.Repeat("0", 64)
			},
		},
		{
			name: "omitted source",
			mutate: func(inv *InventoryFile, _ *ReportFile) {
				inv.Sources = inv.Sources[1:]
			},
		},
		{
			name: "omitted decision",
			mutate: func(inv *InventoryFile, rep *ReportFile) {
				omitted := inv.Decisions[len(inv.Decisions)-1]
				inv.Decisions = inv.Decisions[:len(inv.Decisions)-1]
				delete(rep.Decisions.Hits, omitted.ID())
			},
		},
		{
			name: "empty statement set",
			mutate: func(inv *InventoryFile, rep *ReportFile) {
				inv.Statements = []Statement{}
				rep.Statements = StatementCoverage{Measured: true, Hits: map[string]uint64{}, Covered: 0, Total: 0}
			},
		},
		{
			name: "omitted statement block",
			mutate: func(inv *InventoryFile, rep *ReportFile) {
				omitted := inv.Statements[len(inv.Statements)-1]
				inv.Statements = inv.Statements[:len(inv.Statements)-1]
				delete(rep.Statements.Hits, omitted.ID())
				rep.Statements.Covered -= omitted.Statements
				rep.Statements.Total -= omitted.Statements
			},
		},
		{
			name: "fabricated statement position",
			mutate: func(inv *InventoryFile, rep *ReportFile) {
				last := &inv.Statements[len(inv.Statements)-1]
				previous := last.ID()
				last.EndColumn++
				delete(rep.Statements.Hits, previous)
				rep.Statements.Hits[last.ID()] = 1
			},
		},
		{
			name: "fabricated statement count",
			mutate: func(inv *InventoryFile, rep *ReportFile) {
				last := &inv.Statements[len(inv.Statements)-1]
				last.Statements++
				rep.Statements.Covered++
				rep.Statements.Total++
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reports := cloneReports(t, fixture.reports)
			mutateMergePair(t, filepath.Join(reports, "coverage-linux-arm64"), tc.mutate)
			if err := Merge(mergeOptions(fixture, reports)); err == nil {
				t.Fatal("Merge accepted a tampered inventory")
			}
		})
	}
}

func TestMergeRejectsChangedReportBytes(t *testing.T) {
	fixture := newMergeFixture(t)
	reports := cloneReports(t, fixture.reports)
	path := filepath.Join(reports, "coverage-darwin-amd64", "report.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read report: %v", err)
	}
	data = append(data, ' ')
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatalf("write changed report: %v", err)
	}
	if err := Merge(mergeOptions(fixture, reports)); err == nil {
		t.Fatal("Merge accepted changed report bytes")
	}
}

func TestMergeRejectsChangedInventoryBytes(t *testing.T) {
	fixture := newMergeFixture(t)
	reports := cloneReports(t, fixture.reports)
	path := filepath.Join(reports, "coverage-linux-amd64", "inventory.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read inventory: %v", err)
	}
	data = append(data, ' ')
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatalf("write changed inventory: %v", err)
	}
	if err := Merge(mergeOptions(fixture, reports)); err == nil {
		t.Fatal("Merge accepted changed inventory bytes")
	}
}

func TestMergeRejectsInvalidSchema(t *testing.T) {
	fixture := newMergeFixture(t)
	cases := []struct {
		name   string
		mutate func(*InventoryFile, *ReportFile)
	}{
		{
			name: "inventory schema",
			mutate: func(inv *InventoryFile, _ *ReportFile) {
				inv.Schema = "covergate.inventory/v2"
			},
		},
		{
			name: "report schema",
			mutate: func(_ *InventoryFile, rep *ReportFile) {
				rep.Schema = "covergate.report/v2"
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reports := cloneReports(t, fixture.reports)
			dir := filepath.Join(reports, "coverage-darwin-amd64")
			if tc.name == "report schema" {
				mutateMergePair(t, dir, tc.mutate)
			} else {
				inv, err := ReadInventory(filepath.Join(dir, "inventory.json"))
				if err != nil {
					t.Fatalf("read inventory: %v", err)
				}
				rep, err := ReadReport(filepath.Join(dir, "report.json"))
				if err != nil {
					t.Fatalf("read report: %v", err)
				}
				tc.mutate(&inv, &rep)
				writeMergePairRaw(t, dir, inv, rep)
			}
			if err := Merge(mergeOptions(fixture, reports)); err == nil {
				t.Fatal("Merge accepted an invalid schema")
			}
		})
	}
}

func TestMergeRejectsMissingCoverage(t *testing.T) {
	fixture := newMergeFixture(t)
	cases := []struct {
		name   string
		mutate func(*ReportFile)
	}{
		{
			name: "zero statement block",
			mutate: func(rep *ReportFile) {
				for id := range rep.Statements.Hits {
					rep.Statements.Hits[id] = 0
					rep.Statements.Covered = 0
					break
				}
			},
		},
		{
			name: "missing decision hit",
			mutate: func(rep *ReportFile) {
				for id := range rep.Decisions.Hits {
					delete(rep.Decisions.Hits, id)
					break
				}
			},
		},
		{
			name: "tests did not run",
			mutate: func(rep *ReportFile) {
				rep.Tests.Decision = TestExecution{}
			},
		},
		{
			name: "no test cases",
			mutate: func(rep *ReportFile) {
				rep.Tests.Statement.Cases = 0
			},
		},
		{
			name: "statement summary lies",
			mutate: func(rep *ReportFile) {
				rep.Statements.Covered--
			},
		},
		{
			name: "empty statement execution packages",
			mutate: func(rep *ReportFile) {
				rep.Tests.Statement.Packages = nil
			},
		},
		{
			name: "empty decision execution packages",
			mutate: func(rep *ReportFile) {
				rep.Tests.Decision.Packages = nil
			},
		},
		{
			name: "empty statement package name",
			mutate: func(rep *ReportFile) {
				rep.Tests.Statement.Packages = []string{""}
			},
		},
		{
			name: "empty decision package name",
			mutate: func(rep *ReportFile) {
				rep.Tests.Decision.Packages = []string{""}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reports := cloneReports(t, fixture.reports)
			dir := filepath.Join(reports, "coverage-windows-arm64")
			rep, err := ReadReport(filepath.Join(dir, "report.json"))
			if err != nil {
				t.Fatalf("read report: %v", err)
			}
			tc.mutate(&rep)
			if err := WriteReport(dir, rep); err != nil {
				t.Fatalf("write report: %v", err)
			}
			if err := Merge(mergeOptions(fixture, reports)); err == nil {
				t.Fatal("Merge accepted incomplete coverage evidence")
			}
		})
	}
}

func TestMergeRejectsDirtyCheckout(t *testing.T) {
	fixture := newMergeFixture(t)
	if err := os.WriteFile(filepath.Join(fixture.root, "untracked.txt"), []byte("dirty"), 0o644); err != nil {
		t.Fatalf("dirty checkout: %v", err)
	}
	if err := Merge(mergeOptions(fixture, fixture.reports)); err == nil {
		t.Fatal("Merge accepted a dirty CI checkout")
	}
}

func TestMergeReportsMissingCheckout(t *testing.T) {
	fixture := newMergeFixture(t)
	opts := mergeOptions(fixture, fixture.reports)
	opts.Dir = filepath.Join(t.TempDir(), "missing")
	if err := Merge(opts); err == nil {
		t.Fatal("Merge accepted a missing checkout")
	}
}

func TestMergeRequiresSixPlatforms(t *testing.T) {
	if len(mergePlatforms) != 6 {
		t.Fatalf("mergePlatforms has %d entries, want 6", len(mergePlatforms))
	}
	seen := make(map[string]bool)
	for _, platform := range mergePlatforms {
		name := platformDirName(platform)
		if seen[name] {
			t.Fatalf("duplicate merge platform directory %q", name)
		}
		seen[name] = true
	}
	want := []string{
		"coverage-linux-amd64",
		"coverage-linux-arm64",
		"coverage-darwin-amd64",
		"coverage-darwin-arm64",
		"coverage-windows-amd64",
		"coverage-windows-arm64",
	}
	for _, name := range want {
		if !seen[name] {
			t.Fatalf("mergePlatforms is missing %q", name)
		}
	}
}

func TestMergeFixtureUsesPlatformSpecificSources(t *testing.T) {
	fixture := newMergeFixture(t)
	for _, platform := range mergePlatforms {
		dir := filepath.Join(fixture.reports, platformDirName(platform))
		inventory, err := ReadInventory(filepath.Join(dir, "inventory.json"))
		if err != nil {
			t.Fatalf("read %s inventory: %v", dir, err)
		}
		want := "target_" + platform.GOOS + "_" + platform.GOARCH + ".go"
		found := false
		for _, source := range inventory.Sources {
			if source.Path == want {
				found = true
			}
		}
		if !found {
			t.Fatalf("%s inventory does not select %s: %v", dir, want, inventory.Sources)
		}
	}
}

func TestMergeRejectsWrongPlatformName(t *testing.T) {
	fixture := newMergeFixture(t)
	reports := cloneReports(t, fixture.reports)
	if err := os.RemoveAll(filepath.Join(reports, "coverage-darwin-amd64")); err != nil {
		t.Fatalf("remove platform: %v", err)
	}
	if err := os.Rename(
		filepath.Join(reports, "coverage-darwin-arm64"),
		filepath.Join(reports, "coverage-darwin-amd64"),
	); err != nil {
		t.Fatalf("rename platform: %v", err)
	}
	if err := Merge(mergeOptions(fixture, reports)); err == nil {
		t.Fatal("Merge accepted a directory whose name and platform disagree")
	}
}

func TestMergeStartsFromFrozenSelection(t *testing.T) {
	fixture := newMergeFixture(t)
	// A merge-runner environment override must not change the checkout
	// selection or the reported denominator.
	opts := mergeOptions(fixture, fixture.reports)
	opts.Environment = append(opts.Environment, "GOFLAGS=-tags=never", "GOOS=plan9", "GOARCH=mips")
	if err := Merge(opts); err != nil {
		t.Fatalf("Merge rejected reports under inherited build overrides: %v", err)
	}
}

func TestMergeRejectsEmptyReportsDirectory(t *testing.T) {
	fixture := newMergeFixture(t)
	if err := Merge(mergeOptions(fixture, t.TempDir())); err == nil {
		t.Fatal("Merge accepted an empty reports directory")
	}
}

func TestMergeRejectsMissingReportsFlagValue(t *testing.T) {
	fixture := newMergeFixture(t)
	opts := MergeOptions{Dir: fixture.root, Environment: fixture.env}
	if err := Merge(opts); err == nil {
		t.Fatal("Merge accepted an empty reports directory value")
	}
}

func TestMergeErrorMentionsPlatform(t *testing.T) {
	fixture := newMergeFixture(t)
	reports := cloneReports(t, fixture.reports)
	if err := os.RemoveAll(filepath.Join(reports, "coverage-windows-amd64")); err != nil {
		t.Fatalf("remove platform: %v", err)
	}
	err := Merge(mergeOptions(fixture, reports))
	if err == nil {
		t.Fatal("Merge accepted a missing platform")
	}
	if !strings.Contains(err.Error(), "coverage-windows-amd64") && !strings.Contains(err.Error(), "windows") {
		t.Fatalf("error does not identify the missing platform: %v", err)
	}
}

func artifactCoverageInventory(t *testing.T, platform Platform, sha string) InventoryFile {
	t.Helper()
	inventory := sampleInventory()
	inventory.Platform = platform
	inventory.Provenance.Commit = CommitProvenance{Mode: "ci", Expected: sha, Actual: sha}
	return inventory
}

func artifactCoverageWritePair(t *testing.T, dir string, inventory InventoryFile) ReportFile {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("create artifact directory: %v", err)
	}
	report := sampleReport(t, inventory)
	digest, err := WriteInventory(dir, inventory)
	if err != nil {
		t.Fatalf("write inventory: %v", err)
	}
	report.InventorySHA256 = digest
	report.Provenance = inventory.Provenance
	report.Platform = inventory.Platform
	if err := WriteReport(dir, report); err != nil {
		t.Fatalf("write report: %v", err)
	}
	return report
}

func artifactCoverageWriteNoncanonicalInventoryPair(t *testing.T, dir string, inventory InventoryFile) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("create artifact directory: %v", err)
	}
	compact, err := json.Marshal(inventory)
	if err != nil {
		t.Fatalf("encode compact inventory: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "inventory.json"), compact, 0o644); err != nil {
		t.Fatalf("write compact inventory: %v", err)
	}
	sum := sha256.Sum256(compact)
	report := sampleReport(t, inventory)
	report.InventorySHA256 = "sha256:" + hex.EncodeToString(sum[:])
	if err := WriteReport(dir, report); err != nil {
		t.Fatalf("write report: %v", err)
	}
}

func artifactCoverageWriteUnvalidatedInventoryPair(t *testing.T, dir string, inventory InventoryFile) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("create artifact directory: %v", err)
	}
	data, err := EncodeInventory(inventory)
	if err != nil {
		t.Fatalf("encode unvalidated inventory: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "inventory.json"), data, 0o644); err != nil {
		t.Fatalf("write unvalidated inventory: %v", err)
	}
	sum := sha256.Sum256(data)
	report := sampleReport(t, inventory)
	report.InventorySHA256 = "sha256:" + hex.EncodeToString(sum[:])
	if err := WriteReport(dir, report); err != nil {
		t.Fatalf("write report: %v", err)
	}
}

func artifactCoverageSixReports(t *testing.T, sha string) string {
	t.Helper()
	reports := t.TempDir()
	for _, platform := range mergePlatforms {
		dir := filepath.Join(reports, platformDirName(platform))
		artifactCoverageWritePair(t, dir, artifactCoverageInventory(t, platform, sha))
	}
	return reports
}

func artifactCoverageGitRoot(t *testing.T) (string, string) {
	t.Helper()
	isolateGitConfig(t)
	root := t.TempDir()
	writeTestFile(t, root, "README.md", "fixture\n")
	gitRun(t, root, "init", "-q")
	gitRun(t, root, "config", "user.email", "fixture@example.invalid")
	gitRun(t, root, "config", "user.name", "Fixture")
	gitRun(t, root, "add", ".")
	gitRun(t, root, "commit", "-q", "-m", "fixture")
	return root, strings.TrimSpace(gitRun(t, root, "rev-parse", "HEAD"))
}

func artifactCoverageWitnessSet(root, rel, importPath, pkg string) SourceSet {
	return SourceSet{
		Module:  ModuleInfo{Root: root, Path: "example.com/witnessfixture"},
		Sources: []SourceFile{{Path: rel, ImportPath: importPath, Package: pkg}},
		Packages: []PackageInfo{{
			ImportPath: importPath,
			Package:    pkg,
			Dir:        ".",
		}},
	}
}

func artifactCoverageWitnessProfile(lines ...string) []byte {
	return []byte("mode: atomic\n" + strings.Join(lines, "\n") + "\n")
}

// mergeFailingDirEntry lets tests exercise the directory-entry inspection error
// paths without depending on host filesystem permission enforcement.
type mergeFailingDirEntry struct {
	name string
	err  error
}

func (e mergeFailingDirEntry) Name() string      { return e.name }
func (e mergeFailingDirEntry) IsDir() bool       { return false }
func (e mergeFailingDirEntry) Type() os.FileMode { return 0 }
func (e mergeFailingDirEntry) Info() (os.FileInfo, error) {
	return nil, e.err
}

func TestArtifactCoverageEntryInspectionPropagatesInfoErrors(t *testing.T) {
	entry := mergeFailingDirEntry{name: "covmeta.entry", err: errors.New("inspect failure")}
	if _, err := inspectWitnessMetaEntry(entry); err == nil || !strings.Contains(err.Error(), "inspect witness meta entry") {
		t.Fatalf("inspectWitnessMetaEntry error = %v, want inspect witness meta entry", err)
	}
	if err := validateReportEntry(entry); err == nil || !strings.Contains(err.Error(), "inspect report entry") {
		t.Fatalf("validateReportEntry error = %v, want inspect report entry", err)
	}
	if err := validateArtifactEntry("coverage-linux-amd64", entry); err == nil || !strings.Contains(err.Error(), "inspect") {
		t.Fatalf("validateArtifactEntry error = %v, want inspect", err)
	}
}

func TestArtifactCoverageReadWitnessProfilePropagatesReadError(t *testing.T) {
	_, err := readWitnessProfile(filepath.Join(t.TempDir(), "missing"), SourceSet{})
	if err == nil || !strings.Contains(err.Error(), "read witness statement profile") {
		t.Fatalf("error = %v, want read witness statement profile", err)
	}
}

func TestArtifactCoverageCheckWitnessStatements(t *testing.T) {
	want := []Statement{{File: "a.go", StartLine: 1, StartColumn: 1, EndLine: 1, EndColumn: 2, Statements: 1}}
	if err := checkWitnessStatements(want, nil, want); err != nil {
		t.Fatalf("checkWitnessStatements rejected equal statements: %v", err)
	}
	if err := checkWitnessStatements(want, errors.New("witness failure"), want); err == nil || !strings.Contains(err.Error(), "recompute statement witness") {
		t.Fatalf("checkWitnessStatements error = %v, want recompute statement witness", err)
	}
	if err := checkWitnessStatements(nil, nil, want); err == nil || !strings.Contains(err.Error(), "do not match") {
		t.Fatalf("checkWitnessStatements error = %v, want do not match", err)
	}
}

func TestArtifactCoverageNormalizeGitSHAHandlesEveryHexClass(t *testing.T) {
	lower := strings.Repeat("ab", 20)
	if got, ok := normalizeGitSHA(strings.ToUpper(lower)); !ok || got != lower {
		t.Fatalf("normalizeGitSHA(uppercase) = %q, %v, want %q, true", got, ok, lower)
	}
	if _, ok := normalizeGitSHA(strings.Repeat("/", 40)); ok {
		t.Fatal("normalizeGitSHA accepted a non-hex character")
	}
	if _, ok := normalizeGitSHA(strings.Repeat(" ", 40)); ok {
		t.Fatal("normalizeGitSHA accepted a whitespace character")
	}
}

func TestArtifactCoverageWithinDirectory(t *testing.T) {
	root := t.TempDir()
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	inside := filepath.Join(root, "sub")
	if err := os.MkdirAll(inside, 0o755); err != nil {
		t.Fatalf("create nested directory: %v", err)
	}
	sibling := filepath.Join(filepath.Dir(root), filepath.Base(root)+"-sibling")
	if !withinDirectory(root, root) {
		t.Fatal("withinDirectory rejected the root itself")
	}
	if !withinDirectory(root, inside) {
		t.Fatal("withinDirectory rejected a nested path")
	}
	if withinDirectory(root, filepath.Dir(root)) {
		t.Fatal("withinDirectory accepted the parent directory")
	}
	if withinDirectory(root, sibling) {
		t.Fatal("withinDirectory accepted a sibling with a shared prefix")
	}
}

func TestArtifactCoverageValidateMergeCheckoutRejectsUnavailableAndMismatchedHEAD(t *testing.T) {
	sha := strings.Repeat("a", 40)
	t.Run("unavailable checkout", func(t *testing.T) {
		root := t.TempDir()
		blockGitDiscovery(t, root)
		_, err := validateMergeCheckout(root, []string{"GITHUB_SHA=" + sha})
		if err == nil {
			t.Fatal("validateMergeCheckout accepted a checkout without git")
		}
		if !strings.Contains(err.Error(), "unavailable") {
			t.Fatalf("error = %v, want unavailable", err)
		}
	})
	t.Run("head mismatch", func(t *testing.T) {
		root, head := artifactCoverageGitRoot(t)
		wrong := strings.Repeat("b", 40)
		if wrong == head {
			t.Fatal("fixture HEAD unexpectedly equals the wrong SHA")
		}
		_, err := validateMergeCheckout(root, []string{"GITHUB_SHA=" + wrong})
		if err == nil {
			t.Fatal("validateMergeCheckout accepted a mismatched HEAD")
		}
		if !strings.Contains(err.Error(), "does not match") {
			t.Fatalf("error = %v, want does not match", err)
		}
	})
	t.Run("normalized sha", func(t *testing.T) {
		root, head := artifactCoverageGitRoot(t)
		got, err := validateMergeCheckout(root, []string{"GITHUB_SHA=  " + strings.ToUpper(head) + "  "})
		if err != nil {
			t.Fatalf("validateMergeCheckout rejected a normalized HEAD: %v", err)
		}
		if got != head {
			t.Fatalf("normalized SHA = %q, want %q", got, head)
		}
	})
}

func TestArtifactCoverageMergeFallsBackToProcessEnvironment(t *testing.T) {
	sha := strings.Repeat("a", 40)
	dir := t.TempDir()
	blockGitDiscovery(t, dir)
	t.Setenv("GITHUB_SHA", sha)
	err := Merge(MergeOptions{ReportsDir: t.TempDir(), Dir: dir})
	if err == nil {
		t.Fatal("Merge accepted a non-git checkout")
	}
	if !strings.Contains(err.Error(), "unavailable") {
		t.Fatalf("error = %v, want unavailable", err)
	}
}

func TestArtifactCoverageMergeRejectsUnusableWorkDirectory(t *testing.T) {
	root, sha := artifactCoverageGitRoot(t)
	env := append(os.Environ(), "GITHUB_SHA="+sha)
	t.Run("missing TMPDIR", func(t *testing.T) {
		reports := artifactCoverageSixReports(t, sha)
		missing := filepath.Join(root, "missing-tmp")
		t.Setenv("TMPDIR", missing)
		t.Setenv("TMP", missing)
		t.Setenv("TEMP", missing)
		err := Merge(MergeOptions{ReportsDir: reports, Dir: root, Environment: env})
		if err == nil {
			t.Fatal("Merge accepted an unusable temporary directory")
		}
		if !strings.Contains(err.Error(), "create work directory") {
			t.Fatalf("error = %v, want create work directory", err)
		}
	})
	t.Run("TMPDIR inside checkout", func(t *testing.T) {
		reports := artifactCoverageSixReports(t, sha)
		t.Setenv("TMPDIR", root)
		t.Setenv("TMP", root)
		t.Setenv("TEMP", root)
		err := Merge(MergeOptions{ReportsDir: reports, Dir: root, Environment: env})
		if err == nil {
			t.Fatal("Merge accepted a work directory inside the checkout")
		}
		if !strings.Contains(err.Error(), "inside the checkout") {
			t.Fatalf("error = %v, want inside the checkout", err)
		}
	})
}

func TestArtifactCoverageMergeRejectsCheckoutWithoutGoModule(t *testing.T) {
	root, sha := artifactCoverageGitRoot(t)
	reports := artifactCoverageSixReports(t, sha)
	env := append(os.Environ(), "GITHUB_SHA="+sha)
	err := Merge(MergeOptions{ReportsDir: reports, Dir: root, Environment: env})
	if err == nil {
		t.Fatal("Merge accepted a checkout without a Go module")
	}
	if !strings.Contains(err.Error(), "recompute target") {
		t.Fatalf("error = %v, want recompute target", err)
	}
}

func TestArtifactCoverageReadMergeArtifactsRejectsMalformedLayout(t *testing.T) {
	sha := strings.Repeat("a", 40)
	t.Run("missing directory", func(t *testing.T) {
		_, err := readMergeArtifacts(filepath.Join(t.TempDir(), "missing"), sha)
		if err == nil || !strings.Contains(err.Error(), "read --reports") {
			t.Fatalf("error = %v, want read --reports", err)
		}
	})
	t.Run("platform name is a file", func(t *testing.T) {
		reports := t.TempDir()
		if err := os.WriteFile(filepath.Join(reports, "coverage-linux-amd64"), []byte("not a directory"), 0o644); err != nil {
			t.Fatalf("write platform file: %v", err)
		}
		_, err := readMergeArtifacts(reports, sha)
		if err == nil || !strings.Contains(err.Error(), "not a directory") {
			t.Fatalf("error = %v, want not a directory", err)
		}
	})
	t.Run("platform name is a symlink", func(t *testing.T) {
		reports := t.TempDir()
		target := t.TempDir()
		if err := os.Symlink(target, filepath.Join(reports, "coverage-linux-amd64")); err != nil {
			t.Skipf("symlink unavailable: %v", err)
		}
		_, err := readMergeArtifacts(reports, sha)
		if err == nil || !strings.Contains(err.Error(), "not a directory") {
			t.Fatalf("error = %v, want not a directory", err)
		}
	})
	t.Run("missing platform", func(t *testing.T) {
		_, err := readMergeArtifacts(t.TempDir(), sha)
		if err == nil || !strings.Contains(err.Error(), "missing required platform") {
			t.Fatalf("error = %v, want missing required platform", err)
		}
	})
}

func TestArtifactCoverageReadMergeArtifactRejectsMalformedPairs(t *testing.T) {
	sha := strings.Repeat("a", 40)
	platform := Platform{GOOS: "linux", GOARCH: "amd64"}
	newDir := func(t *testing.T) string {
		t.Helper()
		return filepath.Join(t.TempDir(), platformDirName(platform))
	}

	t.Run("missing directory", func(t *testing.T) {
		_, err := readMergeArtifact(filepath.Join(t.TempDir(), "missing"), platform, sha)
		if err == nil || !strings.Contains(err.Error(), "read:") {
			t.Fatalf("error = %v, want read", err)
		}
	})
	t.Run("missing files", func(t *testing.T) {
		dir := newDir(t)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("create artifact directory: %v", err)
		}
		_, err := readMergeArtifact(dir, platform, sha)
		if err == nil || !strings.Contains(err.Error(), "missing inventory.json") {
			t.Fatalf("error = %v, want missing inventory.json", err)
		}
	})
	t.Run("unexpected entry", func(t *testing.T) {
		dir := newDir(t)
		artifactCoverageWritePair(t, dir, artifactCoverageInventory(t, platform, sha))
		if err := os.WriteFile(filepath.Join(dir, "extra.json"), []byte("{}"), 0o644); err != nil {
			t.Fatalf("write extra entry: %v", err)
		}
		_, err := readMergeArtifact(dir, platform, sha)
		if err == nil || !strings.Contains(err.Error(), "unexpected entry") {
			t.Fatalf("error = %v, want unexpected entry", err)
		}
	})
	t.Run("nonregular file", func(t *testing.T) {
		dir := newDir(t)
		artifactCoverageWritePair(t, dir, artifactCoverageInventory(t, platform, sha))
		path := filepath.Join(dir, "inventory.json")
		if err := os.Remove(path); err != nil {
			t.Fatalf("remove inventory: %v", err)
		}
		if err := os.Mkdir(path, 0o755); err != nil {
			t.Fatalf("create inventory directory: %v", err)
		}
		_, err := readMergeArtifact(dir, platform, sha)
		if err == nil || !strings.Contains(err.Error(), "not a regular file") {
			t.Fatalf("error = %v, want not a regular file", err)
		}
	})
	t.Run("malformed inventory json", func(t *testing.T) {
		dir := newDir(t)
		artifactCoverageWritePair(t, dir, artifactCoverageInventory(t, platform, sha))
		if err := os.WriteFile(filepath.Join(dir, "inventory.json"), []byte("{"), 0o644); err != nil {
			t.Fatalf("write malformed inventory: %v", err)
		}
		_, err := readMergeArtifact(dir, platform, sha)
		if err == nil || !strings.Contains(err.Error(), "decode inventory") {
			t.Fatalf("error = %v, want decode inventory", err)
		}
	})
	t.Run("malformed report json", func(t *testing.T) {
		dir := newDir(t)
		artifactCoverageWritePair(t, dir, artifactCoverageInventory(t, platform, sha))
		if err := os.WriteFile(filepath.Join(dir, "report.json"), []byte("{"), 0o644); err != nil {
			t.Fatalf("write malformed report: %v", err)
		}
		_, err := readMergeArtifact(dir, platform, sha)
		if err == nil || !strings.Contains(err.Error(), "decode report") {
			t.Fatalf("error = %v, want decode report", err)
		}
	})
	t.Run("inventory read failure", func(t *testing.T) {
		dir := newDir(t)
		artifactCoverageWritePair(t, dir, artifactCoverageInventory(t, platform, sha))
		readFile := func(string) ([]byte, error) {
			return nil, errors.New("inventory read failure")
		}
		_, err := readMergeArtifactWith(dir, platform, sha, readFile)
		if err == nil || !strings.Contains(err.Error(), "read inventory") {
			t.Fatalf("error = %v, want read inventory", err)
		}
	})
	t.Run("report read failure", func(t *testing.T) {
		dir := newDir(t)
		artifactCoverageWritePair(t, dir, artifactCoverageInventory(t, platform, sha))
		reportPath := filepath.Join(dir, "report.json")
		readFile := func(path string) ([]byte, error) {
			if path == reportPath {
				return nil, errors.New("report read failure")
			}
			return os.ReadFile(path)
		}
		_, err := readMergeArtifactWith(dir, platform, sha, readFile)
		if err == nil || !strings.Contains(err.Error(), "read report") {
			t.Fatalf("error = %v, want read report", err)
		}
	})
	t.Run("noncanonical inventory", func(t *testing.T) {
		dir := newDir(t)
		artifactCoverageWriteNoncanonicalInventoryPair(t, dir, artifactCoverageInventory(t, platform, sha))
		_, err := readMergeArtifact(dir, platform, sha)
		if err == nil || !strings.Contains(err.Error(), "inventory bytes changed") {
			t.Fatalf("error = %v, want inventory bytes changed", err)
		}
	})
	t.Run("invalid inventory contract", func(t *testing.T) {
		dir := newDir(t)
		inventory := artifactCoverageInventory(t, platform, sha)
		inventory.Schema = "covergate.inventory/v2"
		artifactCoverageWriteUnvalidatedInventoryPair(t, dir, inventory)
		_, err := readMergeArtifact(dir, platform, sha)
		if err == nil || !strings.Contains(err.Error(), "inventory schema") {
			t.Fatalf("error = %v, want inventory schema", err)
		}
	})
	t.Run("pair mismatch", func(t *testing.T) {
		dir := newDir(t)
		inventory := artifactCoverageInventory(t, platform, sha)
		report := artifactCoverageWritePair(t, dir, inventory)
		report.Status = StatusFail
		if err := WriteReport(dir, report); err != nil {
			t.Fatalf("rewrite report: %v", err)
		}
		_, err := readMergeArtifact(dir, platform, sha)
		if err == nil || !strings.Contains(err.Error(), "report status") {
			t.Fatalf("error = %v, want report status", err)
		}
	})
	t.Run("platform mismatch", func(t *testing.T) {
		dir := newDir(t)
		artifactCoverageWritePair(t, dir, artifactCoverageInventory(t, platform, sha))
		_, err := readMergeArtifact(dir, Platform{GOOS: "darwin", GOARCH: "amd64"}, sha)
		if err == nil || !strings.Contains(err.Error(), "mismatched") {
			t.Fatalf("error = %v, want mismatched", err)
		}
	})
	t.Run("local commit", func(t *testing.T) {
		dir := newDir(t)
		inventory := artifactCoverageInventory(t, platform, sha)
		inventory.Provenance.Commit = CommitProvenance{Mode: "local", AllowUncommitted: true}
		artifactCoverageWritePair(t, dir, inventory)
		_, err := readMergeArtifact(dir, platform, sha)
		if err == nil || !strings.Contains(err.Error(), "is not CI") {
			t.Fatalf("error = %v, want is not CI", err)
		}
	})
	t.Run("uncommitted source", func(t *testing.T) {
		dir := newDir(t)
		inventory := artifactCoverageInventory(t, platform, sha)
		inventory.Provenance.Commit.AllowUncommitted = true
		artifactCoverageWritePair(t, dir, inventory)
		_, err := readMergeArtifact(dir, platform, sha)
		if err == nil || !strings.Contains(err.Error(), "allows uncommitted") {
			t.Fatalf("error = %v, want allows uncommitted", err)
		}
	})
	t.Run("dirty worktree", func(t *testing.T) {
		dir := newDir(t)
		inventory := artifactCoverageInventory(t, platform, sha)
		inventory.Provenance.Commit.Dirty = true
		artifactCoverageWritePair(t, dir, inventory)
		_, err := readMergeArtifact(dir, platform, sha)
		if err == nil || !strings.Contains(err.Error(), "dirty worktree") {
			t.Fatalf("error = %v, want dirty worktree", err)
		}
	})
	t.Run("wrong source sha", func(t *testing.T) {
		dir := newDir(t)
		inventory := artifactCoverageInventory(t, platform, sha)
		inventory.Provenance.Commit.Expected = strings.Repeat("c", 40)
		inventory.Provenance.Commit.Actual = strings.Repeat("c", 40)
		artifactCoverageWritePair(t, dir, inventory)
		_, err := readMergeArtifact(dir, platform, sha)
		if err == nil || !strings.Contains(err.Error(), "want clean HEAD") {
			t.Fatalf("error = %v, want clean HEAD", err)
		}
	})
	t.Run("valid pair", func(t *testing.T) {
		dir := newDir(t)
		artifactCoverageWritePair(t, dir, artifactCoverageInventory(t, platform, sha))
		artifact, err := readMergeArtifact(dir, platform, sha)
		if err != nil {
			t.Fatalf("readMergeArtifact: %v", err)
		}
		if artifact.platform != platform || artifact.dirName != platformDirName(platform) {
			t.Fatalf("artifact = %+v", artifact)
		}
	})
}

func TestArtifactCoverageWitnessStatementsHandlesSourceSetErrors(t *testing.T) {
	empty, err := witnessStatements(SourceSet{}, t.TempDir())
	if err != nil {
		t.Fatalf("witnessStatements with no sources: %v", err)
	}
	if len(empty) != 0 {
		t.Fatalf("witnessStatements with no sources = %v, want empty", empty)
	}

	t.Run("unselected source", func(t *testing.T) {
		set := SourceSet{Sources: []SourceFile{{Path: "a.go", ImportPath: "example.com/x/a"}}}
		_, err := witnessStatements(set, t.TempDir())
		if err == nil || !strings.Contains(err.Error(), "unselected package") {
			t.Fatalf("error = %v, want unselected package", err)
		}
	})
	t.Run("selected package without sources", func(t *testing.T) {
		set := SourceSet{
			Sources: []SourceFile{{Path: "a.go", ImportPath: "example.com/x/z"}},
			Packages: []PackageInfo{
				{ImportPath: "example.com/x/a"},
				{ImportPath: "example.com/x/z"},
			},
		}
		_, err := witnessStatements(set, t.TempDir())
		if err == nil || !strings.Contains(err.Error(), "has no sources") {
			t.Fatalf("error = %v, want has no sources", err)
		}
	})
	t.Run("meta directory", func(t *testing.T) {
		work := filepath.Join(t.TempDir(), "work")
		if err := os.WriteFile(work, []byte("not a directory"), 0o644); err != nil {
			t.Fatalf("write work file: %v", err)
		}
		set := SourceSet{Sources: []SourceFile{{Path: "a.go"}}}
		_, err := witnessStatements(set, work)
		if err == nil || !strings.Contains(err.Error(), "create witness meta directory") {
			t.Fatalf("error = %v, want create witness meta directory", err)
		}
	})
	t.Run("package directory", func(t *testing.T) {
		work := t.TempDir()
		if err := os.WriteFile(filepath.Join(work, "pkg-000"), []byte("not a directory"), 0o644); err != nil {
			t.Fatalf("write package file: %v", err)
		}
		set := artifactCoverageWitnessSet(work, "a.go", "example.com/x/a", "a")
		_, err := witnessStatements(set, work)
		if err == nil || !strings.Contains(err.Error(), "create witness package directory") {
			t.Fatalf("error = %v, want create witness package directory", err)
		}
	})
	t.Run("config write", func(t *testing.T) {
		work := t.TempDir()
		if err := os.MkdirAll(filepath.Join(work, "pkg-000", "pkgcfg.json"), 0o755); err != nil {
			t.Fatalf("create config directory: %v", err)
		}
		set := artifactCoverageWitnessSet(work, "a.go", "example.com/x/a", "a")
		_, err := witnessStatements(set, work)
		if err == nil || !strings.Contains(err.Error(), "write witness package config") {
			t.Fatalf("error = %v, want write witness package config", err)
		}
	})
	t.Run("output list write", func(t *testing.T) {
		work := t.TempDir()
		if err := os.MkdirAll(filepath.Join(work, "pkg-000", "outfilelist.txt"), 0o755); err != nil {
			t.Fatalf("create output list directory: %v", err)
		}
		set := artifactCoverageWitnessSet(work, "a.go", "example.com/x/a", "a")
		_, err := witnessStatements(set, work)
		if err == nil || !strings.Contains(err.Error(), "write witness output list") {
			t.Fatalf("error = %v, want write witness output list", err)
		}
	})
}

func TestArtifactCoverageWitnessStatementsRejectsInstrumentationFailure(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "go.mod", "module example.com/witnessfixture\n\ngo 1.27.4\n")
	writeTestFile(t, root, "a.go", "package a\nfunc {\n")
	set := artifactCoverageWitnessSet(root, "a.go", "example.com/witnessfixture/a", "a")
	_, err := witnessStatements(set, t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "instrument package") {
		t.Fatalf("error = %v, want instrument package", err)
	}
}

func TestArtifactCoverageWitnessStatementsRejectsUnreadableMeta(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "go.mod", "module example.com/witnessfixture\n\ngo 1.27.4\n")
	writeTestFile(t, root, "a.go", "package a\n\nfunc A() {}\n")
	work := t.TempDir()
	if err := os.MkdirAll(filepath.Join(work, "meta"), 0o755); err != nil {
		t.Fatalf("create meta directory: %v", err)
	}
	if err := os.WriteFile(filepath.Join(work, "meta", "covmeta.junk"), []byte("not coverage metadata"), 0o644); err != nil {
		t.Fatalf("write junk metadata: %v", err)
	}
	set := artifactCoverageWitnessSet(root, "a.go", "example.com/witnessfixture/a", "a")
	_, err := witnessStatements(set, work)
	if err == nil || !strings.Contains(err.Error(), "export witness statement profile") {
		t.Fatalf("error = %v, want export witness statement profile", err)
	}
}

func TestArtifactCoverageWitnessStatementsTreatsDeclarationOnlyPackageAsEmpty(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "go.mod", "module example.com/witnessfixture\n\ngo 1.27.4\n")
	writeTestFile(t, root, "decl.go", "package declonly\n\nconst Name = \"declonly\"\n\ntype Thing struct {\n\tValue int\n}\n")
	set := artifactCoverageWitnessSet(root, "decl.go", "example.com/witnessfixture/declonly", "declonly")
	statements, err := witnessStatements(set, t.TempDir())
	if err != nil {
		t.Fatalf("witnessStatements: %v", err)
	}
	if len(statements) != 0 {
		t.Fatalf("declaration-only package produced statement blocks: %v", statements)
	}
}

func TestArtifactCoverageRemoveEmptyMetaFiles(t *testing.T) {
	t.Run("missing directory", func(t *testing.T) {
		_, err := removeEmptyMetaFiles(filepath.Join(t.TempDir(), "missing"))
		if err == nil || !strings.Contains(err.Error(), "read witness meta directory") {
			t.Fatalf("error = %v, want read witness meta directory", err)
		}
	})
	t.Run("unexpected entry", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "junk.txt"), []byte("x"), 0o644); err != nil {
			t.Fatalf("write junk entry: %v", err)
		}
		_, err := removeEmptyMetaFiles(dir)
		if err == nil || !strings.Contains(err.Error(), "unexpected witness meta entry") {
			t.Fatalf("error = %v, want unexpected witness meta entry", err)
		}
	})
	t.Run("unexpected directory entry", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.Mkdir(filepath.Join(dir, "covmeta.directory"), 0o755); err != nil {
			t.Fatalf("create metadata directory: %v", err)
		}
		_, err := removeEmptyMetaFiles(dir)
		if err == nil || !strings.Contains(err.Error(), "unexpected witness meta entry") {
			t.Fatalf("error = %v, want unexpected witness meta entry", err)
		}
	})
	t.Run("removes empty and keeps nonempty", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "covmeta.empty"), nil, 0o644); err != nil {
			t.Fatalf("write empty metadata: %v", err)
		}
		if err := os.WriteFile(filepath.Join(dir, "covmeta.full"), []byte("x"), 0o644); err != nil {
			t.Fatalf("write nonempty metadata: %v", err)
		}
		remaining, err := removeEmptyMetaFiles(dir)
		if err != nil {
			t.Fatalf("removeEmptyMetaFiles: %v", err)
		}
		if !remaining {
			t.Fatal("removeEmptyMetaFiles reported no metadata remaining")
		}
		if _, err := os.Stat(filepath.Join(dir, "covmeta.empty")); !os.IsNotExist(err) {
			t.Fatalf("empty metadata was not removed: %v", err)
		}
		if _, err := os.Stat(filepath.Join(dir, "covmeta.full")); err != nil {
			t.Fatalf("nonempty metadata was removed: %v", err)
		}
	})
	t.Run("removal failure", func(t *testing.T) {
		dir := t.TempDir()
		meta := filepath.Join(dir, "covmeta.empty")
		if err := os.WriteFile(meta, nil, 0o644); err != nil {
			t.Fatalf("write empty metadata: %v", err)
		}
		remove := func(string) error { return errors.New("remove failure") }
		_, err := removeEmptyMetaFilesWith(dir, remove)
		if err == nil || !strings.Contains(err.Error(), "remove empty witness meta entry") {
			t.Fatalf("error = %v, want remove empty witness meta entry", err)
		}
	})
}

func TestArtifactCoverageParseWitnessProfileRejectsMalformedInput(t *testing.T) {
	set := SourceSet{Module: ModuleInfo{Root: "/module"}, Sources: []SourceFile{{Path: "a/a.go"}}}
	valid := "/module/a/a.go:3.1,3.2"
	cases := []struct {
		name string
		data []byte
		want string
	}{
		{name: "no mode", data: []byte("  \n"), want: "no mode line"},
		{name: "wrong mode", data: []byte("mode: set\n"), want: "mode"},
		{name: "field count", data: artifactCoverageWitnessProfile("bogus"), want: "malformed witness profile line"},
		{name: "location", data: artifactCoverageWitnessProfile("not-a-location 1 0"), want: "malformed witness profile line"},
		{name: "unknown source", data: artifactCoverageWitnessProfile("/module/b/b.go:1.1,1.2 1 0"), want: "unknown source"},
		{name: "statements not a number", data: artifactCoverageWitnessProfile(valid + " x 0"), want: "malformed witness statement count"},
		{name: "statements negative", data: artifactCoverageWitnessProfile(valid + " -1 0"), want: "malformed witness statement count"},
		{name: "counter present", data: artifactCoverageWitnessProfile(valid + " 1 1"), want: "counters"},
		{name: "counter not a number", data: artifactCoverageWitnessProfile(valid + " 1 x"), want: "counters"},
		{name: "duplicate with different statements", data: artifactCoverageWitnessProfile(valid+" 1 0", valid+" 2 0"), want: "duplicate witness statement"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseWitnessProfile(tc.data, set)
			if err == nil {
				t.Fatal("parseWitnessProfile accepted malformed input")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestArtifactCoverageParseWitnessProfileSkipsZeroStatementsAndSorts(t *testing.T) {
	set := SourceSet{Module: ModuleInfo{Root: "/module"}, Sources: []SourceFile{{Path: "a/a.go"}}}
	profile := artifactCoverageWitnessProfile(
		"/module/a/a.go:3.1,3.2 0 0",
		"/module/a/a.go:5.1,5.2 1 0",
		"/module/a/a.go:5.1,5.2 1 0",
		"/module/a/a.go:2.1,2.2 1 0",
	)
	blocks, err := parseWitnessProfile(profile, set)
	if err != nil {
		t.Fatalf("parseWitnessProfile: %v", err)
	}
	want := []string{"a/a.go:2.1,2.2", "a/a.go:5.1,5.2"}
	if len(blocks) != len(want) {
		t.Fatalf("blocks = %v, want %v", blocks, want)
	}
	for index, block := range blocks {
		if block.ID() != want[index] {
			t.Fatalf("block %d = %q, want %q", index, block.ID(), want[index])
		}
	}
}

func TestArtifactCoverageParseWitnessProfileRejectsDuplicateSourceMapping(t *testing.T) {
	set := SourceSet{Module: ModuleInfo{Root: "/module"}, Sources: []SourceFile{
		{Path: "a.go"},
		{Path: "sub/../a.go"},
	}}
	_, err := parseWitnessProfile([]byte("mode: atomic\n/module/a.go:1.1,1.2 1 0\n"), set)
	if err == nil || !strings.Contains(err.Error(), "maps to both") {
		t.Fatalf("error = %v, want maps to both", err)
	}
}

func TestArtifactCoverageWitnessStatementsPropagatesMetaRemovalError(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "go.mod", "module example.com/witnessfixture\n\ngo 1.27.4\n")
	writeTestFile(t, root, "a.go", "package a\n\nfunc A() {}\n")
	work := t.TempDir()
	if err := os.MkdirAll(filepath.Join(work, "meta"), 0o755); err != nil {
		t.Fatalf("create meta directory: %v", err)
	}
	if err := os.WriteFile(filepath.Join(work, "meta", "junk.txt"), []byte("x"), 0o644); err != nil {
		t.Fatalf("write junk metadata: %v", err)
	}
	set := artifactCoverageWitnessSet(root, "a.go", "example.com/witnessfixture/a", "a")
	_, err := witnessStatements(set, work)
	if err == nil || !strings.Contains(err.Error(), "unexpected witness meta entry") {
		t.Fatalf("error = %v, want unexpected witness meta entry", err)
	}
}

func TestArtifactCoverageMergeDefaultsCheckoutDirectory(t *testing.T) {
	root, sha := artifactCoverageGitRoot(t)
	reports := artifactCoverageSixReports(t, sha)
	t.Setenv("GITHUB_SHA", sha)
	t.Chdir(root)
	err := Merge(MergeOptions{ReportsDir: reports})
	if err == nil {
		t.Fatal("Merge accepted a checkout without a Go module from the default directory")
	}
	if !strings.Contains(err.Error(), "recompute target") {
		t.Fatalf("error = %v, want recompute target", err)
	}
}

func TestArtifactCoverageReadMergeArtifactRejectsUnreadableFiles(t *testing.T) {
	sha := strings.Repeat("a", 40)
	platform := Platform{GOOS: "linux", GOARCH: "amd64"}
	newPair := func(t *testing.T) string {
		t.Helper()
		dir := filepath.Join(t.TempDir(), platformDirName(platform))
		artifactCoverageWritePair(t, dir, artifactCoverageInventory(t, platform, sha))
		return dir
	}
	t.Run("unreadable inventory", func(t *testing.T) {
		dir := newPair(t)
		path := filepath.Join(dir, "inventory.json")
		if err := os.Chmod(path, 0); err != nil {
			t.Fatalf("chmod inventory: %v", err)
		}
		t.Cleanup(func() { _ = os.Chmod(path, 0o644) })
		_, err := readMergeArtifact(dir, platform, sha)
		if err == nil {
			t.Skip("filesystem did not enforce the unreadable inventory")
		}
		if !strings.Contains(err.Error(), "read inventory") {
			t.Fatalf("error = %v, want read inventory", err)
		}
	})
	t.Run("unreadable report", func(t *testing.T) {
		dir := newPair(t)
		path := filepath.Join(dir, "report.json")
		if err := os.Chmod(path, 0); err != nil {
			t.Fatalf("chmod report: %v", err)
		}
		t.Cleanup(func() { _ = os.Chmod(path, 0o644) })
		_, err := readMergeArtifact(dir, platform, sha)
		if err == nil {
			t.Skip("filesystem did not enforce the unreadable report")
		}
		if !strings.Contains(err.Error(), "read report") {
			t.Fatalf("error = %v, want read report", err)
		}
	})
}

func artifactCoverageWriteSelectedPair(t *testing.T, dir string, set SourceSet, platform Platform, sha string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("create artifact directory: %v", err)
	}
	records := make([]SourceRecord, 0, len(set.Sources))
	for _, source := range set.Sources {
		records = append(records, SourceRecord{Path: source.Path, Digest: source.Digest})
	}
	inventory := InventoryFile{
		Schema:   InventorySchema,
		Platform: platform,
		Provenance: Provenance{
			Commit:    CommitProvenance{Mode: "ci", Expected: sha, Actual: sha},
			GoVersion: set.Module.GoVersion,
			Build:     frozenBuildEnvironment(),
		},
		Module:     ModuleIdentity{Path: set.Module.Path},
		Sources:    records,
		Decisions:  []Outcome{},
		Statements: []Statement{},
	}
	digest, err := WriteInventory(dir, inventory)
	if err != nil {
		t.Fatalf("write selected inventory: %v", err)
	}
	report := ReportFile{
		Schema:          ReportSchema,
		Status:          StatusPass,
		Platform:        platform,
		Provenance:      inventory.Provenance,
		InventorySHA256: digest,
		Tests: TestRuns{
			Statement: TestExecution{Ran: true, Cases: 1, Packages: []string{set.Module.Path}},
			Decision:  TestExecution{Ran: true, Cases: 1, Packages: []string{set.Module.Path}},
		},
		Statements: StatementCoverage{Measured: true, Hits: map[string]uint64{}},
		Decisions:  DecisionCoverage{Measured: true, Hits: map[string]uint64{}},
	}
	if err := WriteReport(dir, report); err != nil {
		t.Fatalf("write selected report: %v", err)
	}
}

func TestArtifactCoverageMergeRejectsUnenumerableCheckoutSource(t *testing.T) {
	isolateGitConfig(t)
	root := t.TempDir()
	writeTestFile(t, root, "go.mod", "module example.com/mergefixture\n\ngo 1.27.4\n")
	writeTestFile(t, root, "fallthrough.go", "package fixture\n\nfunc F(x int) int {\n\tswitch x {\n\tcase 1:\n\t\tfallthrough\n\tcase 2:\n\t\treturn 2\n\t}\n\treturn 0\n}\n")
	gitRun(t, root, "init", "-q")
	gitRun(t, root, "config", "user.email", "fixture@example.invalid")
	gitRun(t, root, "config", "user.name", "Fixture")
	gitRun(t, root, "add", ".")
	gitRun(t, root, "commit", "-q", "-m", "fixture")
	sha := strings.TrimSpace(gitRun(t, root, "rev-parse", "HEAD"))

	reports := t.TempDir()
	for _, platform := range mergePlatforms {
		set, err := selectSourcesForTarget(root, os.Environ(), platform)
		if err != nil {
			t.Fatalf("select %s/%s: %v", platform.GOOS, platform.GOARCH, err)
		}
		artifactCoverageWriteSelectedPair(t, filepath.Join(reports, platformDirName(platform)), set, platform, sha)
	}
	env := append(os.Environ(), "GITHUB_SHA="+sha)
	err := Merge(MergeOptions{ReportsDir: reports, Dir: root, Environment: env})
	if err == nil {
		t.Fatal("Merge accepted a checkout whose selected source cannot be enumerated")
	}
	if !strings.Contains(err.Error(), "recompute decisions") {
		t.Fatalf("error = %v, want recompute decisions", err)
	}
}
