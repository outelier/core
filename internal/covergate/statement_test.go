package covergate

import (
	"strings"
	"testing"
)

func statementFixture() SourceSet {
	return SourceSet{
		Module: ModuleInfo{Root: "/module", Path: "example.com/fixture"},
		Sources: []SourceFile{
			{Path: "a/a.go", ImportPath: "example.com/fixture/a", Package: "a"},
			{Path: "b/b.go", ImportPath: "example.com/fixture/b", Package: "b"},
		},
		Packages: []PackageInfo{
			{ImportPath: "example.com/fixture/a", Package: "a", Dir: "a"},
			{ImportPath: "example.com/fixture/b", Package: "b", Dir: "b"},
		},
	}
}

func TestParseStatementProfileMergesCountsAndExcludesEmptyBlocks(t *testing.T) {
	profile := []byte(`mode: atomic
example.com/fixture/a/a.go:3.10,4.2 2 1
example.com/fixture/a/a.go:3.10,4.2 2 3
example.com/fixture/b/b.go:5.1,5.9 0 0
`)
	blocks, hits, err := ParseStatementProfile(profile, statementFixture())
	if err != nil {
		t.Fatalf("ParseStatementProfile: %v", err)
	}
	if len(blocks) != 1 {
		t.Fatalf("blocks = %v, want one non-empty block", blocks)
	}
	if got := blocks[0].ID(); got != "a/a.go:3.10,4.2" {
		t.Fatalf("block ID = %q", got)
	}
	if blocks[0].Statements != 2 {
		t.Fatalf("statements = %d, want 2", blocks[0].Statements)
	}
	if got := hits[blocks[0].ID()]; got != 4 {
		t.Fatalf("merged hits = %d, want 4", got)
	}
	if _, ok := hits["b/b.go:5.1,5.9"]; ok {
		t.Fatal("zero-statement block entered the statement denominator")
	}
}

func TestParseStatementProfileRejectsNonAtomicAndUnknownSources(t *testing.T) {
	cases := []struct {
		name    string
		profile string
		want    string
	}{
		{name: "non atomic", profile: "mode: set\nexample.com/fixture/a/a.go:3.1,3.2 1 1\n", want: "atomic"},
		{name: "unknown source", profile: "mode: atomic\nexample.com/fixture/nope/nope.go:3.1,3.2 1 1\n", want: "unknown"},
		{name: "malformed", profile: "mode: atomic\nnot a profile line\n", want: "malformed"},
		{name: "negative count", profile: "mode: atomic\nexample.com/fixture/a/a.go:3.1,3.2 1 -1\n", want: "negative"},
		{name: "statements mismatch", profile: "mode: atomic\nexample.com/fixture/a/a.go:3.1,3.2 1 1\nexample.com/fixture/a/a.go:3.1,3.2 2 1\n", want: "statements"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := ParseStatementProfile([]byte(tc.profile), statementFixture())
			if err == nil {
				t.Fatal("ParseStatementProfile accepted invalid input")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want substring %q", err, tc.want)
			}
		})
	}
}

func TestParseStatementProfileSupplementalFiltersForeignModules(t *testing.T) {
	profile := []byte(`mode: atomic
example.com/fixture/a/a.go:3.10,4.2 2 1
example.com/foreignfixture/x/x.go:7.1,7.2 3 9
`)
	blocks, hits, err := ParseStatementProfileSupplemental(profile, statementFixture())
	if err != nil {
		t.Fatalf("ParseStatementProfileSupplemental: %v", err)
	}
	if len(blocks) != 1 || blocks[0].ID() != "a/a.go:3.10,4.2" {
		t.Fatalf("supplemental denominator = %v, want only the target module block", blocks)
	}
	if len(hits) != 1 || hits["a/a.go:3.10,4.2"] != 1 {
		t.Fatalf("supplemental hits = %v, want only the target module hit", hits)
	}
}

func TestParseStatementProfileSupplementalIntersectsFrozenSources(t *testing.T) {
	profile := []byte(`mode: atomic
example.com/fixture/a/a.go:3.10,4.2 2 1
example.com/fixture/testdata/tool/main.go:7.1,7.2 3 9
example.com/fixture/a/extra.go:9.1,9.2 1 1
example.com/fixture/nope/nope.go:8.1,8.2 1 1
`)
	blocks, hits, err := ParseStatementProfileSupplemental(profile, statementFixture())
	if err != nil {
		t.Fatalf("ParseStatementProfileSupplemental: %v", err)
	}
	if len(blocks) != 1 || blocks[0].ID() != "a/a.go:3.10,4.2" {
		t.Fatalf("supplemental denominator = %v, want only the frozen source", blocks)
	}
	if len(hits) != 1 || hits["a/a.go:3.10,4.2"] != 1 {
		t.Fatalf("supplemental hits = %v, want only the frozen source hit", hits)
	}
}

func TestVerifyStatementsRequiresEveryBlock(t *testing.T) {
	blocks := []Statement{
		{File: "a/a.go", StartLine: 3, StartColumn: 1, EndLine: 3, EndColumn: 2, Statements: 1},
		{File: "a/a.go", StartLine: 4, StartColumn: 1, EndLine: 4, EndColumn: 2, Statements: 1},
	}
	observed := map[string]uint64{blocks[0].ID(): 1}
	err := VerifyStatements(blocks, observed)
	if err == nil {
		t.Fatal("VerifyStatements accepted an uncovered statement block")
	}
	if !strings.Contains(err.Error(), blocks[1].ID()) || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("error does not name the exact missing block: %v", err)
	}

	observed[blocks[1].ID()] = 0
	err = VerifyStatements(blocks, observed)
	if err == nil || !strings.Contains(err.Error(), "zero") {
		t.Fatalf("VerifyStatements did not distinguish zero hits: %v", err)
	}
}

func TestVerifyStatementsRejectsUnexpectedAndNil(t *testing.T) {
	blocks := []Statement{{File: "a/a.go", StartLine: 3, StartColumn: 1, EndLine: 3, EndColumn: 2, Statements: 1}}
	if err := VerifyStatements(blocks, map[string]uint64{blocks[0].ID(): 1, "b/b.go:1.1,1.2": 1}); err == nil || !strings.Contains(err.Error(), "unexpected") {
		t.Fatalf("VerifyStatements accepted an unexpected block: %v", err)
	}
	if err := VerifyStatements(nil, nil); err == nil {
		t.Fatal("VerifyStatements accepted a nil inventory")
	}
	empty := make([]Statement, 0)
	if err := VerifyStatements(empty, map[string]uint64{}); err != nil {
		t.Fatalf("VerifyStatements rejected a valid empty inventory: %v", err)
	}
}

func TestArtifactCoverageVerifyStatementsRejectsInvalidExpectedBlocks(t *testing.T) {
	valid := Statement{File: "a/a.go", StartLine: 1, StartColumn: 0, EndLine: 1, EndColumn: 1, Statements: 1}
	cases := []struct {
		name   string
		mutate func(*Statement)
	}{
		{name: "file", mutate: func(s *Statement) { s.File = "" }},
		{name: "start line", mutate: func(s *Statement) { s.StartLine = 0 }},
		{name: "start column", mutate: func(s *Statement) { s.StartColumn = -1 }},
		{name: "end line", mutate: func(s *Statement) { s.EndLine = 0 }},
		{name: "end column", mutate: func(s *Statement) { s.EndColumn = -1 }},
		{name: "statements", mutate: func(s *Statement) { s.Statements = 0 }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			block := valid
			tc.mutate(&block)
			err := VerifyStatements([]Statement{block}, map[string]uint64{})
			if err == nil {
				t.Fatal("VerifyStatements accepted an invalid expected block")
			}
			if !strings.Contains(err.Error(), "invalid expected statement") {
				t.Fatalf("error = %v, want invalid expected statement", err)
			}
		})
	}
}

func TestArtifactCoverageVerifyStatementsRejectsDuplicateExpectedBlock(t *testing.T) {
	block := Statement{File: "a/a.go", StartLine: 1, StartColumn: 1, EndLine: 1, EndColumn: 2, Statements: 1}
	err := VerifyStatements([]Statement{block, block}, map[string]uint64{block.ID(): 1})
	if err == nil {
		t.Fatal("VerifyStatements accepted a duplicate expected block")
	}
	if !strings.Contains(err.Error(), "duplicate expected statement") {
		t.Fatalf("error = %v, want duplicate expected statement", err)
	}
}

func artifactCoverageStatementProfile(location, statements, count string) []byte {
	return []byte("mode: atomic\n" + location + " " + statements + " " + count + "\n")
}

func TestArtifactCoverageParseStatementProfileRejectsMalformedPositions(t *testing.T) {
	cases := []struct {
		name     string
		location string
	}{
		{name: "missing separator", location: "not-a-location"},
		{name: "trailing separator", location: "example.com/fixture/a/a.go:"},
		{name: "missing range", location: "example.com/fixture/a/a.go:3"},
		{name: "empty start range", location: "example.com/fixture/a/a.go:,3.1"},
		{name: "empty end range", location: "example.com/fixture/a/a.go:3.1,"},
		{name: "start missing dot", location: "example.com/fixture/a/a.go:3,4.2"},
		{name: "start malformed line", location: "example.com/fixture/a/a.go:x.1,4.2"},
		{name: "start nonpositive line", location: "example.com/fixture/a/a.go:0.1,4.2"},
		{name: "start malformed column", location: "example.com/fixture/a/a.go:3.x,4.2"},
		{name: "end missing dot", location: "example.com/fixture/a/a.go:3.1,4"},
		{name: "end malformed line", location: "example.com/fixture/a/a.go:3.1,x.2"},
		{name: "end nonpositive line", location: "example.com/fixture/a/a.go:3.1,0.2"},
		{name: "end negative column", location: "example.com/fixture/a/a.go:3.1,4.-1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := ParseStatementProfile(artifactCoverageStatementProfile(tc.location, "1", "0"), statementFixture())
			if err == nil {
				t.Fatal("ParseStatementProfile accepted a malformed position")
			}
			if !strings.Contains(err.Error(), "malformed") {
				t.Fatalf("error = %v, want malformed", err)
			}
		})
	}
}

func TestArtifactCoverageParseStatementProfileRejectsMalformedCountsAndMissingMode(t *testing.T) {
	location := "example.com/fixture/a/a.go:3.1,3.2"
	cases := []struct {
		name       string
		statements string
		count      string
		want       string
	}{
		{name: "statements not a number", statements: "x", count: "0", want: "malformed statement count"},
		{name: "statements negative", statements: "-1", count: "0", want: "malformed statement count"},
		{name: "count not a number", statements: "1", count: "x", want: "malformed or negative hit count"},
		{name: "count negative", statements: "1", count: "-1", want: "malformed or negative hit count"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := ParseStatementProfile(artifactCoverageStatementProfile(location, tc.statements, tc.count), statementFixture())
			if err == nil {
				t.Fatal("ParseStatementProfile accepted a malformed count")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want %q", err, tc.want)
			}
		})
	}

	if _, _, err := ParseStatementProfile([]byte("  \n\n"), statementFixture()); err == nil || !strings.Contains(err.Error(), "no mode line") {
		t.Fatalf("ParseStatementProfile accepted a profile without a mode line: %v", err)
	}
}

func TestArtifactCoverageParseStatementProfileRejectsUnknownSelectedPackageSource(t *testing.T) {
	profile := artifactCoverageStatementProfile("example.com/fixture/a/extra.go:3.1,3.2", "1", "0")
	_, _, err := ParseStatementProfile(profile, statementFixture())
	if err == nil {
		t.Fatal("ParseStatementProfile accepted a source outside the frozen source set")
	}
	if !strings.Contains(err.Error(), "unknown source") {
		t.Fatalf("error = %v, want unknown source", err)
	}
}

func TestArtifactCoverageModuleRelativeProfilePathRejectsEscape(t *testing.T) {
	set := statementFixture()
	set.Packages = []PackageInfo{{ImportPath: "example.com/fixture/a", Package: "a", Dir: "../outside"}}
	_, err := moduleRelativeProfilePath("example.com/fixture/a/x.go", set)
	if err == nil {
		t.Fatal("moduleRelativeProfilePath accepted a path that escapes the module")
	}
	if !strings.Contains(err.Error(), "escapes module") {
		t.Fatalf("error = %v, want escapes module", err)
	}
}

// A profile entry whose package directory and file collapse to the package root
// (or its parent) is rejected before the relative path can be trusted. These
// cases exercise the earlier operands of the escape guard, so the later checks
// are genuinely short-circuited rather than merely untested.
func TestArtifactCoverageModuleRelativeProfilePathRejectsRootAliases(t *testing.T) {
	cases := []struct {
		name string
		dir  string
	}{
		{name: "current directory", dir: "."},
		{name: "parent directory", dir: ".."},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			set := statementFixture()
			set.Packages = []PackageInfo{{ImportPath: "example.com/fixture/a", Package: "a", Dir: tc.dir}}
			// The trailing slash leaves an empty relative suffix, so path.Join
			// produces exactly the package directory alias.
			_, err := moduleRelativeProfilePath("example.com/fixture/a/", set)
			if err == nil {
				t.Fatal("moduleRelativeProfilePath accepted a root alias")
			}
			if !strings.Contains(err.Error(), "escapes module") {
				t.Fatalf("error = %v, want escapes module", err)
			}
		})
	}
}

func TestArtifactCoverageParseStatementProfileSortsEveryPositionField(t *testing.T) {
	profile := []byte(`mode: atomic
example.com/fixture/a/a.go:1.1,1.3 1 0
example.com/fixture/a/a.go:2.1,2.2 1 0
example.com/fixture/a/a.go:1.2,1.2 1 0
example.com/fixture/a/a.go:1.1,3.2 1 0
example.com/fixture/b/b.go:5.1,5.2 1 0
example.com/fixture/a/a.go:1.1,1.2 1 0
example.com/fixture/a/a.go:1.1,2.2 1 0
`)
	blocks, _, err := ParseStatementProfile(profile, statementFixture())
	if err != nil {
		t.Fatalf("ParseStatementProfile: %v", err)
	}
	want := []string{
		"a/a.go:1.1,1.2",
		"a/a.go:1.1,1.3",
		"a/a.go:1.1,2.2",
		"a/a.go:1.1,3.2",
		"a/a.go:1.2,1.2",
		"a/a.go:2.1,2.2",
		"b/b.go:5.1,5.2",
	}
	if len(blocks) != len(want) {
		t.Fatalf("blocks = %v, want %v", blocks, want)
	}
	for index, block := range blocks {
		if block.ID() != want[index] {
			t.Fatalf("block %d = %q, want %q", index, block.ID(), want[index])
		}
	}
}
