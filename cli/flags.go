package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

var currentWorkingDirectory = os.Getwd
var absolutePath = filepath.Abs

type parsed struct {
	inv     Invocation
	help    bool
	version bool
}

func parse(args []string, streams Streams) (parsed, error) {
	p, err := scanArgs(args)
	p.inv.Streams = streams
	return p, err
}

// CommandArgs scans global flags and returns only the leftover command tokens.
func CommandArgs(args []string) ([]string, error) {
	p, err := scanArgs(args)
	if p.inv.Args == nil {
		return []string{}, err
	}
	return p.inv.Args, err
}

func scanArgs(args []string) (parsed, error) {
	var p parsed
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			p.inv.Args = append(p.inv.Args, args[i+1:]...)
			break
		}
		switch {
		case a == "--help":
			p.help = true
		case a == "--version":
			p.version = true
		case a == "--dry-run":
			p.inv.DryRun = true
		case a == "--verbose":
			p.inv.Verbose = true
		case a == "--quiet":
			p.inv.Quiet = true
		case a == "--json":
			p.inv.JSON = true
		case a == "--no-color":
			p.inv.NoColor = true
		case a == "--cwd", strings.HasPrefix(a, "--cwd="):
			v, next, err := flagValue(args, i, "--cwd")
			if err != nil {
				return p, err
			}
			p.inv.CWD, i = v, next
		case a == "--config", strings.HasPrefix(a, "--config="):
			v, next, err := flagValue(args, i, "--config")
			if err != nil {
				return p, err
			}
			p.inv.ConfigPath, i = v, next
		default:
			p.inv.Args = append(p.inv.Args, a)
		}
	}
	if p.inv.Verbose && p.inv.Quiet {
		return p, errors.New("--verbose and --quiet cannot be combined")
	}
	return p, nil
}

func flagValue(args []string, i int, flag string) (string, int, error) {
	a := args[i]
	if strings.HasPrefix(a, flag+"=") {
		value := strings.TrimPrefix(a, flag+"=")
		if value == "" || strings.HasPrefix(value, "-") {
			return "", i, fmt.Errorf("%s requires a value", flag)
		}
		return value, i, nil
	}
	if i+1 >= len(args) || strings.HasPrefix(args[i+1], "-") || args[i+1] == "" {
		return "", i, fmt.Errorf("%s requires a value", flag)
	}
	return args[i+1], i + 1, nil
}

func resolveCWD(cwd string) (string, error) {
	if cwd == "" {
		var err error
		cwd, err = currentWorkingDirectory()
		if err != nil {
			return "", err
		}
	}
	abs, err := absolutePath(cwd)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(abs)
	if err != nil || !info.IsDir() {
		return "", errors.New("not a directory")
	}
	return abs, nil
}

func printHelp(w io.Writer, app App) {
	usage := fmt.Sprintf("Usage: %s [global flags] <command> [args]", app.Name())
	if policy, ok := app.(UsagePolicy); ok {
		usage = policy.Usage()
	}
	_, _ = fmt.Fprintf(w, "%s\n\nGlobal flags: --config <path>, --cwd <dir>, --dry-run, --verbose, --quiet, --json, --no-color, --help, --version\n", usage)
}
