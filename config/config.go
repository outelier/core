package config

import (
	"errors"
	"fmt"
)

type Error struct {
	Path string
	Err  error
}

func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	if e.Path == "" {
		return "configuration: " + safeReason(e.Err)
	}
	return fmt.Sprintf("configuration %s: %s", e.Path, safeReason(e.Err))
}

func (e *Error) Unwrap() error { return e.Err }

type failure struct {
	reason string
	err    error
}

func (e *failure) Error() string { return e.reason }
func (e *failure) Unwrap() error { return e.err }

func invalidFailure(err error) error   { return &failure{reason: "invalid configuration", err: err} }
func unknownFailure(err error) error   { return &failure{reason: "unknown field", err: err} }
func duplicateFailure(err error) error { return &failure{reason: "duplicate key", err: err} }
func validationFailure(err error) error {
	return &failure{reason: "validation failed", err: err}
}

func safeReason(err error) string {
	if err == nil {
		return "unknown error"
	}
	var safe *failure
	if errors.As(err, &safe) {
		return safe.reason
	}
	if errors.Is(err, ErrNotFound) {
		return ErrNotFound.Error()
	}
	if errors.Is(err, ErrNilValidate) {
		return ErrNilValidate.Error()
	}
	if errors.Is(err, ErrInvalidTool) {
		return ErrInvalidTool.Error()
	}
	return "invalid configuration"
}
