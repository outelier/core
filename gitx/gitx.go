package gitx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/outelier/core/execx"
)

type Repository struct {
	Root      string
	GitDir    string
	IndexPath string

	commonDir       string
	objectDirectory string
}

var ErrNotRepository = errors.New("not inside a Git repository")
var ErrEmptyCWD = errors.New("cwd must not be empty")
var ErrEmptyGitArgv = errors.New("git argv must contain at least one element")

func Discover(ctx context.Context, cwd string) (Repository, error) {
	if cwd == "" {
		return Repository{}, ErrEmptyCWD
	}
	repo, err := discoverWithQuery(ctx, cwd, discoverField)
	if err != nil {
		return Repository{}, err
	}
	if index := os.Getenv("GIT_INDEX_FILE"); index != "" {
		if !filepath.IsAbs(index) {
			index = filepath.Join(repo.Root, index)
		}
		repo.IndexPath = filepath.Clean(index)
	}
	return repo, nil
}

type discoverQuery func(context.Context, string, ...string) (string, error)

func discoverWithQuery(ctx context.Context, cwd string, runQuery discoverQuery) (Repository, error) {
	var repository Repository
	type fieldQuery struct {
		argv  []string
		field *string
	}
	queries := []fieldQuery{
		{[]string{"rev-parse", "--show-toplevel"}, &repository.Root},
		{[]string{"rev-parse", "--absolute-git-dir"}, &repository.GitDir},
		{[]string{"rev-parse", "--path-format=absolute", "--git-path", "index"}, &repository.IndexPath},
	}
	if os.Getenv("GIT_COMMON_DIR") != "" {
		queries = append(queries, fieldQuery{[]string{"rev-parse", "--path-format=absolute", "--git-common-dir"}, &repository.commonDir})
	}
	if os.Getenv("GIT_OBJECT_DIRECTORY") != "" {
		queries = append(queries, fieldQuery{[]string{"rev-parse", "--path-format=absolute", "--git-path", "objects"}, &repository.objectDirectory})
	}
	for _, fieldQuery := range queries {
		value, err := runQuery(ctx, cwd, fieldQuery.argv...)
		if err != nil {
			if ctx.Err() != nil {
				return Repository{}, ctx.Err()
			}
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
	environment := []string{
		"GIT_DIR=" + r.GitDir,
		"GIT_WORK_TREE=" + r.Root,
		"GIT_INDEX_FILE=" + r.IndexPath,
		"GIT_TERMINAL_PROMPT=0",
	}
	if r.commonDir != "" {
		environment = append(environment, "GIT_COMMON_DIR="+r.commonDir)
	}
	if r.objectDirectory != "" {
		environment = append(environment, "GIT_OBJECT_DIRECTORY="+r.objectDirectory)
	}
	err := execx.Run(ctx, execx.Command{
		Argv: args,
		Dir:  r.Root,
		Env:  environment,
		UnsetEnv: []string{
			"GIT_COMMON_DIR",
			"GIT_OBJECT_DIRECTORY",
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
	cmd := execx.Command{Argv: args}
	if os.Getenv("GIT_INDEX_FILE") == "" {
		cmd.UnsetEnv = []string{"GIT_INDEX_FILE"}
	}
	if err := execx.Run(ctx, cmd, execx.Streams{Out: &stdout}); err != nil {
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
