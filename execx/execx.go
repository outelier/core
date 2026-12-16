package execx

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
)

type Command struct {
	Argv     []string
	Dir      string
	Env      []string
	UnsetEnv []string
}

type Streams struct {
	In       io.Reader
	Out, Err io.Writer
}

type ExitError struct {
	Code   int
	Stderr string
}

func (e *ExitError) Error() string {
	if e.Stderr == "" {
		return "command exited with status " + strconv.Itoa(e.Code)
	}
	return "command exited with status " + strconv.Itoa(e.Code) + ": " + e.Stderr
}

var ErrEmptyArgv = errors.New("argv must contain at least one element")
var ErrInvalidEnv = errors.New("environment entry must be KEY=VALUE")

func Run(ctx context.Context, cmd Command, streams Streams) error {
	if len(cmd.Argv) == 0 {
		return ErrEmptyArgv
	}
	inherited, err := withoutEnv(os.Environ(), cmd.UnsetEnv, runtime.GOOS == "windows")
	if err != nil {
		return err
	}
	env, err := overlayEnv(inherited, cmd.Env, runtime.GOOS == "windows")
	if err != nil {
		return err
	}

	child := exec.CommandContext(ctx, cmd.Argv[0], cmd.Argv[1:]...)
	child.Dir = cmd.Dir
	child.Env = env
	if streams.In != nil {
		child.Stdin = streams.In
	} else {
		child.Stdin = strings.NewReader("")
	}
	if streams.Out != nil {
		child.Stdout = streams.Out
	} else {
		child.Stdout = io.Discard
	}
	var stderr strings.Builder
	if streams.Err != nil {
		child.Stderr = io.MultiWriter(streams.Err, &stderr)
	} else {
		child.Stderr = &stderr
	}

	err = child.Run()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err == nil {
		return nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return &ExitError{Code: exitErr.ExitCode(), Stderr: strings.TrimSpace(stderr.String())}
	}
	return err
}

func withoutEnv(inherited, names []string, caseInsensitive bool) ([]string, error) {
	removed := make(map[string]struct{}, len(names))
	for _, name := range names {
		if name == "" || strings.ContainsAny(name, "=\x00") {
			return nil, ErrInvalidEnv
		}
		if caseInsensitive {
			name = strings.ToUpper(name)
		}
		removed[name] = struct{}{}
	}
	result := make([]string, 0, len(inherited))
	for _, entry := range inherited {
		key, _, ok := strings.Cut(entry, "=")
		if !ok || key == "" {
			result = append(result, entry)
			continue
		}
		if caseInsensitive {
			key = strings.ToUpper(key)
		}
		if _, exists := removed[key]; !exists {
			result = append(result, entry)
		}
	}
	return result, nil
}

func overlayEnv(inherited, overrides []string, caseInsensitive bool) ([]string, error) {
	positions := make(map[string]int, len(inherited)+len(overrides))
	result := make([]string, 0, len(inherited)+len(overrides))
	for _, entry := range inherited {
		keyEnd := strings.IndexByte(entry, '=')
		if keyEnd <= 0 {
			result = append(result, entry)
			continue
		}
		key := entry[:keyEnd]
		if caseInsensitive {
			key = strings.ToUpper(key)
		}
		if pos, ok := positions[key]; ok {
			result[pos] = entry
		} else {
			positions[key] = len(result)
			result = append(result, entry)
		}
	}
	for _, entry := range overrides {
		keyEnd := strings.IndexByte(entry, '=')
		if keyEnd <= 0 || strings.IndexByte(entry, 0) >= 0 {
			return nil, ErrInvalidEnv
		}
		key := entry[:keyEnd]
		lookup := key
		if caseInsensitive {
			lookup = strings.ToUpper(lookup)
		}
		if pos, ok := positions[lookup]; ok {
			result[pos] = entry
		} else {
			positions[lookup] = len(result)
			result = append(result, entry)
		}
	}
	return result, nil
}
