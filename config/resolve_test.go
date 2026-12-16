package config

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"
)

func TestLoadPrefersDedicatedConfig(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "outflow.yaml", "version: 1\nname: dedicated\n")
	writeConfig(t, dir, "outelier.yaml", "outflow:\n  version: 2\n  name: organization\n")
	writeConfig(t, dir, "out.yaml", "outflow:\n  version: 3\n  name: short\n")

	got, err := Load[sample](Options{CWD: dir, Tool: "outflow"}, valid)
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "dedicated" || got.Version != 1 {
		t.Fatalf("got %#v", got)
	}
}

func TestLoadFallsThroughAbsentDedicated(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "outelier.yaml", "outflow:\n  version: 2\n  name: organization\n")

	got, err := Load[sample](Options{CWD: dir, Tool: "outflow"}, valid)
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "organization" {
		t.Fatalf("got %#v", got)
	}
}

func TestLoadFallsThroughUnifiedWithoutSection(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "outelier.yaml", "outrelease:\n  version: 1\n")
	writeConfig(t, dir, "out.yaml", "outflow:\n  version: 2\n  name: short\n")

	got, err := Load[sample](Options{CWD: dir, Tool: "outflow"}, valid)
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "short" {
		t.Fatalf("got %#v", got)
	}
}

func TestLoadRejectsMalformedUnifiedBeforeFallback(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "outelier.yaml", "outflow: [\n")
	writeConfig(t, dir, "out.yaml", "outflow:\n  version: 2\n  name: short\n")

	_, err := Load[sample](Options{CWD: dir, Tool: "outflow"}, valid)
	assertConfigError(t, err, filepath.Join(dir, "outelier.yaml"))
	if !strings.Contains(err.Error(), "invalid configuration") {
		t.Fatalf("error = %v", err)
	}
}

func TestLoadRejectsInvalidSectionBeforeFallback(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "outelier.yaml", "outflow:\n  version: not-an-int\n")
	writeConfig(t, dir, "out.yaml", "outflow:\n  version: 2\n  name: short\n")

	_, err := Load[sample](Options{CWD: dir, Tool: "outflow"}, valid)
	assertConfigError(t, err, filepath.Join(dir, "outelier.yaml"))
}

func TestLoadRejectsExistingMalformedDedicated(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "outflow.yaml", "version: [\n")
	writeConfig(t, dir, "outelier.yaml", "outflow:\n  version: 2\n")

	_, err := Load[sample](Options{CWD: dir, Tool: "outflow"}, valid)
	assertConfigError(t, err, filepath.Join(dir, "outflow.yaml"))
}

func TestResolveUsesRelativeExplicitPath(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "custom.yaml", "version: 1\nname: relative\n")
	source, err := Resolve(Options{CWD: dir, Path: "custom.yaml", Tool: "outflow"})
	if err != nil || source.Path != filepath.Join(dir, "custom.yaml") {
		t.Fatalf("source=%#v err=%v", source, err)
	}
}

func TestResolveReportsWorkingDirectoryFailure(t *testing.T) {
	original := getwd
	getwd = func() (string, error) { return "", errors.New("getwd unavailable") }
	t.Cleanup(func() { getwd = original })
	_, err := Resolve(Options{Tool: "outflow"})
	if err == nil || !strings.Contains(err.Error(), "invalid configuration") {
		t.Fatalf("error = %v", err)
	}
}

func TestResolveExplicitAbsolutePath(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "outflow.yaml")
	writeConfig(t, dir, "outflow.yaml", "version: 1\nname: absolute\n")
	source, err := Resolve(Options{Path: path, Tool: "outflow"})
	if err != nil || source.Path != path || string(source.Section) != "version: 1\nname: absolute\n" {
		t.Fatalf("source=%#v err=%v", source, err)
	}
}

func TestResolveRejectsDirectoryCandidate(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "outflow.yaml"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := Resolve(Options{CWD: dir, Tool: "outflow"})
	assertConfigError(t, err, filepath.Join(dir, "outflow.yaml"))
	if errors.Is(err, ErrNotFound) {
		t.Fatalf("directory error was treated as not found: %v", err)
	}
}

func TestResolveRejectsMalformedDedicatedStructure(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "outflow.yaml", "version: 1\nversion: 2\n")
	_, err := Resolve(Options{CWD: dir, Tool: "outflow"})
	assertConfigError(t, err, filepath.Join(dir, "outflow.yaml"))
	if !strings.Contains(err.Error(), "duplicate key") {
		t.Fatalf("error = %v", err)
	}
}

func TestResolveRejectsInvalidSecondDocument(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "outflow.yaml", "version: 1\n---\n[\n")
	_, err := Resolve(Options{CWD: dir, Tool: "outflow"})
	assertConfigError(t, err, filepath.Join(dir, "outflow.yaml"))
}

func TestLoadExplicitPathOverridesDiscovery(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "outflow.yaml", "version: 1\nname: discovered\n")
	path := filepath.Join(dir, "other.yaml")
	writeConfig(t, dir, "other.yaml", "version: 2\nname: explicit\n")

	got, err := Load[sample](Options{CWD: dir, Path: path, Tool: "outflow"}, valid)
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "explicit" {
		t.Fatalf("got %#v", got)
	}
}

func TestLoadExplicitPathMissingIsNotFound(t *testing.T) {
	_, err := Load[sample](Options{Path: "/missing/outflow.yaml", Tool: "outflow"}, valid)
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("error = %v", err)
	}
}

func TestLoadNotFound(t *testing.T) {
	_, err := Load[sample](Options{CWD: t.TempDir(), Tool: "outflow"}, valid)
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("error = %v", err)
	}
}

func TestResolveSectionIsToolSection(t *testing.T) {
	dir := t.TempDir()
	dedicated := []byte("version: 1\nname: dedicated\n")
	writeConfig(t, dir, "outflow.yaml", string(dedicated))
	source, err := Resolve(Options{CWD: dir, Tool: "outflow"})
	if err != nil {
		t.Fatal(err)
	}
	if string(source.Section) != string(dedicated) {
		t.Fatalf("dedicated section = %q", source.Section)
	}

	if err := os.Remove(filepath.Join(dir, "outflow.yaml")); err != nil {
		t.Fatal(err)
	}
	writeConfig(t, dir, "outelier.yaml", "outflow:\n  version: 2\n  name: unified\noutrelease:\n  version: 9\n")
	source, err = Resolve(Options{CWD: dir, Tool: "outflow"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(source.Section), "name: unified") || strings.Contains(string(source.Section), "outrelease") {
		t.Fatalf("unified section = %q", source.Section)
	}
}

func TestLoadDoesNotSearchParents(t *testing.T) {
	parent := t.TempDir()
	child := filepath.Join(parent, "child")
	if err := os.Mkdir(child, 0o755); err != nil {
		t.Fatal(err)
	}
	writeConfig(t, parent, "outflow.yaml", "version: 1\n")
	_, err := Load[sample](Options{CWD: child, Tool: "outflow"}, valid)
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("error = %v", err)
	}
}

func TestLoadExplicitUnifiedAlwaysSelectsSection(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"outelier.yaml", "out.yaml"} {
		writeConfig(t, dir, name, "outflow:\n  version: 1\n  name: selected\noutrelease:\n  version: 2\n")
		got, err := Load[sample](Options{Path: filepath.Join(dir, name), Tool: "outflow"}, valid)
		if err != nil {
			t.Fatal(err)
		}
		if got.Name != "selected" {
			t.Fatalf("%s: got %#v", name, got)
		}
	}
	writeConfig(t, dir, "outflow.yaml", "version: 3\nname: dedicated\n")
	got, err := Load[sample](Options{Path: filepath.Join(dir, "outflow.yaml"), Tool: "outflow"}, valid)
	if err != nil || got.Name != "dedicated" {
		t.Fatalf("dedicated: %#v, %v", got, err)
	}
}

func TestLoadRejectsDuplicateUnifiedKey(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "outelier.yaml", "outflow:\n  version: 1\noutflow:\n  version: 2\n")
	_, err := Load[sample](Options{CWD: dir, Tool: "outflow"}, valid)
	assertConfigError(t, err, filepath.Join(dir, "outelier.yaml"))
	if !strings.Contains(err.Error(), "duplicate key") {
		t.Fatalf("error = %v", err)
	}
}

func TestLoadRejectsWrongUnifiedShape(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "outelier.yaml", "- outflow\n")
	_, err := Load[sample](Options{CWD: dir, Tool: "outflow"}, valid)
	assertConfigError(t, err, filepath.Join(dir, "outelier.yaml"))
	if !strings.Contains(err.Error(), "invalid configuration") {
		t.Fatalf("error = %v", err)
	}
}

func TestLoadRejectsExtraUnifiedDocument(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "outelier.yaml", "outflow:\n  version: 1\n---\noutflow:\n  version: 2\n")
	_, err := Load[sample](Options{CWD: dir, Tool: "outflow"}, valid)
	assertConfigError(t, err, filepath.Join(dir, "outelier.yaml"))
}

func TestLoadReportsUnifiedMarshalFailure(t *testing.T) {
	original := marshalYAML
	marshalYAML = func(any, ...yaml.Option) ([]byte, error) { return nil, errors.New("serialization failed") }
	t.Cleanup(func() { marshalYAML = original })
	dir := t.TempDir()
	writeConfig(t, dir, "outelier.yaml", "outflow:\n  version: 1\n")
	_, err := Load[sample](Options{CWD: dir, Tool: "outflow"}, valid)
	assertConfigError(t, err, filepath.Join(dir, "outelier.yaml"))
	if !strings.Contains(err.Error(), "invalid configuration") || strings.Contains(err.Error(), "serialization failed") {
		t.Fatalf("error = %v", err)
	}
}

func TestLoadRejectsNullUnifiedSection(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "outelier.yaml", "outflow: null\n")
	_, err := Load[sample](Options{CWD: dir, Tool: "outflow"}, valid)
	assertConfigError(t, err, filepath.Join(dir, "outelier.yaml"))
}

func TestLoadExplicitUnifiedMissingSectionIsNotFound(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "outelier.yaml")
	writeConfig(t, dir, "outelier.yaml", "outrelease:\n  version: 1\n")
	_, err := Load[sample](Options{Path: path, Tool: "outflow"}, valid)
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("error = %v", err)
	}
}

func TestLoadRejectsUnknownFieldInSelectedUnifiedSection(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "outelier.yaml", "outflow:\n  version: 1\n  untrusted-secret-field: true\n")
	_, err := Load[sample](Options{CWD: dir, Tool: "outflow"}, valid)
	assertConfigError(t, err, filepath.Join(dir, "outelier.yaml"))
	if !strings.Contains(err.Error(), "unknown field") || strings.Contains(err.Error(), "untrusted-secret-field") {
		t.Fatalf("error = %v", err)
	}
}

func TestLoadIgnoresUnknownFieldsInOtherUnifiedSections(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "outelier.yaml", "outflow:\n  version: 1\n  name: selected\noutrelease:\n  unknown: true\n")
	got, err := Load[sample](Options{CWD: dir, Tool: "outflow"}, valid)
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "selected" || got.Version != 1 {
		t.Fatalf("got %#v", got)
	}
}

func TestLoadRejectsNonMappingDedicatedRoot(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "outflow.yaml", "- version: 1\n")
	_, err := Load[sample](Options{CWD: dir, Tool: "outflow"}, valid)
	assertConfigError(t, err, filepath.Join(dir, "outflow.yaml"))
	if !strings.Contains(err.Error(), "invalid configuration") {
		t.Fatalf("error = %v", err)
	}
}

type aliasPair struct {
	Version int    `yaml:"version"`
	Name    string `yaml:"name"`
	Copy    string `yaml:"copy"`
}

func TestLoadDedicatedAliasAndMerge(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "outflow.yaml", "version: 4\nname: &value dedicated-alias\ncopy: *value\n")
	got, err := Load[aliasPair](Options{CWD: dir, Tool: "outflow"}, func(aliasPair) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	if got.Version != 4 || got.Name != "dedicated-alias" || got.Copy != "dedicated-alias" {
		t.Fatalf("got %#v", got)
	}

	writeConfig(t, dir, "outflow.yaml", "<<: &base\n  version: 6\n  name: dedicated-merge\n")
	merged, err := Load[sample](Options{CWD: dir, Tool: "outflow"}, valid)
	if err != nil {
		t.Fatal(err)
	}
	if merged.Version != 6 || merged.Name != "dedicated-merge" {
		t.Fatalf("merged %#v", merged)
	}
}

func TestLoadUnifiedPreservesInternalAliases(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "outelier.yaml", "outflow:\n  version: 4\n  name: &value selected-alias\n  copy: *value\n")
	got, err := Load[aliasPair](Options{CWD: dir, Tool: "outflow"}, func(aliasPair) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	if got.Version != 4 || got.Name != "selected-alias" || got.Copy != "selected-alias" {
		t.Fatalf("got %#v", got)
	}

	writeConfig(t, dir, "outelier.yaml", "outflow:\n  <<: &base\n    version: 5\n    name: internal-merge\n")
	merged, err := Load[sample](Options{CWD: dir, Tool: "outflow"}, valid)
	if err != nil {
		t.Fatal(err)
	}
	if merged.Version != 5 || merged.Name != "internal-merge" {
		t.Fatalf("merged %#v", merged)
	}
}

func TestLoadRejectsCyclicUnifiedAlias(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "outelier.yaml", "outflow:\n  version: 1\n  name: &self\n    back: *self\n")
	_, err := Load[sample](Options{CWD: dir, Tool: "outflow"}, valid)
	assertConfigError(t, err, filepath.Join(dir, "outelier.yaml"))
	if !strings.Contains(err.Error(), "invalid configuration") {
		t.Fatalf("error = %v", err)
	}
}

func TestLoadRejectsDuplicateComplexUnifiedKey(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "outelier.yaml", "outflow:\n  version: 1\n  name: selected\nother:\n  ? [a, b]\n  : one\n  ? [a, b]\n  : two\n")
	_, err := Load[sample](Options{CWD: dir, Tool: "outflow"}, valid)
	assertConfigError(t, err, filepath.Join(dir, "outelier.yaml"))
	if !strings.Contains(err.Error(), "duplicate key") {
		t.Fatalf("error = %v", err)
	}
}

func TestRejectDuplicateKeysAliasEdgeCases(t *testing.T) {
	value := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "value"}
	unresolved := &yaml.Node{Kind: yaml.AliasNode}
	cycleA := &yaml.Node{Kind: yaml.AliasNode}
	cycleB := &yaml.Node{Kind: yaml.AliasNode}
	cycleA.Alias = cycleB
	cycleB.Alias = cycleA
	for _, key := range []*yaml.Node{unresolved, cycleA} {
		node := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{key, value}}
		if err := rejectDuplicateKeys(node); err != nil {
			t.Fatalf("key error = %v", err)
		}
	}
	nilKey := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{nil, value, nil, value}}
	if err := rejectDuplicateKeys(nilKey); err == nil || !strings.Contains(err.Error(), "duplicate key") {
		t.Fatalf("nil duplicate key error = %v", err)
	}
}

func TestLoadUnifiedIgnoresAliasAnchorNameForSelection(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "outelier.yaml", "placeholder: &outflow wrong\n*outflow: &wrong\n  version: 9\n  name: wrong\noutflow:\n  version: 1\n  name: selected\n")
	got, err := Load[sample](Options{CWD: dir, Tool: "outflow"}, valid)
	if err != nil {
		t.Fatal(err)
	}
	if got.Version != 1 || got.Name != "selected" {
		t.Fatalf("got %#v", got)
	}
}

func TestLoadUnifiedAcceptsAliasToMappingSection(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "outelier.yaml", "defaults: &defaults\n  version: 2\n  name: aliased\noutflow: *defaults\n")
	got, err := Load[sample](Options{CWD: dir, Tool: "outflow"}, valid)
	if err != nil {
		t.Fatal(err)
	}
	if got.Version != 2 || got.Name != "aliased" {
		t.Fatalf("got %#v", got)
	}
}

func TestLoadUnifiedResolvesExternalAnchors(t *testing.T) {
	for _, tc := range []struct {
		name     string
		contents string
		version  int
		wantName string
	}{
		{
			name:     "scalar alias",
			contents: "shared: &shared shared-name\noutflow:\n  version: 3\n  name: *shared\n",
			version:  3,
			wantName: "shared-name",
		},
		{
			name:     "merge alias",
			contents: "base: &base\n  version: 4\n  name: external-merge\noutflow:\n  <<: *base\n",
			version:  4,
			wantName: "external-merge",
		},
		{
			name:     "repeated alias with nested anchor",
			contents: "base: &base\n  version: 5\n  name: &name repeated\n  copy: *name\noutflow:\n  a: *base\n  b: *base\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeConfig(t, dir, "outelier.yaml", tc.contents)
			if tc.name == "repeated alias with nested anchor" {
				source, err := Resolve(Options{CWD: dir, Tool: "outflow"})
				if err != nil {
					t.Fatal(err)
				}
				if !strings.Contains(string(source.Section), "&name repeated") || strings.Count(string(source.Section), "*name") != 2 {
					t.Fatalf("section = %q", source.Section)
				}
				return
			}
			got, err := Load[sample](Options{CWD: dir, Tool: "outflow"}, valid)
			if err != nil {
				t.Fatal(err)
			}
			if got.Version != tc.version || got.Name != tc.wantName {
				t.Fatalf("got %#v", got)
			}
		})
	}
}

func TestLoadUnifiedSelectsSectionFromTopLevelMerge(t *testing.T) {
	for _, tc := range []struct {
		name     string
		contents string
		version  int
		wantName string
	}{
		{
			name:     "merged only",
			contents: "defaults: &defaults\n  outflow:\n    version: 5\n    name: top-level-merge\n<<: *defaults\n",
			version:  5,
			wantName: "top-level-merge",
		},
		{
			name:     "explicit override",
			contents: "defaults: &defaults\n  outflow:\n    version: 5\n    name: merged\noutflow:\n  version: 6\n  name: explicit\n<<: *defaults\n",
			version:  6,
			wantName: "explicit",
		},
		{
			name:     "sequence precedence",
			contents: "first: &first\n  outflow:\n    version: 7\n    name: first\nsecond: &second\n  outflow:\n    version: 8\n    name: second\n<<: [*first, *second]\n",
			version:  7,
			wantName: "first",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeConfig(t, dir, "outelier.yaml", tc.contents)
			got, err := Load[sample](Options{CWD: dir, Tool: "outflow"}, valid)
			if err != nil {
				t.Fatal(err)
			}
			if got.Version != tc.version || got.Name != tc.wantName {
				t.Fatalf("got %#v", got)
			}
		})
	}
}

func TestLoadAcceptsDistinctComplexAndTypedScalarKeys(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "outelier.yaml", "outflow:\n  version: 1\n  name: selected\nother:\n  ? [a, b]\n  : one\n  ? [c, d]\n  : two\n  ? {x: 1}\n  : three\n  ? {y: 2}\n  : four\n  1: int-key\n  \"1\": string-key\n  true: bool-key\n  \"true\": string-bool-key\n")
	got, err := Load[sample](Options{CWD: dir, Tool: "outflow"}, valid)
	if err != nil {
		t.Fatal(err)
	}
	if got.Version != 1 || got.Name != "selected" {
		t.Fatalf("got %#v", got)
	}
}

func TestLoadRejectsCanonicalDuplicateScalarKeys(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "outelier.yaml", "outflow:\n  version: 1\nother:\n  0x1: hex\n  1: decimal\n")
	_, err := Load[sample](Options{CWD: dir, Tool: "outflow"}, valid)
	assertConfigError(t, err, filepath.Join(dir, "outelier.yaml"))
	if !strings.Contains(err.Error(), "duplicate key") {
		t.Fatalf("error = %v", err)
	}
}

func TestLoadRejectsCyclicTopLevelMerge(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "outelier.yaml", "&self\n<<: *self\n")
	_, err := Load[sample](Options{CWD: dir, Tool: "outflow"}, valid)
	assertConfigError(t, err, filepath.Join(dir, "outelier.yaml"))
	if !strings.Contains(err.Error(), "invalid configuration") {
		t.Fatalf("error = %v", err)
	}
}

func TestSelectUnifiedSectionBranches(t *testing.T) {
	str := func(value string) *yaml.Node {
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value}
	}
	unresolved := &yaml.Node{Kind: yaml.AliasNode}
	for _, tc := range []struct {
		name      string
		effective *yaml.Node
	}{
		{
			name:      "key alias error",
			effective: &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{unresolved, str("x")}},
		},
		{
			name:      "value alias error",
			effective: &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{str("outflow"), unresolved}},
		},
		{
			name:      "non-mapping section",
			effective: &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{str("outflow"), str("not-a-mapping")}},
		},
		{
			name:      "non-map tagged section",
			effective: &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{str("outflow"), {Kind: yaml.MappingNode, Tag: "!!str"}}},
		},
		{
			name: "clone error",
			effective: &yaml.Node{
				Kind: yaml.MappingNode,
				Tag:  "!!map",
				Content: []*yaml.Node{str("outflow"), {
					Kind:    yaml.MappingNode,
					Tag:     "!!map",
					Content: []*yaml.Node{nil},
				}},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := selectUnifiedSection(tc.effective, "outflow")
			if err == nil || !strings.Contains(err.Error(), "invalid configuration") {
				t.Fatalf("error = %v", err)
			}
		})
	}

	effective := &yaml.Node{
		Kind: yaml.MappingNode,
		Tag:  "!!map",
		Content: []*yaml.Node{
			&yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}, str("sequence"),
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: "1"}, str("int"),
			str("other"), str("other-value"),
			str("outflow"), &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{str("version"), &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: "1"}}},
		},
	}
	section, err := selectUnifiedSection(effective, "outflow")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(section), "version: 1") {
		t.Fatalf("section = %q", section)
	}
	if _, err := selectUnifiedSection(&yaml.Node{
		Kind:    yaml.MappingNode,
		Tag:     "!!map",
		Content: []*yaml.Node{str("other"), str("value")},
	}, "outflow"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing section error = %v", err)
	}
}

func TestResolveAliasAndIsMergeKeyBranches(t *testing.T) {
	if _, err := resolveAlias(nil); err == nil {
		t.Fatal("nil alias accepted")
	}
	unresolved := &yaml.Node{Kind: yaml.AliasNode}
	if _, err := resolveAlias(unresolved); err == nil {
		t.Fatal("unresolved alias accepted")
	}
	cycleA := &yaml.Node{Kind: yaml.AliasNode}
	cycleB := &yaml.Node{Kind: yaml.AliasNode}
	cycleA.Alias = cycleB
	cycleB.Alias = cycleA
	if _, err := resolveAlias(cycleA); err == nil {
		t.Fatal("cyclic alias accepted")
	}
	target := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "value"}
	alias := &yaml.Node{Kind: yaml.AliasNode, Alias: &yaml.Node{Kind: yaml.AliasNode, Alias: target}}
	resolved, err := resolveAlias(alias)
	if err != nil || resolved != target {
		t.Fatalf("resolved=%#v err=%v", resolved, err)
	}

	for _, tc := range []struct {
		name string
		node *yaml.Node
		want bool
	}{
		{name: "nil", node: nil, want: false},
		{name: "sequence", node: &yaml.Node{Kind: yaml.SequenceNode}, want: false},
		{name: "merge tag", node: &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!merge", Value: "<<"}, want: true},
		{name: "plain merge", node: &yaml.Node{Kind: yaml.ScalarNode, Value: "<<"}, want: true},
		{name: "quoted merge", node: &yaml.Node{Kind: yaml.ScalarNode, Value: "<<", Style: yaml.SingleQuotedStyle}, want: false},
		{name: "string tag", node: &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "<<"}, want: false},
		{name: "other key", node: &yaml.Node{Kind: yaml.ScalarNode, Value: "name"}, want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := isMergeKey(tc.node); got != tc.want {
				t.Fatalf("isMergeKey = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestEffectiveMappingErrorBranches(t *testing.T) {
	str := func(value string) *yaml.Node {
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value}
	}
	merge := func() *yaml.Node {
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!merge", Value: "<<"}
	}
	unresolved := &yaml.Node{Kind: yaml.AliasNode}
	for _, tc := range []struct {
		name string
		node *yaml.Node
	}{
		{name: "alias error", node: unresolved},
		{name: "non-mapping", node: str("value")},
		{
			name: "key alias error",
			node: &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{unresolved, str("value")}},
		},
		{
			name: "directive alias error",
			node: &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{merge(), unresolved}},
		},
		{
			name: "merge source error",
			node: &yaml.Node{
				Kind: yaml.MappingNode,
				Tag:  "!!map",
				Content: []*yaml.Node{
					merge(),
					&yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{unresolved, str("value")}},
				},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := effectiveMapping(tc.node)
			if err == nil || !strings.Contains(err.Error(), "invalid configuration") {
				t.Fatalf("error = %v", err)
			}
		})
	}

	cycle := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	cycle.Content = []*yaml.Node{merge(), &yaml.Node{Kind: yaml.AliasNode, Alias: cycle}}
	if _, err := effectiveMapping(cycle); err == nil || !strings.Contains(err.Error(), "invalid configuration") {
		t.Fatalf("cyclic merge error = %v", err)
	}

	original := mergeMappings
	mergeMappings = func(yaml.MergeKeyInput) (*yaml.Node, error) {
		return nil, errors.New("merge failed")
	}
	t.Cleanup(func() { mergeMappings = original })
	merged, err := effectiveMapping(&yaml.Node{
		Kind: yaml.MappingNode,
		Tag:  "!!map",
		Content: []*yaml.Node{
			merge(),
			&yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"},
		},
	})
	if merged != nil || err == nil || !strings.Contains(err.Error(), "invalid configuration") {
		t.Fatalf("merged=%#v error=%v", merged, err)
	}
}

func TestSectionCopyAndDuplicateHelperBranches(t *testing.T) {
	str := func(value string) *yaml.Node {
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value}
	}
	if _, err := selfContainedSection(nil); err == nil {
		t.Fatal("nil section accepted")
	}
	unresolved := &yaml.Node{Kind: yaml.AliasNode}
	if _, err := selfContainedSection(&yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{unresolved, str("value")}}); err == nil || !strings.Contains(err.Error(), "invalid configuration") {
		t.Fatalf("alias error = %v", err)
	}
	if _, err := detachedNode(unresolved); err == nil || !strings.Contains(err.Error(), "invalid configuration") {
		t.Fatalf("detached alias error = %v", err)
	}
	if _, err := selfContainedSection(&yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{nil}}); err == nil || !strings.Contains(err.Error(), "invalid configuration") {
		t.Fatalf("child error = %v", err)
	}

	alias := &yaml.Node{Kind: yaml.AliasNode}
	child := str("child")
	owned, err := boundedOwnedNodes(&yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Content: []*yaml.Node{nil, alias, child, child}}, newWorkBudget())
	if err != nil {
		t.Fatal(err)
	}
	if len(owned) != 2 || !owned[child] {
		t.Fatalf("owned = %v", owned)
	}

	if err := rejectDuplicateKeys(nil); err != nil {
		t.Fatalf("nil duplicate scan error = %v", err)
	}
	if err := rejectDuplicateKeys(str("value")); err != nil {
		t.Fatalf("scalar duplicate scan error = %v", err)
	}
}

func TestKeyIdentityAndScalarIdentityBranches(t *testing.T) {
	identityOf := func(node *yaml.Node) string {
		t.Helper()
		identity, err := keyIdentity(node, newWorkBudget())
		if err != nil {
			t.Fatal(err)
		}
		return identity
	}
	cycle := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	cycle.Content = []*yaml.Node{cycle, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "value"}}
	if identity := identityOf(cycle); !strings.Contains(identity, "cycle:") {
		t.Fatalf("cycle identity = %q", identity)
	}
	if identity := identityOf(&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!merge", Value: "<<"}); !strings.Contains(identity, "merge:<<") {
		t.Fatalf("merge identity = %q", identity)
	}
	if identity := identityOf(&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!null", Value: "null"}); !strings.Contains(identity, "null") {
		t.Fatalf("null identity = %q", identity)
	}
	if identity := identityOf(&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!timestamp", Value: "2020-01-02T03:04:05Z"}); !strings.Contains(identity, "time:") {
		t.Fatalf("timestamp identity = %q", identity)
	}
	if identity := identityOf(&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: "not-an-int"}); !strings.Contains(identity, "raw:not-an-int") {
		t.Fatalf("raw identity = %q", identity)
	}
	if identity := identityOf(&yaml.Node{Kind: yaml.DocumentNode, Value: "document"}); identity == "" {
		t.Fatal("default identity empty")
	}

	left := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "a"}, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: "1"},
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "b"}, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: "2"},
	}}
	right := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "b"}, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: "2"},
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "a"}, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: "1"},
	}}
	if identityOf(left) != identityOf(right) {
		t.Fatalf("mapping order changed identity: %q != %q", identityOf(left), identityOf(right))
	}
}

type anchoredRoundTrip struct {
	Name   string            `yaml:"name"`
	Nested map[string]string `yaml:"nested"`
	Copy   string            `yaml:"copy"`
}

func TestLoadUnifiedRenamesConflictingInlinedAnchors(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "outelier.yaml", "base: &base\n  value: &dup external\noutflow:\n  name: &dup internal\n  nested: *base\n  copy: *dup\n")
	got, err := Load[anchoredRoundTrip](Options{CWD: dir, Tool: "outflow"}, func(anchoredRoundTrip) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "internal" || got.Nested["value"] != "external" || got.Copy != "internal" {
		t.Fatalf("got %#v", got)
	}
}

func sharedAliasChain(depth int) *yaml.Node {
	current := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "leaf", Anchor: "anchor0"}
	for i := 1; i <= depth; i++ {
		current = &yaml.Node{
			Kind:   yaml.SequenceNode,
			Tag:    "!!seq",
			Anchor: "anchor" + strconv.Itoa(i),
			Content: []*yaml.Node{
				{Kind: yaml.AliasNode, Value: current.Anchor, Alias: current},
				{Kind: yaml.AliasNode, Value: current.Anchor, Alias: current},
			},
		}
	}
	return current
}

func sharedMergeChain(depth int) *yaml.Node {
	current := &yaml.Node{
		Kind:   yaml.MappingNode,
		Tag:    "!!map",
		Anchor: "mapping0",
		Content: []*yaml.Node{
			{Kind: yaml.ScalarNode, Tag: "!!str", Value: "version"},
			{Kind: yaml.ScalarNode, Tag: "!!int", Value: "1"},
		},
	}
	for i := 1; i <= depth; i++ {
		current = &yaml.Node{
			Kind:   yaml.MappingNode,
			Tag:    "!!map",
			Anchor: "mapping" + strconv.Itoa(i),
			Content: []*yaml.Node{
				{Kind: yaml.ScalarNode, Tag: "!!merge", Value: "<<"},
				{Kind: yaml.SequenceNode, Tag: "!!seq", Content: []*yaml.Node{
					{Kind: yaml.AliasNode, Value: current.Anchor, Alias: current},
					{Kind: yaml.AliasNode, Value: current.Anchor, Alias: current},
				}},
			},
		}
	}
	return current
}

func assertRedactedBudgetError(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		t.Fatal("expected invalid configuration error")
	}
	if err.Error() != "invalid configuration" {
		t.Fatalf("error = %q", err.Error())
	}
}

func exceedBudgetDepth() int {
	depth := 0
	for expansions := 1; expansions <= resolveWorkLimit; expansions *= 2 {
		depth++
	}
	return depth
}

func TestBoundedDeepSharedAliasGraphsFailClosed(t *testing.T) {
	depth := exceedBudgetDepth()
	t.Run("effective mapping", func(t *testing.T) {
		merged, err := effectiveMapping(sharedMergeChain(depth))
		assertRedactedBudgetError(t, err)
		if merged != nil {
			t.Fatalf("merged = %#v", merged)
		}
	})
	t.Run("detached node", func(t *testing.T) {
		copied, err := detachedNode(sharedAliasChain(depth))
		assertRedactedBudgetError(t, err)
		if copied != nil {
			t.Fatalf("copied = %#v", copied)
		}
	})
	t.Run("key identity", func(t *testing.T) {
		mapping := &yaml.Node{
			Kind: yaml.MappingNode,
			Tag:  "!!map",
			Content: []*yaml.Node{
				sharedAliasChain(depth),
				{Kind: yaml.ScalarNode, Tag: "!!str", Value: "value"},
			},
		}
		err := rejectDuplicateKeys(mapping)
		assertRedactedBudgetError(t, err)
	})
}

func TestLoadUnifiedRenamesReservedAnchorCollisions(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "outelier.yaml", "outflow:\n  a: &dup one\n  b: &dup two\n  c: &dup_2 three\n  d: *dup\n")
	got, err := Load[map[string]string](Options{CWD: dir, Tool: "outflow"}, func(map[string]string) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	if got["a"] != "one" || got["b"] != "two" || got["c"] != "three" || got["d"] != "two" {
		t.Fatalf("got %#v", got)
	}
}

func TestBoundedHelpersRejectOverflowBranches(t *testing.T) {
	if err := renameAnchors(nil, newWorkBudget()); err == nil || !strings.Contains(err.Error(), "invalid configuration") {
		t.Fatalf("nil anchor rename error = %v", err)
	}
	var nilBudget *workBudget
	assertRedactedBudgetError(t, nilBudget.spend())
	exhausted := &workBudget{}
	assertRedactedBudgetError(t, exhausted.spend())
	scalar := func(value string) *yaml.Node {
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value}
	}
	mergeKey := func() *yaml.Node {
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!merge", Value: "<<"}
	}
	pairMapping := func() *yaml.Node {
		return &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{
			scalar("key"), scalar("value"),
		}}
	}
	if _, err := boundedOwnedNodes(scalar("value"), exhausted); err == nil {
		t.Fatal("owned-node budget accepted")
	} else {
		assertRedactedBudgetError(t, err)
	}
	if _, err := detachedNodeActive(scalar("value"), exhausted); err == nil {
		t.Fatal("detached budget accepted")
	} else {
		assertRedactedBudgetError(t, err)
	}
	if err := renameAnchors(scalar("value"), exhausted); err == nil {
		t.Fatal("anchor rename budget accepted")
	} else {
		assertRedactedBudgetError(t, err)
	}
	if _, err := keyIdentity(pairMapping(), &workBudget{remaining: 1}); err == nil {
		t.Fatal("mapping key identity budget accepted")
	} else {
		assertRedactedBudgetError(t, err)
	}
	if _, err := keyIdentity(pairMapping(), &workBudget{remaining: 2}); err == nil {
		t.Fatal("mapping value identity budget accepted")
	} else {
		assertRedactedBudgetError(t, err)
	}
	sequence := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Content: []*yaml.Node{
		scalar("first"), scalar("second"),
	}}
	if _, err := keyIdentity(sequence, &workBudget{remaining: 2}); err == nil {
		t.Fatal("sequence identity budget accepted")
	} else {
		assertRedactedBudgetError(t, err)
	}
	child := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "value", Anchor: "dup"}
	unchanged := &yaml.Node{Kind: yaml.AliasNode, Value: "missing", Alias: &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str"}}
	if err := renameAnchors(&yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Content: []*yaml.Node{
		nil,
		child,
		child,
		{Kind: yaml.AliasNode, Value: "dup", Alias: child},
		unchanged,
	}}, newWorkBudget()); err != nil {
		t.Fatal(err)
	}
	if unchanged.Value != "missing" {
		t.Fatalf("unchanged alias = %q", unchanged.Value)
	}
	if _, err := selfContainedSectionWithBudgets(scalar("value"), exhausted, newWorkBudget(), newWorkBudget()); err == nil {
		t.Fatal("section normalize budget accepted")
	} else {
		assertRedactedBudgetError(t, err)
	}
	if _, err := selfContainedSectionWithBudgets(scalar("value"), newWorkBudget(), exhausted, newWorkBudget()); err == nil {
		t.Fatal("section scan budget accepted")
	} else {
		assertRedactedBudgetError(t, err)
	}
	if _, err := selfContainedSectionWithBudgets(pairMapping(), newWorkBudget(), newWorkBudget(), exhausted); err == nil {
		t.Fatal("section rename budget accepted")
	} else {
		assertRedactedBudgetError(t, err)
	}
	if _, err := effectiveMappingActive(pairMapping(), make(map[*yaml.Node]bool), &workBudget{remaining: 1}); err == nil {
		t.Fatal("effective mapping pair budget accepted")
	} else {
		assertRedactedBudgetError(t, err)
	}
	mergeTarget := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{
		mergeKey(), pairMapping(),
	}}
	if _, err := effectiveMappingActive(mergeTarget, make(map[*yaml.Node]bool), &workBudget{remaining: 4}); err == nil {
		t.Fatal("merge key callback budget accepted")
	} else {
		assertRedactedBudgetError(t, err)
	}
	if err := rejectDuplicateKeysActive(pairMapping(), &workBudget{remaining: 1}); err == nil {
		t.Fatal("duplicate pair budget accepted")
	} else {
		assertRedactedBudgetError(t, err)
	}
	if err := rejectDuplicateKeysActive(&yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Content: []*yaml.Node{
		scalar("item"),
	}}, &workBudget{remaining: 1}); err == nil {
		t.Fatal("duplicate child scan budget accepted")
	} else {
		assertRedactedBudgetError(t, err)
	}
	if _, err := normalizeMergeAliases(scalar("value"), exhausted); err == nil {
		t.Fatal("normalize budget accepted")
	} else {
		assertRedactedBudgetError(t, err)
	}
	if _, err := normalizeMergeAliases(pairMapping(), &workBudget{remaining: 1}); err == nil {
		t.Fatal("normalize pair budget accepted")
	} else {
		assertRedactedBudgetError(t, err)
	}
	unresolved := &yaml.Node{Kind: yaml.AliasNode}
	unresolvedMapping := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{unresolved, scalar("value")}}
	if _, err := normalizeMergeAliases(unresolvedMapping, newWorkBudget()); err == nil || !strings.Contains(err.Error(), "invalid configuration") {
		t.Fatalf("normalize unresolved key error = %v", err)
	}
	unresolvedMerge := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{
		mergeKey(), unresolved,
	}}
	if _, err := normalizeMergeAliases(unresolvedMerge, newWorkBudget()); err == nil || !strings.Contains(err.Error(), "invalid configuration") {
		t.Fatalf("normalize unresolved merge error = %v", err)
	}
	unaligned := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{
		mergeKey(), nil,
	}}
	if changed, err := normalizeMergeAliases(unaligned, newWorkBudget()); err != nil || changed {
		t.Fatalf("normalize nil merge value changed=%v err=%v", changed, err)
	}
	mappingAlias := &yaml.Node{Kind: yaml.AliasNode, Value: "mapping", Alias: pairMapping()}
	mappingMerge := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{
		mergeKey(), mappingAlias,
	}}
	if changed, err := normalizeMergeAliases(mappingMerge, newWorkBudget()); err != nil || changed {
		t.Fatalf("normalize mapping alias changed=%v err=%v", changed, err)
	}
	seqTarget := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
	seqAlias := &yaml.Node{Kind: yaml.AliasNode, Value: "seq", Alias: seqTarget}
	seqMerge := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{
		mergeKey(), seqAlias,
	}}
	if _, err := normalizeMergeAliases(seqMerge, &workBudget{remaining: 2}); err == nil {
		t.Fatal("normalize replacement budget accepted")
	} else {
		assertRedactedBudgetError(t, err)
	}
	sharedAlias := &yaml.Node{Kind: yaml.AliasNode, Value: "missing", Alias: scalar("value")}
	if changed, err := normalizeMergeAliases(&yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Content: []*yaml.Node{
		nil,
		sharedAlias,
		sharedAlias,
	}}, newWorkBudget()); err != nil || changed {
		t.Fatalf("normalize alias traversal changed=%v err=%v", changed, err)
	}
}

type mergeSequenceEntry struct {
	Version int    `yaml:"version"`
	Name    string `yaml:"name"`
}

type mergeSequenceDocument struct {
	Defaults []mergeSequenceEntry `yaml:"defaults"`
	Version  int                  `yaml:"version"`
	Name     string               `yaml:"name"`
}

func TestUnifiedAndDedicatedAliasToSequenceMergeMatch(t *testing.T) {
	dedicated := []byte("defaults: &defaults\n  - version: 1\n    name: first\n  - version: 2\n    name: second\n<<: *defaults\n")
	unified := []byte("defaults: &defaults\n  - version: 1\n    name: first\n  - version: 2\n    name: second\noutflow:\n  <<: *defaults\n")
	validate := func(mergeSequenceDocument) error { return nil }
	section, err := unifiedSection(unified, "outflow")
	if err != nil {
		t.Fatalf("unified section error = %v", err)
	}
	dedicatedSectionBytes, err := dedicatedSection(dedicated)
	if err != nil {
		t.Fatalf("dedicated section error = %v", err)
	}
	fromUnified, unifiedErr := Decode[mergeSequenceDocument](section, validate)
	fromDedicated, dedicatedErr := Decode[mergeSequenceDocument](dedicatedSectionBytes, validate)
	if unifiedErr != nil || dedicatedErr != nil {
		t.Fatalf("unified error = %v, dedicated error = %v, section = %q", unifiedErr, dedicatedErr, dedicatedSectionBytes)
	}
	if fromUnified.Version != fromDedicated.Version || fromUnified.Name != fromDedicated.Name {
		t.Fatalf("unified = %#v, dedicated = %#v", fromUnified, fromDedicated)
	}
	if fromUnified.Version != 1 || fromUnified.Name != "first" || len(fromDedicated.Defaults) != 2 {
		t.Fatalf("unified = %#v, dedicated = %#v", fromUnified, fromDedicated)
	}
	if _, err := dedicatedSectionWithBudgets(dedicated, newWorkBudget(), exhaustedBudget()); err == nil {
		t.Fatal("dedicated rename budget accepted")
	} else {
		assertRedactedBudgetError(t, err)
	}
	if _, err := dedicatedSectionWithBudgets(dedicated, exhaustedBudget(), newWorkBudget()); err == nil {
		t.Fatal("dedicated normalize budget accepted")
	} else {
		assertRedactedBudgetError(t, err)
	}
}

func exhaustedBudget() *workBudget {
	return &workBudget{}
}

func TestUnifiedSelectedSectionInternalAliasToSequenceMerge(t *testing.T) {
	unified := []byte("outflow:\n  defaults: &defaults\n    - version: 1\n      name: first\n  <<: *defaults\n")
	dedicated := []byte("defaults: &defaults\n  - version: 1\n    name: first\n<<: *defaults\n")
	validate := func(mergeSequenceDocument) error { return nil }
	section, err := unifiedSection(unified, "outflow")
	if err != nil {
		t.Fatalf("unified section error = %v", err)
	}
	fromUnified, err := Decode[mergeSequenceDocument](section, validate)
	if err != nil {
		t.Fatalf("unified decode error = %v, section = %q", err, section)
	}
	dedicatedSectionBytes, err := dedicatedSection(dedicated)
	if err != nil {
		t.Fatalf("dedicated section error = %v", err)
	}
	fromDedicated, err := Decode[mergeSequenceDocument](dedicatedSectionBytes, validate)
	if err != nil {
		t.Fatalf("dedicated decode error = %v, section = %q", err, dedicatedSectionBytes)
	}
	if fromUnified.Version != 1 || fromUnified.Name != "first" || len(fromUnified.Defaults) != 1 || fromUnified.Defaults[0].Name != "first" {
		t.Fatalf("unified = %#v", fromUnified)
	}
	if fromUnified.Version != fromDedicated.Version || fromUnified.Name != fromDedicated.Name || len(fromUnified.Defaults) != len(fromDedicated.Defaults) {
		t.Fatalf("unified = %#v, dedicated = %#v", fromUnified, fromDedicated)
	}
}

func TestOrdinaryLargeMappingAccepted(t *testing.T) {
	var source strings.Builder
	for i := 0; i < 2500; i++ {
		source.WriteString("entry")
		source.WriteString(strconv.Itoa(i))
		source.WriteString(": value\n")
	}
	mapping, err := parseMappingDocument([]byte(source.String()))
	if err != nil {
		t.Fatal(err)
	}
	if len(mapping.Content) != 5000 {
		t.Fatalf("parsed entries = %d", len(mapping.Content)/2)
	}
	effective, err := effectiveMapping(mapping)
	if err != nil {
		t.Fatal(err)
	}
	if len(effective.Content) != 5000 {
		t.Fatalf("effective entries = %d", len(effective.Content)/2)
	}
	section, err := selfContainedSection(effective)
	if err != nil {
		t.Fatal(err)
	}
	if len(section.Content) != 5000 {
		t.Fatalf("section entries = %d", len(section.Content)/2)
	}
	decoded, err := Decode[map[string]string]([]byte(source.String()), func(map[string]string) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	if len(decoded) != 2500 {
		t.Fatalf("decoded entries = %d", len(decoded))
	}
}

func TestDedicatedSectionRedactsMarshalFailure(t *testing.T) {
	original := marshalYAML
	marshalYAML = func(any, ...yaml.Option) ([]byte, error) {
		return nil, errors.New("secret marshal failure")
	}
	t.Cleanup(func() { marshalYAML = original })
	_, err := dedicatedSection([]byte("defaults: &defaults\n  - version: 1\n<<: *defaults\n"))
	assertRedactedBudgetError(t, err)
}

func TestLoadRejectsEmptyAndCommentOnlyConfigForms(t *testing.T) {
	for _, tc := range []struct {
		name     string
		contents string
	}{
		{name: "empty", contents: ""},
		{name: "comment-only", contents: "# comment only\n"},
		{name: "empty-document", contents: "---\n"},
	} {
		t.Run(tc.name+"/dedicated", func(t *testing.T) {
			dir := t.TempDir()
			writeConfig(t, dir, "outflow.yaml", tc.contents)
			_, err := Load[sample](Options{CWD: dir, Tool: "outflow"}, valid)
			assertConfigError(t, err, filepath.Join(dir, "outflow.yaml"))
			if !strings.Contains(err.Error(), "invalid configuration") {
				t.Fatalf("error = %v", err)
			}
		})
		t.Run(tc.name+"/unified", func(t *testing.T) {
			dir := t.TempDir()
			writeConfig(t, dir, "outelier.yaml", tc.contents)
			writeConfig(t, dir, "out.yaml", "outflow:\n  version: 1\n")
			_, err := Load[sample](Options{CWD: dir, Tool: "outflow"}, valid)
			assertConfigError(t, err, filepath.Join(dir, "outelier.yaml"))
			if !strings.Contains(err.Error(), "invalid configuration") {
				t.Fatalf("error = %v", err)
			}
		})
	}
}

func TestUnifiedAndDedicatedAliasedMergeKeyMatch(t *testing.T) {
	for _, tc := range []struct {
		name      string
		dedicated string
		unified   string
		wantName  string
	}{
		{
			name:      "mapping merge value",
			dedicated: "mk: &mk <<\nbase: &base {version: 1, name: aliased}\n*mk: *base\n",
			unified:   "outflow:\n  mk: &mk <<\n  base: &base {version: 1, name: aliased}\n  *mk: *base\n",
			wantName:  "aliased",
		},
		{
			name:      "sequence merge value",
			dedicated: "mk: &mk <<\ndefaults: &defaults\n  - {version: 2, name: sequence}\n*mk: *defaults\n",
			unified:   "outflow:\n  mk: &mk <<\n  defaults: &defaults\n    - {version: 2, name: sequence}\n  *mk: *defaults\n",
			wantName:  "sequence",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			validate := func(map[string]any) error { return nil }
			section, err := unifiedSection([]byte(tc.unified), "outflow")
			if err != nil {
				t.Fatalf("unified section error = %v", err)
			}
			dedicatedBytes, err := dedicatedSection([]byte(tc.dedicated))
			if err != nil {
				t.Fatalf("dedicated section error = %v", err)
			}
			fromUnified, unifiedErr := Decode[map[string]any](section, validate)
			fromDedicated, dedicatedErr := Decode[map[string]any](dedicatedBytes, validate)
			if unifiedErr != nil || dedicatedErr != nil {
				t.Fatalf("unified error = %v, dedicated error = %v, section = %q", unifiedErr, dedicatedErr, dedicatedBytes)
			}
			if !reflect.DeepEqual(fromUnified, fromDedicated) {
				t.Fatalf("unified = %#v, dedicated = %#v", fromUnified, fromDedicated)
			}
			if fromUnified["version"] == nil || fromUnified["name"] != tc.wantName {
				t.Fatalf("unified = %#v", fromUnified)
			}
		})
	}
}

func TestLoadRejectsNonMapTaggedRootAndSection(t *testing.T) {
	for _, tc := range []struct {
		name     string
		file     string
		contents string
	}{
		{name: "dedicated root", file: "outflow.yaml", contents: "!!seq {version: 1}\n"},
		{name: "unified root", file: "outelier.yaml", contents: "!!seq {outflow: {version: 1}}\n"},
		{name: "unified section", file: "outelier.yaml", contents: "outflow: !!str {version: 1}\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeConfig(t, dir, tc.file, tc.contents)
			_, err := Load[sample](Options{CWD: dir, Tool: "outflow"}, valid)
			assertConfigError(t, err, filepath.Join(dir, tc.file))
			if !strings.Contains(err.Error(), "invalid configuration") {
				t.Fatalf("error = %v", err)
			}
		})
	}
	for _, tc := range []struct {
		name     string
		file     string
		contents string
		wantName string
	}{
		{name: "dedicated explicit map tag", file: "outflow.yaml", contents: "!!map {version: 1, name: dedicated-tag}\n", wantName: "dedicated-tag"},
		{name: "unified explicit map tag", file: "outelier.yaml", contents: "outflow: !!map {version: 2, name: unified-tag}\n", wantName: "unified-tag"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeConfig(t, dir, tc.file, tc.contents)
			got, err := Load[sample](Options{CWD: dir, Tool: "outflow"}, valid)
			if err != nil {
				t.Fatal(err)
			}
			if got.Name != tc.wantName {
				t.Fatalf("got %#v", got)
			}
		})
	}
}
