package covergate

import (
	"errors"
	"fmt"
	"path"
	"sort"
	"strconv"
	"strings"
)

// Statement is one fixed executable statement block in the inventory. The
// block spans physical source positions and contains Statements executable
// statements as reported by the Go compiler's atomic coverage profile. Blocks
// with zero statements are not part of the denominator.
type Statement struct {
	File        string `json:"file"`
	StartLine   int    `json:"start_line"`
	StartColumn int    `json:"start_column"`
	EndLine     int    `json:"end_line"`
	EndColumn   int    `json:"end_column"`
	Statements  int    `json:"statements"`
}

// ID returns the stable module-relative identifier used for statement hits.
func (s Statement) ID() string {
	return fmt.Sprintf("%s:%d.%d,%d.%d", s.File, s.StartLine, s.StartColumn, s.EndLine, s.EndColumn)
}

func (s Statement) validate() error {
	switch {
	case s.File == "":
		return errors.New("empty file")
	case s.StartLine <= 0 || s.StartColumn < 0:
		return errors.New("invalid start position")
	case s.EndLine <= 0 || s.EndColumn < 0:
		return errors.New("invalid end position")
	case s.Statements <= 0:
		return errors.New("statement count must be positive")
	}
	return nil
}

// ParseStatementProfile parses an atomic Go coverage profile into the fixed
// statement-block denominator and its observed counts. It merges duplicate
// blocks produced when -coverpkg=./... instruments a package into more than one
// test binary, ignores zero-statement blocks, and rejects sources outside the
// selected production set. Counts are hit data; the returned Statement list
// does not depend on them.
func ParseStatementProfile(data []byte, set SourceSet) ([]Statement, map[string]uint64, error) {
	return parseStatementProfile(data, set, false)
}

// ParseStatementProfileSupplemental parses child-process coverage converted from
// GOCOVERDIR. Test-built foreign-module fixtures can appear there; their blocks
// are filtered out. Unknown or mismatched sources inside the target module stay
// hard errors, so this cannot hide missing own-module coverage. The primary
// profile remains strict.
func ParseStatementProfileSupplemental(data []byte, set SourceSet) ([]Statement, map[string]uint64, error) {
	return parseStatementProfile(data, set, true)
}

func parseStatementProfile(data []byte, set SourceSet, supplemental bool) ([]Statement, map[string]uint64, error) {
	lines := strings.Split(string(data), "\n")
	sources := make(map[string]struct{}, len(set.Sources))
	for _, source := range set.Sources {
		sources[source.Path] = struct{}{}
	}

	blocks := make(map[string]Statement)
	hits := make(map[string]uint64)
	sawMode := false
	for _, raw := range lines {
		line := strings.TrimSuffix(raw, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		if !sawMode {
			if line != "mode: atomic" {
				return nil, nil, fmt.Errorf("covergate: statement profile mode = %q, want atomic", line)
			}
			sawMode = true
			continue
		}

		fields := strings.Fields(line)
		if len(fields) != 3 {
			return nil, nil, fmt.Errorf("covergate: malformed statement profile line %q", line)
		}
		file, startLine, startColumn, endLine, endColumn, err := parseProfileLocation(fields[0])
		if err != nil {
			return nil, nil, fmt.Errorf("covergate: malformed statement profile line %q: %w", line, err)
		}
		rel, err := moduleRelativeProfilePath(file, set)
		if err != nil {
			if supplemental {
				continue
			}
			return nil, nil, err
		}
		if _, ok := sources[rel]; !ok {
			if supplemental {
				continue
			}
			return nil, nil, fmt.Errorf("covergate: statement profile names unknown source %q", rel)
		}
		statements, err := strconv.Atoi(fields[1])
		if err != nil || statements < 0 {
			return nil, nil, fmt.Errorf("covergate: malformed statement count %q", fields[1])
		}
		count, err := strconv.ParseInt(fields[2], 10, 64)
		if err != nil || count < 0 {
			return nil, nil, fmt.Errorf("covergate: malformed or negative hit count %q", fields[2])
		}
		if statements == 0 {
			continue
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
				return nil, nil, fmt.Errorf(
					"covergate: duplicate statement block %q has %d and %d statements",
					id, previous.Statements, statements,
				)
			}
		} else {
			blocks[id] = block
		}
		hits[id] += uint64(count)
	}
	if !sawMode {
		return nil, nil, errors.New("covergate: statement profile has no mode line")
	}

	out := make([]Statement, 0, len(blocks))
	for _, block := range blocks {
		out = append(out, block)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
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
	})
	return out, hits, nil
}

func parseProfileLocation(location string) (file string, startLine, startColumn, endLine, endColumn int, err error) {
	colon := strings.LastIndexByte(location, ':')
	if colon <= 0 || colon == len(location)-1 {
		return "", 0, 0, 0, 0, errors.New("missing file:position separator")
	}
	file = location[:colon]
	rangePart := location[colon+1:]
	comma := strings.IndexByte(rangePart, ',')
	if comma <= 0 || comma == len(rangePart)-1 {
		return "", 0, 0, 0, 0, errors.New("missing start,end range")
	}
	startLine, startColumn, err = parseProfilePosition(rangePart[:comma])
	if err != nil {
		return "", 0, 0, 0, 0, err
	}
	endLine, endColumn, err = parseProfilePosition(rangePart[comma+1:])
	if err != nil {
		return "", 0, 0, 0, 0, err
	}
	return file, startLine, startColumn, endLine, endColumn, nil
}

func parseProfilePosition(value string) (line, column int, err error) {
	dot := strings.IndexByte(value, '.')
	if dot <= 0 || dot == len(value)-1 {
		return 0, 0, fmt.Errorf("malformed position %q", value)
	}
	line, err = strconv.Atoi(value[:dot])
	if err != nil || line <= 0 {
		return 0, 0, fmt.Errorf("malformed line in %q", value)
	}
	column, err = strconv.Atoi(value[dot+1:])
	if err != nil || column < 0 {
		return 0, 0, fmt.Errorf("malformed column in %q", value)
	}
	return line, column, nil
}

func moduleRelativeProfilePath(file string, set SourceSet) (string, error) {
	file = strings.ReplaceAll(file, "\\", "/")
	packages := append([]PackageInfo(nil), set.Packages...)
	sort.Slice(packages, func(i, j int) bool {
		return len(packages[i].ImportPath) > len(packages[j].ImportPath)
	})
	for _, pkg := range packages {
		prefix := pkg.ImportPath + "/"
		if !strings.HasPrefix(file, prefix) {
			continue
		}
		rel := path.Join(pkg.Dir, strings.TrimPrefix(file, prefix))
		if rel == "." || rel == ".." || strings.HasPrefix(rel, "../") {
			return "", fmt.Errorf("covergate: profile source %q escapes module", file)
		}
		return rel, nil
	}
	return "", fmt.Errorf("covergate: unknown source %q outside the selected packages", file)
}

// VerifyStatements requires every expected statement block to have positive
// hits and rejects observations outside the fixed denominator. A nil expected
// slice means a missing inventory and always fails; a non-nil empty slice is a
// valid source set with no executable statements.
func VerifyStatements(expected []Statement, observed map[string]uint64) error {
	if expected == nil {
		return errors.New("covergate: nil statement inventory; a missing inventory never verifies")
	}
	required := make(map[string]Statement, len(expected))
	for _, block := range expected {
		if err := block.validate(); err != nil {
			return fmt.Errorf("covergate: invalid expected statement %+v: %w", block, err)
		}
		id := block.ID()
		if _, ok := required[id]; ok {
			return fmt.Errorf("covergate: duplicate expected statement %q", id)
		}
		required[id] = block
	}

	ids := make([]string, 0, len(required))
	for id := range required {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	var missing, zero, unexpected []string
	for _, id := range ids {
		hits, ok := observed[id]
		switch {
		case !ok:
			missing = append(missing, id)
		case hits == 0:
			zero = append(zero, id)
		}
	}
	for id := range observed {
		if _, ok := required[id]; !ok {
			unexpected = append(unexpected, id)
		}
	}
	sort.Strings(unexpected)
	if len(missing) == 0 && len(zero) == 0 && len(unexpected) == 0 {
		return nil
	}

	var message strings.Builder
	message.WriteString("covergate: statement coverage failed")
	if len(missing) > 0 {
		fmt.Fprintf(&message, "; missing=%s", strings.Join(missing, ","))
	}
	if len(zero) > 0 {
		fmt.Fprintf(&message, "; zero=%s", strings.Join(zero, ","))
	}
	if len(unexpected) > 0 {
		fmt.Fprintf(&message, "; unexpected=%s", strings.Join(unexpected, ","))
	}
	return errors.New(message.String())
}
