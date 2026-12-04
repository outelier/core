package execx

import (
	"reflect"
	"runtime"
	"testing"
)

func TestBatchRejectsInvalidArgv(t *testing.T) {
	for name, argv := range map[string][]string{
		"empty":                 nil,
		"placeholder argv0":     {"{}", "fixed"},
		"duplicate placeholder": {"tool", "{}", "fixed", "{}"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Batch(argv, "{}", []string{"value"}, 100); err == nil {
				t.Fatal("expected validation error")
			}
		})
	}
}

func TestBatchNoPlaceholderExactFitAndOverflow(t *testing.T) {
	argv := []string{"tool", "fixed"}
	budget := commandLineUnits(argv, false)
	if got, err := batchWithModel(argv, -1, nil, budget, false); err != nil || !reflect.DeepEqual(got, [][]string{argv}) {
		t.Fatalf("exact fit: batches = %#v, error = %v", got, err)
	}
	if _, err := batchWithModel(argv, -1, nil, budget-1, false); err == nil {
		t.Fatal("expected overflow error")
	}
}

func TestBatchBudget(t *testing.T) {
	argv := []string{"tool", "--name", "fixed", "{}"}
	values := []string{"one", "two", "three"}
	budget := commandLineUnits([]string{"tool", "--name", "fixed", "one", "two"}, runtime.GOOS == "windows")
	got, err := Batch(argv, "{}", values, budget)
	if err != nil {
		t.Fatal(err)
	}
	want := [][]string{
		{"tool", "--name", "fixed", "one", "two"},
		{"tool", "--name", "fixed", "three"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("batches = %#v, want %#v", got, want)
	}

	if _, err := Batch([]string{"tool", "very-long-fixed-argument", "{}"}, "{}", []string{"v"}, 1); err == nil {
		t.Fatal("expected oversized fixed argument error")
	}
}

func TestBatchRejectsOversizedFirstValue(t *testing.T) {
	if _, err := batchWithModel([]string{"tool", "{}"}, 1, []string{"too-large"}, len("tool")+1, false); err == nil {
		t.Fatal("expected oversized first value error")
	}
}

func TestBatchRejectsLateOversizedValue(t *testing.T) {
	argv := []string{"tool", "{}"}
	budget := commandLineUnits([]string{"tool", "a"}, false)
	if _, err := Batch(argv, "{}", []string{"a", "too-large"}, budget); err == nil {
		t.Fatal("expected late oversized value error")
	}
}

func TestBatchWindowsModelWithFixedArguments(t *testing.T) {
	argv := []string{"tool", "--flag", "{}"}
	budget := commandLineUnits([]string{"tool", "--flag", "a", "b"}, true)
	got, err := batchWithModel(argv, 2, []string{"a", "b", "c"}, budget, true)
	if err != nil {
		t.Fatal(err)
	}
	want := [][]string{{"tool", "--flag", "a", "b"}, {"tool", "--flag", "c"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("batches = %#v, want %#v", got, want)
	}
}

func TestBatchWindowsModelWithNoFixedArguments(t *testing.T) {
	argv := []string{"tool", "{}"}
	budget := commandLineUnits([]string{"tool", "a", "b"}, true)
	got, err := batchWithModel(argv, 1, []string{"a", "b", "c"}, budget, true)
	if err != nil {
		t.Fatal(err)
	}
	want := [][]string{{"tool", "a", "b"}, {"tool", "c"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("batches = %#v, want %#v", got, want)
	}
}

func TestCommandLineUnitsEmpty(t *testing.T) {
	if got := commandLineUnits(nil, false); got != 0 {
		t.Fatalf("empty POSIX command units = %d", got)
	}
	if got := commandLineUnits(nil, true); got != 0 {
		t.Fatalf("empty Windows command units = %d", got)
	}
}

func TestBatchBudgetModels(t *testing.T) {
	posix := []string{"tool", "é"}
	if got, want := commandLineUnits(posix, false), len("tool")+1+len("é")+1; got != want {
		t.Fatalf("POSIX units = %d, want %d", got, want)
	}
	windows := []string{"tool", "a b", `C:\path\`}
	if got := commandLineUnits(windows, true); got <= len("tool") {
		t.Fatalf("Windows units = %d, expected quoted command line accounting", got)
	}
	if got, want := commandLineUnits([]string{"😀"}, true), 3; got != want {
		t.Fatalf("Windows non-BMP units = %d, want %d", got, want)
	}
}

func TestWindowsEscapeArgMatchesCommandLineRules(t *testing.T) {
	cases := map[string]string{
		"":              `""`,
		"a b":           `"a b"`,
		`C:\path\ foo\`: "\"C:\\path\\ foo\\\\\"",
		`a"b`:           `a\"b`,
		`a"b\`:          `a\"b\`,
	}
	for input, want := range cases {
		if got := windowsEscapeArg(input); got != want {
			t.Errorf("windowsEscapeArg(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestWindowsBudgetExactFitAndOneOver(t *testing.T) {
	argv := []string{"tool", "a b", `C:\path\\`}
	budget := commandLineUnits(argv, runtime.GOOS == "windows")
	if got, err := Batch(argv, "{}", nil, budget); err != nil || !reflect.DeepEqual(got, [][]string{argv}) {
		t.Fatalf("exact fit: batches = %#v, error = %v", got, err)
	}
	if _, err := Batch(argv, "{}", nil, budget-1); err == nil {
		t.Fatal("expected one-over budget error")
	}
}

func TestBatchExpandsOnlyWholePlaceholder(t *testing.T) {
	got, err := Batch([]string{"tool", "prefix{}", "{}", "suffix"}, "{}", []string{"a", "b"}, 1000)
	if err != nil {
		t.Fatal(err)
	}
	want := [][]string{{"tool", "prefix{}", "a", "b", "suffix"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("batches = %#v, want %#v", got, want)
	}
}

func TestBatchDoesNotExpandPlaceholderInArgv0(t *testing.T) {
	argv := []string{"{}", "fixed"}
	if _, err := Batch(argv, "{}", []string{"value"}, 100); err == nil {
		t.Fatal("expected argv0 placeholder validation error")
	}
}

func TestBatchNoPlaceholderIsOneCommand(t *testing.T) {
	argv := []string{"tool", "one", "two"}
	got, err := Batch(argv, "{}", []string{"ignored"}, commandLineUnits(argv, runtime.GOOS == "windows"))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, [][]string{argv}) {
		t.Fatalf("batches = %#v, want one command", got)
	}
}

func TestBatchZeroValuesReturnsNoBatches(t *testing.T) {
	got, err := Batch([]string{"tool", "{}"}, "{}", nil, 100)
	if err != nil {
		t.Fatal(err)
	}
	if got != nil {
		t.Fatalf("batches = %#v, want nil", got)
	}
}

func TestBatchSplitsOnlyBetweenValues(t *testing.T) {
	argv := []string{"tool", "{}"}
	values := []string{"a", "b", "c"}
	budget := commandLineUnits([]string{"tool", "a", "b"}, runtime.GOOS == "windows")
	got, err := Batch(argv, "{}", values, budget)
	if err != nil {
		t.Fatal(err)
	}
	want := [][]string{{"tool", "a", "b"}, {"tool", "c"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("batches = %#v, want %#v", got, want)
	}
}
