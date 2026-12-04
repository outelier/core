package gitx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/outelier/core/execx"
)

type Repository struct {
	Root      string
	GitDir    string
	IndexPath string
}

var ErrNotRepository = errors.New("not inside a Git repository")
var ErrEmptyCWD = errors.New("cwd must not be empty")
var ErrEmptyGitArgv = errors.New("git argv must contain at least one element")

func Discover(ctx context.Context, cwd string) (Repository, error) {
	if cwd == "" {
		return Repository{}, ErrEmptyCWD
	}
	return discoverWithQuery(ctx, cwd, discoverField)
}

type discoverQuery func(context.Context, string, ...string) (string, error)

func discoverWithQuery(ctx context.Context, cwd string, runQuery discoverQuery) (Repository, error) {
	var repository Repository
	queries := []struct {
		argv  []string
		field *string
	}{
		{[]string{"rev-parse", "--show-toplevel"}, &repository.Root},
		{[]string{"rev-parse", "--absolute-git-dir"}, &repository.GitDir},
		{[]string{"rev-parse", "--path-format=absolute", "--git-path", "index"}, &repository.IndexPath},
	}
	for _, fieldQuery := range queries {
		value, err := runQuery(ctx, cwd, fieldQuery.argv...)
		if err != nil {
			return Repository{}, fmt.Errorf("%w: %v", ErrNotRepository, err)
		}
		absolute, err := absolutePath(value)
		if err != nil {
			return Repository{}, fmt.Errorf("%w: %v", ErrNotRepository, err)
		}
		*fieldQuery.field = absolute
	}
	return repository, nil
}

func (r Repository) Run(ctx context.Context, argv ...string) ([]byte, error) {
	if len(argv) == 0 {
		return nil, ErrEmptyGitArgv
	}

	var stdout bytes.Buffer
	args := append([]string{"git", "--no-optional-locks", "-C", r.Root}, argv...)
	err := execx.Run(ctx, execx.Command{
		Argv: args,
		Dir:  r.Root,
		Env: []string{
			"GIT_DIR=" + r.GitDir,
			"GIT_WORK_TREE=" + r.Root,
			"GIT_INDEX_FILE=" + r.IndexPath,
			"GIT_TERMINAL_PROMPT=0",
		},
	}, execx.Streams{Out: &stdout})
	if err != nil {
		return nil, err
	}
	return stdout.Bytes(), nil
}

func discoverField(ctx context.Context, cwd string, argv ...string) (string, error) {
	var stdout bytes.Buffer
	args := append([]string{"git", "-C", cwd}, argv...)
	if err := execx.Run(ctx, execx.Command{Argv: args}, execx.Streams{Out: &stdout}); err != nil {
		return "", err
	}
	return stripOneLineEnding(stdout.String(), runtime.GOOS == "windows"), nil
}

func stripOneLineEnding(value string, windows bool) string {
	if windows && strings.HasSuffix(value, "\r\n") {
		return value[:len(value)-2]
	}
	if strings.HasSuffix(value, "\n") {
		return value[:len(value)-1]
	}
	return value
}

func absolutePath(path string) (string, error) {
	path = filepath.FromSlash(path)
	if !filepath.IsAbs(path) {
		return "", fmt.Errorf("git returned a non-absolute path %q", path)
	}
	return filepath.Clean(path), nil
}
