package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/outelier/core/config"
	"github.com/outelier/core/lockx"
)

type openExclusive func(path string) (io.WriteCloser, error)

func defaultOpenExclusive(path string) (io.WriteCloser, error) {
	return os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
}

type initResult struct {
	SchemaVersion int    `json:"schema_version"`
	Path          string `json:"path"`
}

type validateResult struct {
	SchemaVersion int    `json:"schema_version"`
	Path          string `json:"path"`
	Valid         bool   `json:"valid"`
}

func Run(ctx context.Context, args []string, streams Streams, app App) int {
	return runWithOpen(ctx, args, streams, app, defaultOpenExclusive)
}

func runWithOpen(ctx context.Context, args []string, streams Streams, app App, open openExclusive) int {
	streams = safeStreams(streams)
	parsed, err := parse(args, streams)
	if err != nil {
		return failResult(streams, app, jsonRequested(args), ExitUsage, err)
	}
	if parsed.version {
		_, _ = fmt.Fprintln(streams.Out, app.Version())
		return ExitOK
	}
	if parsed.help {
		printHelp(streams.Out, app)
		return ExitOK
	}
	cwd, err := resolveCWD(parsed.inv.CWD)
	if err != nil {
		return failResult(streams, app, jsonRequested(args), ExitUsage, errors.New("invalid working directory"))
	}
	parsed.inv.CWD = cwd

	jsonMode := parsed.inv.JSON
	var jsonOutput bytes.Buffer
	if jsonMode {
		parsed.inv.Streams.Out = &jsonOutput
	}
	code, err, product := dispatch(ctx, parsed.inv, app, open)
	if product && jsonMode {
		if policy, ok := app.(JSONStreamPolicy); ok && policy.JSONStreamOnly(parsed.inv) {
			if err != nil {
				return failResult(streams, app, false, code, err)
			}
			return ExitOK
		}
	}
	if err != nil {
		if jsonMode {
			result := bytes.TrimSpace(jsonOutput.Bytes())
			if len(result) > 0 && singleJSON(result) {
				writeDiagnostic(streams.Err, err)
				_, _ = streams.Out.Write(append(result, '\n'))
				return code
			}
		}
		return failResult(streams, app, jsonMode, code, err)
	}
	if !jsonMode {
		return ExitOK
	}
	result := bytes.TrimSpace(jsonOutput.Bytes())
	if len(result) == 0 {
		result = []byte("null")
	}
	if !singleJSON(result) {
		return failResult(streams, app, true, ExitError, errors.New("command produced invalid JSON output"))
	}
	_, _ = streams.Out.Write(append(result, '\n'))
	return ExitOK
}

func jsonRequested(args []string) bool {
	p, _ := scanArgs(args)
	return p.inv.JSON
}

func failResult(streams Streams, app App, jsonMode bool, code int, err error) int {
	writeDiagnostic(streams.Err, err)
	if jsonMode && code != 0 {
		writeJSONError(streams.Out, app, code)
	}
	return code
}

func dispatch(ctx context.Context, inv Invocation, app App, open openExclusive) (int, error, bool) {
	if len(inv.Args) > 0 {
		switch inv.Args[0] {
		case "init":
			if len(inv.Args) != 1 {
				return ExitUsage, errors.New("invalid init arguments"), false
			}
			code, err := runInit(inv, app, open)
			return code, err, false
		case "doctor":
			if len(inv.Args) != 1 {
				return ExitUsage, errors.New("invalid doctor arguments"), false
			}
			code, err := runDoctor(ctx, inv, app)
			return code, err, false
		case "config":
			if len(inv.Args) >= 2 && inv.Args[1] == "validate" {
				if len(inv.Args) != 2 {
					return ExitUsage, errors.New("invalid config validate arguments"), false
				}
				code, err := runValidate(inv, app)
				return code, err, false
			}
		}
	}
	if err := app.Run(ctx, inv); err != nil {
		return mapError(err), err, true
	}
	return ExitOK, nil, true
}

func runInit(inv Invocation, app App, open openExclusive) (int, error) {
	path := inv.ConfigPath
	if path == "" {
		path = filepath.Join(inv.CWD, app.ConfigStem()+".yaml")
	} else if !filepath.IsAbs(path) {
		path = filepath.Join(inv.CWD, path)
	}
	if inv.DryRun {
		if inv.JSON {
			_, _ = inv.Streams.Out.Write(encodeJSON(initResult{SchemaVersion: 1, Path: path}))
		}
		return ExitOK, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return ExitError, errors.New("cannot create starter configuration")
	}
	file, err := open(path)
	if err != nil {
		return ExitError, errors.New("cannot create starter configuration")
	}
	keep := false
	defer func() {
		if !keep {
			_ = os.Remove(path)
		}
	}()
	data := app.StarterConfig()
	if base := filepath.Base(path); base == "outelier.yaml" || base == "out.yaml" {
		data = wrapStarter(app.ConfigStem(), data)
	}
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		return ExitError, errors.New("cannot write starter configuration")
	}
	if err := file.Close(); err != nil {
		return ExitError, errors.New("cannot finalize starter configuration")
	}
	keep = true
	if inv.JSON {
		_, _ = inv.Streams.Out.Write(encodeJSON(initResult{SchemaVersion: 1, Path: path}))
	} else if !inv.Quiet {
		_, _ = fmt.Fprintf(inv.Streams.Err, "created %s\n", path)
	}
	return ExitOK, nil
}

func runValidate(inv Invocation, app App) (int, error) {
	source, err := config.Resolve(config.Options{CWD: inv.CWD, Path: inv.ConfigPath, Tool: app.ConfigStem()})
	if err != nil {
		return ExitUsage, errors.New("configuration error")
	}
	if err := app.ValidateConfig(source.Section, inv.CWD); err != nil {
		return ExitUsage, errors.New("configuration error")
	}
	if inv.JSON {
		_, _ = inv.Streams.Out.Write(encodeJSON(validateResult{SchemaVersion: 1, Path: source.Path, Valid: true}))
	} else if !inv.Quiet {
		_, _ = fmt.Fprintln(inv.Streams.Err, "configuration valid")
	}
	return ExitOK, nil
}

func runDoctor(ctx context.Context, inv Invocation, app App) (int, error) {
	report, err := app.Doctor(ctx, inv)
	if err != nil {
		return mapError(err), err
	}
	report.SchemaVersion = 1
	failed := false
	for _, check := range report.Checks {
		if check.Status != "pass" {
			failed = true
		}
	}
	if failed && inv.JSON {
		return ExitError, errors.New("doctor found failing checks")
	}
	if inv.JSON {
		_, _ = inv.Streams.Out.Write(encodeJSON(report))
	} else if !inv.Quiet {
		for _, check := range report.Checks {
			_, _ = fmt.Fprintf(inv.Streams.Err, "%s: %s", check.Name, check.Status)
			if check.Detail != "" {
				_, _ = fmt.Fprintf(inv.Streams.Err, " (%s)", check.Detail)
			}
			_, _ = fmt.Fprintln(inv.Streams.Err)
		}
	}
	if failed {
		return ExitError, errors.New("doctor found failing checks")
	}
	return ExitOK, nil
}

func wrapStarter(tool string, data []byte) []byte {
	var buffer bytes.Buffer
	buffer.WriteString(tool)
	buffer.WriteString(":\n")
	for _, line := range bytes.SplitAfter(data, []byte("\n")) {
		if len(line) != 0 {
			buffer.WriteString("  ")
			_, _ = buffer.Write(line)
		}
	}
	return buffer.Bytes()
}

func mapError(err error) int {
	var usage *UsageError
	if errors.As(err, &usage) {
		return ExitUsage
	}
	if errors.Is(err, lockx.ErrHeld) {
		return ExitLock
	}
	var recovery *RecoveryError
	if errors.As(err, &recovery) {
		return ExitRecovery
	}
	var coded *ExitCodeError
	if errors.As(err, &coded) && coded != nil && coded.Err != nil && coded.Code > 0 && coded.Code <= 255 {
		return coded.Code
	}
	return ExitError
}

func safeError(err error) error {
	var configErr *config.Error
	if errors.As(err, &configErr) {
		return errors.New("configuration error")
	}
	return err
}
