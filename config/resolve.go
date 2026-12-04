package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"

	"go.yaml.in/yaml/v3"
)

var (
	validTool   = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
	getwd       = os.Getwd
	marshalYAML = yaml.Marshal
)

func Resolve(opts Options) (Source, error) {
	cwd, err := workingDir(opts.CWD)
	if err != nil {
		return Source{}, &Error{Err: err}
	}
	if !validTool.MatchString(opts.Tool) {
		return Source{}, &Error{Err: ErrInvalidTool}
	}

	if opts.Path != "" {
		path := opts.Path
		if !filepath.IsAbs(path) {
			path = filepath.Join(cwd, path)
		}
		base := filepath.Base(path)
		return readSelected(path, opts.Tool, base == "outelier.yaml" || base == "out.yaml")
	}

	for _, name := range []string{opts.Tool + ".yaml", "outelier.yaml", "out.yaml"} {
		path := filepath.Join(cwd, name)
		source, err := readSelected(path, opts.Tool, name == "outelier.yaml" || name == "out.yaml")
		if err == nil {
			return source, nil
		}
		if errors.Is(err, ErrNotFound) {
			continue
		}
		return Source{}, err
	}
	return Source{}, &Error{Path: filepath.Join(cwd, opts.Tool+".yaml"), Err: ErrNotFound}
}

func workingDir(cwd string) (string, error) {
	if cwd == "" {
		return getwd()
	}
	return filepath.Abs(cwd)
}

func readSelected(path, tool string, unified bool) (Source, error) {
	contents, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Source{}, &Error{Path: path, Err: ErrNotFound}
		}
		return Source{}, &Error{Path: path, Err: err}
	}
	if !unified {
		if _, err := parseMappingDocument(contents); err != nil {
			return Source{}, &Error{Path: path, Err: err}
		}
		return Source{Path: path, Section: contents}, nil
	}
	section, err := unifiedSection(contents, tool)
	if err != nil {
		return Source{}, &Error{Path: path, Err: err}
	}
	return Source{Path: path, Section: section}, nil
}

func unifiedSection(contents []byte, tool string) ([]byte, error) {
	mapping, err := parseMappingDocument(contents)
	if err != nil {
		return nil, err
	}
	for i := 0; i < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value != tool {
			continue
		}
		value := mapping.Content[i+1]
		if value.Kind != yaml.MappingNode {
			return nil, invalidFailure(errors.New("tool configuration section must be a mapping"))
		}
		section, err := marshalYAML(value)
		if err != nil {
			return nil, invalidFailure(err)
		}
		return section, nil
	}
	return nil, ErrNotFound
}

func parseMappingDocument(contents []byte) (*yaml.Node, error) {
	decoder := yaml.NewDecoder(bytes.NewReader(contents))
	var root yaml.Node
	if err := decoder.Decode(&root); err != nil {
		return nil, invalidFailure(err)
	}
	if err := noExtraDocument(decoder); err != nil {
		return nil, err
	}
	if root.Content[0].Kind != yaml.MappingNode {
		return nil, invalidFailure(errors.New("configuration root must be a mapping"))
	}
	if err := rejectDuplicateKeys(root.Content[0]); err != nil {
		return nil, err
	}
	return root.Content[0], nil
}

func rejectDuplicateKeys(node *yaml.Node) error {
	if node.Kind == yaml.MappingNode {
		keys := make(map[string]struct{}, len(node.Content)/2)
		for i := 0; i+1 < len(node.Content); i += 2 {
			key := node.Content[i]
			identity := fmt.Sprintf("%d:%s", key.Kind, key.Value)
			if _, ok := keys[identity]; ok {
				return duplicateFailure(errors.New("duplicate key"))
			}
			keys[identity] = struct{}{}
		}
	}
	for _, child := range node.Content {
		if err := rejectDuplicateKeys(child); err != nil {
			return err
		}
	}
	return nil
}

func noExtraDocument(decoder *yaml.Decoder) error {
	var extra yaml.Node
	if err := decoder.Decode(&extra); err == io.EOF {
		return nil
	} else if err != nil {
		return invalidFailure(err)
	}
	return invalidFailure(errors.New("configuration must contain one YAML document"))
}
