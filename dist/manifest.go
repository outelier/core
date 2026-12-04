package dist

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"sort"
)

// WriteManifest writes the canonical v1 manifest representation.
func WriteManifest(w io.Writer, m Manifest) error {
	if err := validateManifest(m); err != nil {
		return err
	}

	artifacts := append([]Artifact(nil), m.Artifacts...)
	sort.Slice(artifacts, func(i, j int) bool { return artifacts[i].Name < artifacts[j].Name })
	if artifacts == nil {
		artifacts = []Artifact{}
	}
	m.Artifacts = artifacts

	encoder := json.NewEncoder(w)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(m); err != nil {
		return fmt.Errorf("write manifest: %w", err)
	}
	return nil
}

// ReadManifest reads and strictly validates a v1 manifest.
func ReadManifest(r io.Reader) (Manifest, error) {
	var manifest Manifest
	var artifactsRaw json.RawMessage
	fields := map[string]strictField{
		"schema_version": {decode: func(raw json.RawMessage) error { return decodeField(raw, &manifest.SchemaVersion) }},
		"version":        {decode: func(raw json.RawMessage) error { return decodeField(raw, &manifest.Version) }},
		"artifacts":      {decode: func(raw json.RawMessage) error { artifactsRaw = append(artifactsRaw[:0], raw...); return nil }},
	}
	decoder := json.NewDecoder(r)
	if err := readStrictObject(decoder, "manifest", fields); err != nil {
		return Manifest{}, fmt.Errorf("parse manifest: %w", err)
	}
	if err := requireEnd(decoder); err != nil {
		return Manifest{}, fmt.Errorf("parse manifest: %w", err)
	}
	artifacts, err := decodeArtifacts(artifactsRaw)
	if err != nil {
		return Manifest{}, err
	}
	manifest.Artifacts = artifacts
	if err := validateManifest(manifest); err != nil {
		return Manifest{}, err
	}
	return manifest, nil
}

type strictField struct {
	nullable bool
	decode   func(json.RawMessage) error
}

func readStrictObject(decoder *json.Decoder, kind string, fields map[string]strictField) error {
	token, err := decoder.Token()
	if err != nil {
		return fmt.Errorf("read %s object: %w", kind, err)
	}
	if token != json.Delim('{') {
		return fmt.Errorf("%s must be an object", kind)
	}

	seen := make(map[string]struct{}, len(fields))
	for decoder.More() {
		key, err := decoder.Token()
		if err != nil {
			return fmt.Errorf("read %s field: %w", kind, err)
		}
		name := key.(string)
		field, ok := fields[name]
		if !ok {
			return fmt.Errorf("unknown %s field %q", kind, name)
		}
		if _, ok := seen[name]; ok {
			return fmt.Errorf("duplicate %s field %q", kind, name)
		}
		seen[name] = struct{}{}
		var raw json.RawMessage
		if err := decoder.Decode(&raw); err != nil {
			return fmt.Errorf("read %s field %q: %w", kind, name, err)
		}
		if isJSONNull(raw) && !field.nullable {
			return fmt.Errorf("%s field %q cannot be null", kind, name)
		}
		if err := field.decode(raw); err != nil {
			return fmt.Errorf("decode %s field %q: %w", kind, name, err)
		}
	}
	_, err = decoder.Token()
	if err != nil {
		return fmt.Errorf("end %s object: %w", kind, err)
	}
	for name := range fields {
		if _, ok := seen[name]; !ok {
			return fmt.Errorf("%s missing field %q", kind, name)
		}
	}
	return nil
}

func decodeArtifacts(raw json.RawMessage) ([]Artifact, error) {
	var rawArtifacts []json.RawMessage
	if err := json.Unmarshal(raw, &rawArtifacts); err != nil {
		return nil, fmt.Errorf("manifest artifacts must be an array: %w", err)
	}

	artifacts := make([]Artifact, 0, len(rawArtifacts))
	for _, rawArtifact := range rawArtifacts {
		var artifact Artifact
		fields := map[string]strictField{
			"name":   {decode: func(raw json.RawMessage) error { return decodeField(raw, &artifact.Name) }},
			"path":   {decode: func(raw json.RawMessage) error { return decodeField(raw, &artifact.Path) }},
			"format": {decode: func(raw json.RawMessage) error { return decodeField(raw, &artifact.Format) }},
			"sha256": {decode: func(raw json.RawMessage) error { return decodeField(raw, &artifact.SHA256) }},
			"os":     {nullable: true, decode: func(raw json.RawMessage) error { return decodeField(raw, &artifact.OS) }},
			"arch":   {nullable: true, decode: func(raw json.RawMessage) error { return decodeField(raw, &artifact.Arch) }},
			"size":   {decode: func(raw json.RawMessage) error { return decodeField(raw, &artifact.Size) }},
		}
		artifactDecoder := json.NewDecoder(bytes.NewReader(rawArtifact))
		if err := readStrictObject(artifactDecoder, "artifact", fields); err != nil {
			return nil, err
		}
		artifacts = append(artifacts, artifact)
	}
	return artifacts, nil
}

func decodeField(raw json.RawMessage, target any) error {
	return json.Unmarshal(raw, target)
}

func requireEnd(decoder *json.Decoder) error {
	token, err := decoder.Token()
	if err == io.EOF {
		return nil
	}
	if err != nil {
		return fmt.Errorf("trailing data: %w", err)
	}
	return fmt.Errorf("trailing JSON value %v", token)
}

func isJSONNull(raw json.RawMessage) bool { return bytes.Equal(bytes.TrimSpace(raw), []byte("null")) }
