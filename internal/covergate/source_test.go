package covergate

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSelectSourcesResolvesDirectorySymlinkAlias(t *testing.T) {
	root := fixtureModule(t)
	writeTestFile(t, root, "lib.go", "package sample\n\nfunc A() {}\n")

	alias := filepath.Join(t.TempDir(), "module-alias")
	if err := os.Symlink(root, alias); err != nil {
		t.Skipf("create directory symlink: %v", err)
	}

	src, err := SelectSources(alias, nil)
	if err != nil {
		t.Fatalf("SelectSources through directory symlink: %v", err)
	}
	if len(src.Sources) != 1 || src.Sources[0].Path != "lib.go" {
		t.Fatalf("sources = %v, want only lib.go", src.Sources)
	}
}

func TestSelectSourcesUsesGoBuildContext(t *testing.T) {
	root := fixtureModule(t)
	writeTestFile(t, root, "lib.go", "package sample\n\nfunc A(flag bool) bool { return flag }\n")
	writeTestFile(t, root, "lib_test.go", "package sample\n")
	writeTestFile(t, root, "excluded.go", "//go:build never\n\npackage sample\n\nfunc Excluded(flag bool) bool { return flag }\n")
	writeTestFile(t, root, "cmd/child/main.go", "package main\n\nfunc main() {}\n")
	writeTestFile(t, root, "testhelpers/helper.go", "package testhelpers\n\nfunc Help(flag bool) bool { return flag }\n")

	src, err := SelectSources(root, nil)
	if err != nil {
		t.Fatalf("SelectSources: %v", err)
	}
	if src.Module.Path != "example.com/fixture" {
		t.Fatalf("module path = %q", src.Module.Path)
	}

	got := make([]string, 0, len(src.Sources))
	for _, source := range src.Sources {
		got = append(got, source.Path)
	}
	want := []string{"cmd/child/main.go", "lib.go", "testhelpers/helper.go"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("sources = %v, want %v", got, want)
	}
	for i := 1; i < len(src.Sources); i++ {
		if src.Sources[i-1].Path >= src.Sources[i].Path {
			t.Fatalf("sources are not sorted and unique: %v", src.Sources)
		}
	}
	for _, source := range src.Sources {
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(source.Path)))
		if err != nil {
			t.Fatalf("read %s: %v", source.Path, err)
		}
		sum := sha256.Sum256(data)
		wantDigest := "sha256:" + hex.EncodeToString(sum[:])
		if source.Digest != wantDigest {
			t.Fatalf("%s digest = %q, want %q", source.Path, source.Digest, wantDigest)
		}
	}
}

func TestSelectSourcesRejectsNonModuleDirectories(t *testing.T) {
	tests := []struct {
		name string
		dir  func(t *testing.T) string
		want string
	}{
		{name: "missing directory", dir: func(t *testing.T) string {
			return filepath.Join(t.TempDir(), "missing")
		}, want: "module directory"},
		{name: "regular file", dir: func(t *testing.T) string {
			return writeTestFile(t, t.TempDir(), "mod", "not a directory")
		}, want: "not a directory"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := SelectSources(tt.dir(t), nil); err == nil {
				t.Fatalf("SelectSources accepted an invalid module directory")
			} else if !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error = %v, want substring %q", err, tt.want)
			}
		})
	}
}

func TestModuleDirectoryBlankUsesWorkingDirectory(t *testing.T) {
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	dir, err := moduleDirectory(" \t ")
	if err != nil {
		t.Fatalf("moduleDirectory: %v", err)
	}
	if dir != cwd {
		t.Fatalf("moduleDirectory = %q, want %q", dir, cwd)
	}
}

func TestSelectSourcesForTargetRequiresBothCoordinates(t *testing.T) {
	root := fixtureModule(t)
	tests := []struct {
		name   string
		target Platform
	}{
		{name: "goos only", target: Platform{GOOS: "linux"}},
		{name: "goarch only", target: Platform{GOARCH: "amd64"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := selectSourcesForTarget(root, nil, tt.target); err == nil {
				t.Fatalf("selectSourcesForTarget accepted %+v", tt.target)
			} else if !strings.Contains(err.Error(), "both GOOS and GOARCH") {
				t.Fatalf("error = %v", err)
			}
		})
	}
}

func TestSelectSourcesRejectsNoProductionSources(t *testing.T) {
	root := fixtureModule(t)
	if _, err := SelectSources(root, nil); err == nil {
		t.Fatal("SelectSources accepted a module without production Go sources")
	} else if !strings.Contains(err.Error(), "no production Go source") {
		t.Fatalf("error = %v", err)
	}
}

func TestSelectSourcesSkipsTestOnlyPackages(t *testing.T) {
	root := fixtureModule(t)
	writeTestFile(t, root, "lib/lib.go", "package lib\n\nfunc F() {}\n")
	writeTestFile(t, root, "onlytest/only_test.go", "package onlytest\n")
	set, err := SelectSources(root, nil)
	if err != nil {
		t.Fatalf("SelectSources: %v", err)
	}
	if len(set.Sources) != 1 || set.Sources[0].Path != "lib/lib.go" {
		t.Fatalf("sources = %v, want only lib/lib.go", set.Sources)
	}
	if len(set.Packages) != 1 || set.Packages[0].ImportPath != "example.com/fixture/lib" {
		t.Fatalf("packages = %v, want only the non-test package", set.Packages)
	}
}

func TestSelectSourcesRejectsConflictingPackages(t *testing.T) {
	root := fixtureModule(t)
	writeTestFile(t, root, "a.go", "package alpha\n")
	writeTestFile(t, root, "b.go", "package beta\n")
	if _, err := SelectSources(root, nil); err == nil {
		t.Fatal("SelectSources accepted conflicting package names")
	} else if !strings.Contains(err.Error(), "go list") {
		t.Fatalf("error = %v, want the failing go list invocation", err)
	}
}

func TestSelectSourcesRejectsMalformedModuleFile(t *testing.T) {
	root := fixtureModule(t)
	writeTestFile(t, root, "go.mod", "not a module file\n")
	writeTestFile(t, root, "lib.go", "package lib\n")
	if _, err := SelectSources(root, nil); err == nil {
		t.Fatal("SelectSources accepted a malformed go.mod")
	} else if !strings.Contains(err.Error(), "go list -m") {
		t.Fatalf("error = %v, want the failing module lookup", err)
	}
}

func TestSelectSourcesRejectsMissingGoCommand(t *testing.T) {
	root := fixtureModule(t)
	t.Setenv("PATH", t.TempDir())
	if _, err := SelectSources(root, nil); err == nil {
		t.Fatal("SelectSources accepted a missing go command")
	} else if !strings.Contains(err.Error(), "resolve module fetch policy") {
		t.Fatalf("error = %v", err)
	}
}

func TestSameProductionSetDetectsDifferences(t *testing.T) {
	base := func() SourceSet {
		return SourceSet{
			Sources:  []SourceFile{{Path: "lib.go", ImportPath: "example.com/fixture", Package: "fixture"}},
			Packages: []PackageInfo{{ImportPath: "example.com/fixture", Package: "fixture"}},
		}
	}
	tests := []struct {
		name    string
		mutate  func(*SourceSet)
		wantErr string
	}{
		{name: "identical"},
		{name: "sources differ", mutate: func(set *SourceSet) { set.Sources[0].Package = "other" }, wantErr: "sources"},
		{name: "packages differ", mutate: func(set *SourceSet) { set.Packages[0].Dir = "sub" }, wantErr: "packages"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a, b := base(), base()
			if tt.mutate != nil {
				tt.mutate(&b)
			}
			err := sameProductionSet(a, b)
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("sameProductionSet: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatal("sameProductionSet accepted a different production set")
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("error = %v, want substring %q", err, tt.wantErr)
			}
		})
	}
}

func TestFileDigestRejectsMissingFile(t *testing.T) {
	if _, err := fileDigest(filepath.Join(t.TempDir(), "missing.go")); err == nil {
		t.Fatal("fileDigest accepted a missing file")
	}
}

func TestSameDirectoryRejectsMissingPaths(t *testing.T) {
	existing := t.TempDir()
	if !sameDirectory(existing, existing) {
		t.Fatal("sameDirectory rejected equal paths")
	}
	missing := filepath.Join(existing, "missing")
	if sameDirectory(existing, missing) {
		t.Fatal("sameDirectory accepted a missing second path")
	}
	if sameDirectory(missing, existing) {
		t.Fatal("sameDirectory accepted a missing first path")
	}
}

func TestRedactErrorHandlesNilAndEmptySecrets(t *testing.T) {
	if err := redactError(nil, []string{"secret"}); err != nil {
		t.Fatalf("redactError(nil) = %v", err)
	}
	base := errors.New("plain failure")
	if err := redactError(base, nil); err == nil || err.Error() != base.Error() {
		t.Fatalf("redactError without secrets = %v", err)
	}
	if err := redactError(base, []string{"", "plain"}); err == nil || err.Error() != "[redacted] failure" {
		t.Fatalf("redactError with an empty secret = %v", err)
	}
}

func TestSelectSourcesRejectsSubdirectory(t *testing.T) {
	root := fixtureModule(t)
	writeTestFile(t, root, "sub/nested.go", "package sub\n\nfunc F() {}\n")
	if _, err := SelectSources(filepath.Join(root, "sub"), nil); err == nil {
		t.Fatal("SelectSources accepted a subdirectory instead of the module root")
	} else if !strings.Contains(err.Error(), "module root") {
		t.Fatalf("error does not name the module-root rule: %v", err)
	}
}

func TestSelectSourcesRejectsMissingModule(t *testing.T) {
	if _, err := SelectSources(t.TempDir(), nil); err == nil {
		t.Fatal("SelectSources accepted a directory without go.mod")
	}
}

func TestSelectSourcesRejectsCgo(t *testing.T) {
	root := fixtureModule(t)
	writeTestFile(t, root, "cgo.go", "package sample\n\n/* int x; */\nimport \"C\"\n\nfunc F() { _ = C.x }\n")
	if _, err := SelectSources(root, nil); err == nil {
		t.Fatal("SelectSources silently omitted selected cgo production source")
	} else if !strings.Contains(err.Error(), "cgo") {
		t.Fatalf("error does not explain cgo support: %v", err)
	}
}

func TestSelectSourcesRejectsCgoDespiteInheritedCgoDisabled(t *testing.T) {
	t.Setenv("CGO_ENABLED", "0")
	root := fixtureModule(t)
	writeTestFile(t, root, "cgo.go", "package sample\n\n/* int x; */\nimport \"C\"\n\nfunc F() { _ = C.x }\n")
	if _, err := SelectSources(root, nil); err == nil {
		t.Fatal("CGO_ENABLED=0 silently dropped active cgo production source")
	} else if !strings.Contains(err.Error(), "cgo") {
		t.Fatalf("error does not explain cgo support: %v", err)
	}
}

func TestSelectSourcesRejectsCgoWithoutCCompiler(t *testing.T) {
	t.Setenv("CC", filepath.Join(t.TempDir(), "missing-cc"))
	root := fixtureModule(t)
	writeTestFile(t, root, "cgo.go", "package sample\n\n/* int x; */\nimport \"C\"\n\nfunc F() { _ = C.x }\n")
	if _, err := SelectSources(root, nil); err == nil {
		t.Fatal("SelectSources accepted cgo without requiring detection")
	} else if !strings.Contains(err.Error(), "cgo") {
		t.Fatalf("error does not explain cgo detection without a compiler: %v", err)
	}
}

func TestRedactErrorRemovesPolicyValues(t *testing.T) {
	secret := "https://user:password@example.invalid/proxy"
	err := redactError(errors.New("fetching "+secret+" failed"), []string{secret})
	if strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), "password") {
		t.Fatalf("redacted error still echoed the policy value: %v", err)
	}
	if !strings.Contains(err.Error(), "[redacted]") {
		t.Fatalf("redacted error lost its marker: %v", err)
	}

	policy := modulePolicy{GOPROXY: secret + ",direct"}
	err = redactError(errors.New("fetching "+secret+" failed"), policy.secrets())
	if strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), "password") {
		t.Fatalf("redacted error echoed a GOPROXY component credential: %v", err)
	}
}

func TestSelectSourcesRejectsCgoBuildTagDrift(t *testing.T) {
	root := fixtureModule(t)
	writeTestFile(t, root, "plain.go", "package sample\n\nfunc F() {}\n")
	writeTestFile(t, root, "cgo_only.go", "//go:build cgo\n\npackage sample\n\nfunc CgoOnly() {}\n")
	if _, err := SelectSources(root, nil); err == nil {
		t.Fatal("SelectSources accepted a cgo build-tag production set change")
	} else if !strings.Contains(err.Error(), "cgo") {
		t.Fatalf("error does not explain the cgo build-tag drift: %v", err)
	}
}

func TestSelectSourcesRejectsCgoBuildTagPackageDrift(t *testing.T) {
	root := fixtureModule(t)
	writeTestFile(t, root, "plain.go", "package sample\n\nfunc F() {}\n")
	writeTestFile(t, root, "cgo_only/tool.go", "//go:build cgo\n\npackage cgoonly\n\nfunc Tool() {}\n")
	if _, err := SelectSources(root, nil); err == nil {
		t.Fatal("SelectSources accepted a cgo build-tag package set change")
	} else if !strings.Contains(err.Error(), "cgo") {
		t.Fatalf("error does not explain the cgo package drift: %v", err)
	}
}

func TestSelectSourcesIgnoresInheritedBuildFeatureKnobs(t *testing.T) {
	t.Setenv("CGO_ENABLED", "0")
	t.Setenv("GOEXPERIMENT", "bogus")
	t.Setenv("GOENV", "bogus")
	t.Setenv("GOFLAGS", "-tags=never")
	t.Setenv("GOAMD64", "v9")
	root := fixtureModule(t)
	writeTestFile(t, root, "plain.go", "package sample\n\nfunc F(flag bool) bool { return flag }\n")
	set, err := SelectSources(root, nil)
	if err != nil {
		t.Fatalf("SelectSources: %v", err)
	}
	if len(set.Sources) != 1 || set.Sources[0].Path != "plain.go" {
		t.Fatalf("inherited feature knobs changed selected sources: %v", set.Sources)
	}
}

// A file that only the CGO_ENABLED=1 probe selects can make that probe fail
// while the CGO_ENABLED=0 measurement still succeeds. The collector must report
// the probe failure instead of trusting the measurement selection.
func TestSelectSourcesRejectsProbeSelectionFailure(t *testing.T) {
	root := fixtureModule(t)
	writeTestFile(t, root, "plain.go", "package alpha\n\nfunc F() {}\n")
	writeTestFile(t, root, "cgo_conflict.go", "//go:build cgo\n\npackage beta\n")
	_, err := SelectSources(root, nil)
	if err == nil {
		t.Fatal("SelectSources accepted a failing CGO_ENABLED=1 probe")
	}
	if !strings.Contains(err.Error(), "found packages") {
		t.Fatalf("error = %v, want the probe's go list failure", err)
	}
}

// The metadata commands resolve through PATH. Removing the go command must
// surface each command's real error rather than being mistaken for a selected
// empty source set.
func TestArtifactCoverageSourceMetadataCommandsRejectMissingGo(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	if _, _, err := readModuleEnvironment(t.TempDir(), nil); err == nil || !strings.Contains(err.Error(), "go env -json") {
		t.Fatalf("readModuleEnvironment error = %v, want the go env failure", err)
	}
	if _, err := readGoEnv(t.TempDir(), nil); err == nil || !strings.Contains(err.Error(), "go env -json") {
		t.Fatalf("readGoEnv error = %v, want the go env failure", err)
	}
	if _, _, err := resolvedEnvironment(t.TempDir(), nil); err == nil || !strings.Contains(err.Error(), "resolve module fetch policy") {
		t.Fatalf("resolvedEnvironment error = %v, want the policy probe failure", err)
	}
}

func TestArtifactCoverageBaseEnvironmentKeepsMalformedEntry(t *testing.T) {
	env := baseEnvironment([]string{"COVERGATE_MALFORMED_ENTRY"}, false)
	for _, entry := range env {
		if entry == "COVERGATE_MALFORMED_ENTRY" {
			return
		}
	}
	t.Fatalf("baseEnvironment dropped an environment entry without '=': %v", env)
}

// Inherited PWD can name the child's working directory through a symlink while
// the collector canonicalizes overlay keys. Dropping PWD makes Go derive the
// physical working directory from cmd.Dir, while unrelated policy survives.
func TestArtifactCoverageBaseEnvironmentDropsPWD(t *testing.T) {
	for _, keepGOENV := range []bool{false, true} {
		env := baseEnvironment([]string{
			"PWD=/var/folders/symlink-spelling",
			"GOPROXY=https://proxy.example",
			"GOTOOLCHAIN=auto",
			"COVERGATE_UNRELATED=keep",
		}, keepGOENV)
		for _, entry := range env {
			if strings.HasPrefix(entry, "PWD=") {
				t.Fatalf("baseEnvironment(keepGOENV=%v) kept inherited PWD: %v", keepGOENV, env)
			}
		}
		if got := environmentValue(env, "GOPROXY"); got != "https://proxy.example" {
			t.Fatalf("baseEnvironment(keepGOENV=%v) GOPROXY = %q", keepGOENV, got)
		}
		if got := environmentValue(env, "GOTOOLCHAIN"); got != "local" {
			t.Fatalf("baseEnvironment(keepGOENV=%v) GOTOOLCHAIN = %q", keepGOENV, got)
		}
		if got := environmentValue(env, "COVERGATE_UNRELATED"); got != "keep" {
			t.Fatalf("baseEnvironment(keepGOENV=%v) unrelated entry = %q", keepGOENV, got)
		}
	}
}

func TestParseGoEnvValidatesPlatform(t *testing.T) {
	env, err := parseGoEnv(`{"GOMOD":"/tmp/go.mod","GOOS":"linux","GOARCH":"amd64","GOVERSION":"go1.27.5"}`)
	if err != nil {
		t.Fatalf("parseGoEnv: %v", err)
	}
	if env.GOOS != "linux" || env.GOARCH != "amd64" || env.GOVERSION != "go1.27.5" {
		t.Fatalf("parseGoEnv = %+v", env)
	}

	tests := []struct {
		name string
		data string
		want string
	}{
		{name: "malformed", data: `{`, want: "decode go env"},
		{name: "wrong GOOS", data: `{"GOOS":"","GOARCH":"amd64","GOVERSION":"go1.27.5"}`, want: "incomplete platform"},
		{name: "wrong GOARCH", data: `{"GOOS":"linux","GOARCH":"","GOVERSION":"go1.27.5"}`, want: "incomplete platform"},
		{name: "wrong version", data: `{"GOOS":"linux","GOARCH":"amd64","GOVERSION":""}`, want: "incomplete platform"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := parseGoEnv(tt.data)
			if err == nil {
				t.Fatal("parseGoEnv accepted invalid input")
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error = %v, want substring %q", err, tt.want)
			}
		})
	}
}

func TestParseModulePathValidatesModule(t *testing.T) {
	path, err := parseModulePath(`{"Path":"example.com/fixture","Dir":"/tmp"}`)
	if err != nil || path != "example.com/fixture" {
		t.Fatalf("parseModulePath = %q, %v", path, err)
	}

	tests := []struct {
		name string
		data string
		want string
	}{
		{name: "malformed", data: `{`, want: "decode module"},
		{name: "wrong module", data: `{"Path":"","Dir":"/tmp"}`, want: "no module path"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := parseModulePath(tt.data)
			if err == nil {
				t.Fatal("parseModulePath accepted invalid input")
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error = %v, want substring %q", err, tt.want)
			}
		})
	}
}

func TestParseListedPackagesDecodesStream(t *testing.T) {
	stream := `{"Dir":"/tmp/a","ImportPath":"example.com/fixture/a","Name":"a","GoFiles":["a.go"]}` + "\n" +
		`{"ImportPath":"fmt","Standard":true}`
	packages, err := parseListedPackages(stream)
	if err != nil {
		t.Fatalf("parseListedPackages: %v", err)
	}
	if len(packages) != 2 {
		t.Fatalf("packages = %v, want 2", packages)
	}
	if packages[0].ImportPath != "example.com/fixture/a" || len(packages[0].GoFiles) != 1 {
		t.Fatalf("first package = %+v", packages[0])
	}
	if !packages[1].Standard {
		t.Fatalf("second package = %+v, want standard", packages[1])
	}

	empty, err := parseListedPackages("")
	if err != nil || len(empty) != 0 {
		t.Fatalf("parseListedPackages(empty) = %v, %v", empty, err)
	}
	if _, err := parseListedPackages(`{"ImportPath":"example.com/fixture/a"} {`); err == nil || !strings.Contains(err.Error(), "decode go list output") {
		t.Fatalf("malformed stream error = %v, want the decode failure", err)
	}
}

func TestParseModuleRootChecksGoMod(t *testing.T) {
	abs := filepath.Join(t.TempDir(), "module")
	root, err := parseModuleRoot(abs, " \t"+filepath.Join(abs, "go.mod")+"\n")
	if err != nil || root != abs {
		t.Fatalf("parseModuleRoot = %q, %v", root, err)
	}
	for _, gomod := range []string{"", " \n", filepath.Join(abs, "go.sum")} {
		if _, err := parseModuleRoot(abs, gomod); err == nil || !strings.Contains(err.Error(), "not inside a Go module") {
			t.Fatalf("parseModuleRoot(%q) error = %v", gomod, err)
		}
	}
}

func TestParseModulePolicyDecodes(t *testing.T) {
	policy, err := parseModulePolicy([]byte(`{"GOPROXY":"https://proxy.invalid","GOVCS":"*:off"}`))
	if err != nil || policy.GOPROXY != "https://proxy.invalid" || policy.GOVCS != "*:off" {
		t.Fatalf("parseModulePolicy = %+v, %v", policy, err)
	}
	if _, err := parseModulePolicy([]byte(`{`)); err == nil || !strings.Contains(err.Error(), "decode module fetch policy") {
		t.Fatalf("malformed policy error = %v, want the decode failure", err)
	}
}

func TestValidateModuleLocationRequiresModuleRoot(t *testing.T) {
	root := t.TempDir()
	sub := filepath.Join(root, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	env := goEnvironment{GOMOD: filepath.Join(root, "go.mod")}
	if err := validateModuleLocation(root, env); err != nil {
		t.Fatalf("validateModuleLocation(root) = %v", err)
	}
	if err := validateModuleLocation(sub, env); err == nil || !strings.Contains(err.Error(), "module root") {
		t.Fatalf("validateModuleLocation(sub) error = %v", err)
	}
	other := goEnvironment{GOMOD: filepath.Join(t.TempDir(), "go.mod")}
	if err := validateModuleLocation(root, other); err == nil {
		t.Fatal("validateModuleLocation accepted a different module")
	}
}

func TestSelectProductionPackagesRejectsInvalid(t *testing.T) {
	root := fixtureModule(t)
	var err error
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, root, "a.go", "package sample\n")
	writeTestFile(t, root, "nested/go.mod", "module example.com/nested\n\ngo 1.27.5\n")
	writeTestFile(t, root, "nested/n.go", "package nested\n")
	modulePath := "example.com/fixture"

	tests := []struct {
		name string
		pkg  listedPackage
		want string
	}{
		{
			name: "package error",
			pkg:  listedPackage{ImportPath: modulePath + "/a", Error: listedPackageError("boom")},
			want: "go list example.com/fixture/a: boom",
		},
		{
			name: "missing module",
			pkg:  listedPackage{Dir: root, ImportPath: modulePath + "/a"},
			want: "has no module identity",
		},
		{
			name: "empty module path",
			pkg:  listedPackage{Dir: root, ImportPath: modulePath + "/a", Module: listedModule("")},
			want: "has no module identity",
		},
		{
			name: "wrong module",
			pkg:  listedPackage{Dir: root, ImportPath: modulePath + "/a", Module: listedModule("example.com/other")},
			want: "belongs to module",
		},
		{
			name: "cgo rejected",
			pkg: listedPackage{
				Dir: root, ImportPath: modulePath + "/a", Module: listedModule(modulePath),
				CgoFiles: []string{"cgo.go"},
			},
			want: "selects cgo production files",
		},
		{
			name: "outside module root",
			pkg: listedPackage{
				Dir: filepath.Dir(root), ImportPath: modulePath + "/a", Module: listedModule(modulePath),
				GoFiles: []string{"a.go"},
			},
			want: "is outside module root",
		},
		{
			name: "non-go file",
			pkg: listedPackage{
				Dir: root, ImportPath: modulePath + "/a", Module: listedModule(modulePath),
				GoFiles: []string{"README"},
			},
			want: "non-production file",
		},
		{
			name: "test file",
			pkg: listedPackage{
				Dir: root, ImportPath: modulePath + "/a", Module: listedModule(modulePath),
				GoFiles: []string{"a_test.go"},
			},
			want: "non-production file",
		},
		{
			name: "unresolvable package directory",
			pkg: listedPackage{
				Dir: "relative/package", ImportPath: modulePath + "/a", Module: listedModule(modulePath),
				GoFiles: []string{"a.go"},
			},
			want: "resolve package",
		},
		{
			name: "source outside every module",
			pkg: listedPackage{
				Dir: root, ImportPath: modulePath + "/a", Module: listedModule(modulePath),
				GoFiles: []string{strings.Repeat("../", 64) + "escape.go"},
			},
			want: "no go.mod found",
		},
		{
			name: "source outside module root",
			pkg: listedPackage{
				Dir: filepath.Join(root, "nested"), ImportPath: modulePath + "/nested", Module: listedModule(modulePath),
				GoFiles: []string{"n.go"},
			},
			want: "resolves outside module root",
		},
		{
			name: "missing source",
			pkg: listedPackage{
				Dir: root, ImportPath: modulePath + "/a", Module: listedModule(modulePath),
				GoFiles: []string{"missing.go"},
			},
			want: "digest missing.go",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, _, err := selectProductionPackages(root, modulePath, []listedPackage{tt.pkg}, true)
			if err == nil {
				t.Fatal("selectProductionPackages accepted an invalid package")
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error = %v, want substring %q", err, tt.want)
			}
		})
	}
}

func TestSelectProductionPackagesRejectsDuplicates(t *testing.T) {
	root := fixtureModule(t)
	var err error
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, root, "a.go", "package sample\n")
	if err := os.Mkdir(filepath.Join(root, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	modulePath := "example.com/fixture"
	module := listedModule(modulePath)

	t.Run("duplicate package", func(t *testing.T) {
		packages := []listedPackage{
			{Dir: root, ImportPath: modulePath, Name: "sample", GoFiles: []string{"a.go"}, Module: module},
			{Dir: filepath.Join(root, "sub"), ImportPath: modulePath, Name: "sample", GoFiles: []string{"b.go"}, Module: module},
		}
		if _, _, err := selectProductionPackages(root, modulePath, packages, true); err == nil || !strings.Contains(err.Error(), "duplicate package") {
			t.Fatalf("duplicate package error = %v", err)
		}
	})

	t.Run("duplicate source", func(t *testing.T) {
		packages := []listedPackage{
			{Dir: root, ImportPath: modulePath + "/a", Name: "a", GoFiles: []string{"a.go"}, Module: module},
			{Dir: root, ImportPath: modulePath + "/b", Name: "b", GoFiles: []string{"a.go"}, Module: module},
		}
		if _, _, err := selectProductionPackages(root, modulePath, packages, true); err == nil || !strings.Contains(err.Error(), "duplicate source") {
			t.Fatalf("duplicate source error = %v", err)
		}
	})
}

func TestSelectProductionPackagesSelectsProduction(t *testing.T) {
	root := fixtureModule(t)
	var err error
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, root, "root.go", "package fixture\n")
	writeTestFile(t, root, "a/a.go", "package a\n")
	writeTestFile(t, root, "z/z.go", "package z\n")
	modulePath := "example.com/fixture"
	module := listedModule(modulePath)
	packages := []listedPackage{
		{ImportPath: "fmt", Standard: true},
		{ImportPath: ""},
		{Dir: root, ImportPath: modulePath + "/empty", Name: "empty", Module: module},
		{Dir: root, ImportPath: modulePath, Name: "fixture", GoFiles: []string{"root.go"}, Module: module},
		{Dir: filepath.Join(root, "z"), ImportPath: modulePath + "/z", Name: "z", GoFiles: []string{"z.go"}, Module: module},
		{Dir: filepath.Join(root, "a"), ImportPath: modulePath + "/a", Name: "a", GoFiles: []string{"a.go"}, Module: module},
		{Dir: root, ImportPath: modulePath + "/cgo", Name: "cgo", CgoFiles: []string{"bind.go"}, Module: module},
	}
	set, cgoFiles, err := selectProductionPackages(root, modulePath, packages, false)
	if err != nil {
		t.Fatalf("selectProductionPackages: %v", err)
	}
	var paths []string
	for _, source := range set.Sources {
		paths = append(paths, source.Path)
	}
	if strings.Join(paths, ",") != "a/a.go,root.go,z/z.go" {
		t.Fatalf("sources = %v", paths)
	}
	var imports []string
	for _, pkg := range set.Packages {
		imports = append(imports, pkg.ImportPath+":"+pkg.Dir)
	}
	if strings.Join(imports, ",") != modulePath+":,"+modulePath+"/a:a,"+modulePath+"/z:z" {
		t.Fatalf("packages = %v", imports)
	}
	if strings.Join(cgoFiles, ",") != modulePath+"/cgo/bind.go" {
		t.Fatalf("cgo files = %v", cgoFiles)
	}
}

func listedModule(path string) *struct {
	Path string
	Dir  string
} {
	return &struct {
		Path string
		Dir  string
	}{Path: path}
}

func listedPackageError(message string) *struct{ Err string } {
	return &struct{ Err string }{Err: message}
}
