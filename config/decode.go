package config

import (
	"errors"
	"strings"

	"go.yaml.in/yaml/v4"
)

func Load[T any](opts Options, validate func(T) error) (T, error) {
	var zero T
	if validate == nil {
		return zero, &Error{Err: ErrNilValidate}
	}
	source, err := Resolve(opts)
	if err != nil {
		return zero, err
	}
	value, err := Decode(source.Section, validate)
	if err != nil {
		return zero, &Error{Path: source.Path, Err: err}
	}
	return value, nil
}

func Decode[T any](section []byte, validate func(T) error) (T, error) {
	var zero T
	if validate == nil {
		return zero, &Error{Err: ErrNilValidate}
	}

	if _, err := parseMappingDocument(section); err != nil {
		return zero, &Error{Err: err}
	}

	var value T
	if err := yaml.Load(section, &value, yaml.WithKnownFields()); err != nil {
		return zero, &Error{Err: decodeFailure(err)}
	}
	if err := validate(value); err != nil {
		return zero, &Error{Err: validationFailure(err)}
	}
	return value, nil
}

func decodeFailure(err error) error {
	var loadErrs *yaml.LoadErrors
	if errors.As(err, &loadErrs) {
		for _, detail := range loadErrs.Errors {
			if strings.Contains(detail.Message, "field ") && strings.Contains(detail.Message, "not found") {
				return unknownFailure(err)
			}
		}
	}
	return invalidFailure(err)
}
