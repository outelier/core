package config

import (
	"bytes"
	"errors"
	"strings"

	"go.yaml.in/yaml/v3"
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

	if err := validateSection(section); err != nil {
		return zero, &Error{Err: err}
	}

	decoder := yaml.NewDecoder(bytes.NewReader(section))
	decoder.KnownFields(true)
	var value T
	if err := decoder.Decode(&value); err != nil {
		return zero, &Error{Err: decodeFailure(err)}
	}
	if err := validate(value); err != nil {
		return zero, &Error{Err: validationFailure(err)}
	}
	return value, nil
}

func validateSection(section []byte) error {
	_, err := parseMappingDocument(section)
	return err
}

func decodeFailure(err error) error {
	var typeErr *yaml.TypeError
	if errors.As(err, &typeErr) {
		for _, detail := range typeErr.Errors {
			if strings.Contains(detail, "field ") && strings.Contains(detail, "not found") {
				return unknownFailure(err)
			}
		}
	}
	return invalidFailure(err)
}
