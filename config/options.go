package config

import "errors"

type Options struct {
	CWD  string
	Path string
	Tool string
}

type Source struct {
	Path    string
	Section []byte
}

var (
	ErrNotFound    = errors.New("configuration file not found")
	ErrNilValidate = errors.New("validate must not be nil")
	ErrInvalidTool = errors.New("tool name must match [a-z][a-z0-9-]*")
)
