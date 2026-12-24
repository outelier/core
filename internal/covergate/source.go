package covergate

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

// ModuleInfo is the module and native Go build context used for one
// collection. Root is absolute and never enters the reports; Path is the go.mod
// module path.
type ModuleInfo struct {
	Root      string
	Path      string
	GOOS      string
	GOARCH    string
	GoVersion string
}

// SourceFile is one production Go source selected by the Go build context.
// Path is slash-separated and relative to the module root. Digest is
// "sha256:" followed by the hex SHA-256 of the file bytes.
type SourceFile struct {
	Path       string `json:"path"`
	Digest     string `json:"digest"`
	ImportPath string `json:"import_path"`
	Package    string `json:"package"`
}

// PackageInfo maps a selected production package to its module-relative
// directory so coverage profile paths can be resolved without guessing.
type PackageInfo struct {
	ImportPath string
	Package    string
	Dir        string
}

// SourceSet is the fixed production source set selected by `go list ./...`
// under the collector's frozen build environment. environment carries the
// resolved fetch policy and is never serialized into reports.
type SourceSet struct {
	Module      ModuleInfo
	Sources     []SourceFile
	Packages    []PackageInfo
	environment []string
	secrets     []string
}

func (s SourceSet) buildEnvironment() []string {
	if s.environment != nil {
		return s.environment
	}
	return frozenEnvironment(nil)
}

// SelectSources asks the Go command for the production Go files selected by
// `./...` for the current build context. It uses go list instead of walking the
// tree, so build-excluded files and _test.go files are absent, while every
// selected production package is included regardless of its directory name.
//
// Measurement uses CGO_ENABLED=0 so standard packages never require a C
// compiler. A separate CGO_ENABLED=1 go list probe (which parses only) must
// select the same production sources and packages and no CgoFiles; otherwise
// the collector fails closed rather than silently shrinking the denominator.
//
// The returned environment is frozen before invoking Go: GOFLAGS is emptied,
// GOWORK=off and GO111MODULE=on are forced, and GOOS/GOARCH, GOCOVERDIR,
// toolchain/feature overrides and the covergate hit variables are removed so
// inherited overrides cannot change the denominator or measurement location.
// Effective module-fetch policy is resolved once and carried without report
// serialization. dir must be the module root.
func SelectSources(dir string, env []string) (SourceSet, error) {
	return selectSources(dir, env, Platform{})
}

// selectSourcesForTarget selects production sources for an explicit native
// target. GOOS and GOARCH are applied after the environment has been frozen,
// and selection still uses `go list` only: no target binary is built or run.
// A zero target keeps the host platform.
func selectSourcesForTarget(dir string, env []string, target Platform) (SourceSet, error) {
	if (target.GOOS == "") != (target.GOARCH == "") {
		return SourceSet{}, errors.New("covergate: target requires both GOOS and GOARCH")
	}
	return selectSources(dir, env, target)
}

func selectSources(dir string, env []string, target Platform) (SourceSet, error) {
	abs, err := moduleDirectory(dir)
	if err != nil {
		return SourceSet{}, err
	}
	policy, err := resolveModulePolicy(abs, env)
	if err != nil {
		return SourceSet{}, err
	}
	frozen := frozenEnvironmentWithPolicy(env, policy)
	if target.GOOS != "" {
		frozen = setEnvironment(frozen, "GOOS", target.GOOS)
		frozen = setEnvironment(frozen, "GOARCH", target.GOARCH)
	}
	goEnv, root, err := readModuleEnvironment(abs, frozen)
	if err != nil {
		return SourceSet{}, redactError(err, policy.secrets())
	}
	if err := validateModuleLocation(root, goEnv); err != nil {
		return SourceSet{}, err
	}

	modulePath, err := readModulePath(root, frozen)
	if err != nil {
		return SourceSet{}, redactError(err, policy.secrets())
	}

	measured, _, err := selectProduction(root, modulePath, frozen, true)
	if err != nil {
		return SourceSet{}, redactError(err, policy.secrets())
	}
	probeEnv := setEnvironment(frozen, "CGO_ENABLED", "1")
	probed, probeCgo, err := selectProduction(root, modulePath, probeEnv, false)
	if err != nil {
		return SourceSet{}, redactError(err, policy.secrets())
	}
	if len(probeCgo) > 0 {
		return SourceSet{}, fmt.Errorf(
			"covergate: CGO_ENABLED=1 probe selects cgo production files %v; cgo is unsupported, not excluded",
			probeCgo,
		)
	}
	if len(measured.Sources) == 0 && len(probed.Sources) == 0 {
		return SourceSet{}, errors.New("covergate: no production Go source files selected by ./...")
	}
	if err := sameProductionSet(measured, probed); err != nil {
		return SourceSet{}, fmt.Errorf("covergate: cgo build tags change the production denominator; fail closed: %w", err)
	}

	measured.Module = ModuleInfo{
		Root:      root,
		Path:      modulePath,
		GOOS:      goEnv.GOOS,
		GOARCH:    goEnv.GOARCH,
		GoVersion: goEnv.GOVERSION,
	}
	measured.environment = frozen
	measured.secrets = policy.secrets()
	return measured, nil
}

func selectProduction(root, modulePath string, env []string, rejectCgo bool) (SourceSet, []string, error) {
	packages, err := listPackages(root, env)
	if err != nil {
		return SourceSet{}, nil, err
	}
	return selectProductionPackages(root, modulePath, packages, rejectCgo)
}

func selectProductionPackages(root, modulePath string, packages []listedPackage, rejectCgo bool) (SourceSet, []string, error) {
	var set SourceSet
	var cgoFiles []string
	byPath := make(map[string]SourceFile)
	byImport := make(map[string]PackageInfo)
	for _, pkg := range packages {
		if pkg.Error != nil {
			return SourceSet{}, nil, fmt.Errorf("covergate: go list %s: %s", pkg.ImportPath, pkg.Error.Err)
		}
		if pkg.Standard || pkg.ImportPath == "" {
			continue
		}
		if pkg.Module == nil || pkg.Module.Path == "" {
			return SourceSet{}, nil, fmt.Errorf("covergate: package %s has no module identity", pkg.ImportPath)
		}
		if pkg.Module.Path != modulePath {
			return SourceSet{}, nil, fmt.Errorf(
				"covergate: package %s belongs to module %q, want %q",
				pkg.ImportPath, pkg.Module.Path, modulePath,
			)
		}
		for _, name := range pkg.CgoFiles {
			cgoFiles = append(cgoFiles, pkg.ImportPath+"/"+name)
		}
		if len(pkg.CgoFiles) > 0 && rejectCgo {
			return SourceSet{}, nil, fmt.Errorf(
				"covergate: package %s selects cgo production files %v; cgo is unsupported, not excluded",
				pkg.ImportPath, pkg.CgoFiles,
			)
		}
		if len(pkg.GoFiles) == 0 {
			continue
		}

		physicalDir, evalErr := filepath.EvalSymlinks(pkg.Dir)
		relDir, relErr := filepath.Rel(root, physicalDir)
		if err := errors.Join(evalErr, relErr); err != nil {
			return SourceSet{}, nil, fmt.Errorf("covergate: resolve package %s: %w", pkg.ImportPath, err)
		}
		relDir = filepath.ToSlash(relDir)
		if relDir == "." {
			relDir = ""
		}
		if relDir == ".." || strings.HasPrefix(relDir, "../") {
			return SourceSet{}, nil, fmt.Errorf("covergate: package %s is outside module root", pkg.ImportPath)
		}
		if other, ok := byImport[pkg.ImportPath]; ok {
			return SourceSet{}, nil, fmt.Errorf(
				"covergate: duplicate package %s in %q and %q",
				pkg.ImportPath, other.Dir, relDir,
			)
		}
		byImport[pkg.ImportPath] = PackageInfo{
			ImportPath: pkg.ImportPath,
			Package:    pkg.Name,
			Dir:        relDir,
		}

		for _, name := range pkg.GoFiles {
			if filepath.Ext(name) != ".go" || strings.HasSuffix(name, "_test.go") {
				return SourceSet{}, nil, fmt.Errorf("covergate: go list returned non-production file %q in %s", name, pkg.ImportPath)
			}
			abs := filepath.Join(physicalDir, name)
			sourceRoot, rel, err := moduleIdentity(abs)
			if err != nil {
				return SourceSet{}, nil, fmt.Errorf("covergate: source %q: %w", abs, err)
			}
			if sourceRoot != root {
				return SourceSet{}, nil, fmt.Errorf("covergate: source %q resolves outside module root", abs)
			}
			if other, ok := byPath[rel]; ok {
				return SourceSet{}, nil, fmt.Errorf(
					"covergate: duplicate source %q from %q and %q",
					rel, other.ImportPath, pkg.ImportPath,
				)
			}
			digest, err := fileDigest(abs)
			if err != nil {
				return SourceSet{}, nil, fmt.Errorf("covergate: digest %s: %w", rel, err)
			}
			byPath[rel] = SourceFile{
				Path:       rel,
				Digest:     digest,
				ImportPath: pkg.ImportPath,
				Package:    pkg.Name,
			}
		}
	}

	if len(byPath) == 0 {
		return SourceSet{}, cgoFiles, nil
	}
	for _, source := range byPath {
		set.Sources = append(set.Sources, source)
	}
	for _, pkg := range byImport {
		set.Packages = append(set.Packages, pkg)
	}
	sort.Slice(set.Sources, func(i, j int) bool { return set.Sources[i].Path < set.Sources[j].Path })
	sort.Slice(set.Packages, func(i, j int) bool {
		return set.Packages[i].ImportPath < set.Packages[j].ImportPath
	})
	return set, cgoFiles, nil
}

func sameProductionSet(a, b SourceSet) error {
	aSources, bSources := sourceIdentities(a), sourceIdentities(b)
	if strings.Join(aSources, "\n") != strings.Join(bSources, "\n") {
		return fmt.Errorf("sources %v differ from %v", aSources, bSources)
	}
	aPackages, bPackages := packageIdentities(a), packageIdentities(b)
	if strings.Join(aPackages, "\n") != strings.Join(bPackages, "\n") {
		return fmt.Errorf("packages %v differ from %v", aPackages, bPackages)
	}
	return nil
}

func sourceIdentities(set SourceSet) []string {
	out := make([]string, 0, len(set.Sources))
	for _, source := range set.Sources {
		out = append(out, source.Path+"\x00"+source.ImportPath+"\x00"+source.Package)
	}
	return out
}

func packageIdentities(set SourceSet) []string {
	out := make([]string, 0, len(set.Packages))
	for _, pkg := range set.Packages {
		out = append(out, pkg.ImportPath+"\x00"+pkg.Package+"\x00"+pkg.Dir)
	}
	return out
}

func fileDigest(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}

func moduleDirectory(dir string) (string, error) {
	if strings.TrimSpace(dir) == "" {
		dir = "."
	}
	lexical, absErr := filepath.Abs(dir)
	abs, evalErr := filepath.EvalSymlinks(lexical)
	info, statErr := os.Stat(abs)
	if err := errors.Join(absErr, evalErr, statErr); err != nil {
		return "", fmt.Errorf("covergate: module directory %q: %w", dir, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("covergate: module path %q is not a directory", abs)
	}
	return abs, nil
}

// readModuleEnvironment reads the module root and native platform from one Go
// invocation. Folding both into a single command means a failure to read the
// module context is reported once and cannot diverge from the platform used to
// select sources.
func readModuleEnvironment(abs string, env []string) (goEnvironment, string, error) {
	goEnv, err := readGoEnv(abs, env)
	if err != nil {
		return goEnvironment{}, "", err
	}
	root, err := parseModuleRoot(abs, goEnv.GOMOD)
	if err != nil {
		return goEnvironment{}, "", err
	}
	return goEnv, root, nil
}

func parseModuleRoot(abs, gomod string) (string, error) {
	gomod = strings.TrimSpace(gomod)
	if gomod == "" || filepath.Base(gomod) != "go.mod" {
		return "", fmt.Errorf("covergate: %q is not inside a Go module", abs)
	}
	return abs, nil
}

type goEnvironment struct {
	GOMOD     string
	GOOS      string
	GOARCH    string
	GOVERSION string
}

func readGoEnv(dir string, env []string) (goEnvironment, error) {
	out, err := runGoJSON(dir, env, "env", "-json", "GOMOD", "GOOS", "GOARCH", "GOVERSION")
	if err != nil {
		return goEnvironment{}, err
	}
	return parseGoEnv(out)
}

func parseGoEnv(out string) (goEnvironment, error) {
	var result goEnvironment
	if err := json.Unmarshal([]byte(out), &result); err != nil {
		return goEnvironment{}, fmt.Errorf("covergate: decode go env: %w", err)
	}
	if result.GOOS == "" || result.GOARCH == "" || result.GOVERSION == "" {
		return goEnvironment{}, errors.New("covergate: go env returned an incomplete platform")
	}
	return result, nil
}

func validateModuleLocation(root string, env goEnvironment) error {
	if !sameDirectory(root, filepath.Dir(env.GOMOD)) {
		return fmt.Errorf(
			"covergate: run from the Go module root only; module root is %q",
			filepath.Dir(env.GOMOD),
		)
	}
	return nil
}

type moduleJSON struct {
	Path string
	Dir  string
}

func readModulePath(dir string, env []string) (string, error) {
	out, err := runGoJSON(dir, env, "list", "-m", "-json")
	if err != nil {
		return "", err
	}
	return parseModulePath(out)
}

func parseModulePath(out string) (string, error) {
	var mod moduleJSON
	if err := json.Unmarshal([]byte(out), &mod); err != nil {
		return "", fmt.Errorf("covergate: decode module: %w", err)
	}
	if mod.Path == "" {
		return "", errors.New("covergate: go list -m returned no module path")
	}
	return mod.Path, nil
}

type listedPackage struct {
	Dir        string
	ImportPath string
	Name       string
	GoFiles    []string
	CgoFiles   []string
	Standard   bool
	Error      *struct{ Err string }
	Module     *struct {
		Path string
		Dir  string
	}
}

func listPackages(dir string, env []string) ([]listedPackage, error) {
	out, err := runGoJSON(dir, env, "list", "-json", "./...")
	if err != nil {
		return nil, err
	}
	return parseListedPackages(out)
}

func parseListedPackages(out string) ([]listedPackage, error) {
	decoder := json.NewDecoder(strings.NewReader(out))
	packages := make([]listedPackage, 0)
	for decoder.More() {
		var pkg listedPackage
		if err := decoder.Decode(&pkg); err != nil {
			return nil, fmt.Errorf("covergate: decode go list output: %w", err)
		}
		packages = append(packages, pkg)
	}
	return packages, nil
}

func runGo(dir string, env []string, args ...string) (string, error) {
	cmd := exec.Command("go", args...)
	cmd.Dir = dir
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("covergate: go %s failed: %w\n%s", strings.Join(args, " "), err, out)
	}
	return string(out), nil
}

func runGoJSON(dir string, env []string, args ...string) (string, error) {
	cmd := exec.Command("go", args...)
	cmd.Dir = dir
	cmd.Env = env
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("covergate: go %s failed: %w\n%s", strings.Join(args, " "), err, stderr.String())
	}
	return stdout.String(), nil
}

// frozenEnvironment removes overrides that would silently change the selected
// source set, platform, or measurement destination, then pins the values the
// reports audit. It preserves any fetch-policy variables already in env;
// resolvedEnvironment replaces them with the values Go actually resolves.
func frozenEnvironment(env []string) []string {
	return baseEnvironment(env, false)
}

func baseEnvironment(env []string, keepGOENV bool) []string {
	if env == nil {
		env = os.Environ()
	}
	drop := map[string]bool{
		"GOFLAGS":      true,
		"GOWORK":       true,
		"GO111MODULE":  true,
		"GOOS":         true,
		"GOARCH":       true,
		"GOCOVERDIR":   true,
		"CGO_ENABLED":  true,
		"GOENV":        true,
		"GOTOOLCHAIN":  true,
		"GOEXPERIMENT": true,
		"GODEBUG":      true,
		"GO386":        true,
		"GOAMD64":      true,
		"GOARM":        true,
		"GOARM64":      true,
		"GOMIPS":       true,
		"GOMIPS64":     true,
		"GOPPC64":      true,
		"GORISCV64":    true,
		"GOWASM":       true,
		// PWD may spell the child's working directory through a symlink. Go
		// prefers it over cmd.Dir, which would name files differently from
		// the collector's canonicalized overlay keys, so let Go derive the
		// physical directory itself.
		"PWD":         true,
		HitsEnvVar:    true,
		HitsDirEnvVar: true,
	}
	if keepGOENV {
		delete(drop, "GOENV")
	}
	out := make([]string, 0, len(env)+9)
	for _, entry := range env {
		name := entry
		if index := strings.IndexByte(entry, '='); index >= 0 {
			name = entry[:index]
		}
		if drop[name] {
			continue
		}
		out = append(out, entry)
	}
	out = append(out,
		"GOFLAGS=", "GOWORK=off", "GO111MODULE=on",
		"CGO_ENABLED="+frozenCGOEnabled,
		"GOTOOLCHAIN="+frozenGOToolchain,
		"GOEXPERIMENT=",
		"GODEBUG=",
	)
	if !keepGOENV {
		out = append(out, "GOENV="+frozenGOENV)
	}
	sort.Strings(out)
	return out
}

const (
	frozenCGOEnabled      = "0"
	frozenCGOProbeEnabled = "1"
	frozenGOENV           = "off"
	frozenGOToolchain     = "local"
)

type modulePolicy struct {
	GOPROXY    string `json:"GOPROXY"`
	GOPRIVATE  string `json:"GOPRIVATE"`
	GONOPROXY  string `json:"GONOPROXY"`
	GONOSUMDB  string `json:"GONOSUMDB"`
	GOSUMDB    string `json:"GOSUMDB"`
	GOVCS      string `json:"GOVCS"`
	GOINSECURE string `json:"GOINSECURE"`
	GOPATH     string `json:"GOPATH"`
	GOMODCACHE string `json:"GOMODCACHE"`
	GOCACHE    string `json:"GOCACHE"`
	GOAUTH     string `json:"GOAUTH"`
}

func (p modulePolicy) secrets() []string {
	values := []string{p.GOPROXY, p.GOPRIVATE, p.GONOPROXY, p.GONOSUMDB, p.GOSUMDB, p.GOVCS, p.GOINSECURE, p.GOAUTH}
	out := make([]string, 0, len(values)*2)
	add := func(value string) {
		value = strings.TrimSpace(value)
		if value == "" || value == "off" || value == "direct" || value == "auto" {
			return
		}
		out = append(out, value)
	}
	for _, value := range values {
		add(value)
		for _, part := range strings.FieldsFunc(value, func(r rune) bool {
			return r == ',' || r == '|' || r == ' ' || r == '\t'
		}) {
			add(part)
		}
	}
	return out
}

func (p modulePolicy) entries() [][2]string {
	return [][2]string{
		{"GOPROXY", p.GOPROXY},
		{"GOPRIVATE", p.GOPRIVATE},
		{"GONOPROXY", p.GONOPROXY},
		{"GONOSUMDB", p.GONOSUMDB},
		{"GOSUMDB", p.GOSUMDB},
		{"GOVCS", p.GOVCS},
		{"GOINSECURE", p.GOINSECURE},
		{"GOPATH", p.GOPATH},
		{"GOMODCACHE", p.GOMODCACHE},
		{"GOCACHE", p.GOCACHE},
		{"GOAUTH", p.GOAUTH},
	}
}

// resolvedEnvironment carries the effective module-fetch policy into the frozen
// environment. The policy probe uses the user's GOENV but pins build flags and
// toolchain choices so the probe cannot change the measurement context. Values
// are only passed to child commands and are redacted from errors.
func resolvedEnvironment(dir string, env []string) ([]string, modulePolicy, error) {
	policy, err := resolveModulePolicy(dir, env)
	if err != nil {
		return nil, modulePolicy{}, err
	}
	return frozenEnvironmentWithPolicy(env, policy), policy, nil
}

func frozenEnvironmentWithPolicy(env []string, policy modulePolicy) []string {
	out := baseEnvironment(env, false)
	for _, entry := range policy.entries() {
		out = setEnvironment(out, entry[0], entry[1])
	}
	sort.Strings(out)
	return out
}

func resolveModulePolicy(dir string, base []string) (modulePolicy, error) {
	cmd := exec.Command("go", "env", "-json",
		"GOPROXY", "GOPRIVATE", "GONOPROXY", "GONOSUMDB", "GOSUMDB", "GOVCS", "GOINSECURE",
		"GOPATH", "GOMODCACHE", "GOCACHE", "GOAUTH")
	cmd.Dir = dir
	cmd.Env = baseEnvironment(base, true)
	out, err := cmd.Output()
	if err != nil {
		return modulePolicy{}, fmt.Errorf("covergate: resolve module fetch policy: %w", err)
	}
	return parseModulePolicy(out)
}

func parseModulePolicy(out []byte) (modulePolicy, error) {
	var policy modulePolicy
	if err := json.Unmarshal(out, &policy); err != nil {
		return modulePolicy{}, errors.New("covergate: decode module fetch policy")
	}
	return policy, nil
}

func redactError(err error, secrets []string) error {
	if err == nil {
		return nil
	}
	message := err.Error()
	for _, secret := range secrets {
		if secret != "" {
			message = strings.ReplaceAll(message, secret, "[redacted]")
		}
	}
	return errors.New(message)
}

// statementGoFlags instruments binaries built by tests so separately built
// child executables write their coverage to the test run's GOCOVERDIR. It does
// not change which sources or statements are selected.
const statementGoFlags = "-cover -covermode=atomic"

// overlayGoFlags encodes an overlay flag for GOFLAGS. Go's GOFLAGS parser only
// honours quotes around a whole field, performs no unescaping, and rejects a
// field containing both quote styles. Paths with whitespace must therefore be
// quoted as one field.
func overlayGoFlags(path string) (string, error) {
	return quoteGoFlagArgument("-overlay=" + path)
}

func quoteGoFlagArgument(argument string) (string, error) {
	if !strings.ContainsAny(argument, " \t\r\n\"'") {
		return argument, nil
	}
	if !strings.ContainsRune(argument, '\'') {
		return "'" + argument + "'", nil
	}
	if !strings.ContainsRune(argument, '"') {
		return "\"" + argument + "\"", nil
	}
	return "", fmt.Errorf("covergate: GOFLAGS argument %q contains both quote styles", argument)
}

func setEnvironment(env []string, name, value string) []string {
	out := make([]string, 0, len(env)+1)
	prefix := name + "="
	for _, entry := range env {
		if strings.HasPrefix(entry, prefix) {
			continue
		}
		out = append(out, entry)
	}
	out = append(out, prefix+value)
	sort.Strings(out)
	return out
}

func sameDirectory(a, b string) bool {
	ai, err := os.Stat(a)
	if err != nil {
		return false
	}
	bi, err := os.Stat(b)
	if err != nil {
		return false
	}
	return os.SameFile(ai, bi)
}
