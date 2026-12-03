package covergate

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// MergeOptions configures one six-platform merge. ReportsDir is the directory
// holding exactly one coverage-<goos>-<goarch> directory per target. Dir is the
// module checkout the reports must describe; it defaults to the current
// directory. Environment defaults to os.Environ and supplies GITHUB_SHA.
type MergeOptions struct {
	ReportsDir  string
	Dir         string
	Environment []string
}

// mergePlatforms is the fixed native matrix. Every platform is required, and
// each report is validated on its own so a union of hits cannot hide a missing
// platform or an untaken edge.
var mergePlatforms = []Platform{
	{GOOS: "linux", GOARCH: "amd64"},
	{GOOS: "linux", GOARCH: "arm64"},
	{GOOS: "darwin", GOARCH: "amd64"},
	{GOOS: "darwin", GOARCH: "arm64"},
	{GOOS: "windows", GOARCH: "amd64"},
	{GOOS: "windows", GOARCH: "arm64"},
}

func platformDirName(platform Platform) string {
	return "coverage-" + platform.GOOS + "-" + platform.GOARCH
}

func withinDirectory(root, path string) bool {
	if physical, err := filepath.EvalSymlinks(path); err == nil {
		path = physical
	}
	// Rel fails only when the two paths cannot be made relative (for example,
	// different Windows volumes). Such a path is never inside root, so the
	// empty result is the correct fail-closed value.
	rel, _ := filepath.Rel(root, path)
	return filepath.IsLocal(rel)
}

// coverPkgConfig mirrors the public JSON shape consumed by
// `go tool cover -pkgcfg` (cmd/internal/cov/covcmd.CoverPkgConfig). It is
// declared locally so internal Go packages are not imported.
type coverPkgConfig struct {
	OutConfig    string
	PkgPath      string
	PkgName      string
	Granularity  string
	ModulePath   string
	Local        bool
	EmitMetaFile string
}

// witnessStatements recomputes the compiler statement-block denominator for
// one selected source set. It instruments each selected package with
// `go tool cover` into an owned temporary area and exports only the coverage
// metadata through `go tool covdata textfmt`, so no target binary is built or
// run. Profile filenames are remapped from the exact checkout paths to the
// module-relative source paths used by inventory.json.
func witnessStatements(set SourceSet, work string) ([]Statement, error) {
	if len(set.Sources) == 0 {
		return []Statement{}, nil
	}
	metaDir := filepath.Join(work, "meta")
	if err := os.MkdirAll(metaDir, 0o755); err != nil {
		return nil, fmt.Errorf("create witness meta directory: %w", err)
	}

	packageSet := make(map[string]struct{}, len(set.Packages))
	for _, pkg := range set.Packages {
		packageSet[pkg.ImportPath] = struct{}{}
	}
	byImport := make(map[string][]SourceFile, len(set.Packages))
	for _, source := range set.Sources {
		if _, ok := packageSet[source.ImportPath]; !ok {
			return nil, fmt.Errorf("source %q belongs to unselected package %q", source.Path, source.ImportPath)
		}
		byImport[source.ImportPath] = append(byImport[source.ImportPath], source)
	}

	packages := append([]PackageInfo(nil), set.Packages...)
	sort.Slice(packages, func(i, j int) bool { return packages[i].ImportPath < packages[j].ImportPath })
	for index, pkg := range packages {
		sources := byImport[pkg.ImportPath]
		if len(sources) == 0 {
			return nil, fmt.Errorf("selected package %q has no sources", pkg.ImportPath)
		}
		sort.Slice(sources, func(i, j int) bool { return sources[i].Path < sources[j].Path })

		pkgWork := filepath.Join(work, fmt.Sprintf("pkg-%03d", index))
		instrumented := filepath.Join(pkgWork, "instrumented")
		if err := os.MkdirAll(instrumented, 0o755); err != nil {
			return nil, fmt.Errorf("create witness package directory: %w", err)
		}
		metaSum := sha256.Sum256([]byte(pkg.ImportPath))
		metaPath := filepath.Join(metaDir, "covmeta."+hex.EncodeToString(metaSum[:16]))
		config := coverPkgConfig{
			OutConfig:    filepath.Join(pkgWork, "outconfig.json"),
			PkgPath:      pkg.ImportPath,
			PkgName:      pkg.Package,
			Granularity:  "perblock",
			ModulePath:   set.Module.Path,
			Local:        true,
			EmitMetaFile: metaPath,
		}
		// coverPkgConfig contains only strings and one bool, so the JSON
		// encoder cannot fail; an empty file would still be rejected by
		// `go tool cover`.
		configData, _ := json.Marshal(config)
		configPath := filepath.Join(pkgWork, "pkgcfg.json")
		if err := os.WriteFile(configPath, configData, 0o644); err != nil {
			return nil, fmt.Errorf("write witness package config: %w", err)
		}

		outputs := []string{filepath.Join(pkgWork, "covervars.go")}
		inputs := make([]string, 0, len(sources))
		for sourceIndex, source := range sources {
			inputs = append(inputs, filepath.Join(set.Module.Root, filepath.FromSlash(source.Path)))
			outputs = append(outputs, filepath.Join(instrumented, fmt.Sprintf("file-%03d.go", sourceIndex)))
		}
		listPath := filepath.Join(pkgWork, "outfilelist.txt")
		if err := os.WriteFile(listPath, []byte(strings.Join(outputs, "\n")+"\n"), 0o644); err != nil {
			return nil, fmt.Errorf("write witness output list: %w", err)
		}

		args := []string{
			"tool", "cover",
			"-mode=atomic", "-var=Proof",
			"-pkgcfg=" + configPath,
			"-outfilelist=" + listPath,
		}
		args = append(args, inputs...)
		if _, err := runGo(set.Module.Root, set.buildEnvironment(), args...); err != nil {
			return nil, fmt.Errorf("instrument package %q: %w", pkg.ImportPath, err)
		}
	}

	remaining, err := removeEmptyMetaFiles(metaDir)
	if err != nil {
		return nil, err
	}
	if !remaining {
		return []Statement{}, nil
	}
	profilePath := filepath.Join(work, "witness.cover")
	if _, err := runGo(set.Module.Root, set.buildEnvironment(), "tool", "covdata", "textfmt", "-i="+metaDir, "-o="+profilePath); err != nil {
		return nil, fmt.Errorf("export witness statement profile: %w", err)
	}
	return readWitnessProfile(profilePath, set)
}

func readWitnessProfile(path string, set SourceSet) ([]Statement, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read witness statement profile: %w", err)
	}
	return parseWitnessProfile(data, set)
}

// removeEmptyMetaFiles drops the zero-byte metadata files the cover tool emits
// for declaration-only packages. It reports whether any metadata remains; an
// empty directory and an all-empty directory are both valid empty witnesses.
func removeEmptyMetaFiles(metaDir string) (bool, error) {
	return removeEmptyMetaFilesWith(metaDir, os.Remove)
}

func removeEmptyMetaFilesWith(metaDir string, remove func(string) error) (bool, error) {
	entries, err := os.ReadDir(metaDir)
	if err != nil {
		return false, fmt.Errorf("read witness meta directory: %w", err)
	}
	remaining := false
	for _, entry := range entries {
		empty, err := inspectWitnessMetaEntry(entry)
		if err != nil {
			return false, err
		}
		if !empty {
			remaining = true
			continue
		}
		if err := remove(filepath.Join(metaDir, entry.Name())); err != nil {
			return false, fmt.Errorf("remove empty witness meta entry %q: %w", entry.Name(), err)
		}
	}
	return remaining, nil
}

func inspectWitnessMetaEntry(entry os.DirEntry) (bool, error) {
	info, err := entry.Info()
	if err != nil {
		return false, fmt.Errorf("inspect witness meta entry %q: %w", entry.Name(), err)
	}
	if !info.Mode().IsRegular() || !strings.HasPrefix(entry.Name(), "covmeta.") {
		return false, fmt.Errorf("unexpected witness meta entry %q", entry.Name())
	}
	return info.Size() == 0, nil
}

func parseWitnessProfile(data []byte, set SourceSet) ([]Statement, error) {
	byPath := make(map[string]string, len(set.Sources))
	for _, source := range set.Sources {
		abs := filepath.Join(set.Module.Root, filepath.FromSlash(source.Path))
		for _, key := range witnessPathKeys(abs) {
			if previous, ok := byPath[key]; ok && previous != source.Path {
				return nil, fmt.Errorf("witness source path %q maps to both %q and %q", key, previous, source.Path)
			}
			byPath[key] = source.Path
		}
	}

	blocks := make(map[string]Statement)
	sawMode := false
	for _, raw := range strings.Split(string(data), "\n") {
		line := strings.TrimSuffix(raw, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		if !sawMode {
			if line != "mode: atomic" {
				return nil, fmt.Errorf("witness profile mode = %q, want atomic", line)
			}
			sawMode = true
			continue
		}

		fields := strings.Fields(line)
		if len(fields) != 3 {
			return nil, fmt.Errorf("malformed witness profile line %q", line)
		}
		file, startLine, startColumn, endLine, endColumn, err := parseProfileLocation(fields[0])
		if err != nil {
			return nil, fmt.Errorf("malformed witness profile line %q: %w", line, err)
		}
		rel, ok := lookupWitnessPath(byPath, file)
		if !ok {
			return nil, fmt.Errorf("witness profile names unknown source %q", file)
		}
		statements, err := strconv.Atoi(fields[1])
		if err != nil || statements < 0 {
			return nil, fmt.Errorf("malformed witness statement count %q", fields[1])
		}
		if statements == 0 {
			continue
		}
		count, err := strconv.ParseInt(fields[2], 10, 64)
		if err != nil || count != 0 {
			return nil, fmt.Errorf("witness profile unexpectedly contains counters in %q", line)
		}

		block := Statement{
			File:        rel,
			StartLine:   startLine,
			StartColumn: startColumn,
			EndLine:     endLine,
			EndColumn:   endColumn,
			Statements:  statements,
		}
		id := block.ID()
		if previous, ok := blocks[id]; ok {
			if previous.Statements != statements {
				return nil, fmt.Errorf("duplicate witness statement %q has %d and %d statements", id, previous.Statements, statements)
			}
		} else {
			blocks[id] = block
		}
	}
	if !sawMode {
		return nil, errors.New("witness profile has no mode line")
	}

	out := make([]Statement, 0, len(blocks))
	for _, block := range blocks {
		out = append(out, block)
	}
	sort.Slice(out, func(i, j int) bool { return statementBefore(out[i], out[j]) })
	return out, nil
}

func witnessPathKeys(path string) []string {
	return []string{
		path,
		filepath.Clean(path),
		filepath.ToSlash(path),
		filepath.Clean(filepath.FromSlash(filepath.ToSlash(path))),
	}
}

func lookupWitnessPath(byPath map[string]string, path string) (string, bool) {
	for _, key := range witnessPathKeys(path) {
		if rel, ok := byPath[key]; ok {
			return rel, true
		}
	}
	return "", false
}

type mergeArtifact struct {
	platform  Platform
	dirName   string
	inventory InventoryFile
}

// Merge verifies the complete six-target coverage artifact set for one CI
// checkout. It refuses local or dirty provenance, requires GITHUB_SHA to name
// the clean checked-out HEAD, validates every inventory/report pair with the
// canonical validators, and recomputes the selected source set, decision
// inventory, and compiler statement blocks for each target from the checkout.
// Recomputation uses `go list`, `go tool cover`, and `go tool covdata`; no
// target binary is built or executed.
func Merge(opts MergeOptions) error {
	reportsDir := strings.TrimSpace(opts.ReportsDir)
	if reportsDir == "" {
		return errors.New("covergate: merge requires --reports <dir>")
	}

	dir := opts.Dir
	if strings.TrimSpace(dir) == "" {
		dir = "."
	}
	root, err := moduleDirectory(dir)
	if err != nil {
		return err
	}
	env := opts.Environment
	if env == nil {
		env = os.Environ()
	}
	sha, err := validateMergeCheckout(root, env)
	if err != nil {
		return err
	}

	artifacts, err := readMergeArtifacts(reportsDir, sha)
	if err != nil {
		return err
	}

	work, err := os.MkdirTemp("", "covergate-merge-*")
	if err != nil {
		return fmt.Errorf("covergate: merge: create work directory: %w", err)
	}
	defer os.RemoveAll(work)
	if withinDirectory(root, work) {
		return fmt.Errorf("covergate: merge: work directory %q is inside the checkout", work)
	}

	modulePath := ""
	goVersion := ""
	for _, artifact := range artifacts {
		// Recompute selection for this exact target. Only `go list` runs; no
		// target binary is built or executed.
		set, err := selectSourcesForTarget(root, env, artifact.platform)
		if err != nil {
			return fmt.Errorf("covergate: merge %s: recompute target: %w", artifact.dirName, err)
		}
		// selectSourcesForTarget reads the same checkout go.mod for every
		// target, so its module path and Go version are constant. One
		// reference value is enough; the artifact checks below prove every
		// report was produced from that same module and toolchain.
		if modulePath == "" {
			modulePath = set.Module.Path
			goVersion = set.Module.GoVersion
		}
		if artifact.inventory.Module.Path != modulePath {
			return fmt.Errorf(
				"covergate: merge %s: inventory module %q != checkout module %q",
				artifact.dirName, artifact.inventory.Module.Path, modulePath,
			)
		}
		if artifact.inventory.Provenance.GoVersion != goVersion {
			return fmt.Errorf(
				"covergate: merge %s: artifact Go version %q != merge runner Go version %q",
				artifact.dirName, artifact.inventory.Provenance.GoVersion, goVersion,
			)
		}
		recomputed := make([]SourceRecord, 0, len(set.Sources))
		sources := make([]string, 0, len(set.Sources))
		for _, source := range set.Sources {
			recomputed = append(recomputed, SourceRecord{Path: source.Path, Digest: source.Digest})
			sources = append(sources, filepath.Join(root, filepath.FromSlash(source.Path)))
		}
		if !slices.Equal(recomputed, artifact.inventory.Sources) {
			return fmt.Errorf(
				"covergate: merge %s: inventory source manifest does not match checkout selection",
				artifact.dirName,
			)
		}
		decisions, err := Inventory(sources)
		if err != nil {
			return fmt.Errorf("covergate: merge %s: recompute decisions: %w", artifact.dirName, err)
		}
		if !slices.Equal(decisions, artifact.inventory.Decisions) {
			return fmt.Errorf(
				"covergate: merge %s: inventory decisions do not match checkout selection",
				artifact.dirName,
			)
		}
		statements, witnessErr := witnessStatements(set, filepath.Join(work, artifact.dirName))
		if err := checkWitnessStatements(statements, witnessErr, artifact.inventory.Statements); err != nil {
			return fmt.Errorf("covergate: merge %s: %w", artifact.dirName, err)
		}
	}
	return nil
}

func checkWitnessStatements(got []Statement, witnessErr error, want []Statement) error {
	if witnessErr != nil {
		return fmt.Errorf("recompute statement witness: %w", witnessErr)
	}
	if !slices.Equal(got, want) {
		return errors.New("inventory statement blocks do not match checkout selection")
	}
	return nil
}

func validateMergeCheckout(root string, env []string) (string, error) {
	expected, ok := normalizeGitSHA(strings.TrimSpace(mergeEnvironmentValue(env, "GITHUB_SHA")))
	if !ok {
		return "", fmt.Errorf(
			"covergate: merge requires GITHUB_SHA to be a full 40-character commit SHA, got %q",
			mergeEnvironmentValue(env, "GITHUB_SHA"),
		)
	}
	actual, dirty, available := readGitCheckout(root)
	actual, actualOK := normalizeGitSHA(actual)
	if !available || !actualOK {
		return "", fmt.Errorf(
			"covergate: GITHUB_SHA=%q is set but the actual checkout HEAD is unavailable", expected,
		)
	}
	if actual != expected {
		return "", fmt.Errorf(
			"covergate: GITHUB_SHA=%q does not match checked-out HEAD %q", expected, actual,
		)
	}
	if dirty {
		return "", fmt.Errorf(
			"covergate: merge requires a clean CI checkout; GITHUB_SHA=%q is dirty", expected,
		)
	}
	return expected, nil
}

func mergeEnvironmentValue(env []string, name string) string {
	prefix := name + "="
	value := ""
	for _, entry := range env {
		if strings.HasPrefix(entry, prefix) {
			value = strings.TrimPrefix(entry, prefix)
		}
	}
	return value
}

func normalizeGitSHA(value string) (string, bool) {
	value = strings.TrimSpace(value)
	if len(value) != 40 {
		return "", false
	}
	for _, char := range value {
		switch {
		case char >= '0' && char <= '9':
		case char >= 'a' && char <= 'f':
		case char >= 'A' && char <= 'F':
		default:
			return "", false
		}
	}
	return strings.ToLower(value), true
}

func readMergeArtifacts(reportsDir, sha string) ([]mergeArtifact, error) {
	allowed := make(map[string]Platform, len(mergePlatforms))
	for _, platform := range mergePlatforms {
		allowed[platformDirName(platform)] = platform
	}

	entries, err := os.ReadDir(reportsDir)
	if err != nil {
		return nil, fmt.Errorf("covergate: read --reports %q: %w", reportsDir, err)
	}
	present := make(map[string]bool, len(entries))
	for _, entry := range entries {
		if _, ok := allowed[entry.Name()]; !ok {
			return nil, fmt.Errorf("covergate: merge: unexpected report entry %q", entry.Name())
		}
		if err := validateReportEntry(entry); err != nil {
			return nil, err
		}
		present[entry.Name()] = true
	}

	artifacts := make([]mergeArtifact, 0, len(mergePlatforms))
	for _, platform := range mergePlatforms {
		name := platformDirName(platform)
		if !present[name] {
			return nil, fmt.Errorf("covergate: merge: missing required platform %q", name)
		}
		// readMergeArtifact requires the inventory and report to carry the
		// expected platform, so every directory name is bound to exactly one
		// platform and duplicates are impossible here.
		artifact, err := readMergeArtifact(filepath.Join(reportsDir, name), platform, sha)
		if err != nil {
			return nil, err
		}
		artifacts = append(artifacts, artifact)
	}
	return artifacts, nil
}

func validateReportEntry(entry os.DirEntry) error {
	info, err := entry.Info()
	if err != nil {
		return fmt.Errorf("covergate: inspect report entry %q: %w", entry.Name(), err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("covergate: merge: report entry %q is not a directory", entry.Name())
	}
	return nil
}

func readMergeArtifact(dir string, platform Platform, sha string) (mergeArtifact, error) {
	return readMergeArtifactWith(dir, platform, sha, os.ReadFile)
}

func readMergeArtifactWith(dir string, platform Platform, sha string, readFile func(string) ([]byte, error)) (mergeArtifact, error) {
	name := platformDirName(platform)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return mergeArtifact{}, fmt.Errorf("covergate: merge %s: read: %w", name, err)
	}
	allowed := map[string]bool{"inventory.json": true, "report.json": true}
	found := make(map[string]bool, len(entries))
	for _, entry := range entries {
		if !allowed[entry.Name()] {
			return mergeArtifact{}, fmt.Errorf("covergate: merge %s: unexpected entry %q", name, entry.Name())
		}
		if err := validateArtifactEntry(name, entry); err != nil {
			return mergeArtifact{}, err
		}
		found[entry.Name()] = true
	}
	for _, file := range []string{"inventory.json", "report.json"} {
		if !found[file] {
			return mergeArtifact{}, fmt.Errorf("covergate: merge %s: missing %s", name, file)
		}
	}

	inventoryPath := filepath.Join(dir, "inventory.json")
	reportPath := filepath.Join(dir, "report.json")
	rawInventory, err := readFile(inventoryPath)
	if err != nil {
		return mergeArtifact{}, fmt.Errorf("covergate: merge %s: read inventory: %w", name, err)
	}
	var inventory InventoryFile
	if err := json.Unmarshal(rawInventory, &inventory); err != nil {
		return mergeArtifact{}, fmt.Errorf("covergate: merge %s: decode inventory: %w", name, err)
	}
	var report ReportFile
	data, err := readFile(reportPath)
	if err != nil {
		return mergeArtifact{}, fmt.Errorf("covergate: merge %s: read report: %w", name, err)
	}
	if err := json.Unmarshal(data, &report); err != nil {
		return mergeArtifact{}, fmt.Errorf("covergate: merge %s: decode report: %w", name, err)
	}
	// ReportFile contains only strings, numbers, booleans, slices and maps
	// with string keys, so encoding cannot fail. If it ever did, the nil
	// result differs from the non-empty report bytes and still fails closed.
	canonicalReport, _ := EncodeReport(report)
	if !bytes.Equal(canonicalReport, data) {
		return mergeArtifact{}, fmt.Errorf("covergate: merge %s: report bytes changed or are not canonical", name)
	}

	sum := sha256.Sum256(rawInventory)
	rawDigest := "sha256:" + hex.EncodeToString(sum[:])
	if report.InventorySHA256 != rawDigest {
		return mergeArtifact{}, fmt.Errorf(
			"covergate: merge %s: report inventory digest %q does not match inventory bytes %q",
			name, report.InventorySHA256, rawDigest,
		)
	}
	// InventoryFile has the same fixed, always-encodable field set.
	canonical, _ := EncodeInventory(inventory)
	if !bytes.Equal(canonical, rawInventory) {
		return mergeArtifact{}, fmt.Errorf("covergate: merge %s: inventory bytes changed or are not canonical", name)
	}
	if err := ValidateInventory(inventory); err != nil {
		return mergeArtifact{}, fmt.Errorf("covergate: merge %s: %w", name, err)
	}
	if err := ValidatePair(inventory, report); err != nil {
		return mergeArtifact{}, fmt.Errorf("covergate: merge %s: %w", name, err)
	}
	if inventory.Platform != platform || report.Platform != platform {
		return mergeArtifact{}, fmt.Errorf(
			"covergate: merge %s: artifact platform %s/%s is mismatched",
			name, inventory.Platform.GOOS, inventory.Platform.GOARCH,
		)
	}

	commit := inventory.Provenance.Commit
	if commit.Mode != "ci" {
		return mergeArtifact{}, fmt.Errorf("covergate: merge %s: commit mode %q is not CI", name, commit.Mode)
	}
	if commit.AllowUncommitted {
		return mergeArtifact{}, fmt.Errorf("covergate: merge %s: artifact allows uncommitted source", name)
	}
	if commit.Dirty {
		return mergeArtifact{}, fmt.Errorf("covergate: merge %s: artifact records a dirty worktree", name)
	}
	expected, expectedOK := normalizeGitSHA(commit.Expected)
	actual, actualOK := normalizeGitSHA(commit.Actual)
	if !expectedOK || !actualOK || expected != sha || actual != sha {
		return mergeArtifact{}, fmt.Errorf(
			"covergate: merge %s: artifact source SHA expected=%q actual=%q, want clean HEAD %q",
			name, commit.Expected, commit.Actual, sha,
		)
	}

	return mergeArtifact{
		platform:  platform,
		dirName:   name,
		inventory: inventory,
	}, nil
}

func validateArtifactEntry(name string, entry os.DirEntry) error {
	info, err := entry.Info()
	if err != nil {
		return fmt.Errorf("covergate: merge %s: inspect %q: %w", name, entry.Name(), err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("covergate: merge %s: %q is not a regular file", name, entry.Name())
	}
	return nil
}
