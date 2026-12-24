// Command covergate collects the fixed statement and decision coverage
// inventory and measurements for one Go module, and merges the native
// six-platform artifacts in CI.
package main

import (
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/outelier/core/internal/covergate"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		usage(stderr)
		return 2
	}
	switch args[0] {
	case "collect":
		return runCollect(args[1:], stdout, stderr)
	case "merge":
		return runMerge(args[1:], stdout, stderr)
	default:
		usage(stderr)
		return 2
	}
}

func usage(stderr io.Writer) {
	fmt.Fprintln(stderr, "usage: covergate collect --out <dir> [--timeout <duration>]")
	fmt.Fprintln(stderr, "       covergate merge --reports <dir>")
}

func runCollect(args []string, _ io.Writer, stderr io.Writer) int {
	flags := flag.NewFlagSet("covergate collect", flag.ContinueOnError)
	flags.SetOutput(stderr)
	out := flags.String("out", "", "directory for inventory.json and report.json")
	timeout := flags.Duration("timeout", covergate.DefaultTimeout, "per-test-binary go test timeout")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if *out == "" {
		fmt.Fprintln(stderr, "covergate: collect requires --out <dir>")
		return 2
	}
	if *timeout <= 0 {
		fmt.Fprintf(stderr, "covergate: --timeout must be positive, got %s\n", *timeout)
		return 2
	}
	if flags.NArg() != 0 {
		fmt.Fprintf(stderr, "covergate: unexpected arguments: %v\n", flags.Args())
		return 2
	}
	if err := covergate.Collect(covergate.Options{Out: *out, Timeout: *timeout}); err != nil {
		fmt.Fprintf(stderr, "covergate: %v\n", err)
		return 1
	}
	return 0
}

func runMerge(args []string, _ io.Writer, stderr io.Writer) int {
	flags := flag.NewFlagSet("covergate merge", flag.ContinueOnError)
	flags.SetOutput(stderr)
	reports := flags.String("reports", "", "directory containing the six coverage-<goos>-<goarch> reports")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if *reports == "" {
		fmt.Fprintln(stderr, "covergate: merge requires --reports <dir>")
		return 2
	}
	if flags.NArg() != 0 {
		fmt.Fprintf(stderr, "covergate: unexpected arguments: %v\n", flags.Args())
		return 2
	}
	if err := covergate.Merge(covergate.MergeOptions{ReportsDir: *reports, Environment: os.Environ()}); err != nil {
		fmt.Fprintf(stderr, "covergate: %v\n", err)
		return 1
	}
	return 0
}
