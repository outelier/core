package execx

import (
	"errors"
	"runtime"
	"strings"
	"unicode/utf16"
)

var (
	errBatchBudget      = errors.New("command exceeds budget")
	errBatchEmptyArgv   = errors.New("argv must contain at least one element")
	errBatchArgv0       = errors.New("placeholder must not be argv0")
	errBatchPlaceholder = errors.New("placeholder must occur exactly once")
)

func Batch(argv []string, placeholder string, values []string, budget int) ([][]string, error) {
	if len(argv) == 0 {
		return nil, errBatchEmptyArgv
	}
	if argv[0] == placeholder {
		return nil, errBatchArgv0
	}
	placeholderIndex := -1
	for i := 1; i < len(argv); i++ {
		if argv[i] != placeholder {
			continue
		}
		if placeholderIndex >= 0 {
			return nil, errBatchPlaceholder
		}
		placeholderIndex = i
	}

	return batchWithModel(argv, placeholderIndex, values, budget, runtime.GOOS == "windows")
}

func batchWithModel(argv []string, placeholderIndex int, values []string, budget int, windows bool) ([][]string, error) {
	if placeholderIndex < 0 {
		if commandLineUnits(argv, windows) > budget {
			return nil, errBatchBudget
		}
		return [][]string{append([]string(nil), argv...)}, nil
	}
	if len(values) == 0 {
		return nil, nil
	}

	prefix, suffix := argv[:placeholderIndex], argv[placeholderIndex+1:]
	fixed := makeBatch(prefix, nil, suffix)
	fixedUnits := commandLineUnits(fixed, windows)
	if fixedUnits > budget {
		return nil, errBatchBudget
	}
	available := budget - fixedUnits

	var batches [][]string
	start, used := 0, 0
	for i, value := range values {
		units := commandElementUnits(value, windows)
		if windows {
			units++ // One separator per value; fixed includes argv0.
		}
		if units > available {
			return nil, errBatchBudget
		}
		if units > available-used {
			batches = append(batches, makeBatch(prefix, values[start:i], suffix))
			start, used = i, 0
		}
		used += units
	}
	return append(batches, makeBatch(prefix, values[start:], suffix)), nil
}

func makeBatch(prefix, values, suffix []string) []string {
	batch := make([]string, 0, len(prefix)+len(values)+len(suffix))
	batch = append(batch, prefix...)
	batch = append(batch, values...)
	batch = append(batch, suffix...)
	return batch
}

func commandLineUnits(argv []string, windows bool) int {
	if len(argv) == 0 {
		return 0
	}
	total := 0
	for i, arg := range argv {
		if windows && i > 0 {
			total++
		}
		total += commandElementUnits(arg, windows)
	}
	if windows {
		total++
	}
	return total
}

func commandElementUnits(arg string, windows bool) int {
	if !windows {
		return len(arg) + 1
	}
	return utf16Units(windowsEscapeArg(arg))
}

func utf16Units(value string) int {
	return len(utf16.Encode([]rune(value)))
}

func windowsEscapeArg(arg string) string {
	if arg == "" {
		return `""`
	}
	if !strings.ContainsAny(arg, " \t\"") {
		return arg
	}
	quoted := strings.ContainsAny(arg, " \t")
	var b strings.Builder
	if quoted {
		b.WriteByte('"')
	}
	backslashes := 0
	for _, r := range arg {
		switch r {
		case '\\':
			backslashes++
		case '"':
			b.WriteString(strings.Repeat(`\`, backslashes*2+1))
			b.WriteRune(r)
			backslashes = 0
		default:
			if backslashes > 0 {
				b.WriteString(strings.Repeat(`\`, backslashes))
				backslashes = 0
			}
			b.WriteRune(r)
		}
	}
	if quoted {
		b.WriteString(strings.Repeat(`\`, backslashes*2))
		b.WriteByte('"')
	} else {
		b.WriteString(strings.Repeat(`\`, backslashes))
	}
	return b.String()
}
