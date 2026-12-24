package covergate

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// DefaultTimeout is Go's default per-test-binary test timeout.
const DefaultTimeout = 10 * time.Minute

// Options configures one collection. Dir defaults to the current directory and
// must be the module root. Out must name the report directory.
type Options struct {
	Dir     string
	Out     string
	Timeout time.Duration
}

// Failure-path hooks are package variables so tests can inject cleanup and
// failure-record write errors without changing production behavior.
var (
	removePassArtifactsOnFailure = removePassArtifacts
	writeFailureOnFailure        = WriteFailure
	writeReportOnPublish         = WriteReport
)

func resolveTimeout(timeout time.Duration) (time.Duration, error) {
	if timeout < 0 {
		return 0, fmt.Errorf("covergate: timeout must not be negative: %s", timeout)
	}
	if timeout == 0 {
		return DefaultTimeout, nil
	}
	return timeout, nil
}

// Collect measures the fixed inventory for one Go module and writes
// inventory.json and report.json side by side in Out.
//
// The ordinary Go statement profile (atomic, -count=1, exact -coverpkg import
// paths from the frozen SourceSet) and the overlay decision run (unique
// per-process hit files via COVERGATE_HITS_DIR)
// must both execute tests. Every statement block and every decision outcome is
// required; rounded percentages are never used. On any failure, prior passing
// artifacts are removed and failure.json is written before the error returns.
func Collect(opts Options) (err error) {
	timeout, err := resolveTimeout(opts.Timeout)
	if err != nil {
		return err
	}
	out, err := prepareOutput(opts.Out)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			cleanupErr := removePassArtifactsOnFailure(out)
			writeErr := writeFailureOnFailure(out, err)
			err = errors.Join(err, cleanupErr, writeErr)
		}
	}()

	dir := opts.Dir
	if strings.TrimSpace(dir) == "" {
		dir = "."
	}
	set, err := SelectSources(dir, nil)
	if err != nil {
		return err
	}
	commit, err := collectCommit(set.Module.Root)
	if err != nil {
		return err
	}
	provenance := Provenance{
		Commit:    commit,
		GoVersion: set.Module.GoVersion,
		Build:     frozenBuildEnvironment(),
	}

	return collectInto(out, set, provenance, timeout)
}

// collectInto runs both measurements and publishes the pair. It owns the
// temporary work directory, so every exit removes it before Collect's failure
// cleanup records the error.
func collectInto(out string, set SourceSet, provenance Provenance, timeout time.Duration) error {
	work, err := os.MkdirTemp("", "covergate-collect-*")
	if err != nil {
		return fmt.Errorf("covergate: create work directory: %w", err)
	}
	defer os.RemoveAll(work)

	absSources := make([]string, 0, len(set.Sources))
	for _, source := range set.Sources {
		absSources = append(absSources, filepath.Join(set.Module.Root, filepath.FromSlash(source.Path)))
	}
	instrumented, err := Instrument(absSources, filepath.Join(work, "instrument"))
	if err != nil {
		return err
	}

	statements, statementHits, statementRun, statementErr := collectStatements(set, work, timeout)
	decisionHits, decisionRun, decisionErr := collectDecisions(set, instrumented, work, timeout)
	var measurements []error
	if statementErr != nil {
		measurements = append(measurements, statementErr)
	}
	if decisionErr != nil {
		measurements = append(measurements, decisionErr)
	}
	if len(measurements) > 0 {
		return errors.Join(measurements...)
	}
	if err := verifySourceSelection(set); err != nil {
		return err
	}

	sourceRecords := make([]SourceRecord, 0, len(set.Sources))
	for _, source := range set.Sources {
		sourceRecords = append(sourceRecords, SourceRecord{Path: source.Path, Digest: source.Digest})
	}
	decisions := make([]Outcome, len(instrumented.Inventory))
	copy(decisions, instrumented.Inventory)
	inventory := InventoryFile{
		Schema:     InventorySchema,
		Platform:   Platform{GOOS: set.Module.GOOS, GOARCH: set.Module.GOARCH},
		Provenance: provenance,
		Module:     ModuleIdentity{Path: set.Module.Path},
		Sources:    sourceRecords,
		Decisions:  decisions,
		Statements: statements,
	}

	// collectStatements already required every expected block to have a
	// positive hit, so the covered count is the whole denominator.
	total := totalStatements(statements)
	report := ReportFile{
		Schema:     ReportSchema,
		Status:     StatusPass,
		Platform:   inventory.Platform,
		Provenance: provenance,
		Tests: TestRuns{
			Statement: statementRun,
			Decision:  decisionRun,
		},
		Statements: StatementCoverage{
			Measured: true,
			Hits:     statementHits,
			Covered:  total,
			Total:    total,
		},
		Decisions: DecisionCoverage{
			Measured: true,
			Hits:     decisionHits,
		},
	}
	return writeArtifacts(out, inventory, report)
}

// writeArtifacts publishes the inventory/report pair and rechecks the digest
// link after both writes. Collect's deferred cleanup removes a partial pair
// when this fails.
func writeArtifacts(out string, inventory InventoryFile, report ReportFile) error {
	digest, err := WriteInventory(out, inventory)
	if err != nil {
		return err
	}
	report.InventorySHA256 = digest
	if err := writeReportOnPublish(out, report); err != nil {
		return err
	}
	if err := ValidatePair(inventory, report); err != nil {
		return fmt.Errorf("covergate: self-check of written reports failed: %w", err)
	}
	return nil
}

// resolveOutput fixes --out to an absolute path before any artifact is
// touched. The resolver is injected so the external working-directory failure
// can be exercised without changing process state.
func resolveOutput(out string, abs func(string) (string, error)) (string, error) {
	if strings.TrimSpace(out) == "" {
		return "", errors.New("covergate: collect requires --out <dir>")
	}
	resolved, err := abs(out)
	if err != nil {
		return "", fmt.Errorf("covergate: resolve --out: %w", err)
	}
	return resolved, nil
}

func prepareOutput(out string) (string, error) {
	return prepareOutputWithStat(out, filepath.Abs, os.Stat)
}

func prepareOutputWithStat(out string, absFunc func(string) (string, error), statFunc func(string) (os.FileInfo, error)) (string, error) {
	abs, err := resolveOutput(out, absFunc)
	if err != nil {
		return "", err
	}
	if info, err := statFunc(abs); err == nil {
		if !info.IsDir() {
			return "", fmt.Errorf("covergate: --out %q is not a directory", abs)
		}
	} else if !os.IsNotExist(err) {
		return "", fmt.Errorf("covergate: stat --out %q: %w", abs, err)
	}
	if err := os.MkdirAll(abs, 0o755); err != nil {
		return "", fmt.Errorf("covergate: create --out %q: %w", abs, err)
	}
	if err := removePassArtifacts(abs); err != nil {
		return "", err
	}
	if err := os.Remove(filepath.Join(abs, "failure.json")); err != nil && !os.IsNotExist(err) {
		return "", fmt.Errorf("covergate: remove stale failure.json: %w", err)
	}
	return abs, nil
}

func removePassArtifacts(out string) error {
	for _, name := range []string{"inventory.json", "report.json"} {
		if err := os.Remove(filepath.Join(out, name)); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("covergate: remove stale %s: %w", name, err)
		}
	}
	return nil
}

func collectCommit(dir string) (CommitProvenance, error) {
	expected := strings.TrimSpace(os.Getenv("GITHUB_SHA"))
	actual, dirty, available := readGitCheckout(dir)
	provenance := CommitProvenance{
		Expected: expected,
		Actual:   actual,
		Dirty:    dirty,
	}
	if expected == "" {
		provenance.Mode = "local"
		provenance.AllowUncommitted = true
		return provenance, nil
	}

	provenance.Mode = "ci"
	if !available || actual == "" {
		return CommitProvenance{}, fmt.Errorf(
			"covergate: GITHUB_SHA=%q is set but the actual checkout HEAD is unavailable", expected,
		)
	}
	if actual != expected {
		return CommitProvenance{}, fmt.Errorf(
			"covergate: GITHUB_SHA=%q does not match checked-out HEAD %q", expected, actual,
		)
	}
	if dirty {
		return CommitProvenance{}, fmt.Errorf(
			"covergate: CI coverage requires a clean worktree; GITHUB_SHA=%q is dirty", expected,
		)
	}
	return provenance, nil
}

func readGitCheckout(dir string) (actual string, dirty, available bool) {
	out, err := runGit(dir, "rev-parse", "--verify", "HEAD")
	if err == nil {
		actual = strings.TrimSpace(out)
	}
	status, statusErr := runGit(dir, "status", "--porcelain")
	if statusErr == nil {
		available = true
		dirty = strings.TrimSpace(status) != ""
	}
	return actual, dirty, available
}

func runGit(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"--no-optional-locks"}, args...)...)
	cmd.Dir = dir
	cmd.Env = os.Environ()
	out, err := cmd.CombinedOutput()
	return string(out), err
}

const maxCoverPackageArgument = 16 * 1024

var reservedCoverPatternTokens = map[string]struct{}{
	"all":  {},
	"std":  {},
	"cmd":  {},
	"tool": {},
	"work": {},
}

// statementCoverPackages derives the exact -coverpkg import paths from the
// frozen source selection. Directory patterns such as ./... would also match
// packages in a dependency cache nested inside the module root, and reserved
// or pattern tokens can silently select more or fewer packages than frozen.
func statementCoverPackages(set SourceSet) (string, error) {
	if len(set.Packages) == 0 {
		return "", errors.New("covergate: statement run requires at least one selected package")
	}
	seen := make(map[string]struct{}, len(set.Packages))
	importPaths := make([]string, 0, len(set.Packages))
	for _, pkg := range set.Packages {
		if !validCoverImportPath(pkg.ImportPath) {
			return "", fmt.Errorf("covergate: invalid selected package import path %q", pkg.ImportPath)
		}
		if _, ok := seen[pkg.ImportPath]; ok {
			continue
		}
		seen[pkg.ImportPath] = struct{}{}
		importPaths = append(importPaths, pkg.ImportPath)
	}
	sort.Strings(importPaths)
	coverPkg := strings.Join(importPaths, ",")
	if len(coverPkg) > maxCoverPackageArgument {
		return "", fmt.Errorf(
			"covergate: -coverpkg argument is %d bytes, exceeds limit %d; refusing to drop selected packages",
			len(coverPkg), maxCoverPackageArgument,
		)
	}
	return coverPkg, nil
}

func validCoverImportPath(importPath string) bool {
	if importPath == "" {
		return false
	}
	if strings.TrimSpace(importPath) != importPath {
		return false
	}
	if strings.Contains(importPath, "...") {
		return false
	}
	if strings.ContainsAny(importPath, " \t\r\n!\"#$%&'()*,:;<=>?[\\]^`{|}@") {
		return false
	}
	if _, reserved := reservedCoverPatternTokens[importPath]; reserved {
		return false
	}
	for _, segment := range strings.Split(importPath, "/") {
		if segment == "" {
			return false
		}
		if segment == "." {
			return false
		}
		if segment == ".." {
			return false
		}
	}
	return true
}

func collectStatements(set SourceSet, work string, timeout time.Duration) ([]Statement, map[string]uint64, TestExecution, error) {

	profile := filepath.Join(work, "statements.cover")
	goTmp := filepath.Join(work, "gotmp-statement")
	if err := os.MkdirAll(goTmp, 0o755); err != nil {
		return nil, nil, TestExecution{}, fmt.Errorf("covergate: create statement GOTMPDIR: %w", err)
	}
	defer os.RemoveAll(goTmp)
	coverPkg, err := statementCoverPackages(set)
	if err != nil {
		return nil, nil, TestExecution{}, err
	}
	env := setEnvironment(set.buildEnvironment(), "GOFLAGS", statementGoFlags)
	env = setEnvironment(env, "GOTMPDIR", goTmp)
	args := []string{
		"test", "-json", "-count=1", "-work",
		"-timeout=" + timeout.String(),
		"-covermode=atomic", "-coverpkg=" + coverPkg,
		"-coverprofile=" + profile,
		"./...",
	}
	out, err := runGo(set.Module.Root, env, args...)
	if err != nil {
		return nil, nil, TestExecution{}, fmt.Errorf("covergate: ordinary statement test run failed: %w", redactError(err, set.secrets))
	}
	return finishStatementRun(out, profile, goTmp, work, set, env)
}

func finishStatementRun(output, profile, goTmp, work string, set SourceSet, env []string) ([]Statement, map[string]uint64, TestExecution, error) {
	execution, goWork, err := parseStatementRun(output, goTmp)
	if err != nil {
		return nil, nil, TestExecution{}, err
	}
	if !execution.Ran {
		return nil, nil, TestExecution{}, errors.New(
			"covergate: no test cases ran in the ordinary statement run; coverage is not measured",
		)
	}
	blocks, hits, err := readStatementProfile(profile, set)
	if err != nil {
		return nil, nil, TestExecution{}, err
	}
	subprocessHits, err := subprocessStatementHits(goWork, work, set, env)
	if err != nil {
		return nil, nil, TestExecution{}, err
	}
	mergeHits(hits, subprocessHits)
	if err := VerifyStatements(blocks, hits); err != nil {
		return nil, nil, TestExecution{}, err
	}
	return blocks, hits, execution, nil
}

// parseStatementRun decodes the JSON test stream once for the execution proof
// and the retained work directory, so a malformed stream fails closed before
// any profile is read.
func parseStatementRun(output, ownedParent string) (TestExecution, string, error) {
	execution, err := parseTestExecution(output)
	if err != nil {
		return TestExecution{}, "", err
	}
	work, err := parseWorkDir(output, ownedParent)
	if err != nil {
		return TestExecution{}, "", err
	}
	return execution, work, nil
}

// readStatementProfile reads and strictly parses the ordinary statement
// profile. The read stays separate from the Go run because the profile can be
// removed between the run and this read.
func readStatementProfile(path string, set SourceSet) ([]Statement, map[string]uint64, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, fmt.Errorf("covergate: read statement profile: %w", err)
	}
	return ParseStatementProfile(data, set)
}

// mergeHits accumulates per-process statement counts with max semantics.
func mergeHits(dst, src map[string]uint64) {
	for id, count := range src {
		if count > dst[id] {
			dst[id] = count
		}
	}
}

func parseWorkDir(output, ownedParent string) (string, error) {
	scanner := bufio.NewScanner(strings.NewReader(output))
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	work := ""
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if strings.HasPrefix(line, "WORK=") {
			work = strings.TrimPrefix(line, "WORK=")
			continue
		}
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var event testEvent
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			return "", fmt.Errorf("covergate: decode go test work event: %w", err)
		}
		if strings.HasPrefix(event.Output, "WORK=") {
			work = strings.TrimSpace(strings.TrimPrefix(event.Output, "WORK="))
		}
	}
	if err := scanner.Err(); err != nil {
		return "", fmt.Errorf("covergate: read go test work output: %w", err)
	}
	if work == "" {
		return "", errors.New("covergate: go test did not report its retained work directory")
	}
	parent, err := filepath.EvalSymlinks(ownedParent)
	if err != nil {
		return "", fmt.Errorf("covergate: resolve owned GOTMPDIR: %w", err)
	}
	candidate, err := filepath.EvalSymlinks(work)
	if err != nil {
		return "", fmt.Errorf("covergate: resolve go test work directory %q: %w", work, err)
	}
	rel, err := filepath.Rel(parent, candidate)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", fmt.Errorf("covergate: go test work directory %q is outside owned GOTMPDIR %q", work, ownedParent)
	}
	if _, err := os.ReadDir(candidate); err != nil {
		return "", fmt.Errorf("covergate: go test work directory %q is unavailable", work)
	}
	return candidate, nil
}

func subprocessStatementHits(goWork, work string, set SourceSet, env []string) (map[string]uint64, error) {
	return subprocessStatementHitsWithWalk(goWork, work, set, env, filepath.WalkDir)
}

func subprocessStatementHitsWithWalk(goWork, work string, set SourceSet, env []string, walkDir func(string, fs.WalkDirFunc) error) (map[string]uint64, error) {
	hits := make(map[string]uint64)
	index := 0
	err := walkDir(goWork, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if !entry.IsDir() || entry.Name() != "gocoverdir" {
			return nil
		}
		empty, err := directoryEmpty(path)
		if err != nil {
			return err
		}
		if empty {
			return nil
		}
		output := filepath.Join(work, fmt.Sprintf("subprocess-%03d.cover", index))
		index++
		if _, err := runGo(set.Module.Root, env, "tool", "covdata", "textfmt", "-i="+path, "-o="+output); err != nil {
			return fmt.Errorf("covergate: convert subprocess coverage from %s: %w", path, redactError(err, set.secrets))
		}
		profileHits, err := readSubprocessCoverage(output, set)
		if err != nil {
			return err
		}
		mergeHits(hits, profileHits)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("covergate: scan subprocess coverage: %w", err)
	}
	return hits, nil
}

// readSubprocessCoverage reads the text profile exported from one child
// coverage directory. The temporary file can disappear when the work tree is
// cleaned or tampered with, so the read stays checked.
func readSubprocessCoverage(output string, set SourceSet) (map[string]uint64, error) {
	data, err := os.ReadFile(output)
	if err != nil {
		return nil, fmt.Errorf("covergate: read subprocess coverage: %w", err)
	}
	_, hits, err := ParseStatementProfileSupplemental(data, set)
	if err != nil {
		return nil, fmt.Errorf("covergate: parse subprocess coverage: %w", err)
	}
	return hits, nil
}

func directoryEmpty(dir string) (bool, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false, err
	}
	return len(entries) == 0, nil
}

func collectDecisions(set SourceSet, instrumented *Instrumented, work string, timeout time.Duration) (map[string]uint64, TestExecution, error) {
	hitsDir := filepath.Join(work, "hits")
	if err := os.MkdirAll(hitsDir, 0o755); err != nil {
		return nil, TestExecution{}, fmt.Errorf("covergate: create hit directory: %w", err)
	}
	goTmp := filepath.Join(work, "gotmp-decision")
	if err := os.MkdirAll(goTmp, 0o755); err != nil {
		return nil, TestExecution{}, fmt.Errorf("covergate: create decision GOTMPDIR: %w", err)
	}
	defer os.RemoveAll(goTmp)
	flags, err := overlayGoFlags(instrumented.OverlayPath)
	if err != nil {
		return nil, TestExecution{}, err
	}
	env := setEnvironment(set.buildEnvironment(), "GOFLAGS", flags)
	env = setEnvironment(env, HitsDirEnvVar, hitsDir)
	env = setEnvironment(env, "GOTMPDIR", goTmp)
	args := []string{
		"test", "-json", "-count=1",
		"-timeout=" + timeout.String(),
		"-overlay=" + instrumented.OverlayPath,
		"./...",
	}
	out, err := runGo(set.Module.Root, env, args...)
	if err != nil {
		return nil, TestExecution{}, fmt.Errorf("covergate: overlay decision test run failed: %w", redactError(err, set.secrets))
	}
	execution, observed, err := readDecisionHits(out, hitsDir)
	if err != nil {
		return nil, TestExecution{}, err
	}
	if !execution.Ran {
		return nil, TestExecution{}, errors.New(
			"covergate: no test cases ran in the overlay decision run; decisions are not measured",
		)
	}
	if err := Verify(instrumented.Inventory, observed); err != nil {
		if execution.HitFiles == 0 && len(instrumented.Inventory) > 0 {
			return nil, TestExecution{}, fmt.Errorf(
				"covergate: no per-process decision hit files were produced: %w", err,
			)
		}
		return nil, TestExecution{}, err
	}
	return observed, execution, nil
}

// readDecisionHits parses the overlay run and accumulates every per-process
// hit file. Parsing first means a malformed stream fails closed before a stale
// or partly written hit directory is trusted.
func readDecisionHits(output, hitsDir string) (TestExecution, map[string]uint64, error) {
	execution, err := parseTestExecution(output)
	if err != nil {
		return TestExecution{}, nil, err
	}
	files, err := hitFiles(hitsDir)
	if err != nil {
		return TestExecution{}, nil, err
	}
	execution.HitFiles = len(files)
	observed := make(map[string]uint64)
	for _, file := range files {
		hits, err := ReadHits(file)
		if err != nil {
			return TestExecution{}, nil, err
		}
		for id, count := range hits {
			observed[id] += count
		}
	}
	return execution, observed, nil
}

func hitFiles(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("covergate: read hit directory: %w", err)
	}
	files := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			return nil, fmt.Errorf("covergate: unexpected directory %q in hit directory", entry.Name())
		}
		files = append(files, filepath.Join(dir, entry.Name()))
	}
	sort.Strings(files)
	return files, nil
}

type testEvent struct {
	Action  string
	Package string
	Test    string
	Output  string
}

func parseTestExecution(output string) (TestExecution, error) {
	packages := make(map[string]struct{})
	cases := make(map[string]struct{})
	scanner := bufio.NewScanner(strings.NewReader(output))
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var event testEvent
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			return TestExecution{}, fmt.Errorf("covergate: decode go test event: %w", err)
		}
		if event.Package != "" {
			packages[event.Package] = struct{}{}
		}
		if event.Action == "pass" && event.Test != "" {
			cases[event.Package+":"+event.Test] = struct{}{}
		}
	}
	if err := scanner.Err(); err != nil {
		return TestExecution{}, fmt.Errorf("covergate: read go test events: %w", err)
	}
	list := make([]string, 0, len(packages))
	for pkg := range packages {
		list = append(list, pkg)
	}
	sort.Strings(list)
	return TestExecution{
		Ran:      len(cases) > 0,
		Cases:    len(cases),
		Packages: list,
	}, nil
}

// verifySourceSelection re-runs the frozen production selection after both
// measurements and compares packages, source paths, and digests with the
// original selection so added or removed packages/files fail closed.
func verifySourceSelection(set SourceSet) error {
	current, _, err := selectProduction(set.Module.Root, set.Module.Path, set.buildEnvironment(), true)
	if err != nil {
		return fmt.Errorf("covergate: re-select production sources after measurement: %w", redactError(err, set.secrets))
	}
	if err := sameProductionSet(set, current); err != nil {
		return fmt.Errorf("covergate: production source selection changed during collection: %w", err)
	}
	if err := verifySelectedSourceDigests(set, current); err != nil {
		return err
	}
	probeEnv := setEnvironment(set.buildEnvironment(), "CGO_ENABLED", "1")
	probed, cgoFiles, err := selectProduction(set.Module.Root, set.Module.Path, probeEnv, false)
	if err != nil {
		return fmt.Errorf("covergate: re-select cgo probe after measurement: %w", redactError(err, set.secrets))
	}
	if len(cgoFiles) > 0 {
		return fmt.Errorf("covergate: production source selection changed during collection: cgo files %v", cgoFiles)
	}
	if err := sameProductionSet(current, probed); err != nil {
		return fmt.Errorf("covergate: production source selection changed during collection: %w", err)
	}
	return verifySelectedSourceDigests(set, probed)
}

func verifySelectedSourceDigests(expected, current SourceSet) error {
	digests := make(map[string]string, len(current.Sources))
	for _, source := range current.Sources {
		digests[source.Path] = source.Digest
	}
	for _, source := range expected.Sources {
		digest, ok := digests[source.Path]
		if !ok {
			return fmt.Errorf("covergate: source %s disappeared during collection", source.Path)
		}
		if digest != source.Digest {
			return fmt.Errorf("covergate: source %s changed during collection", source.Path)
		}
	}
	return nil
}
